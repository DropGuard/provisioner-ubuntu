#!/usr/bin/env python3
# Consume a subscription URL (or local file) and render a dae config that
# proxies everything except CN/private destinations via a TCP-transport node
# group. 
#
# ARCHITECTURE NOTES:
# 1. Why TCP only: QUIC/UDP (hysteria2/tuic) loses packets through QEMU
#    slirp, breaking TLS handshakes on the VM test link.
# 2. Why curl -6 first: Subscription IPv4 is routinely DNS-poisoned. curl's
#    dual-stack happy-eyeballs burns a minute on the dead v4. Cloudflare IPv6
#    often bypasses GFW DNS poisoning, allowing bare-metal setups to fetch
#    subscriptions directly without an existing proxy.
# 3. Why --cache: QEMU slirp networking drops IPv6 packets, breaking the
#    above bare-metal trick during E2E tests. The test framework injects a
#    prefetched cache via SSH, which this script prioritizes if present.

import argparse, base64, os, subprocess, sys

parser = argparse.ArgumentParser(description='Convert subscription to dae config')
parser.add_argument('--url', help='Subscription URL', required=True)
parser.add_argument('--cache', help='Path to prefetched cache file (used during provisioning)', required=False)
parser.add_argument('--out', help='Output config path', required=True)
args = parser.parse_args()

raw = None

if args.cache and os.path.isfile(args.cache) and os.path.getsize(args.cache) > 0:
    print(f"sub2dae: prefetched subscription cache found at {args.cache}, using it directly")
    raw = open(args.cache, 'rb').read()
else:
    for cmd in (['curl', '-6', '-fsSL', '--max-time', '8', args.url],
                ['curl', '-fsSL', '--max-time', '15', args.url]):
        try:
            raw = subprocess.check_output(cmd)
            break
        except subprocess.CalledProcessError as e:
            print(f"sub2dae: fetch attempt failed (rc={e.returncode})")
    if raw is None:
        sys.exit("sub2dae: direct fetch failed and no prefetch cache available")

raw = raw.replace(b'\n', b'').replace(b'\r', b'').strip()
raw += b'=' * (-len(raw) % 4)

try:
    links = base64.b64decode(raw).decode('utf-8', 'ignore').splitlines()
except Exception as e:
    sys.exit(f"sub2dae: failed to decode base64: {e}")

tcp = [l.strip() for l in links if l.split('://', 1)[0] in ('vless', 'vmess', 'trojan', 'ss', 'ssr')]
if not tcp:
    sys.exit("sub2dae: no TCP-transport node in subscription (maybe GFW block page or URL decoded as base64?)")

node_entries = "\n".join(f"    n{i}: '{l}'" for i, l in enumerate(tcp))

with open(args.out, 'w', encoding='utf-8') as f:
    f.write(f"""global {{
    wan_interface: auto
    dial_mode: domain
}}
node {{
{node_entries}
}}
group {{
    proxy {{
        policy: min_avg10
    }}
}}
routing {{
    pname(NetworkManager, systemd-resolved) -> must_direct
    dip(geoip:private, geoip:cn) -> direct
    domain(geosite:cn) -> direct
    fallback: proxy
}}
""")
os.chmod(args.out, 0o600)
