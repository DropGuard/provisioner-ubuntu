package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"provisioner-ubuntu/internal/payload"
	"provisioner-ubuntu/internal/provconfig"
	"provisioner-ubuntu/internal/usb"
)

func findRepoRoot() string {
	for _, dir := range []string{".", "..", "../.."} {
		if _, err := os.Stat(filepath.Join(dir, "ansible")); err == nil {
			return dir
		}
	}
	return "."
}

// usbCmd builds a bootable autoinstall USB (port of prepare-usb.sh).
func usbCmd() *cobra.Command {
	var iso, disk, serial, payloadDir, repo, configFile string
	cmd := &cobra.Command{
		Use:   "usb",
		Short: "Build a bootable autoinstall USB (needs root — WIPES the disk)",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := provconfig.Load(configFile)
			if err != nil {
				return err
			}

			if serial == "" {
				serial = cfg.Serial
			}
			if iso == "" {
				if cfg.ISO != "" {
					iso = cfg.ISO
				}
			}
			if iso == "" {
				return fmt.Errorf("base ISO is required: specify via --iso or set 'iso' in config/provisioner.yaml")
			}
			if disk == "" {
				disk = cfg.Disk
			}
			if repo == "" {
				if cfg.Repo != "" {
					repo = cfg.Repo
				} else {
					repo = findRepoRoot()
				}
			}

			if disk == "" {
				return fmt.Errorf("target disk is required: specify via --disk (e.g. --disk /dev/sdb) or set 'disk' in config/provisioner.yaml")
			}
			cfg.ISO, cfg.Disk, cfg.Serial, cfg.Repo = iso, disk, serial, repo

			payloadMap, err := buildUSBPayload(repo, payloadDir, cfg)
			if err != nil {
				return err
			}

			fmt.Printf("building USB on %s (target SSD serial: %s, iso: %s)...\n", disk, serial, iso)
			return usb.Build(usb.Options{
				ISO:       iso,
				Disk:      disk,
				Serial:    serial,
				User:      cfg.Identity.Username,
				Password:  cfg.Identity.Password,
				Hostname:  cfg.Identity.Hostname,
				SSHKey:    cfg.Identity.SSHKey,
				AptMirror: cfg.Network.AptMirror,
				Payload:   payloadMap,
			})
		},
	}
	cmd.Flags().StringVar(&configFile, "config", "", "provisioner config file path (default: config/provisioner.yaml)")
	cmd.Flags().StringVar(&iso, "iso", "", "original Ubuntu desktop ISO (default: auto-detect)")
	cmd.Flags().StringVar(&disk, "disk", "", "USB block device, e.g. /dev/sdb (WILL BE WIPED)")
	cmd.Flags().StringVar(&serial, "serial", "", "target system disk serial (default from config)")
	cmd.Flags().StringVar(&repo, "repo", "", "repository root containing ansible/, config/, dotfiles/ (default: auto-detect)")
	cmd.Flags().StringVar(&payloadDir, "payload", "", "explicit pre-built payload dir (optional; auto-builds if omitted)")
	return cmd
}

func buildUSBPayload(repo, payloadDir string, config provconfig.Config) (map[string][]byte, error) {
	if payloadDir == "" {
		tmpPayload, err := os.MkdirTemp("", "provision-payload-*")
		if err != nil {
			return nil, fmt.Errorf("create temp payload dir: %w", err)
		}
		defer os.RemoveAll(tmpPayload)
		fmt.Printf("auto-building seed payload from %s...\n", repo)
		if err := payload.Build(payload.Options{
			Out:      tmpPayload,
			Scripts:  filepath.Join(repo, "scripts"),
			Config:   filepath.Join(repo, "config"),
			Dotfiles: filepath.Join(repo, "dotfiles"),
			Ansible:  filepath.Join(repo, "ansible"),
		}); err != nil {
			return nil, fmt.Errorf("build payload: %w", err)
		}
		payloadDir = tmpPayload
	}
	payloadMap, err := payloadFromDir(payloadDir)
	if err != nil {
		return nil, err
	}
	configData, err := config.YAML()
	if err != nil {
		return nil, fmt.Errorf("render provisioner config: %w", err)
	}
	payloadMap["config/provisioner.yaml"] = configData
	return payloadMap, nil
}

// payloadFromDir reads payload files, excluding local build metadata.
func payloadFromDir(dir string) (map[string][]byte, error) {
	files := map[string][]byte{}
	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if rel == payload.MetadataFile {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files[rel] = data
		return nil
	})
	return files, err
}
