#!/usr/bin/env bash
#
# Configure the fcitx5 pinyin input method on this machine (Ubuntu + GNOME + Wayland).
# Designed to be idempotent: skip installation if present, overwrite configuration to the correct state.
#
set -euo pipefail
log() { printf '\033[32m[OK]\033[0m   %s\n' "$*"; }

# 1. Install (only if missing, to avoid sudo on every run)
if ! command -v fcitx5 >/dev/null; then
  log "Installing fcitx5 and the pinyin engine..."
  sudo apt-get install -y fcitx5 fcitx5-config-gui fcitx5-chinese-addons \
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

# 3. Autostart fallback (in case fcitx5 does not start on next login)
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
log "Wrote ~/.config/autostart/fcitx5.desktop"

# 4. Start fcitx5 and add the pinyin input method
export GTK_IM_MODULE=fcitx5 QT_IM_MODULE=fcitx5 XMODIFIERS=@im=fcitx5 SDL_IM_MODULE=fcitx5

if pgrep -u "$USER" -x fcitx5 >/dev/null; then
  fcitx5-remote -e >/dev/null 2>&1 || true
  for _ in $(seq 1 20); do pgrep -u "$USER" -x fcitx5 >/dev/null || break; sleep 0.3; done
fi
rm -f /tmp/fcitx5.log
nohup fcitx5 >/tmp/fcitx5.log 2>&1 &
log "Started fcitx5 (PID: $!)"

# Wait until D-Bus is actually reachable
for _ in $(seq 1 30); do
  busctl --user call org.fcitx.Fcitx5 /controller org.fcitx.Fcitx.Controller1 State >/dev/null 2>&1 && break
  sleep 0.5
done

if busctl --user call org.fcitx.Fcitx5 /controller org.fcitx.Fcitx.Controller1 State >/dev/null 2>&1; then
  gdbus call --session --dest org.fcitx.Fcitx5 --object-path /controller \
    --method org.fcitx.Fcitx.Controller1.SetInputMethodGroupInfo \
    "Default" "pinyin" "[( 'keyboard-us', '' ), ( 'pinyin', '' )]" >/dev/null 2>&1 \
    && gdbus call --session --dest org.fcitx.Fcitx5 --object-path /controller \
         --method org.fcitx.Fcitx.Controller1.Save >/dev/null 2>&1
  gdbus call --session --dest org.fcitx.Fcitx5 --object-path /controller \
    --method org.fcitx.Fcitx.Controller1.SetCurrentIM "'pinyin'" >/dev/null 2>&1 || true
  log "Added pinyin and the English keyboard to the default group and switched to pinyin."
else
  log "D-Bus is not up yet; add Pinyin later with fcitx5-configtool."
fi

# 5. Verify (CurrentInputMethod is empty without GUI focus, so check for pinyin in the group instead)
if gdbus call --session --dest org.fcitx.Fcitx5 --object-path /controller \
     --method org.fcitx.Fcitx.Controller1.InputMethodGroupInfo "'Default'" 2>/dev/null \
     | grep -q "'pinyin'"; then
  log "Verified: the default input method group contains pinyin."
else
  log "Verification failed: pinyin not found in the group; check fcitx5-configtool manually."
fi
log "Done. Ctrl+Space works in this session; log out and back in for the environment variables to take effect."
