#!/usr/bin/env bash
# Smoke test for the IDEFY Cardano Relay Node dashboard (v0.2.1).
# Spins up a mock Prometheus server + mock peers-snapshot.json + temp data dir
# and tests: Prometheus parsing (including blockdelay), peer snapshot + RTT +
# offline GeoIP, GET/POST /api/settings + reload trigger, HTML/vendor assets,
# bootstrapping state, and offline state.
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

MP=$(freeport)
BP=$(freeport)
python3 - "$MP" "$BP" <<'PY' &
import sys, http.server, threading, time
NOW_PREPROD_SLOT = int(time.time()) - 1654041600 - 6
SYNCED = f"""# TYPE cardano_node_metrics_blockNum_int gauge
cardano_node_metrics_blockNum_int 11842910
cardano_node_metrics_slotNum_int {NOW_PREPROD_SLOT}
cardano_node_metrics_epoch_int 524
cardano_node_metrics_slotInEpoch_int 318211
cardano_node_metrics_density_real 0.0492
cardano_node_metrics_txsInMempool_int 4
cardano_node_metrics_blockfetchclient_blockdelay_s 0.184
cardano_node_metrics_blockfetchclient_blockdelay_cdfOne 0.94
cardano_node_metrics_blockfetchclient_lateblocks 2
cardano_node_metrics_peerSelection_Hot 16
cardano_node_metrics_peerSelection_Warm 24
cardano_node_metrics_peerSelection_Cold 48
cardano_node_metrics_connectionManager_outboundConns 14
cardano_node_metrics_connectionManager_inboundConns 2
cardano_node_metrics_connectionManager_duplexConns 3
cardano_node_metrics_RTS_gcLiveBytes_int 1073741824
cardano_node_metrics_nodeStartTime_int 1766000000
"""
BOOT = """cardano_node_metrics_slotNum_int 0
cardano_node_metrics_blockNum_int 0
cardano_node_metrics_peerSelection_Hot 0
"""
def mk(body):
    class H(http.server.BaseHTTPRequestHandler):
        def do_GET(self):
            b = body.encode()
            self.send_response(200)
            self.send_header("Content-Type", "text/plain; version=0.0.4")
            self.send_header("Content-Length", str(len(b)))
            self.end_headers()
            self.wfile.write(b)
        def log_message(self, *a): pass
    return H
s1 = http.server.HTTPServer(("127.0.0.1", int(sys.argv[1])), mk(SYNCED))
s2 = http.server.HTTPServer(("127.0.0.1", int(sys.argv[2])), mk(BOOT))
threading.Thread(target=s1.serve_forever, daemon=True).start()
s2.serve_forever()
PY
PIDS+=($!)

# Write realistic peers-snapshot.json exercising offline GeoIP + RTT + IN/OUT
DATA1="$TMP/data1"
mkdir -p "$DATA1"
cat > "$DATA1/peers-snapshot.json" <<JSON
{
  "collectedAt": "$(date -u +%Y-%m-%dT%H:%M:%SZ)",
  "source": "ss",
  "peers": [
    {"ip": "138.201.10.22", "port": 3001, "localPort": 45001, "direction": "out", "rttMs": 42.1, "state": "established"},
    {"ip": "54.81.20.11",   "port": 3001, "localPort": 45002, "direction": "out", "rttMs": 28.0, "state": "established"},
    {"ip": "18.130.40.5",   "port": 3001, "localPort": 45003, "direction": "out", "rttMs": 51.4, "state": "established"},
    {"ip": "51.79.88.12",   "port": 3001, "localPort": 45004, "direction": "out", "rttMs": 34.0, "state": "established"},
    {"ip": "65.21.99.4",    "port": 51200,"localPort": 3001,  "direction": "in",  "rttMs": 63.2, "state": "established"},
    {"ip": "54.94.12.7",    "port": 3001, "localPort": 45006, "direction": "out", "rttMs": 112.0,"state": "established"},
    {"ip": "13.112.55.9",   "port": 3001, "localPort": 45007, "direction": "out", "rttMs": 118.5,"state": "established"},
    {"ip": "192.168.1.50",  "port": 3001, "localPort": 45008, "direction": "out", "rttMs": 1.2,  "state": "established"}
  ]
}
JSON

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
code() { curl -s -o /dev/null -w '%{http_code}' "$1"; }

