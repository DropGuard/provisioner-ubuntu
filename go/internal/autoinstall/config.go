// Package autoinstall builds the cloud-init seed artifacts (user-data and
// grub.cfg) for the Ubuntu desktop autoinstall flow, in a strongly-typed and
// unit-testable way.
//
// The two most history-laden bugs live here and are guarded by table tests:
//   - user-data must start with EXACTLY "#cloud-config" (a space breaks
//     cloud-init's content-type detection and silently drops the config).
//   - grub.cfg's kernel line must escape the ';' in "ds=nocloud;s=..." as
//     "\;" — an unescaped ';' makes grub truncate the cmdline.
package autoinstall

import (
	"fmt"
	"strings"

	"provisioner-ubuntu/internal/passwd"
	"provisioner-ubuntu/internal/paths"
	"provisioner-ubuntu/internal/provconfig"
)

// Identity configures the user created by the installer.
type Identity struct {
	Hostname     string
	Username     string
	PasswordHash string // from `openssl passwd -6` (or argon2) at build time
	SSHKey       string
}

// Config is the typed autoinstall configuration. It mirrors the fields of
// autoinstall/autoinstall.yaml.
type Config struct {
	Identity     Identity
	Locale       string
	Timezone     string
	Keyboard     string
	DiskSerial   string
	Packages     []string
	SSHAllowPW   bool
	SSHInstall   bool     // install openssh-server; implied by a non-empty SSHKey
	AptMirror    string   // primary apt mirror for the install (cloud-init apt: module)
	AptProxy     string   // apt proxy (e.g. host apt-cacher-ng at 10.0.2.2:3142); empty = none
	EarlyCommand []string // run in the live session BEFORE the install starts
	LateCommand  []string // run chrooted to /target during the install
	Reboot       bool     // shutdown action after install
}

// ApplyProvConfig layers config/provisioner.yaml over a Config, hashing the
// plaintext password on the way in. Every entry point that renders a seed
// (usb, test-vm, config-gen) goes through this, so the fields a user can set
// are applied identically everywhere and cannot drift between commands.
func (c *Config) ApplyProvConfig(pc provconfig.Config) error {
	for _, field := range []struct{ name, value string }{
		{"serial", pc.Serial},
		{"identity.username", pc.Identity.Username},
		{"identity.hostname", pc.Identity.Hostname},
		{"network.apt_mirror", pc.Network.AptMirror},
	} {
		if field.value == "" {
			return fmt.Errorf("config: %s is required", field.name)
		}
	}
	if c.Identity.PasswordHash == "" {
		if pc.Identity.Password == "" {
			return fmt.Errorf("config: identity.password is required (or provide --pass-hash for config-gen)")
		}
		hash, err := passwd.Hash(pc.Identity.Password)
		if err != nil {
			return fmt.Errorf("hash identity password: %w", err)
		}
		c.Identity.PasswordHash = hash
	}
	c.DiskSerial = pc.Serial
	c.Identity.Hostname = pc.Identity.Hostname
	c.SetUsername(pc.Identity.Username)
	c.Identity.SSHKey = pc.Identity.SSHKey
	c.AptMirror = pc.Network.AptMirror
	return nil
}

// SetUsername retargets the installed user, keeping late-commands rendered
// with the previous name (the sddm autologin heredoc) consistent.
func (c *Config) SetUsername(u string) {
	if u == "" || u == c.Identity.Username {
		return
	}
	old := c.Identity.Username
	c.Identity.Username = u
	for i, cmd := range c.LateCommand {
		if strings.Contains(cmd, old) {
			c.LateCommand[i] = strings.ReplaceAll(cmd, old, u)
		}
	}
}

