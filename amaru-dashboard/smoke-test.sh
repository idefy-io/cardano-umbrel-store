#!/usr/bin/env bash
# Smoke test for the IDEFY Cardano Node Relay dashboard (v0.4.3).
set -euo pipefail

cd "$(dirname "$0")"
TMP=$(mktemp -d)
PIDS=()
cleanup() { for p in "${PIDS[@]:-}"; do kill "$p" 2>/dev/null || true; done; rm -rf "$TMP"; }
trap cleanup EXIT

echo "== build static Go binary"
CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o "$TMP/dashboard" .
ls -lh "$TMP/dashboard"

freeport() { python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1]); s.close()'; }

PASS=0; FAIL=0
check() {
  local name=$1 want=$2 got=$3
  if [[ "$want" == "$got" ]]; then echo "  PASS  $name ($got)"; PASS=$((PASS+1))
  else echo "  FAIL  $name: want '$want', got '$got'"; FAIL=$((FAIL+1)); fi
}
contains() {
  local name=$1 hay=$2 needle=$3
  if [[ "$hay" == *"$needle"* ]]; then echo "  PASS  $name"; PASS=$((PASS+1))
  else echo "  FAIL  $name: missing '$needle'"; FAIL=$((FAIL+1)); fi
}
not_contains() {
  local name=$1 hay=$2 needle=$3
  if [[ "$hay" != *"$needle"* ]]; then echo "  PASS  $name"; PASS=$((PASS+1))
  else echo "  FAIL  $name: unexpectedly found '$needle'"; FAIL=$((FAIL+1)); fi
}

j() { python3 -c "import sys,json; d=json.load(sys.stdin); print($1)"; }

wait_http() {
  local url=$1
  for _ in $(seq 1 40); do
    curl -sf "$url" >/dev/null && return 0
    sleep 0.1
  done
  echo "timeout waiting for $url" >&2
  return 1
}

# --- Mainnet fixture with a real tip line ---
DATA1="$TMP/data1"
mkdir -p "$DATA1/logs" "$DATA1/chain.mainnet.db" "$DATA1/ledger.mainnet.db"
echo ready > "$DATA1/chain.mainnet.db/CURRENT"
echo ready > "$DATA1/ledger.mainnet.db/CURRENT"
date -u +%Y-%m-%dT%H:%M:%SZ > "$DATA1/.idefy-bootstrap-complete"
touch "$DATA1/.idefy-run-ready"
cat > "$DATA1/.idefy-node-info.json" <<'JSON'
{"network":"mainnet","amaru_bin_version":"amaru 10.11.20261224","image_tag":"v10.11.20261224","image_digest":"sha256:e4a2a238f8d70ce78fc58c00142ec5d089a69e1c8745cfcfd0604a2dbf56f24f","phase":"running","written_at":"2026-12-25T00:00:00Z"}
JSON
cat > "$DATA1/logs/amaru.ndjson" <<'JSON'
{"timestamp":"2026-12-25T12:00:00.000000Z","level":"INFO","fields":{"message":"node.run"},"target":"amaru::cli"}
{"timestamp":"2026-12-25T12:00:01.000000Z","level":"INFO","fields":{"message":"tip.adopt","slot":141850412,"block_height":12840120,"adopt_kind":"roll_forward","epoch":651},"target":"amaru::node"}
{"timestamp":"2026-12-25T12:00:21.000000Z","level":"INFO","fields":{"message":"tip.adopt","slot":141850432,"block_height":12840122,"adopt_kind":"roll_forward","epoch":651},"target":"amaru::node"}
{"timestamp":"2026-12-25T12:00:02.000000Z","level":"INFO","fields":{"message":"peers","inbound":3,"outbound":11},"target":"amaru::network"}
{"timestamp":"2026-12-25T12:00:03.000000Z","level":"INFO","fields":{"message":"manager.peer.connect","peer":"138.201.10.22:3001"},"target":"amaru::protocols"}
{"timestamp":"2026-12-25T12:00:04.000000Z","level":"INFO","fields":{"message":"manager.peer.handshake_completed","peer":"138.201.10.22:3001","conn_id":1,"role":"initiator","full_duplex":true,"advertisable":true,"n2n_version":14,"initiator_only_diffusion_mode":false,"peer_sharing":"Enabled"},"target":"amaru::protocols::manager::peer"}
{"timestamp":"2026-12-25T12:00:05.000000Z","level":"INFO","fields":{"message":"manager.peer.handshake_completed","peer":"54.81.20.11:3001","conn_id":2,"role":"initiator","full_duplex":true,"advertisable":true,"n2n_version":14,"initiator_only_diffusion_mode":false,"peer_sharing":"Enabled"},"target":"amaru::protocols::manager::peer"}
{"timestamp":"2026-12-25T12:00:06.000000Z","level":"INFO","fields":{"message":"manager.peer.handshake_completed","peer":"65.21.99.4:51200","conn_id":3,"role":"responder","full_duplex":true,"advertisable":false,"n2n_version":14,"initiator_only_diffusion_mode":false,"peer_sharing":"Disabled"},"target":"amaru::protocols::manager::peer"}
JSON
cat > "$DATA1/peers-snapshot.json" <<JSON
{
  "collectedAt": "$(date -u +%Y-%m-%dT%H:%M:%SZ)",
  "source": "proc_net_tcp",
  "peers": [
    {"ip": "138.201.10.22", "port": 3001, "localPort": 3001, "direction": "", "rttMs": null, "state": "established"},
    {"ip": "54.81.20.11", "port": 3001, "localPort": 45002, "direction": "out", "rttMs": 28.0, "state": "established"},
    {"ip": "65.21.99.4", "port": 51200, "localPort": 3001, "direction": "in", "state": "established"},
    {"ip": "127.0.0.1", "port": 3001, "localPort": 45003, "direction": "out"},
    {"ip": "172.18.0.6", "port": 44112, "localPort": 3001, "direction": "in"}
  ]
}
JSON