start_dash() {
  local port=$1 mport=$2 ddir=$3
  PORT="$port" NODE_METRICS_URL="http://127.0.0.1:$mport/metrics" NODE_EKG_ADDR="off"     CARDANO_NETWORK="Preprod" DASHBOARD_DATA_DIR="$ddir" HOST_P2P_PORT="30001"     "$TMP/dashboard" >"$TMP/dash-$port.log" 2>&1 &
  PIDS+=($!)
  for _ in $(seq 1 30); do curl -sf "http://127.0.0.1:$port/healthz" >/dev/null && return 0; sleep 0.1; done
  echo "dashboard failed to start on $port"; cat "$TMP/dash-$port.log"; exit 1
}

echo "== synced node + live peers-snapshot.json + offline GeoIP"
D1=$(freeport); start_dash "$D1" "$MP" "$DATA1"
B="http://127.0.0.1:$D1"
check "/healthz 200" 200 "$(code $B/healthz)"
check "/api/health 200" 200 "$(code $B/api/health)"
HJSON=$(curl -s $B/api/health)
check "dashboardVersion 0.2.1" 0.2.1 "$(echo "$HJSON" | j 'd["dashboardVersion"]')"

S=$(curl -s $B/api/status)
check "state synced" synced "$(echo "$S" | j 'd["state"]')"
check "metricsReachable" True "$(echo "$S" | j 'd["metricsReachable"]')"
check "inboundP2P default disabled" disabled "$(echo "$S" | j 'd["inboundP2P"]')"
check "hostP2PPort 30001" 30001 "$(echo "$S" | j 'd["hostP2PPort"]')"
check "block 11842910" 11842910 "$(echo "$S" | j 'd["chain"]["block"]')"
check "epoch 524" 524 "$(echo "$S" | j 'd["chain"]["epoch"]')"
check "syncProgress 100.0" 100.0 "$(echo "$S" | j 'float(d["chain"]["syncProgress"])')"
check "blockDelayMs 184" 184 "$(echo "$S" | j 'int(d["chain"]["blockDelayMs"])')"
check "blockDelayCdfOne 0.94" 0.94 "$(echo "$S" | j 'd["chain"]["blockDelayCdfOne"]')"
check "hot peers 16" 16 "$(echo "$S" | j 'd["peers"]["hot"]')"
check "warm peers 24" 24 "$(echo "$S" | j 'd["peers"]["warm"]')"
check "cold peers 48" 48 "$(echo "$S" | j 'd["peers"]["cold"]')"
check "peerList length 8" 8 "$(echo "$S" | j 'len(d["peerList"])')"
check "socketOutbound 7" 7 "$(echo "$S" | j 'd["socketOutbound"]')"
check "socketInbound 1" 1 "$(echo "$S" | j 'd["socketInbound"]')"
check "peersSource ss" ss "$(echo "$S" | j 'd["peersSource"]')"
check "medianRttMs 46.8" 46.8 "$(echo "$S" | j 'd["medianRttMs"]')"
check "GeoIP Hetzner FRA" "Frankfurt, DE" "$(echo "$S" | j '[p["region"] for p in d["peerList"] if p["ip"]=="138.201.10.22"][0]')"
check "GeoIP AWS IAD" "Ashburn, US-East" "$(echo "$S" | j '[p["region"] for p in d["peerList"] if p["ip"]=="54.81.20.11"][0]')"
check "GeoIP Hetzner HEL inbound" "Helsinki, FI" "$(echo "$S" | j '[p["region"] for p in d["peerList"] if p["ip"]=="65.21.99.4"][0]')"
check "GeoIP inbound direction" "in" "$(echo "$S" | j '[p["direction"] for p in d["peerList"] if p["ip"]=="65.21.99.4"][0]')"
check "GeoIP private LAN unmapped" "False" "$(echo "$S" | j '[p["mapped"] for p in d["peerList"] if p["ip"]=="192.168.1.50"][0]')"

echo "== GET / POST /api/settings + reload trigger"
SET0=$(curl -s $B/api/settings)
check "default inbound_p2p false" False "$(echo "$SET0" | j 'd["inbound_p2p"]')"
check "default diffusion_mode InitiatorOnly" InitiatorOnly "$(echo "$SET0" | j 'd["diffusion_mode"]')"
check "default reload_pending false" False "$(echo "$SET0" | j 'd["reload_pending"]')"

