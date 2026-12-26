#!/usr/bin/env bash
# Validate IDEFY Umbrel community store apps in this repository.
# Only top-level idefy-* directories are installable Umbrel apps. Nested
# copies under archive/ are historical and must not be treated as catalog apps.
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
exec python3 - "$ROOT" <<'PY'
import os, re, sys, json

root = sys.argv[1]
skip_dirs = {".git", "archive"}
required_manifest = [
    "manifestVersion", "id", "category", "name", "version", "tagline",
    "description", "developer", "website", "repo", "support", "port",
    "submitter", "submission",
]
reserved = {
    3001: "Ride The Lightning",
    8332: "Bitcoin RPC",
    8333: "Bitcoin P2P",
    50001: "Electrs",
    3006: "Mempool",
}

apps, ports, host_ports = [], {}, {}
errors, oks = [], []

for name in sorted(os.listdir(root)):
    if name in skip_dirs or name.startswith("."):
        continue
    appdir = os.path.join(root, name)
    if not os.path.isdir(appdir) or not name.startswith("idefy-"):
        continue
    apps.append(name)
    yml = os.path.join(appdir, "umbrel-app.yml")
    compose = os.path.join(appdir, "docker-compose.yml")
    if not os.path.isfile(yml):
        errors.append(f"{name}: missing umbrel-app.yml")
        continue
    if not os.path.isfile(compose):
        errors.append(f"{name}: missing docker-compose.yml")
        continue
    oks.append(f"{name}: umbrel-app.yml + docker-compose.yml present")

    text = open(yml, encoding="utf-8").read()
    for key in required_manifest:
        if re.search(rf"^{re.escape(key)}\s*:", text, re.M) is None:
            errors.append(f"{name}: umbrel-app.yml missing {key}")
        else:
            oks.append(f"{name}: manifest has {key}")
    m = re.search(r"^id:\s*(\S+)", text, re.M)
    if m and m.group(1) != name:
        errors.append(f"{name}: umbrel-app.yml id {m.group(1)!r} != directory")
    m = re.search(r"^port:\s*(\d+)", text, re.M)
    if m:
        p = int(m.group(1))
        if p in ports:
            errors.append(f"{name}: dashboard port {p} already used by {ports[p]}")
        else:
            ports[p] = name
            oks.append(f"{name}: dashboard port {p}")

    ctext = open(compose, encoding="utf-8").read()
    if "APP_HOST:" not in ctext or "APP_PORT:" not in ctext:
        errors.append(f"{name}: docker-compose.yml missing app_proxy APP_HOST/APP_PORT")
    else:
        oks.append(f"{name}: app_proxy wiring present")
    if re.search(r"^\s*PROXY_AUTH_ADD:", ctext, re.M):
        errors.append(f"{name}: PROXY_AUTH_ADD override found (Umbrel login should stay on)")
    for img in re.findall(r"image:\s*(\S+)", ctext):
        if img.startswith(("ghcr.io/pragma-org/", "ghcr.io/intersectmbo/", "ghcr.io/txpipe/", "midnightntwrk/")):
            if "@sha256:" not in img:
                errors.append(f"{name}: node image is not digest-pinned: {img}")
            else:
                oks.append(f"{name}: digest-pinned {img.split('@')[0]}")
    # Host publish mappings only (`- "30002:3001/tcp"`). Do not match
    # `user: "1000:1000"` or other uid:gid strings.
    for hp in re.findall(r'^\s*-\s*"(\d+):\d+(?:/(?:tcp|udp))?"', ctext, re.M):
        hp = int(hp)
        if hp in host_ports:
            errors.append(f"{name}: host port {hp} already used by {host_ports[hp]}")
        else:
            host_ports[hp] = name
            oks.append(f"{name}: host port {hp}")
        if hp in reserved:
            errors.append(f"{name}: host port {hp} collides with common Umbrel app ({reserved[hp]})")

hook = os.path.join(root, "idefy-amaru-relay", "hooks", "pre-start")
if os.path.isfile(hook):
    h = open(hook, encoding="utf-8").read()
    if "amaru node bootstrap" in h:
        oks.append("idefy-amaru-relay hook embeds Mithril bootstrap")
    else:
        errors.append("idefy-amaru-relay hook missing amaru node bootstrap")
    if "idefy-bootstrap-complete" in h:
        oks.append("idefy-amaru-relay hook skips bootstrap when marker present")
    else:
        errors.append("idefy-amaru-relay hook missing bootstrap marker")
else:
    errors.append("idefy-amaru-relay missing hooks/pre-start")

print("APPS", json.dumps(apps))
print("PORTS", json.dumps(ports))
print("HOST_PORTS", json.dumps(host_ports))
for o in oks:
    print("  PASS ", o)
for e in errors:
    print("  FAIL ", e)
print()
print(f"Passed: {len(oks)}  Failed: {len(errors)}")
sys.exit(1 if errors else 0)
PY
