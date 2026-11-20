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

### 1. Customize (optional)

* **Target SSD & USB configuration**: Copy `config/provisioner.example.yaml` to `config/provisioner.yaml` and set your USB device and target SSD serial (see the comments in the file)
* **Language runtimes**: Edit `config/mise.toml` (Node, Python, Go, Rust, etc.)
* **Dotfiles**: Drop your config files into `dotfiles/` (mirrors `$HOME`)

### 2. Build the USB drive (One-step)

From the `go/` directory, run the USB generator (auto-builds payload and writes disk):

```bash
cd go
sudo go run ./cmd/provisioner usb --disk /dev/sdb
```

*(Parameters like `--serial`, `--iso`, or `--config` can also be passed via flags)*

**⚠️ `--disk` is wiped entirely. Double-check you're pointing at the USB drive.**

**Proxy subscription (private, required in CN)**: `config/proxy-subscription.txt` (gitignored) holds the subscription URL. It is **required** for a complete install on a CN network — Flathub, Homebrew, Google-hosted tools and most language-runtime downloads are unreachable without the dae transparent proxy it feeds. The URL file is fetched directly at first boot, which works over IPv6 on most home networks even without an existing proxy. Only the offline fallback is optional: if the target network has neither a proxy nor working IPv6, pre-drop the subscription **body** (not the URL) next to it:

```bash
cp /path/to/subscription-body config/proxy-subscription-cache.txt   # gitignored
```

Neither file is ever committed or embedded into the payload ISO — node secrets stay on your hardware.

### 3. Install

1. Insert the USB into the target machine
2. Boot in UEFI mode
3. **Walk away.** The installer runs without interaction: partition → install base OS → seed payload → reboot → run Ansible playbooks → auto-destruct first-boot service → enter KDE Plasma Wayland desktop.

---

## Validating changes (KVM)

No need to rebuild a USB to test Ansible or config changes (run inside `go/` directory):

```bash
# Stage 1: bake a minimal golden base image (~6 min, cached)
go run ./cmd/provisioner test-vm --iso /path/to/ubuntu-26.04-live-server-amd64.iso --cache-dir /path/to/cache --golden

# Stage 2: run Ansible provisioning on a golden overlay + assert system status
go run ./cmd/provisioner test-provision --base /path/to/golden.qcow2 --cache-dir /path/to/cache --repo ..
```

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

## Security notes

- **dailyuser** password is `1` — change it after setup: `passwd`
- **Auto-login** is enabled via **SDDM** into KDE Plasma Wayland
- **sudo** still requires the password
- **No disk encryption** — single-user desktop setup

---

## Troubleshooting

**Installer didn't auto-start.** Make sure you're booting in UEFI mode, not Legacy/CSM.

**Provisioning failed on first boot.** Check logs with `journalctl -u first-boot.service`, or re-run manually: `sudo /usr/local/bin/bootstrap-provision.sh`.
