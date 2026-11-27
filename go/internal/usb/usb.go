// Package usb builds a bootable autoinstall USB drive (port of
// prepare-usb.sh): GPT + FAT32 partition, the ISO tree, the nocloud seed
// (user-data + payload), and the grub.cfg carrying the autoinstall kernel line.
// Requires root (parted, mkfs.fat, mount).
package usb

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/diskfs/go-diskfs"
	"github.com/diskfs/go-diskfs/filesystem"

	"provisioner-ubuntu/internal/autoinstall"
	"provisioner-ubuntu/internal/provconfig"
)

// Options for building the USB.
type Options struct {
	ISO       string // original Ubuntu desktop ISO
	Disk      string // block device, e.g. /dev/sdb (WILL BE WIPED)
	Serial    string // target system disk serial (autoinstall match)
	User      string // created user
	Password  string
	Hostname  string
	SSHKey    string
	AptMirror string
	Payload   map[string][]byte
}

// Build wipes and populates the USB drive.
func Build(opts Options) (buildErr error) {
	if opts.ISO == "" || opts.Disk == "" {
		return fmt.Errorf("ISO and target disk are required")
	}
	if err := validatePayload(opts.Payload); err != nil {
		return err
	}
	info, err := os.Stat(opts.ISO)
	if err != nil {
		return fmt.Errorf("read ISO %s: %w", opts.ISO, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("ISO must be a regular file: %s", opts.ISO)
	}
	disk, err := diskfs.Open(opts.ISO, diskfs.WithOpenMode(diskfs.ReadOnly))
	if err != nil {
		return fmt.Errorf("open ISO: %w", err)
	}
	defer disk.Close()
	fsys, err := disk.GetFilesystem(0)
	if err != nil {
		return fmt.Errorf("read ISO filesystem: %w", err)
	}
	if err := validateISO(fsys); err != nil {
		return err
	}
	for _, tool := range []string{"parted", "mkfs.fat", "mount", "umount", "openssl"} {
		if _, err := exec.LookPath(tool); err != nil {
			return fmt.Errorf("required tool %s: %w", tool, err)
		}
	}
	// Pin a by-id/by-path alias before validating or modifying the device.
	diskPath, err := filepath.EvalSymlinks(opts.Disk)
	if err != nil {
		return fmt.Errorf("resolve target disk %s: %w", opts.Disk, err)
	}
	info, err = os.Stat(diskPath)
	if err != nil {
		return fmt.Errorf("read target disk %s: %w", diskPath, err)
	}
	if info.Mode()&os.ModeDevice == 0 || info.Mode()&os.ModeCharDevice != 0 {
		return fmt.Errorf("target must be a block device: %s", diskPath)
	}
	target, err := os.OpenFile(diskPath, os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("open target disk for writing: %w", err)
	}
	if err := target.Close(); err != nil {
		return fmt.Errorf("close target disk: %w", err)
	}
	userData, err := renderUserData(opts)
	if err != nil {
		return err
	}
	mnt, err := os.MkdirTemp("", "usb-")
	if err != nil {
		return err
	}
	mounted := false
	defer func() {
		if mounted {
			if err := run("umount", mnt); err != nil {
				buildErr = errors.Join(buildErr, fmt.Errorf("unmount USB (mountpoint kept at %s): %w", mnt, err))
				return
			}
		}
		buildErr = errors.Join(buildErr, os.Remove(mnt))
	}()
	part := partitionPath(diskPath)
	if err := run("parted", "-s", diskPath, "mklabel", "gpt"); err != nil {
		return err
	}
	if err := run("parted", "-s", diskPath, "mkpart", "primary", "fat32", "0%", "100%"); err != nil {
		return err
	}
	if err := run("parted", "-s", diskPath, "set", "1", "boot", "on"); err != nil {
		return err
	}
	if err := run("mkfs.fat", "-F", "32", part); err != nil {
		return err
	}
	if err := run("mount", part, mnt); err != nil {
		return err
	}
	mounted = true

	if err := extractFiles(fsys, mnt); err != nil {
		return err
	}
	return writeSeed(mnt, userData, opts.Payload)
}

func partitionPath(disk string) string {
	if len(disk) > 0 && strings.ContainsAny(disk[len(disk)-1:], "0123456789") {
		return disk + "p1"
	}
	return disk + "1"
}

func validateISO(fsys fs.FS) error {
	for _, name := range []string{"casper/vmlinuz", "casper/initrd"} {
		if info, err := fs.Stat(fsys, name); err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("ISO is missing a readable installer file: %s", name)
		}
	}
	if info, err := fs.Stat(fsys, "boot/grub/grub.cfg"); err != nil || !info.Mode().IsRegular() {
		if info, err := fs.Stat(fsys, "EFI/BOOT/grub.cfg"); err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("ISO is missing boot/grub/grub.cfg or EFI/BOOT/grub.cfg")
		}
	}
	return fs.WalkDir(fsys, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("read ISO entry %s: %w", name, err)
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.Size() > 1<<32-1 {
			return fmt.Errorf("ISO file %s exceeds the FAT32 4 GiB file limit", name)
		}
		return nil
	})
}