SET1=$(curl -s -X POST -H 'Content-Type: application/json'   -d '{"inbound_p2p":true,"relay_label":"PHX-RELAY","relay_region":"Phoenix, US-West","relay_lat":33.45,"relay_lon":-112.07}'   $B/api/settings)
check "updated inbound_p2p true" True "$(echo "$SET1" | j 'd["inbound_p2p"]')"
check "updated diffusion_mode InitiatorAndResponder" InitiatorAndResponder "$(echo "$SET1" | j 'd["diffusion_mode"]')"
check "updated peer_sharing true" True "$(echo "$SET1" | j 'd["peer_sharing"]')"
check "reload_pending true after toggle" True "$(echo "$SET1" | j 'd["reload_pending"]')"
check "relay-settings.json persisted" yes "$([[ -f "$DATA1/relay-settings.json" ]] && echo yes || echo no)"
check ".reload-requested created" yes "$([[ -f "$DATA1/.reload-requested" ]] && echo yes || echo no)"

S_AFTER=$(curl -s $B/api/status)
check "status reflects inboundP2P enabled" enabled "$(echo "$S_AFTER" | j 'd["inboundP2P"]')"
check "status reflects state reloading" reloading "$(echo "$S_AFTER" | j 'd["state"]')"
check "status reflects custom relay label" "PHX-RELAY" "$(echo "$S_AFTER" | j 'd["relay"]["label"]')"

BAD_CODE=$(curl -s -o /dev/null -w '%{http_code}' -X POST -H 'Content-Type: application/json' -d '{"relay_lat":120}' $B/api/settings)
check "invalid relay_lat returns 400" 400 "$BAD_CODE"

rm -f "$DATA1/.reload-requested"
SET2=$(curl -s -X POST -H 'Content-Type: application/json' -d '{"inbound_p2p":false}' $B/api/settings)
check "toggled back inbound_p2p false" False "$(echo "$SET2" | j 'd["inbound_p2p"]')"
check "reload_pending true on toggle back" True "$(echo "$SET2" | j 'd["reload_pending"]')"

echo "== UI HTML & self-hosted vendor assets"
check "GET / is HTML" "text/html; charset=utf-8" "$(curl -s -o /dev/null -w '%{content_type}' $B/)"
H=$(curl -s $B/)
contains "UI title Cardano Relay Node" "$H" "Cardano Relay Node"
contains "Globe toggle button" "$H" 'id="btnGlobe"'
contains "P2P Orbit toggle button" "$H" 'id="btnOrbit"'
contains "Settings button" "$H" 'id="btnSettings"'
contains "Live Peer Activity panel" "$H" "Live Peer Activity"
contains "Concept 4 obsidian token" "$H" "#0B0B0D"
contains "Concept 4 vermilion token" "$H" "#FF4D2E"
contains "v0.1.2 Reset View button" "$H" 'id="btnResetView"'
contains "v0.1.2 Peer Detail popover" "$H" 'id="peerPopover"'
contains "v0.1.2 Warming status pill" "$H" 'id="warmingPill"'
contains "v0.1.2 Globe canvas layer" "$H" 'id="globeCanvas"'
contains "v0.1.2 Live Outbound legend count" "$H" 'id="legOutCount"'
contains "v0.1.2 Live Inbound legend count" "$H" 'id="legInCount"'
contains "v0.1.2 prefers-reduced-motion support" "$H" 'prefers-reduced-motion: reduce'
contains "v0.1.2 touch-action none for drag" "$H" 'touch-action:none'
not_contains "no MOCKUP pill in production UI" "$H" "EXAMPLE TELEMETRY"
check "vendor d3.min.js served" 200 "$(code $B/assets/vendor/d3.min.js)"
check "vendor topojson-client.min.js served" 200 "$(code $B/assets/vendor/topojson-client.min.js)"
check "vendor countries-110m.json served" 200 "$(code $B/assets/vendor/countries-110m.json)"
check "font outfit served" 200 "$(code $B/assets/fonts/outfit.woff2)"
check "font inter served" 200 "$(code $B/assets/fonts/inter.woff2)"
check "font geist-mono served" 200 "$(code $B/assets/fonts/geist-mono.woff2)"
check "favicon served" 200 "$(code $B/favicon.svg)"
check "asset traversal blocked" 307 "$(curl -s -o /dev/null -w %{http_code} --path-as-is $B/assets/../main.go)"
if echo "$H" | grep -Eq 'https?://(fonts|cdn|unpkg)'; then check "no external CDN refs" none found; else check "no external CDN refs" none none; fi


