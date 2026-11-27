package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"provisioner-ubuntu/internal/autoinstall"
	"provisioner-ubuntu/internal/provconfig"
	"provisioner-ubuntu/internal/vmtest"
)

func testvmCmd() *cobra.Command {
	var iso, work, target, payload, serial, aptProxy, cacheDir, configFile string
	var goldenPathFile string
	var timeout time.Duration
	var repackOnly, golden bool
	cmd := &cobra.Command{
		Use:   "test-vm",
		Short: "Validate the autoinstall config end-to-end in a KVM VM",
		RunE: func(cmd *cobra.Command, args []string) error {
			if golden && repackOnly {
				return fmt.Errorf("--golden and --repack-only cannot be used together")
			}
			if cmd.Flags().Changed("golden-path-file") {
				if !golden {
					return fmt.Errorf("--golden-path-file requires --golden")
				}
				if goldenPathFile == "" {
					return fmt.Errorf("--golden-path-file must not be empty")
				}
			}
			// Identity (SSH credentials) comes from config/provisioner.yaml so
			// the ISO build and the test harness can't drift apart.
			pc, err := provconfig.Load(configFile)
			if err != nil {
				return err
			}
			if iso == "" {
				iso = pc.ISO
			}
			if iso == "" {
				return fmt.Errorf("ISO is required: set iso in config or pass --iso")
			}
			if serial == "" {
				serial = pc.Serial
			}
			pc.Serial = serial
			pc.ISO = iso
			cfg := autoinstall.Default()
			if golden {
				cfg = autoinstall.Golden()
			}
			if err := cfg.ApplyProvConfig(pc); err != nil {
				return err
			}
			vmtest.SetTestCredentials(pc.Identity.Username, pc.Identity.Password)
			if aptProxy != "" {
				cfg.AptProxy = aptProxy
			}

			if work == "" {
				work = filepath.Join(cacheDir, "vmtest-work")
			}

			// Golden mode: minimal install, cached by ISO and effective settings.
			if golden {
				hash, err := vmtest.FileSha256(iso)
				if err != nil {
					return fmt.Errorf("hash ISO: %w", err)
				}
				version := goldenCacheVersion(pc, aptProxy)
				cached := vmtest.GoldenImagePath(cacheDir, hash, version)
				if vmtest.GoldenImageCached(cacheDir, hash, version) {
					fmt.Printf("golden image cached: %s (%d bytes)\n", cached, fileSize(cached))
					return writeGoldenPathFile(goldenPathFile, cached)
				}
				fmt.Printf("building golden image (this will take ~10 min)...\n")
				if timeout == 0 {
					timeout = 30 * time.Minute
				}
				opts := vmtest.TestOptions{
					SourceISO:  iso,
					CacheDir:   cacheDir,
					WorkDir:    work,
					TargetDisk: target,
					Timeout:    timeout,
					Config:     cfg,
					// No payload — golden image is a clean install.
					ProgressFunc: func(p vmtest.ProgressReport) {
						tail := lastLine(filepath.Join(work, "console.log"))
						fmt.Printf("  progress: %.1f GiB written (vm %s) | %s\n", p.WrittenGiB, p.Status, tail)
					},
					OnStall: func(p vmtest.ProgressReport) {
						fmt.Printf("  ⚠ SILENT HANG: target not written for a while (%.1f GiB, vm %s)\n", p.WrittenGiB, p.Status)
					},
				}
				res, err := opts.Run()
				if err != nil {
					return err
				}
				if res.TimedOut {
					return fmt.Errorf("golden install timed out after %v — check %s", timeout, res.ConsoleLog)
				}
				if err := vmtest.CacheGoldenImage(cacheDir, hash, version, opts.TargetDisk); err != nil {
					return fmt.Errorf("cache golden: %w", err)
				}
				fmt.Printf("golden image cached: %s (%d bytes)\n", cached, fileSize(cached))
				return writeGoldenPathFile(goldenPathFile, cached)
			}

			// Default() is the production shape: no test packages, no SSH
			// server. This VM is driven over SSH, so opt both back in.
			cfg.Packages = autoinstall.TestPackages
			cfg.SSHInstall = true
			opts := vmtest.TestOptions{
				SourceISO:       iso,
				CacheDir:        cacheDir,
				WorkDir:         work,
				TargetDisk:      target,
				Timeout:         timeout,
				Config:          cfg,
				PayloadDir:      payload,
				ProvisionConfig: &pc,
				ProgressFunc: func(p vmtest.ProgressReport) {
					tail := lastLine(filepath.Join(work, "console.log"))
					fmt.Printf("  progress: %.1f GiB written (vm %s) | %s\n", p.WrittenGiB, p.Status, tail)
				},
				OnStall: func(p vmtest.ProgressReport) {
					fmt.Printf("  ⚠ SILENT HANG: target not written for a while (%.1f GiB, vm %s)\n", p.WrittenGiB, p.Status)
				},
			}
			if repackOnly {
				p, err := opts.Prepare()
				if err != nil {
					return err
				}
				fmt.Printf("repacked ISO: %s\n", p.Repacked)
				fmt.Printf("seed.iso:     %s\n", p.Seed)
				return nil
			}
			res, err := opts.Run()
			if err != nil {
				return err
			}
			if res.TimedOut {
				return fmt.Errorf("qemu timed out after %s — check %s", opts.Timeout, res.ConsoleLog)
			}
			fmt.Printf("qemu exited (install finished). target: %s\n", humanSize(res.TargetSize))
			fmt.Printf("console log: %s\n", res.ConsoleLog)
			return nil
		},
	}
	cmd.Flags().StringVar(&iso, "iso", "", "original Ubuntu ISO (default from config)")
	cmd.Flags().StringVar(&work, "work", "", "scratch dir (default $cache-dir/vmtest-work)")
	cmd.Flags().StringVar(&cacheDir, "cache-dir", "", "root cache dir (required)")
	cmd.Flags().StringVar(&target, "target", "", "qcow2 target (default $work/target.qcow2)")
	cmd.Flags().StringVar(&payload, "payload", "", "dir copied into nocloud/ (provision, first-boot.service, config/, ...)")
	cmd.Flags().StringVar(&serial, "serial", "", "target disk serial (default from config)")
	cmd.Flags().DurationVar(&timeout, "timeout", 40*time.Minute, "qemu timeout")
	cmd.Flags().StringVar(&aptProxy, "apt-proxy", "", "apt proxy for the install (e.g. http://10.0.2.2:3142 for host apt-cacher-ng)")
	cmd.Flags().BoolVar(&repackOnly, "repack-only", false, "build the repacked ISO and stop (no VM)")
	cmd.Flags().BoolVar(&golden, "golden", false, "build the cached golden base image (minimal install, Stage 1 Base)")
	cmd.Flags().StringVar(&goldenPathFile, "golden-path-file", "", "write the absolute golden image path to this file (requires --golden)")
	cmd.Flags().StringVar(&configFile, "config", "", "provisioner config file path (default: config/provisioner.yaml)")
	_ = cmd.MarkFlagRequired("cache-dir")
	return cmd
}