func renderUserData(opts Options) ([]byte, error) {
	pc := provconfig.Config{Serial: opts.Serial}
	pc.Identity.Username = opts.User
	pc.Identity.Password = opts.Password
	pc.Identity.Hostname = opts.Hostname
	pc.Identity.SSHKey = opts.SSHKey
	pc.Network.AptMirror = opts.AptMirror
	cfg := autoinstall.Default()
	if err := cfg.ApplyProvConfig(pc); err != nil {
		return nil, err
	}
	ud, err := autoinstall.RenderUserData(cfg)
	if err != nil {
		return nil, err
	}
	return []byte(ud), nil
}

func validatePayload(payload map[string][]byte) error {
	for name := range payload {
		if !filepath.IsLocal(name) {
			return fmt.Errorf("payload path must stay inside nocloud: %q", name)
		}
		root, _, _ := strings.Cut(filepath.Clean(name), string(filepath.Separator))
		switch strings.ToLower(strings.TrimRight(root, ". ")) {
		case "user-data", "autoinstall.yaml", "meta-data":
			return fmt.Errorf("payload path conflicts with a generated seed file: %q", name)
		}
	}
	return nil
}

// writeSeed plants user-data + meta-data + payload + grub.cfg.
func writeSeed(root string, userData []byte, payload map[string][]byte) error {
	if err := validatePayload(payload); err != nil {
		return err
	}
	seedDir := filepath.Join(root, "nocloud")
	for _, dir := range []string{"config", "dotfiles"} {
		if err := os.MkdirAll(filepath.Join(seedDir, dir), 0o755); err != nil {
			return fmt.Errorf("create seed directory %s: %w", dir, err)
		}
	}
	for _, file := range []struct {
		name string
		data []byte
	}{
		{"user-data", userData},
		{"autoinstall.yaml", userData},
		{"meta-data", []byte("# cloud-init meta-data — intentionally empty.\n")},
	} {
		if err := os.WriteFile(filepath.Join(seedDir, file.name), file.data, 0o644); err != nil {
			return fmt.Errorf("write seed %s: %w", file.name, err)
		}
	}
	for name, data := range payload {
		dst := filepath.Join(seedDir, name)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, data, 0o755); err != nil {
			return err
		}
	}
	// grub.cfg with the autoinstall kernel line (escaped semicolon).
	grub := autoinstall.RenderGrubCfg("/cdrom/nocloud/", false)
	grubPath := filepath.Join(root, "boot", "grub", "grub.cfg")
	if _, err := os.Stat(grubPath); err != nil {
		grubPath = filepath.Join(root, "EFI", "BOOT", "grub.cfg")
	}
	return os.WriteFile(grubPath, []byte(grub), 0o644)
}

func extractFiles(fsys filesystem.FileSystem, dest string) error {
	var walk func(dir string) error
	walk = func(dir string) error {
		ents, err := fsys.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, e := range ents {
			src := filepath.Join(dir, e.Name())
			dst := filepath.Join(dest, dir, e.Name())
			if e.IsDir() {
				if err := os.MkdirAll(dst, 0o755); err != nil {
					return err
				}
				if err := walk(src); err != nil {
					return err
				}
				continue
			}
			if err := copyFromFS(fsys, src, dst); err != nil {
				return err
			}
		}
		return nil
	}
	return walk(".")
}

func copyFromFS(fsys filesystem.FileSystem, src, dst string) error {
	f, err := fsys.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, f)
	return errors.Join(err, out.Close())
}

func run(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}