// Default returns a Config matching the project's current autoinstall.yaml,
// including the late-commands that had to be added because the 26.04 desktop
// installer's Locale/TimeZone controllers are no-ops for the target, and the
// payload copy + first-boot service registration.
//
// Packages is deliberately empty: everything the provisioning pipeline needs
// (git, ansible, build-essential) is installed by bootstrap.sh and the Ansible
// roles afterwards, so nothing extra belongs on a user's machine. Test-only
// packages live in TestPackages and are injected by the VM harness.
func Default() Config {
	return Config{
		Identity: Identity{
			Hostname: provconfig.DefaultHostname,
			Username: provconfig.DefaultUsername,
		},
		Locale:     "en_US.UTF-8",
		Timezone:   "Asia/Shanghai",
		Keyboard:   "us",
		DiskSerial: provconfig.DefaultDiskSerial,
		Packages:   nil,
		// The China mirror matters here: archive.ubuntu.com crawls at ~90KB/s
		// through this host's proxy versus ~1.6MB/s for the mirror.
		AptMirror:  provconfig.DefaultAptMirror,
		SSHAllowPW: true,
		Reboot:     true,
		LateCommand: []string{
			// NOTE: We have standardized on the live-server ISO over the desktop ISO.
			// The desktop installer is bloated and "doesn't respect the user" (e.g. silently
			// drops Locale/TimeZone configurations). We explicitly apply them here as a
			// fallback to ensure a pure and highly predictable baseline environment.
			// `curtin in-target ... debconf-set-selections` applies the tzdata immediately.
			`curtin in-target --target=/target -- bash -c 'printf "tzdata tzdata/Areas select Asia\ntzdata tzdata/Zones/Asia select Shanghai\n" | debconf-set-selections'`,
			"echo 'LANG=en_US.UTF-8' > /target/etc/locale.conf",
			"sed -i 's/^# en_US.UTF-8/en_US.UTF-8/' /target/etc/locale.gen",
			"curtin in-target --target=/target -- locale-gen",
			"ln -sf /usr/share/zoneinfo/Asia/Shanghai /target/etc/localtime",
			"mkdir -p /target/etc/sddm.conf.d",
			"cat > /target/etc/sddm.conf.d/autologin.conf << 'EOF'\n[Autologin]\nUser=" + provconfig.DefaultUsername + "\nSession=plasmawayland\nEOF",
			// Copy payload into the installed system. bootstrap.sh runs the Ansible playbook.
			fmt.Sprintf("mkdir -p %s %s %s", "/target"+paths.ConfigDir, "/target"+paths.DotfilesDir, "/target"+paths.AnsibleDir),
			fmt.Sprintf("cp /cdrom/nocloud/bootstrap-provision.sh %s", "/target"+paths.BootstrapBin),
			fmt.Sprintf("cp -a /cdrom/nocloud/config/. %s/ 2>/dev/null || true", "/target"+paths.ConfigDir),
			fmt.Sprintf("cp -a /cdrom/nocloud/dotfiles/. %s/ 2>/dev/null || true", "/target"+paths.DotfilesDir),
			fmt.Sprintf("cp -a /cdrom/nocloud/ansible/. %s/ 2>/dev/null || true", "/target"+paths.AnsibleDir),
			fmt.Sprintf("chmod +x %s 2>/dev/null || true", "/target"+paths.BootstrapBin),
			// First-boot provisioning service.
			fmt.Sprintf("cp /cdrom/nocloud/first-boot.service %s", "/target"+paths.FirstBootUnit),
			"curtin in-target --target=/target -- systemctl enable first-boot.service",
		},
	}
}

// GoldenVersion is bumped manually whenever Golden()'s base config changes
// (packages, user, mirror, ...). The golden image cache key includes it, so
// bumping forces a clean rebuild instead of silently reusing a stale image.
// v3: username reverted dailyuser←dropguard (open-source identity); the v2
// cache was built under the dropguard name and is not SSH-reachable as dailyuser.
const GoldenVersion = "v3"

// TestPackages are the packages the E2E harness needs and a real install does
// not. openssh-server provides the SSH channel test-provision drives the guest
// over; qemu-guest-agent enables QMP guest-exec. Both are meaningless on a
// user's machine, so they are never part of Default().
var TestPackages = []string{
	"openssh-server",
	"qemu-guest-agent",
}

// Golden returns the minimal config for building the cached golden base image
// (Stage 1 of the e2e pipeline). The image is the smallest clean base Stage 2
// needs: a user to SSH into, openssh-server for the SSH channel, and
// qemu-guest-agent for future QEMU-level control. No snaps, no provision
// payload, no locale/timezone late-commands — the installer's default base is
// fine for a test image. The install finishes in ~6 minutes instead of 40.
// Stage 2 (test-provision) provisions on overlays of this image via SSH.
func Golden() Config {
	return Config{
		Identity: Identity{
			Hostname: provconfig.DefaultHostname,
			Username: provconfig.DefaultUsername,
		},
		Locale:     "en_US.UTF-8",
		Timezone:   "Asia/Shanghai",
		Keyboard:   "us",
		DiskSerial: provconfig.DefaultDiskSerial,
		Packages:   TestPackages,
		AptMirror:  provconfig.DefaultAptMirror,
		SSHAllowPW: true,
		SSHInstall: true,  // test-provision drives the guest over SSH
		Reboot:     false, // poweroff = clean VM exit signal
	}
}