echo "== v0.2.0 Block Flow UI & warming /api/blocks"
contains "v0.2.0 Block Flow toggle button" "$H" 'id="btnBlocks"'
contains "v0.2.0 Block Flow view panel" "$H" 'id="viewBlocks"'
contains "v0.2.0 Block Activity Mix sidebar" "$H" 'id="sideBlockMix"'
contains "v0.2.0 official IDEFY The Break SVG" "$H" 'viewBox="0 0 155 338"'
contains "v0.2.1 Preprod safety banner title" "$H" "Preprod Testnet — Not Mainnet"
contains "v0.2.1 Preprod safety banner note" "$H" "Mainnet requires 24 GB+ RAM"
contains "v0.2.1 Preprod safety banner class" "$H" 'class="net-banner"'
check "/api/blocks 200 (warming)" 200 "$(code $B/api/blocks)"
BW=$(curl -s $B/api/blocks)
check "warming blocks status" warming "$(echo "$BW" | j 'd["status"]')"
check "warming blocks protocol" "Ouroboros LocalChainSync" "$(echo "$BW" | j 'd["protocol"]')"
check "warming blocks externalApiCalls 0" 0 "$(echo "$BW" | j 'd["externalApiCalls"]')"
check "warming blocks windowSize 12" 12 "$(echo "$BW" | j 'd["windowSize"]')"
check "warming blocks recentBlocks empty" 0 "$(echo "$BW" | j 'len(d["recentBlocks"])')"

echo "== v0.2.0 Block Flow demo mode (IDEFY_BLOCKFLOW_DEMO=1)"
DATA_BF="$TMP/data_bf"; mkdir -p "$DATA_BF"
D_BF=$(freeport)
PORT="$D_BF" NODE_METRICS_URL="http://127.0.0.1:$MP/metrics" NODE_EKG_ADDR="off" CARDANO_NETWORK="Mainnet" DASHBOARD_DATA_DIR="$DATA_BF" HOST_P2P_PORT="30001" IDEFY_BLOCKFLOW_DEMO="1" "$TMP/dashboard" >"$TMP/dash-$D_BF.log" 2>&1 &
PIDS+=($!)
for _ in $(seq 1 30); do curl -sf "http://127.0.0.1:$D_BF/healthz" >/dev/null && break; sleep 0.1; done
BD=$(curl -s http://127.0.0.1:$D_BF/api/blocks)
check "demo blocks status live" live "$(echo "$BD" | j 'd["status"]')"
check "demo blocks count 12" 12 "$(echo "$BD" | j 'len(d["recentBlocks"])')"
check "demo blocksPerMin > 0" True "$(echo "$BD" | j 'd["blocksPerMin"] > 0')"
check "demo externalApiCalls 0" 0 "$(echo "$BD" | j 'd["externalApiCalls"]')"
check "demo networkMagic Mainnet" 764824073 "$(echo "$BD" | j 'd["networkMagic"]')"
check "demo activityMix 5 categories" 5 "$(echo "$BD" | j 'len(d["activityMix"]["categories"])')"
check "demo newest block decoded txs > 0" True "$(echo "$BD" | j 'len(d["recentBlocks"][0]["transactions"]) > 0')"
check "demo decoded tx has summary" True "$(echo "$BD" | j 'len(d["recentBlocks"][0]["transactions"][0]["summary"]) > 0')"

echo "== bootstrapping node (metrics up, slot 0, no peers snapshot)"
DATA2="$TMP/data2"; mkdir -p "$DATA2"
D2=$(freeport); start_dash "$D2" "$BP" "$DATA2"
S2=$(curl -s http://127.0.0.1:$D2/api/status)
check "bootstrap state" bootstrapping "$(echo "$S2" | j 'd["state"]')"
check "bootstrap metricsReachable" True "$(echo "$S2" | j 'd["metricsReachable"]')"
check "bootstrap peerList empty" 0 "$(echo "$S2" | j 'len(d["peerList"])')"
check "bootstrap medianRttMs null" None "$(echo "$S2" | j 'd["medianRttMs"]')"

echo "== offline node (metrics endpoint down)"
DATA3="$TMP/data3"; mkdir -p "$DATA3"
D3=$(freeport); start_dash "$D3" "$(freeport)" "$DATA3"
check "offline /api/status still 200" 200 "$(code http://127.0.0.1:$D3/api/status)"
S3=$(curl -s http://127.0.0.1:$D3/api/status)
check "offline state" offline "$(echo "$S3" | j 'd["state"]')"
check "offline metricsReachable false" False "$(echo "$S3" | j 'd["metricsReachable"]')"
check "offline peers null" None "$(echo "$S3" | j 'd["peers"]["hot"]')"
check "offline GET / 200" 200 "$(code http://127.0.0.1:$D3/)"
check "offline /api/health 200" 200 "$(code http://127.0.0.1:$D3/api/health)"

echo
echo "RESULT: $PASS passed, $FAIL failed"
[[ $FAIL -eq 0 ]]
