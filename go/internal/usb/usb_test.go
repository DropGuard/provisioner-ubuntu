package usb

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/diskfs/go-diskfs"
	"github.com/diskfs/go-diskfs/disk"
	"github.com/diskfs/go-diskfs/filesystem"
	"github.com/diskfs/go-diskfs/filesystem/iso9660"
)

func makeTestISO(test *testing.T) string {
	test.Helper()
	path := filepath.Join(test.TempDir(), "installer.iso")
	image, err := diskfs.Create(path, 10<<20, diskfs.SectorSizeDefault)
	if err != nil {
		test.Fatal(err)
	}
	defer image.Close()
	image.LogicalBlocksize = 2048
	fsys, err := image.CreateFilesystem(disk.FilesystemSpec{Partition: 0, FSType: filesystem.TypeISO9660})
	if err != nil {
		test.Fatal(err)
	}
	defer fsys.Close()
	for _, dir := range []string{"casper", "boot/grub"} {
		if err := fsys.Mkdir(dir); err != nil {
			test.Fatal(err)
		}
	}
	for _, name := range []string{"casper/vmlinuz", "casper/initrd", "boot/grub/grub.cfg"} {
		file, err := fsys.OpenFile(name, os.O_CREATE|os.O_RDWR)
		if err != nil {
			test.Fatal(err)
		}
		if _, err := file.Write([]byte("fixture")); err != nil {
			test.Fatal(err)
		}
		if err := file.Close(); err != nil {
			test.Fatal(err)
		}
	}
	if err := fsys.(*iso9660.FileSystem).Finalize(iso9660.FinalizeOptions{RockRidge: true}); err != nil {
		test.Fatal(err)
	}
	return path
}

func TestBuildRejectsInvalidInputsBeforeCommands(test *testing.T) {
	validISO := makeTestISO(test)
	invalidISO := filepath.Join(test.TempDir(), "corrupt.iso")
	if err := os.WriteFile(invalidISO, []byte("not an ISO"), 0o644); err != nil {
		test.Fatal(err)
	}
	regularDisk := filepath.Join(test.TempDir(), "not-a-block-device")
	if err := os.WriteFile(regularDisk, []byte("keep this file"), 0o644); err != nil {
		test.Fatal(err)
	}
	for _, scenario := range []struct {
		name, iso, disk, wantError string
		missingTool                bool
	}{
		{name: "missing ISO", iso: invalidISO + ".missing", disk: regularDisk, wantError: "read ISO"},
		{name: "corrupt ISO", iso: invalidISO, disk: regularDisk, wantError: "ISO"},
		{name: "ISO directory", iso: test.TempDir(), disk: regularDisk, wantError: "regular file"},
		{name: "missing tool", iso: validISO, disk: regularDisk, wantError: "required tool", missingTool: true},
		{name: "regular target", iso: validISO, disk: regularDisk, wantError: "block device"},
	} {
		test.Run(scenario.name, func(test *testing.T) {
			binDir := test.TempDir()
			logPath := filepath.Join(test.TempDir(), "commands.log")
			test.Setenv("COMMAND_LOG", logPath)
			test.Setenv("PATH", binDir)
			if !scenario.missingTool {
				for _, name := range []string{"parted", "mkfs.fat", "mount", "umount", "openssl"} {
					if err := os.WriteFile(filepath.Join(binDir, name), []byte("#!/bin/sh\nprintf 'unexpected command\\n' >> \"$COMMAND_LOG\"\nexit 99\n"), 0o755); err != nil {
						test.Fatal(err)
					}
				}
			}
			err := Build(Options{ISO: scenario.iso, Disk: scenario.disk})
			if err == nil || !strings.Contains(err.Error(), scenario.wantError) {
				test.Fatalf("expected %q error, got %v", scenario.wantError, err)
			}
			if commands, err := os.ReadFile(logPath); !os.IsNotExist(err) {
				test.Fatalf("preflight must not execute external commands: %s, %v", commands, err)
			}
		})
	}
}

