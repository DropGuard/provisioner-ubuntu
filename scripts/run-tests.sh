#!/usr/bin/env bash
set -eou pipefail

# Default to the Server ISO; override via env vars
ISO_PATH="${ISO_PATH:-/mnt/ssd1t/ubuntu-26.04-live-server-amd64.iso}"
CACHE_DIR="${CACHE_DIR:-/mnt/ssd1t/vmtest}"
WORK_DIR="${WORK_DIR:-/mnt/ssd1t/vmtest-work}"
HOST_PROXY_TEST="http://127.0.0.1:3142"
VM_APT_PROXY="http://10.0.2.2:3142"

# All stages share one cache/scratch root; concurrent runs would tear each
# other's overlays and cache entries. Hold the lock for the whole run —
# the kernel releases it even if the script is killed.
mkdir -p "$CACHE_DIR"
exec 9>"$CACHE_DIR/.lock"
flock -n 9 || { echo "❌ Error: another test run is already active (lock: $CACHE_DIR/.lock)"; exit 1; }

echo "=================================================="
echo "🚀 Automated end-to-end test pipeline"
echo "ISO image: $ISO_PATH"
echo "Cache dir:  $CACHE_DIR"
echo "=================================================="

# Switch to the Go framework directory
cd "$(dirname "$0")/../go"

if [ ! -f "$ISO_PATH" ]; then
    echo "❌ Error: ISO image not found at $ISO_PATH"
    exit 1
fi

echo -e "\n[1/2] Baking golden image (Stage 1: Base) ..."
# Probe a local apt cache and pass --apt-proxy when available
PROXY_ARGS=()
if curl -s -m 1 "$HOST_PROXY_TEST" >/dev/null; then
    echo "  > Local apt cache detected at $HOST_PROXY_TEST, enabling for the VM ($VM_APT_PROXY)"
    PROXY_ARGS=("--apt-proxy" "$VM_APT_PROXY")
else
    echo "  > No local apt cache detected, will fetch directly"
fi

GOLDEN_PATH_FILE=$(mktemp)
trap 'rm -f -- "$GOLDEN_PATH_FILE"' EXIT

go run ./cmd/provisioner test-vm \
    --golden \
    --golden-path-file "$GOLDEN_PATH_FILE" \
    --iso "$ISO_PATH" \
    --cache-dir "$CACHE_DIR" \
    --work "$WORK_DIR" \
    "${PROXY_ARGS[@]}"

echo -e "\n[2/2] Running full provisioning and validation (Stage 2: Provision) ..."
GOLDEN_BASE=$(<"$GOLDEN_PATH_FILE")
if [ -z "$GOLDEN_BASE" ]; then
    echo "Error: test-vm did not return a golden image path" >&2
    exit 1
fi
if [ ! -f "$GOLDEN_BASE" ]; then
    printf 'Error: baked golden image not found at %s\n' "$GOLDEN_BASE" >&2
    exit 1
fi

# We use an Ansible playbook for elegant, structured E2E validation.
CHECK_CMD="ansible-playbook -i localhost, -c local /usr/local/share/provisioner-ubuntu/ansible/verify.yml"

go run ./cmd/provisioner test-provision \
    --base "$GOLDEN_BASE" \
    --cache-dir "$CACHE_DIR" \
    --repo ".." \
    --check "$CHECK_CMD"

echo -e "\n✅ All test stages completed!"
