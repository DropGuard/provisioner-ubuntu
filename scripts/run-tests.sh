#!/usr/bin/env bash
set -eou pipefail

# Default to the Server ISO; override via environment variables
ISO_PATH="${ISO_PATH:-/mnt/ssd1t/ubuntu-26.04-live-server-amd64.iso}"
CACHE_DIR="${XDG_CACHE_HOME:-/mnt/ssd1t/cache}"
WORK_DIR="${WORK_DIR:-/mnt/ssd1t/vmtest-work}"
APT_PROXY="${APT_PROXY:-http://127.0.0.1:3142}"

echo "=================================================="
echo "🚀 Automated end-to-end test pipeline"
echo "ISO image: $ISO_PATH"
echo "Cache dir: $CACHE_DIR"
echo "=================================================="

# Switch to the Go framework directory
cd "$(dirname "$0")/../go"

if [ ! -f "$ISO_PATH" ]; then
    echo "❌ Error: ISO image not found at $ISO_PATH"
    exit 1
fi

echo -e "\n[1/2] Baking golden image (Stage 1: Base) ..."
# Add proxy arguments only if the proxy responds
PROXY_FLAG=""
if curl -s -m 1 "$APT_PROXY" >/dev/null; then
    echo "  > Local apt cache detected at $APT_PROXY, enabling for the VM"
    PROXY_FLAG="--apt-proxy $APT_PROXY"
else
    echo "  > No local apt cache detected, will fetch directly"
fi

XDG_CACHE_HOME="$CACHE_DIR" go run ./cmd/provisioner test-vm \
    --golden \
    --iso "$ISO_PATH" \
    --work "$WORK_DIR" \
    $PROXY_FLAG

echo -e "\n[2/2] Running full provisioning and validation (Stage 2: Provision) ..."
XDG_CACHE_HOME="$CACHE_DIR" go run ./cmd/provisioner test-e2e \
    --iso "$ISO_PATH" \
    --serial "50026B727200FDDC"

echo -e "\n✅ All test stages completed!"
