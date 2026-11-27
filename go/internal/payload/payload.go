// Package payload assembles the seed payload — the tree planted under the
// nocloud/ directory of the repacked ISO or the USB, which the autoinstall
// late-commands copy into the installed system. It closes the loop between the
// repo (scripts/, config/, dotfiles/) and the VM/USB harness: one command
// produces exactly the directory `test-vm --payload` and `usb --payload`
// expect, instead of hand-assembling it.
package payload

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"provisioner-ubuntu/internal/provconfig"
)

// scriptFiles maps required repo scripts to their installation-media names.
var scriptFiles = []struct{ src, dst string }{
	{"first-boot.service", "first-boot.service"},
	{"bootstrap.sh", "bootstrap-provision.sh"},
}

// Options configures the payload build.
type Options struct {
	Out             string // output dir (created if needed)
	Binary          string // provisioner binary, copied as "provision" ("" = skip)
	Scripts         string // repo scripts/ dir
	Config          string // repo config/ dir
	Dotfiles        string // repo dotfiles/ dir
	Ansible         string // repo ansible/ dir
	ProvisionConfig *provconfig.Config
}

// MetadataFile marks tool-owned output and is excluded from installation media.
const MetadataFile = ".provisioner-payload"

const ownershipContent = "provisioner-ubuntu payload v1\n"

// Build publishes a complete payload snapshot into an empty or tool-owned Out.
// A failed assembly leaves the previous snapshot intact.
func Build(o Options) error {
	if o.Out == "" {
		return fmt.Errorf("Out required")
	}
	if err := validateOutput(o); err != nil {
		return err
	}
	out, err := filepath.Abs(o.Out)
	if err != nil {
		return err
	}
	if _, err := checkOutput(out); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return err
	}
	staged, err := os.MkdirTemp(filepath.Dir(out), ".payload-build-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staged)
	o.Out = staged
	if err := buildInto(o); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(staged, MetadataFile), []byte(ownershipContent), 0o644); err != nil {
		return err
	}
	return publish(staged, out)
}

func buildInto(o Options) error {
	if o.Binary != "" {
		if err := copyMode(o.Binary, filepath.Join(o.Out, "provision"), 0o755); err != nil {
			return fmt.Errorf("provision binary: %w", err)
		}
	}

	if o.Scripts != "" {
		for _, sf := range scriptFiles {
			src := filepath.Join(o.Scripts, sf.src)
			if err := copyMode(src, filepath.Join(o.Out, sf.dst), 0o755); err != nil {
				return fmt.Errorf("%s: %w", sf.src, err)
			}
		}
	}
	if o.Config != "" {
		if o.Ansible != "" {
			if err := copyTree(o.Ansible, filepath.Join(o.Out, "ansible")); err != nil {
				return fmt.Errorf("ansible: %w", err)
			}
		}
		if err := copyTree(o.Config, filepath.Join(o.Out, "config")); err != nil {
			return fmt.Errorf("config: %w", err)
		}
		// Configuration, including private subscription data, is intentionally
		// copied to the owner's installation media.
	}
	if o.ProvisionConfig != nil {
		data, err := o.ProvisionConfig.YAML()
		if err != nil {
			return fmt.Errorf("render provisioner config: %w", err)
		}
		if err := os.MkdirAll(filepath.Join(o.Out, "config"), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(o.Out, "config", "provisioner.yaml"), data, 0o644); err != nil {
			return fmt.Errorf("write provisioner config: %w", err)
		}
	}
	if o.Dotfiles != "" {
		if err := copyTree(o.Dotfiles, filepath.Join(o.Out, "dotfiles")); err != nil {
			return fmt.Errorf("dotfiles: %w", err)
		}
	}
	return nil
}

