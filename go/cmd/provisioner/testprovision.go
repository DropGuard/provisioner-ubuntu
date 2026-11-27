package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/crypto/ssh"

	"provisioner-ubuntu/internal/payload"
	"provisioner-ubuntu/internal/provconfig"
	"provisioner-ubuntu/internal/vmtest"
)

// testProvisionCmd implements Stage 2 (Provision) of the e2e pipeline: it validates the
// first-boot provisioner on an overlay of the golden base image. It boots an overlay,
// delivers the provision payload via a non-cidata ISO, starts first-boot.service (the real
// provisioner), waits for it to finish, and asserts. Discarding the overlay rolls back.
func testProvisionCmd() *cobra.Command {
	var base, work, check, repo, cacheDir, configFile string
	var timeout time.Duration
	var checkOnly bool
	cmd := &cobra.Command{
		Use:   "test-provision",
		Short: "Stage 2 Provision: run first-boot provision on a golden base snapshot and assert via SSH",
		RunE: func(cmd *cobra.Command, args []string) error {
			// SSH credentials come from config/provisioner.yaml — the same
			// identity test-vm bakes into the golden image.
			pc, err := provconfig.Load(configFile)
			if err != nil {
				return err
			}
			username := pc.Identity.Username
			if username == "" {
				return fmt.Errorf("config: identity.username is required")
			}
			if pc.Identity.Password == "" {
				return fmt.Errorf("config: identity.password is required")
			}
			if pc.Serial == "" {
				return fmt.Errorf("config: serial is required")
			}
			if repo == "" {
				repo = pc.Repo
			}
			if repo == "" {
				repo = "."
			}
			pc.Repo = repo
			vmtest.SetTestCredentials(username, pc.Identity.Password)
			if work == "" {
				work = filepath.Join(cacheDir, "vmtest-provision")
			}
			if err := os.MkdirAll(work, 0o755); err != nil {
				return fmt.Errorf("mkdir %s: %w", work, err)
			}
			if check == "" {
				check = "ls -la /usr/local/bin/ /usr/local/share/provisioner-ubuntu/"
			}

			// --base is optional for --check-only: fall back to the cached
			// provisioned snapshot matching the current payload fingerprint.
			if base == "" {
				if !checkOnly {
					return fmt.Errorf("--base is required (or use --check-only to reuse the cached provisioned snapshot)")
				}
				fp, err := payloadFingerprint(repo, pc)
				if err != nil {
					return err
				}
				snap := filepath.Join(work, "base-"+fp+".qcow2")
				if _, err := os.Stat(snap); err != nil {
					return fmt.Errorf("no cached provisioned snapshot for the current payload — run a full provision first (it is saved automatically on success)")
				}
				base = snap
				fmt.Printf("check-only: using cached provisioned snapshot %s\n", base)
			}

			// check-only boots an already-provisioned base and runs --check
			// without re-provisioning — the fast iteration path once a
			// provisioned snapshot exists (playbook/payload unchanged).
			payloadISO := ""
			if !checkOnly {
				// Assemble the provision payload (scripts + config + dotfiles + ansible).
				payloadDir := filepath.Join(work, "payload")
				if err := payload.Build(payload.Options{
					Out:             payloadDir,
					Scripts:         filepath.Join(repo, "scripts"),
					Config:          filepath.Join(repo, "config"),
					Dotfiles:        filepath.Join(repo, "dotfiles"),
					Ansible:         filepath.Join(repo, "ansible"),
					ProvisionConfig: &pc,
				}); err != nil {
					return err
				}
				// Delivery ISO: non-cidata label so cloud-init ignores it; the guest
				// placement script mounts it by label.
				payloadISO = filepath.Join(work, "provision-payload.iso")
				if err := vmtest.WritePayloadISO(payloadISO, "provision-payload", payloadDir); err != nil {
					return err
				}
			}

			overlay := vmtest.SnapshotOverlayPath(work, "boot")
			if err := vmtest.CreateOverlay(base, overlay); err != nil {
				return fmt.Errorf("create overlay: %w", err)
			}
			fmt.Printf("snapshot overlay: %s (rollback = delete + recreate)\n", overlay)

			// VM boot/SSH has its own, shorter ceiling than the provision run:
			// a stuck boot should fail fast instead of eating the whole timeout
			// silently. 10m covers slow Server-ISO boots; tune if needed.
			bootTimeout := 10 * time.Minute
			if timeout < bootTimeout {
				bootTimeout = timeout
			}
			sess, err := vmtest.BootReady(vmtest.BootOptions{
				Disk: overlay, WorkDir: work, Serial: pc.Serial, Timeout: bootTimeout, Seed: payloadISO,
			})
			if err != nil {
				return err
			}
			defer sess.Kill()
			fmt.Printf("ssh up — console: %s/boot-console.log\n", work)

			if !checkOnly {
				// Deliver the payload + start first-boot provisioning (root via sudo).
				if err := deliverAndStartProvision(sess.SSH, base64.StdEncoding.EncodeToString(fetchSubscriptionBody(repo))); err != nil {
					return err
				}

				// Wait for the provisioner (first-boot.service) to finish.
				// Progress every 60s so a stuck apt/debconf is visible, not silent.
				consoleLog := filepath.Join(work, "boot-console.log")
				state, err := waitProvisionDone(sess.SSH, timeout, 60*time.Second, consoleLog)
				if err != nil {
					return err
				}
				// first-boot.service streams journal+console, so ansible failures and
				// the play recap land in boot-console.log — surface them here instead
				// of forcing a manual grep of a second file.
				if failCtx := consoleFailures(consoleLog); failCtx != "" {
					fmt.Printf("ansible failure/recap summary (boot-console.log):\n%s\n", failCtx)
				}
				if state == "failed" {
					return fmt.Errorf("first-boot.service FAILED — provision did not complete\ndebug: %s", debugBootHint(overlay, work, pc.Serial))
				}

				// Assert SDDM and an active local graphical session, allowing startup time.
				fmt.Println("asserting desktop graphical session autologin...")
				desktopCheckCmd := desktopCheckCommand(username, 30)
				if out, err := vmtest.SshRun(sess.SSH, desktopCheckCmd, 70*time.Second); err != nil {
					return fmt.Errorf("desktop autologin assertion FAILED: %w\n%s\ndebug: %s", err, out, debugBootHint(overlay, work, pc.Serial))
				}

				// Assert developer terminal environment: the target user must be able to resolve mise-managed toolchains both interactively and at login/desktop
				fmt.Println("asserting developer terminal environment & mise shims...")
				envCheckCmd := `
set -e
# 1. verify shim binaries exist
test -f "$HOME/.local/share/mise/shims/java"
test -f "$HOME/.local/share/mise/shims/mvn"
test -f "$HOME/.local/share/mise/shims/node"

# 2. verify interactive shell (loads .bashrc)
bash -i -c "which java mvn node && java -version" >/dev/null

# 3. verify login session / desktop inherits the shim PATH (loads .profile)
bash --login -c "which java mvn node" >/dev/null

echo "DEVELOPER_ENV_OK"
`
				if out, err := vmtest.SshRun(sess.SSH, envCheckCmd, 30*time.Second); err != nil || !strings.Contains(out, "DEVELOPER_ENV_OK") {
					return fmt.Errorf("developer environment assertion FAILED: %w\n%s\ndebug: %s", err, out, debugBootHint(overlay, work, pc.Serial))
				}

			} else {
				fmt.Println("check-only: booting already-provisioned snapshot, skipping full provision")
			}
			// The --check timeout follows --timeout: long checks (e.g. real package
			// installs inside the guest) must not be capped by a hardcoded 30s. The 1m
			// floor guards against the check itself hanging the whole pipeline.
			checkTimeout := timeout
			if checkTimeout < time.Minute {
				checkTimeout = time.Minute
			}
			out, err := vmtest.SshRun(sess.SSH, check, checkTimeout)
			fmt.Printf("guest check result:\n%s\n", out)
			if err != nil {
				return fmt.Errorf("ssh: %w\n%s\ndebug: %s", err, out, debugBootHint(overlay, work, pc.Serial))
			}
			// After check passes, flatten the overlay into a cached provisioned
			// snapshot keyed by payload fingerprint (the slow run becomes the asset:
			// subsequent --check-only reuses it in seconds). Kill the VM first —
			// qemu holds the overlay write lock; convert fails while it is alive.
			if !checkOnly {
				sess.Kill()
				time.Sleep(2 * time.Second)
				fp, fperr := payloadFingerprint(repo, pc)
				if fperr != nil {
					return fperr
				}
				snap := filepath.Join(work, "base-"+fp+".qcow2")
				if perr := promoteSnapshot(overlay, snap); perr != nil {
					fmt.Printf("WARNING: provisioning snapshot caching failed (this run is unaffected): %v\n", perr)
				} else {
					fmt.Printf("provisioned snapshot cached: %s (payload %s)\n", snap, fp)
					fmt.Printf("fast iteration: go run ./cmd/provisioner test-provision --check-only --check '<cmd>' --repo %s --cache-dir %s\n", repo, cacheDir)
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&base, "base", "", "base qcow2 (golden image; optional with --check-only, which reuses the cached provisioned snapshot)")
	cmd.Flags().StringVar(&repo, "repo", "", "repo root containing scripts/, config/, dotfiles/ (default from config, then .)")
	cmd.Flags().StringVar(&work, "work", "", "scratch dir (default $cache-dir/vmtest-provision)")
	cmd.Flags().StringVar(&cacheDir, "cache-dir", "", "root cache dir (required)")
	cmd.Flags().StringVar(&check, "check", "", "shell command to run in the guest (default: list provision payload)")
	cmd.Flags().DurationVar(&timeout, "timeout", 40*time.Minute, "provision timeout")
	cmd.Flags().BoolVar(&checkOnly, "check-only", false, "boot an already-provisioned base and run --check without re-provisioning")
	cmd.Flags().StringVar(&configFile, "config", "", "provisioner config file path (default: config/provisioner.yaml)")
	_ = cmd.MarkFlagRequired("cache-dir")
	return cmd
}

func desktopCheckCommand(username string, attempts int) string {
	return fmt.Sprintf(`set -eu
target_user='%s'
attempt=0
while [ "$attempt" -lt %d ]; do
    attempt=$((attempt + 1))
    if systemctl is-active --quiet sddm; then
        sessions=$(loginctl list-sessions --no-legend --no-pager)
        for session in $(printf '%%s\n' "$sessions" | awk '{print $1}'); do
            info=$(loginctl show-session "$session" --property=Name --property=Type --property=Active --property=Remote) || continue
            printf '%%s\n' "$info" | grep -Fxq "Name=$target_user" || continue
            printf '%%s\n' "$info" | grep -Eq '^Type=(wayland|x11)$' || continue
            printf '%%s\n' "$info" | grep -Fxq 'Active=yes' || continue
            printf '%%s\n' "$info" | grep -Fxq 'Remote=no' || continue
            exit 0
        done
    fi
    if [ "$attempt" -lt %d ]; then sleep 2; fi
done
echo "ERROR: SDDM is inactive or no active local graphical session exists for $target_user" >&2
exit 1
`, strings.ReplaceAll(username, "'", `'\''`), attempts, attempts)
}

// payloadFingerprint hashes the effective config and provision payload sources
// (ansible/, config/, dotfiles/, scripts/ — paths, modes and contents). The key
// names the cached provisioned snapshot; timestamps do not affect it.
func payloadFingerprint(repo string, config provconfig.Config) (string, error) {
	h := sha256.New()
	configData, err := config.YAML()
	if err != nil {
		return "", fmt.Errorf("fingerprint provisioner config: %w", err)
	}
	fmt.Fprintf(h, "config %x\n", sha256.Sum256(configData))
	for _, dir := range []string{"ansible", "config", "dotfiles", "scripts"} {
		root := filepath.Join(repo, dir)
		if _, err := os.Stat(root); os.IsNotExist(err) {
			continue
		}
		err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(repo, path)
			if err != nil {
				return err
			}
			if info.IsDir() {
				fmt.Fprintf(h, "dir %q %o\n", rel, info.Mode().Perm())
				return nil
			}
			file, err := os.Open(path)
			if err != nil {
				return err
			}
			defer file.Close()
			contents := sha256.New()
			if _, err := io.Copy(contents, file); err != nil {
				return err
			}
			fmt.Fprintf(h, "file %q %o %x\n", rel, info.Mode().Perm(), contents.Sum(nil))
			return nil
		})
		if err != nil {
			return "", fmt.Errorf("fingerprint %s: %w", dir, err)
		}
	}
	return hex.EncodeToString(h.Sum(nil))[:16], nil
}

// promoteSnapshot flattens the provisioning overlay (and its golden backing)
// into a standalone snapshot via qemu-img convert, written atomically. Older
// snapshots for stale payload fingerprints are pruned.
func promoteSnapshot(overlay, dest string) error {
	tmp := dest + ".tmp"
	if out, err := exec.Command("qemu-img", "convert", "-O", "qcow2", overlay, tmp).CombinedOutput(); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("qemu-img convert: %w\n%s", err, out)
	}
	if err := os.Rename(tmp, dest); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// provisionPlaceScript runs as root in the guest (via sudo): it mounts the
// payload ISO, copies the payload to the on-target locations (mirroring the
// autoinstall late-commands), and starts first-boot provisioning. set -e makes
// any failure (wrong label, missing file) surface as an error.
const provisionPlaceScript = `set -e
mkdir -p /mnt/payload /usr/local/share/provisioner-ubuntu/config /usr/local/share/provisioner-ubuntu/dotfiles /usr/local/share/provisioner-ubuntu/ansible
mount -t iso9660 -o ro /dev/disk/by-label/provision-payload /mnt/payload
cp /mnt/payload/first-boot.service /etc/systemd/system/first-boot.service
cp /mnt/payload/bootstrap-provision.sh /usr/local/bin/bootstrap-provision.sh
chmod +x /usr/local/bin/bootstrap-provision.sh
cp -a /mnt/payload/config/. /usr/local/share/provisioner-ubuntu/config/
cp -a /mnt/payload/dotfiles/. /usr/local/share/provisioner-ubuntu/dotfiles/
cp -a /mnt/payload/ansible/. /usr/local/share/provisioner-ubuntu/ansible/
systemctl daemon-reload
systemctl enable --now --no-block first-boot.service
`

// consoleFailures extracts ansible failure context from a test VM console log:
// first-boot.service streams StandardOutput=journal+console, so fatal:/FAILED!/
// play-recap lines land here. Keeps the last 15 matches — enough to see the
// failing task and the recap without opening the file.
func consoleFailures(logPath string) string {
	b, err := os.ReadFile(logPath)
	if err != nil {
		return ""
	}
	var lines []string
	for _, ln := range strings.Split(string(b), "\n") {
		if strings.Contains(ln, "fatal:") || strings.Contains(ln, "FAILED!") ||
			strings.Contains(ln, "play recap") || strings.Contains(ln, "ERROR!") ||
			strings.Contains(ln, "failed=") || strings.Contains(ln, "ignored:") ||
			strings.Contains(ln, "FAILED]") {
			lines = append(lines, ln)
		}
	}
	if len(lines) == 0 {
		return ""
	}
	if len(lines) > 15 {
		lines = lines[len(lines)-15:]
	}
	return strings.Join(lines, "\n")
}

// debugBootHint prints a ready-to-run qemu command to re-open the preserved
// overlay for interactive inspection, using the same credentials the harness
// booted with. Flags mirror vmtest.BootReady so the session behaves like the
// harness's.
func debugBootHint(overlay, work, serial string) string {
	vars := filepath.Join(work, "debug.vars")
	user, pass := vmtest.TestCredentials()
	netdev := strings.Join(vmtest.NetdevArgs(), " ")
	return fmt.Sprintf(`overlay kept at %s, to reopen an interactive session:
  cp /usr/share/OVMF/OVMF_VARS_4M.fd %s
  qemu-system-x86_64 -machine q35,accel=kvm -cpu host -m 4096 -smp 2 \
    -drive if=pflash,format=raw,readonly=on,file=/usr/share/OVMF/OVMF_CODE_4M.fd \
    -drive if=pflash,format=raw,file=%s \
    -drive file=%s,format=qcow2,if=none,id=target \
    -device virtio-blk-pci,drive=target,serial=%s \
    %s \
    -nographic -serial file:%s -monitor none -no-reboot
  (SSH into: ssh -p 2222 %s@localhost, password %s)`, overlay, vars, vars, overlay, serial, netdev, filepath.Join(work, "debug-console.log"), user, pass)
}

// deliverAndStartProvision runs the placement script as root via sudo. The
// golden image's dailyuser is in the sudo group with the build-time password
// "1" (matching the autoinstall identity).
//
// subB64 (base64 of the subscription response body, may be empty) is planted
// next to the subscription URL file as proxy-subscription-cache.txt — a
// test-only escape hatch: a fresh body can also be delivered over SSH straight
// from host memory, independently of any cache copied with the payload.
func deliverAndStartProvision(client *ssh.Client, subB64 string) error {
	script := provisionPlaceScript
	if subB64 != "" {
		script += fmt.Sprintf(`
printf %%s '%s' | base64 -d > /usr/local/share/provisioner-ubuntu/config/proxy-subscription-cache.txt
chmod 600 /usr/local/share/provisioner-ubuntu/config/proxy-subscription-cache.txt
`, subB64)
	}
	_, pass := vmtest.TestCredentials()
	safePass := strings.ReplaceAll(pass, "'", `'\''`)
	cmd := fmt.Sprintf("echo '%s' | sudo -S -p '' bash -c '%s'", safePass, strings.ReplaceAll(script, "'", `'\''`))
	out, err := vmtest.SshRun(client, cmd, 60*time.Second)
	if err != nil {
		return fmt.Errorf("deliver payload + start provision: %w\n%s", err, out)
	}
	return nil
}

// fetchSubscriptionBody resolves the subscription URL on the host (which has a
// working proxy and/or reachable IPv6) and returns the response body, or nil
// if no URL file exists or fetching failed. Failure is non-fatal: the guest
// still tries to fetch the subscription itself via sub2dae.py.
func fetchSubscriptionBody(repo string) []byte {
	urlBytes, err := os.ReadFile(filepath.Join(repo, "config", "proxy-subscription.txt"))
	if err != nil {
		return nil
	}
	url := strings.TrimSpace(strings.SplitN(string(urlBytes), "\n", 2)[0])
	if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
		return nil
	}
	client := &http.Client{Timeout: 20 * time.Second}
	for attempt := 1; attempt <= 3; attempt++ {
		resp, err := client.Get(url)
		if err == nil {
			body, err := io.ReadAll(resp.Body)
			resp.Body.Close()
			if err == nil && len(body) > 0 {
				fmt.Printf("subscription fetched on host (%d bytes), will inject via SSH\n", len(body))
				return body
			}
		}
		if attempt < 3 {
			time.Sleep(2 * time.Second)
		}
	}
	fmt.Printf("WARNING: host fetch of proxy subscription failed — guest will try to fetch it itself\n")
	return nil
}

