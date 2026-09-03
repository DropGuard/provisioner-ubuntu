#!/usr/bin/env python3
# Consume a subscription URL (or local file) and render a dae config that
# proxies everything except CN/private destinations via a TCP-transport node
# group. Why TCP only: QUIC/UDP (hysteria2/tuic) loses packets through QEMU
# slirp, breaking TLS handshakes on the VM test link. dae's policy min_avg10
# health-checks every node in the group; no need to pre-filter on naming.
# Why -6 first: subscription IPv4 is routinely DNS-poisoned and curl's
# dual-stack happy-eyeballs burns a minute on the dead v4.
import base64, os, subprocess, sys

if len(sys.argv) < 3:
    sys.exit("Usage: sub2dae.py <sub_url_or_file> <output_config_path>")

sub_src, out_path = sys.argv[1], sys.argv[2]

# sub_src may be a subscription URL or a local file path (for offline workflows).
raw = None
if os.path.isfile(sub_src):
    raw = open(sub_src, 'rb').read()
else:
    for cmd in (['curl', '-6', '-fsSL', '--max-time', '8', sub_src],
                ['curl', '-fsSL', '--max-time', '15', sub_src]):
        try:
            raw = subprocess.check_output(cmd)
            break
        except subprocess.CalledProcessError as e:
            print(f"sub2dae: fetch attempt failed (rc={e.returncode})")
    if raw is None:
        cache = os.path.join(os.path.dirname(os.path.abspath(sub_src)),
                             'proxy-subscription-cache.txt')
        if not os.path.isfile(cache) or os.path.getsize(cache) == 0:
            sys.exit("sub2dae: direct fetch failed and no prefetch cache available")
        print("sub2dae: direct fetch failed, using prefetched subscription cache")
        raw = open(cache, 'rb').read()

links = base64.b64decode(raw).decode('utf-8', 'ignore').splitlines()
tcp = [l.strip() for l in links if l.split('://', 1)[0] in ('vless', 'vmess', 'trojan', 'ss', 'ssr')]
if not tcp:
    sys.exit("sub2dae: no TCP-transport node in subscription")

node_entries = "\n".join(f"    n{i}: '{l}'" for i, l in enumerate(tcp))

with open(out_path, 'w', encoding='utf-8') as f:
    f.write(f"""global {{
    wan_interface: auto
    dial_mode: domain
}}
node {{
{node_entries}
}}
group {{
    proxy {{
        # Every TCP node is in the group; dae min_avg10 handles health-checking
        # and failover. No `filter:` line because its regex syntax is incompatible
        # across dae versions.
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
os.chmod(out_path, 0o600)