func checkOutput(out string) (bool, error) {
	info, err := os.Lstat(out)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.IsDir() {
		return false, fmt.Errorf("payload output must be a directory, not a file or symlink: %s", out)
	}
	entries, err := os.ReadDir(out)
	if err != nil {
		return false, err
	}
	if len(entries) == 0 {
		return true, nil
	}
	marker := filepath.Join(out, MetadataFile)
	info, err = os.Lstat(marker)
	if err == nil && info.Mode().IsRegular() {
		data, err := os.ReadFile(marker)
		if err != nil {
			return false, err
		}
		if string(data) == ownershipContent {
			return true, nil
		}
	}
	return false, fmt.Errorf("refusing to replace nonempty unmanaged payload output %s; choose an empty directory or move the old output aside", out)
}

func publish(staged, out string) error {
	exists, err := checkOutput(out)
	if err != nil {
		return err
	}
	if !exists {
		return os.Rename(staged, out)
	}
	backup, err := os.MkdirTemp(filepath.Dir(out), ".payload-previous-*")
	if err != nil {
		return err
	}
	previous := filepath.Join(backup, "payload")
	if err := os.Rename(out, previous); err != nil {
		return errors.Join(err, os.Remove(backup))
	}
	if err := os.Rename(staged, out); err != nil {
		if restoreErr := os.Rename(previous, out); restoreErr != nil {
			return fmt.Errorf("publish payload: %w; restore previous output from %s: %w", err, previous, restoreErr)
		}
		return errors.Join(err, os.Remove(backup))
	}
	if err := os.RemoveAll(backup); err != nil {
		return fmt.Errorf("payload published to %s; remove previous output at %s: %w", out, backup, err)
	}
	return nil
}

func validateOutput(o Options) error {
	out, err := resolvePath(o.Out)
	if err != nil {
		return fmt.Errorf("resolve payload output: %w", err)
	}
	sources := []string{o.Binary, o.Scripts, o.Config, o.Dotfiles}
	if o.Config != "" {
		sources = append(sources, o.Ansible)
	}
	for _, src := range sources {
		if src == "" {
			continue
		}
		source, err := resolvePath(src)
		if err != nil {
			return fmt.Errorf("resolve payload source %s: %w", src, err)
		}
		insideOut, err := filepath.Rel(out, source)
		if err != nil {
			return err
		}
		insideSource, err := filepath.Rel(source, out)
		if err != nil {
			return err
		}
		if filepath.IsLocal(insideOut) || filepath.IsLocal(insideSource) {
			return fmt.Errorf("payload output %s overlaps source %s", o.Out, src)
		}
	}
	return nil
}

// resolvePath also resolves symlinked parents when the output does not exist yet.
func resolvePath(path string) (string, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	suffix := ""
	for {
		resolved, err := filepath.EvalSymlinks(path)
		if err == nil {
			return filepath.Join(resolved, suffix), nil
		}
		if !os.IsNotExist(err) {
			return "", err
		}
		parent := filepath.Dir(path)
		if parent == path {
			return "", err
		}
		suffix = filepath.Join(filepath.Base(path), suffix)
		path = parent
	}
}

// ReadDir loads payload files without build metadata and optionally overrides
// config/provisioner.yaml with the effective settings for this installation.
func ReadDir(dir string, config *provconfig.Config) (map[string][]byte, error) {
	files := map[string][]byte{}
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if rel == MetadataFile {
			return nil
		}
		files[rel], err = os.ReadFile(path)
		return err
	})
	if err != nil {
		return nil, err
	}
	if config != nil {
		data, err := config.YAML()
		if err != nil {
			return nil, fmt.Errorf("render provisioner config: %w", err)
		}
		files["config/provisioner.yaml"] = data
	}
	return files, nil
}

// copyTree recursively copies src to dst (shallow dirs preserved).
func copyTree(src, dst string) error {
	return filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, info.Mode())
		}
		return copyMode(path, target, info.Mode())
	})
}

// copyMode copies src to dst with the given mode, creating parent dirs.
func copyMode(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	source, err := in.Stat()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	defer out.Close()
	target, err := out.Stat()
	if err != nil {
		return err
	}
	if os.SameFile(source, target) {
		return fmt.Errorf("refusing to copy %s onto itself: %s", src, dst)
	}
	if err := out.Truncate(0); err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return err
}