// waitProvisionDone polls the first-boot.service state (a RemainAfterExit
// oneshot) until it leaves the running states — "active" (finished), "inactive"
// or "failed" — so the assertion runs against the provisioned system.
// systemctl exits non-zero for non-active states, so remote exit errors still
// allow reading the state; transport and timeout errors stop the wait.
//
// It is NOT a black box: every progressInterval it prints the elapsed wait and
// the last ansible TASK seen in the console log, so a hung provision (e.g. apt
// stuck on a debconf prompt) is visible immediately instead of silently eating
// the whole timeout.
func waitProvisionDone(client *ssh.Client, timeout, progressInterval time.Duration, consoleLog string) (string, error) {
	deadline := time.Now().Add(timeout)
	nextProgress := time.Now()
	var lastTask string
	for time.Now().Before(deadline) {
		out, runErr := vmtest.SshRun(client, "systemctl is-active first-boot.service", 10*time.Second)
		var exitErr *ssh.ExitError
		if runErr != nil && !errors.As(runErr, &exitErr) {
			return "", fmt.Errorf("read first-boot.service state: %w", runErr)
		}
		state := strings.TrimSpace(out)
		finished, err := provisionStateFinished(state)
		if err != nil {
			return "", err
		}
		if finished {
			fmt.Printf("first-boot.service state: %s\n", state)
			return state, nil
		}
		// Periodic progress: surface what ansible is doing right now.
		if time.Now().After(nextProgress) {
			cur := lastAnsibleTask(consoleLog)
			if cur != lastTask {
				lastTask = cur
			}
			aptLog, err := vmtest.SshRun(client, "tail -n 1 /var/log/apt/term.log 2>/dev/null || true", 5*time.Second)
			if err != nil {
				return "", fmt.Errorf("read provision progress: %w", err)
			}
			aptLog = strings.TrimSpace(aptLog)
			if aptLog != "" {
				aptLog = " | apt: " + aptLog
			}
			fmt.Printf("[wait %s] provision running — last ansible task: %s%s\n",
				time.Until(deadline).Truncate(time.Second)*-1, orEllipsis(lastTask), aptLog)
			nextProgress = time.Now().Add(progressInterval)
		}
		time.Sleep(5 * time.Second)
	}
	return "", fmt.Errorf("first-boot.service still running after %v", timeout)
}

func provisionStateFinished(state string) (bool, error) {
	switch state {
	case "active", "failed":
		return true, nil
	case "activating", "reloading", "deactivating", "inactive", "":
		return false, nil
	default:
		if strings.HasPrefix(state, "Failed to retrieve") || strings.Contains(state, "disconnected from message bus") {
			return false, nil
		}
		return false, fmt.Errorf("unexpected first-boot.service state: %s", state)
	}
}

// lastAnsibleTask returns the most recent "TASK [..]" line from the console log,
// so progress output shows where provisioning is stuck.
func lastAnsibleTask(consoleLog string) string {
	b, err := os.ReadFile(consoleLog)
	if err != nil {
		return "(log unreadable)"
	}
	last := ""
	for _, ln := range strings.Split(string(b), "\n") {
		if strings.Contains(ln, "TASK [") {
			last = ln
		}
	}
	return last
}

func orEllipsis(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "(no task seen yet)"
	}
	if len(s) > 120 {
		return s[:117] + "..."
	}
	return s
}
