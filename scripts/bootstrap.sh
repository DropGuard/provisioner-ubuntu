#!/usr/bin/env bash
set -euo pipefail

log() { printf '\033[32m[OK]\033[0m   %s\n' "$*"; }

log "Waiting for network..."
until ping -c 1 -W 1 1.1.1.1 >/dev/null 2>&1; do
  sleep 1
done

log "Network up. Switching apt sources to the Aliyun mirror..."
sed -i 's/cn\.archive\.ubuntu\.com/mirrors.aliyun.com/g' /etc/apt/sources.list.d/ubuntu.sources
sed -i 's/archive\.ubuntu\.com/mirrors.aliyun.com/g' /etc/apt/sources.list.d/ubuntu.sources
sed -i 's/security\.ubuntu\.com/mirrors.aliyun.com/g' /etc/apt/sources.list.d/ubuntu.sources

log "Updating the apt index and installing Ansible..."
export DEBIAN_FRONTEND=noninteractive
apt-get update
apt-get install -y ansible git

log "Ansible installed. Running the provisioning playbook..."
# The playbook path is fixed in cloud-init late-commands and always copied to /usr/local/share/provisioner-ubuntu/ansible
# The profile_tasks callback prints per-task duration so slow/stuck tasks are visible (ansible stdout otherwise flushes only after each task completes).
export ANSIBLE_CALLBACKS_ENABLED=profile_tasks
ansible-playbook -c local /usr/local/share/provisioner-ubuntu/ansible/main.yml

log "Provisioning pipeline finished!"