func TestValidateISORejectsMissingFilesAndOversizedFiles(test *testing.T) {
	root := test.TempDir()
	if err := validateISO(os.DirFS(root)); err == nil {
		test.Fatal("missing installer files must fail")
	}
	for _, name := range []string{"casper/vmlinuz", "casper/initrd", "boot/grub/grub.cfg"} {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			test.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("fixture"), 0o644); err != nil {
			test.Fatal(err)
		}
	}
	if err := validateISO(os.DirFS(root)); err != nil {
		test.Fatal(err)
	}
	largeFile := filepath.Join(root, "casper/filesystem.squashfs")
	file, err := os.Create(largeFile)
	if err != nil {
		test.Fatal(err)
	}
	if err := file.Truncate(1 << 32); err != nil {
		file.Close()
		test.Fatal(err)
	}
	if err := file.Close(); err != nil {
		test.Fatal(err)
	}
	if err := validateISO(os.DirFS(root)); err == nil || !strings.Contains(err.Error(), "FAT32") {
		test.Fatalf("expected FAT32 size error, got %v", err)
	}
}

func TestWriteSeedReportsFailures(test *testing.T) {
	for _, name := range []string{"config", "dotfiles", "user-data", "autoinstall.yaml", "meta-data"} {
		test.Run(name, func(test *testing.T) {
			root := test.TempDir()
			if err := os.MkdirAll(filepath.Join(root, "boot/grub"), 0o755); err != nil {
				test.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, "boot/grub/grub.cfg"), []byte("original"), 0o644); err != nil {
				test.Fatal(err)
			}
			path := filepath.Join(root, "nocloud", name)
			if name == "config" || name == "dotfiles" {
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					test.Fatal(err)
				}
				if err := os.WriteFile(path, []byte("obstruction"), 0o644); err != nil {
					test.Fatal(err)
				}
			} else if err := os.MkdirAll(path, 0o755); err != nil {
				test.Fatal(err)
			}
			if err := writeSeed(root, []byte("#cloud-config\n"), nil); err == nil || !strings.Contains(err.Error(), name) {
				test.Fatalf("expected %s write failure, got %v", name, err)
			}
		})
	}
}

func TestWriteSeedPlantsFiles(test *testing.T) {
	for _, grubName := range []string{"boot/grub/grub.cfg", "EFI/BOOT/grub.cfg"} {
		test.Run(grubName, func(test *testing.T) {
			root := test.TempDir()
			grubPath := filepath.Join(root, grubName)
			if err := os.MkdirAll(filepath.Dir(grubPath), 0o755); err != nil {
				test.Fatal(err)
			}
			if err := os.WriteFile(grubPath, []byte("original"), 0o644); err != nil {
				test.Fatal(err)
			}
			userData := []byte("#cloud-config\nautoinstall: {}\n")
			payload := map[string][]byte{"ansible/main.yml": []byte("---\n")}
			if err := writeSeed(root, userData, payload); err != nil {
				test.Fatal(err)
			}
			for _, name := range []string{"user-data", "autoinstall.yaml"} {
				data, err := os.ReadFile(filepath.Join(root, "nocloud", name))
				if err != nil || string(data) != string(userData) {
					test.Fatalf("seed file %s: %q, %v", name, data, err)
				}
			}
			if data, err := os.ReadFile(filepath.Join(root, "nocloud/ansible/main.yml")); err != nil || string(data) != "---\n" {
				test.Fatalf("payload file: %q, %v", data, err)
			}
			if data, err := os.ReadFile(grubPath); err != nil || !strings.Contains(string(data), `ds=nocloud\;s=/cdrom/nocloud/`) {
				test.Fatalf("GRUB config: %q, %v", data, err)
			}
		})
	}
}

func TestRenderUserDataRetargetsUsername(test *testing.T) {
	if _, err := exec.LookPath("openssl"); err != nil {
		test.Skip("openssl is unavailable")
	}
	data, err := renderUserData(Options{User: "customuser", Password: "test-password", Serial: "custom-serial", Hostname: "test-host", AptMirror: "mirrors.example.test"})
	if err != nil {
		test.Fatal(err)
	}
	for _, want := range []string{"username: customuser", "User=customuser", "serial: custom-serial"} {
		if !strings.Contains(string(data), want) {
			test.Errorf("user-data is missing %q", want)
		}
	}
}

func TestPartitionPath(test *testing.T) {
	for device, want := range map[string]string{
		"/dev/sdb": "/dev/sdb1", "/dev/nvme0n1": "/dev/nvme0n1p1", "/dev/mmcblk0": "/dev/mmcblk0p1",
	} {
		if got := partitionPath(device); got != want {
			test.Errorf("partitionPath(%q) = %q, want %q", device, got, want)
		}
	}
}