// writeGoldenPathFile publishes the selected image separately from progress logs.
func writeGoldenPathFile(pathFile, goldenPath string) error {
	if pathFile == "" {
		return nil
	}
	absolutePath, err := filepath.Abs(goldenPath)
	if err != nil {
		return fmt.Errorf("resolve golden image path: %w", err)
	}
	if err := os.WriteFile(pathFile, []byte(absolutePath+"\n"), 0o600); err != nil {
		return fmt.Errorf("write golden path file %q: %w", pathFile, err)
	}
	return nil
}

// goldenCacheVersion covers the effective base-install settings, excluding
// unrelated host paths and Git identity. Quoting keeps field boundaries distinct.
func goldenCacheVersion(pc provconfig.Config, aptProxy string) string {
	settings := []string{
		pc.Serial, pc.Identity.Username, pc.Identity.Password, pc.Identity.Hostname,
		pc.Identity.SSHKey, pc.Network.AptMirror, aptProxy,
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%q", settings)))
	return fmt.Sprintf("%s-%x", autoinstall.GoldenVersion, sum[:8])
}

func fileSize(path string) int64 {
	st, err := os.Stat(path)
	if err != nil {
		return -1
	}
	return st.Size()
}

func humanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGT"[exp])
}

func lastLine(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	lines := strings.Split(string(b), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line != "" {
			if len(line) > 80 {
				return line[:77] + "..."
			}
			return line
		}
	}
	return ""
}
