# Ubuntu Provisioning System

**This is for personal, single-user Ubuntu desktops used for day-to-day development. It is not designed for servers or multi-user machines — trying to use it that way will break things, possibly badly.**

> Plug in a USB drive, walk away, come back to a fully configured Ubuntu dev machine.

Zero-interaction desktop setup from bare metal, powered by **cloud-init autoinstall** (orchestrated & tested via Go) + **Ansible modular playbooks** on first boot.

---

## Architecture & Layout

| Directory / File | Responsibility |
|---|---|
| `go/` | Go CLI, USB generator, cloud-init YAML generator & KVM test harness |
| `ansible/roles/` | Domain-modular Ansible roles (network, system, packages, desktop, dev_tools, user, handover) |
| `config/` | Tool & runtime configurations (`mise.toml`, `haruna/`, `proxy-subscription.txt`, `provisioner.yaml`) |
| `dotfiles/` | User dotfiles mirrored to `$HOME` via GNU Stow (`--adopt`) |
| `scripts/` | Bootstrap entrypoints (`bootstrap.sh`, `first-boot.service`) |

---

## Usage

### 1. Configure

* **Installation configuration**: Copy `config/provisioner.example.yaml` to `config/provisioner.yaml` and set your USB device and target SSD serial. The username, password, hostname and other settings are configurable there (see the comments in the file). An explicit `--config` path must exist; missing configuration is an error.
* **Language runtimes**: Edit `config/mise.toml` (Node, Python, Go, Rust, etc.)
* **Dotfiles**: Drop your config files into `dotfiles/` (mirrors `$HOME`)

### 2. Build the USB drive (One-step)

From the `go/` directory, run the USB generator (auto-builds payload and writes disk):

```bash
cd go
sudo go run ./cmd/provisioner usb --disk /dev/sdb
```

*(Parameters like `--serial`, `--iso`, or `--config` can also be passed via flags)*

**⚠️ `--disk` is wiped entirely. Double-check you're pointing at the USB drive.** Device aliases such as `/dev/disk/by-id/…` are resolved before partitioning.

For an explicit payload build, run `go run ./cmd/provisioner build-payload --repo .. --out ../build/payload` from `go/`. Each build replaces the complete snapshot, removing files deleted from the sources; an assembly failure preserves the previous snapshot. Output must be absent, empty, or carry the tool's `.provisioner-payload` ownership marker. Move old, unmarked nonempty output aside once before rebuilding; arbitrary directories are never cleared. The marker stays local and is excluded from USB/ISO contents.

**Proxy subscription (private, required in CN)**: `config/proxy-subscription.txt` (gitignored) holds the subscription URL. It is **required** for a complete install on a CN network — Flathub, Homebrew, Google-hosted tools and most language-runtime downloads are unreachable without the dae transparent proxy it feeds. The URL file is fetched directly at first boot, which works over IPv6 on most home networks even without an existing proxy. Only the offline fallback is optional: if the target network has neither a proxy nor working IPv6, pre-drop the subscription **body** (not the URL) next to it:

```bash
cp /path/to/subscription-body config/proxy-subscription-cache.txt   # gitignored
```

Neither file is committed. Both are intentionally copied into the payload on your own installation USB (and any payload ISO you build), along with `provisioner.yaml`; keep that media private.

### 3. Install

1. Insert the USB into the target machine
2. Boot in UEFI mode
3. **Walk away.** The installer runs without interaction: partition → install base OS → seed payload → reboot → run Ansible playbooks → auto-destruct first-boot service → enter KDE Plasma Wayland desktop.

---

## Validating changes (KVM)

Ordinary `go test ./...` runs without local image discovery. The existing artifact integration tests are opt-in: set `UBUNTU_ISO=/path/to/ubuntu.iso` for the xorriso check or `VMTEST_QCOW2=/path/to/installed.qcow2` for offline disk verification. Explicitly selected missing/unreadable artifacts fail rather than silently skipping.

No need to rebuild a USB to test Ansible or config changes (run inside `go/` directory):

```bash
# Stage 1: bake a minimal golden base image (~6 min, cached)
go run ./cmd/provisioner test-vm --iso /path/to/ubuntu-26.04-live-server-amd64.iso --cache-dir /path/to/cache --golden

# Stage 2: run Ansible provisioning on a golden overlay + assert system status
go run ./cmd/provisioner test-provision --base /path/to/golden.qcow2 --cache-dir /path/to/cache --repo ..
```

`scripts/run-tests.sh` chains both stages using the exact golden path reported through `test-vm --golden-path-file`, not the newest file in the cache. `--golden` and `--repack-only` cannot be combined; the latter never starts a VM.

`test-vm` uses the configured `iso` unless `--iso` overrides it. `test-provision` uses the configured `repo` unless `--repo` overrides it (falling back to `.`), and boots with the configured `serial`. Golden cache keys include the effective serial, identity, SSH key, APT mirror and install proxy; older keys are not reused. To verify an installed image without booting it, run `go run ./cmd/provisioner verify-disk --disk /path/to/installed.qcow2 --config /path/to/provisioner.yaml`; it checks the configured username and hostname without requiring a password.

---

## Re-running & Granular Maintenance

Provisioning is idempotent. You can re-run the full pipeline or specific tags:

```bash
# Re-run full provisioning
sudo /usr/local/bin/bootstrap-provision.sh

# Or run specific roles via Ansible tags
sudo ansible-playbook -c local /usr/local/share/provisioner-ubuntu/ansible/main.yml --tags dev,dotfiles
```

---

## Default configuration

- The example uses username **dailyuser** and password `1`; both can be changed in `identity` in `config/provisioner.yaml` before building the installation media. These are configurable defaults, not enforced credentials.
- **Auto-login** is enabled via **SDDM** into KDE Plasma Wayland
- **Obsidian** is installed from the latest official amd64 Debian release; reruns keep an already installed same or newer version without downloading it again. The user launcher enables Wayland IME support and handles `obsidian://` links.
- **sudo** still requires the password
- **No disk encryption** — single-user desktop setup

---

## Troubleshooting

**Installer didn't auto-start.** Make sure you're booting in UEFI mode, not Legacy/CSM.

**Provisioning failed on first boot.** Check logs with `journalctl -u first-boot.service`, or re-run manually: `sudo /usr/local/bin/bootstrap-provision.sh`.