P1=$(freeport)
PORT="$P1" CARDANO_NETWORK="mainnet" AMARU_DATA_DIR="$DATA1" NODE_P2P_ADDR="127.0.0.1:1" \
  AMARU_VERSION="10.11.20261224" \
  "$TMP/dashboard" >"$TMP/dash-$P1.log" 2>&1 &
PIDS+=($!)
wait_http "http://127.0.0.1:$P1/healthz"

HTML=$(curl -s "http://127.0.0.1:$P1/")
S=$(curl -s "http://127.0.0.1:$P1/api/status")

echo "== Mainnet live-log fixture"
check "/healthz 200" 200 "$(curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:$P1/healthz")"
check "network id mainnet" "mainnet" "$(echo "$S" | j 'd["network"]["id"]')"
check "network kind mainnet" "mainnet" "$(echo "$S" | j 'd["network"]["kind"]')"
check "tip slot from logs" "141850432" "$(echo "$S" | j 'd["tip"]["slot"]')"
check "tip height from logs" "12840122" "$(echo "$S" | j 'd["tip"]["height"]')"
check "tip epoch from logs" "651" "$(echo "$S" | j 'd["tip"]["epoch"]')"
check "bootstrap complete" "True" "$(echo "$S" | j 'd["bootstrap"]["complete"]')"
check "p2p inbound from live sockets" "1" "$(echo "$S" | j 'd["p2p"]["inbound"]')"
check "p2p outbound from live sockets" "2" "$(echo "$S" | j 'd["p2p"]["outbound"]')"
check "capabilities relay" "True" "$(echo "$S" | j 'd["capabilities"]["relay_p2p"]')"
check "capabilities not producer" "False" "$(echo "$S" | j 'd["capabilities"]["block_producer"]')"
check "capabilities no node.socket" "False" "$(echo "$S" | j 'd["capabilities"]["node_socket"]')"
check "dashboard_version 0.4.3" "0.4.3" "$(echo "$S" | j 'd["dashboard_version"]')"
contains "HTML title Cardano Node Relay" "$HTML" "Cardano Node Relay"
contains "HTML has official IDEFY The Break SVG" "$HTML" 'viewBox="0 0 155 338"'
contains "Globe toggle button" "$HTML" 'id="btnGlobe"'
contains "P2P Orbit toggle button" "$HTML" 'id="btnOrbit"'
not_contains "no Block Flow tab" "$HTML" 'id="btnBlocks"'
contains "Sovereign Earth canvas" "$HTML" 'id="globeCanvas"'
contains "P2P Orbit SVG" "$HTML" 'id="orbitSvg"'
contains "self-hosted d3" "$HTML" 'src="/vendor/d3.min.js"'
contains "self-hosted topojson" "$HTML" 'src="/vendor/topojson-client.min.js"'
contains "globe.js bundle" "$HTML" 'src="/globe.js"'
contains "legend incoming vermilion inward" "$HTML" "Vermilion solid lines are incoming peers that reached you"
contains "legend outgoing alabaster outward" "$HTML" "White dashed lines are outgoing connections you opened"
contains "Latest Blocks strip" "$HTML" "Latest Blocks"
contains "Settings Overview tab" "$HTML" 'data-tab="overview"'
contains "Settings Connections tab" "$HTML" 'data-tab="connections"'
contains "Settings Logs tab" "$HTML" 'data-tab="logs"'
contains "diagnostic download" "$HTML" "Download diagnostic bundle"
check "peerList length 3 (loopback/docker filtered)" "3" "$(echo "$S" | j 'len(d["peerList"])')"
check "socketOutbound 2" "2" "$(echo "$S" | j 'd["socketOutbound"]')"
check "socketInbound 1" "1" "$(echo "$S" | j 'd["socketInbound"]')"
check "listen-port outbound is out via handshake" "out" "$(echo "$S" | j 'next(p["direction"] for p in d["peerList"] if p["ip"]=="138.201.10.22")')"
check "peersSource proc_net_tcp" "proc_net_tcp" "$(echo "$S" | j 'd["peersSource"]')"
check "Hetzner peer mapped FRA" "FRA" "$(echo "$S" | j 'next(p["code"] for p in d["peerList"] if p["ip"]=="138.201.10.22")')"
check "inbound HEL peer" "in" "$(echo "$S" | j 'next(p["direction"] for p in d["peerList"] if p["ip"]=="65.21.99.4")')"
check "no invented RTT on proc snapshot peer" "None" "$(echo "$S" | j 'next(p["rttMs"] for p in d["peerList"] if p["ip"]=="138.201.10.22")')"
check "kept real ss RTT" "28" "$(echo "$S" | j 'int(next(p["rttMs"] for p in d["peerList"] if p["ip"]=="54.81.20.11"))')"
check "recent_blocks present" "True" "$(echo "$S" | j 'len(d.get("recent_blocks") or [])>=1')"
check "vendor countries atlas 200" "200" "$(curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:$P1/vendor/countries-110m.json")"
check "globe.js 200" "200" "$(curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:$P1/globe.js")"
GLOBE=$(curl -s "http://127.0.0.1:$P1/globe.js")
contains "globe inbound interpolates peer to relay" "$GLOBE" "const startLL = isIn ? peerLL : relayLL"
contains "orbit inbound pulse starts at peer" "$GLOBE" "x0: isIn ? pos[0] : cx"
check "/api/logs 200" "200" "$(curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:$P1/api/logs")"
check "/api/diagnostics 200" "200" "$(curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:$P1/api/diagnostics")"
DIAG=$(curl -s "http://127.0.0.1:$P1/api/diagnostics")
contains "diagnostics includes status" "$DIAG" '"status"'
contains "diagnostics includes amaru.ndjson" "$DIAG" "amaru.ndjson"
not_contains "diagnostics omits env dump" "$DIAG" "os.Environ"
contains "Settings button" "$HTML" 'id="btnSettings"'
contains "Concept 4 obsidian token" "$HTML" "#0B0B0D"
contains "Concept 4 vermilion token" "$HTML" "#FF4D2E"
contains "v0.2.0 Preprod safety banner class" "$HTML" 'class="net-banner"'
contains "v0.2.0 Preprod safety banner title" "$HTML" "Preprod Testnet — Not Mainnet"
not_contains "Home has no engine tagline" "$HTML" "2 GiB RAM Mainnet Relay"
not_contains "Home has no TCP 30002 pill id" "$HTML" 'id="pillP2P"'
not_contains "Home has no LocalChainSync" "$HTML" "LocalChainSync"
not_contains "Zero Google Fonts CDN" "$HTML" "fonts.googleapis.com"
not_contains "Zero jsdelivr/unpkg CDN" "$HTML" "cdn.jsdelivr.net"
not_contains "Zero external script src" "$HTML" '<script src="http'
not_contains "no EXAMPLE TELEMETRY in production UI" "$HTML" "EXAMPLE TELEMETRY"

