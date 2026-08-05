#!/usr/bin/env bash
set -euo pipefail

log() { printf '\033[32m[OK]\033[0m   %s\n' "$*"; }

log "Waiting for network..."
until ping -c 1 -W 1 1.1.1.1 >/dev/null 2>&1; do
  sleep 1
done

log "Network up. Updating the apt index and installing Ansible..."
export DEBIAN_FRONTEND=noninteractive
apt-get update
apt-get install -y ansible git

log "Ansible installed. Running the provisioning playbook..."
# The playbook path is fixed in cloud-init late-commands and always copied to /usr/local/share/provisioner-ubuntu/ansible
ansible-playbook -c local /usr/local/share/provisioner-ubuntu/ansible/main.yml

log "Provisioning pipeline finished!"
