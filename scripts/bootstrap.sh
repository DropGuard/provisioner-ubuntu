#!/usr/bin/env bash
set -euo pipefail

log() { printf '\033[32m[OK]\033[0m   %s\n' "$*"; }

log "Waiting for network..."
until ping -c 1 -W 1 1.1.1.1 >/dev/null 2>&1; do
  sleep 1
done

log "Network up. Switching apt sources to configured mirror..."
# The mirror's single source of truth is network.apt_mirror in the payload's
# provisioner.yaml; mirrors.yml re-applies the same value once Ansible is up.
# Nothing else may hardcode it — bootstrap runs before Ansible exists, so it
# reads the value directly instead.
PAYLOAD_CONFIG="/usr/local/share/provisioner-ubuntu/config/provisioner.yaml"
MIRROR="$(sed -n 's/^[[:space:]]*apt_mirror:[[:space:]]*"\?\([^"[:space:]]*\)"\?.*/\1/p' \
  "$PAYLOAD_CONFIG" 2>/dev/null | head -n1 || true)"
if [ -z "$MIRROR" ]; then
  echo "FATAL: apt_mirror not found or empty in $PAYLOAD_CONFIG — fix the config instead of guessing a mirror." >&2
  exit 1
fi
# Replace only URIs in Ubuntu's own deb822 file, including a previous mirror.
# Other fields and additional source files remain untouched, as in mirrors.yml.
sed -i "s|^URIs:.*$|URIs: http://${MIRROR}/ubuntu/|" \
  /etc/apt/sources.list.d/ubuntu.sources

log "Updating apt index and installing Ansible..."
export DEBIAN_FRONTEND=noninteractive
apt-get update
apt-get install -y ansible git

log "Ansible installed. Running provisioning playbook..."
# The playbook path is fixed in cloud-init late-commands and is always copied
# to /usr/local/share/provisioner-ubuntu/ansible
# profile_tasks prints per-task duration so slow/stuck tasks are visible
# (otherwise ansible stdout flushes only after each task completes).
export ANSIBLE_CALLBACKS_ENABLED=profile_tasks
ansible-playbook -c local /usr/local/share/provisioner-ubuntu/ansible/main.yml

log "Provisioning pipeline finished!"