# --- Preprod empty logs: must not invent a tip ---
DATA2="$TMP/data2"
mkdir -p "$DATA2/logs"
cat > "$DATA2/.idefy-node-info.json" <<'JSON'
{"network":"preprod","amaru_bin_version":"amaru 10.11.20261224","image_tag":"v10.11.20261224","phase":"bootstrapping","written_at":"2026-12-25T00:00:00Z"}
JSON
cat > "$DATA2/.idefy-bootstrap.log" <<'LOG'
Downloading snapshots
  40.0%  200MiB / 500MiB
LOG

P2=$(freeport)
PORT="$P2" CARDANO_NETWORK="preprod" AMARU_DATA_DIR="$DATA2" NODE_P2P_ADDR="127.0.0.1:1" \
  "$TMP/dashboard" >"$TMP/dash-$P2.log" 2>&1 &
PIDS+=($!)
wait_http "http://127.0.0.1:$P2/healthz"
S2=$(curl -s "http://127.0.0.1:$P2/api/status")
H2=$(curl -s "http://127.0.0.1:$P2/")

echo "== Preprod bootstrap / honest empty tip"
check "network id preprod" "preprod" "$(echo "$S2" | j 'd["network"]["id"]')"
check "network kind testnet" "testnet" "$(echo "$S2" | j 'd["network"]["kind"]')"
contains "preprod label is unmistakable" "$(echo "$S2" | j 'd["network"]["label"]')" "Not Mainnet"
check "tip unavailable" "True" "$(echo "$S2" | j 'd["tip"]["unavailable"]')"
check "tip slot is null" "None" "$(echo "$S2" | j 'd["tip"]["slot"]')"
check "bootstrap in progress" "True" "$(echo "$S2" | j 'd["bootstrap"]["in_progress"]')"
check "bootstrap percent 40" "40" "$(echo "$S2" | j 'int(d["bootstrap"]["percent"])')"
check "empty peerList during bootstrap" "0" "$(echo "$S2" | j 'len(d["peerList"])')"
check "socketOutbound 0" "0" "$(echo "$S2" | j 'd["socketOutbound"]')"
contains "HTML JS has Mainnet copy" "$H2" "This app follows Cardano Mainnet"
contains "HTML JS has testnet warning path" "$H2" "This is not Mainnet."
contains "About mentions node.socket" "$H2" "node.socket"
contains "Sovereign Earth canvas" "$H2" 'id="globeCanvas"'
contains "P2P Orbit SVG" "$H2" 'id="orbitSvg"'
contains "warming pill on empty globe" "$H2" 'id="warmingPill"'
contains "settings peer list" "$H2" 'id="plist"'
contains "settings intro is network-aware" "$H2" 'id="mIntro"'
contains "bootstrap progress on Home" "$H2" 'id="bootWrap"'

echo
echo "Passed: $PASS  Failed: $FAIL"
if [[ "$FAIL" -ne 0 ]]; then
  echo "---- dashboard logs ----"
  cat "$TMP"/dash-*.log || true
  exit 1
fi
