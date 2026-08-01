#!/usr/bin/env bash
#
# Configure the fcitx5 pinyin input method (Ubuntu + GNOME + Wayland).
# Two invocation modes:
#   - no argument (called during first-boot): install fcitx5, write IM env vars and autostart entries.
#     first-boot runs Before=systemd-user-sessions, so the session D-Bus is not up,
#     so the D-Bus-dependent "add pinyin group" step is not done here.
#   - "pinyin" argument (called by autostart after login): wait for D-Bus, then add pinyin to
#     the default input method group and make it current.
#
set -euo pipefail
log() { printf '\033[32m[OK]\033[0m   %s\n' "$*"; }

if [ "${1:-}" = "pinyin" ]; then
  # ── after login: D-Bus is up, add the pinyin input method group ─────────────────────────
  for _ in $(seq 1 30); do
    gdbus call --session --dest org.fcitx.Fcitx5 --object-path /controller \
      --method org.fcitx.Fcitx.Controller1.State >/dev/null 2>&1 && break
    sleep 1
  done
  if gdbus call --session --dest org.fcitx.Fcitx5 --object-path /controller \
       --method org.fcitx.Fcitx.Controller1.State >/dev/null 2>&1; then
    gdbus call --session --dest org.fcitx.Fcitx5 --object-path /controller \
      --method org.fcitx.Fcitx.Controller1.SetInputMethodGroupInfo \
      "Default" "pinyin" "[('keyboard-us',''),('pinyin','')]" >/dev/null 2>&1 \
      && gdbus call --session --dest org.fcitx.Fcitx5 --object-path /controller \
           --method org.fcitx.Fcitx.Controller1.Save >/dev/null 2>&1
    gdbus call --session --dest org.fcitx.Fcitx5 --object-path /controller \
      --method org.fcitx.Fcitx.Controller1.SetCurrentIM "pinyin" >/dev/null 2>&1 || true
    log "Added pinyin and the English keyboard to the default group and switched to pinyin."
  else
    log "fcitx5 did not respond (not running yet?); add the pinyin group with fcitx5-configtool."
  fi
  exit 0
fi

# ── first-boot: install + env vars + autostart ───────────────────────────────

# 1. Install (only if missing, to avoid sudo on every run)
if ! command -v fcitx5 >/dev/null; then
  log "Installing fcitx5 and the pinyin engine..."
  sudo apt-get install -y fcitx5 fcitx5-config-qt fcitx5-chinese-addons \
    fcitx5-frontend-gtk3 fcitx5-frontend-gtk2 fcitx5-frontend-gtk4 \
    fcitx5-frontend-qt5 fcitx5-frontend-qt6
else
  log "fcitx5 already installed, skipping."
fi

# 2. Environment variables: Wayland ignores ~/.xinputrc, so environment.d is required
mkdir -p ~/.config/environment.d
cat > ~/.config/environment.d/fcitx5.conf <<'EOF'
GTK_IM_MODULE=fcitx5
QT_IM_MODULE=fcitx5
XMODIFIERS=@im=fcitx5
SDL_IM_MODULE=fcitx5
GLFW_IM_MODULE=ibus
EOF
log "Wrote ~/.config/environment.d/fcitx5.conf"

# 3. Autostart: fcitx5 itself plus the pinyin group setup (runs after login to avoid first-boot D-Bus timing)
mkdir -p ~/.config/autostart
cat > ~/.config/autostart/fcitx5.desktop <<'EOF'
[Desktop Entry]
Type=Application
Name=Fcitx 5
Exec=/usr/bin/fcitx5
Terminal=false
X-GNOME-Autostart-enabled=true
X-GNOME-AutoRestart=true
EOF
cat > ~/.config/autostart/fcitx5-pinyin.desktop <<'EOF'
[Desktop Entry]
Type=Application
Name=Fcitx5 Pinyin Setup
Exec=/usr/local/bin/setup-fcitx5-chinese.sh pinyin
Terminal=false
X-GNOME-Autostart-enabled=true
X-GNOME-Autostart-Delay=5
EOF
log "Wrote fcitx5 autostart and pinyin group autostart (effective on next login; Ctrl+Space switches)."
