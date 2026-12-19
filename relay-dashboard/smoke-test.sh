#!/usr/bin/env bash
# Local smoke test for the relay dashboard scaffold against a mock Prometheus endpoint.
# Usage: ./smoke-test.sh [path-to-relay-dashboard-binary]
set -uo pipefail
BIN="${1:-/tmp/relay-dash}"
WORK="$(mktemp -d)"
PASS=0; FAIL=0; PIDS=()
cleanup() { for p in "${PIDS[@]:-}"; do kill "$p" 2>/dev/null; done; rm -rf "$WORK"; }
trap cleanup EXIT
check() { if [[ "$2" == "$3" ]]; then PASS=$((PASS+1)); echo "PASS  $1"; else FAIL=$((FAIL+1)); echo "FAIL  $1 (expected: $2, got: $3)"; fi; }
contains() { if [[ "$2" == *"$3"* ]]; then PASS=$((PASS+1)); echo "PASS  $1"; else FAIL=$((FAIL+1)); echo "FAIL  $1 (missing: $3)"; fi; }
code() { curl -s -o /dev/null -w '%{http_code}' "$1"; }
j() { python3 -c "import sys,json; d=json.load(sys.stdin); print($1)"; }
freeport() { python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1]); s.close()'; }

# Mock cardano-node Prometheus endpoint. Metric names follow cardano-node's
# "cardano_node_metrics_" prefix; connection counters use the 11.2.4 names
# inboundConns / outboundConns found in the 11.2.4 binary.
cat > "$WORK/mock.py" <<'PY'
import http.server, sys
mode = sys.argv[2]
BODY = """# HELP cardano_node_metrics_blockNum_int block number
# TYPE cardano_node_metrics_blockNum_int gauge
cardano_node_metrics_blockNum_int 11234567
cardano_node_metrics_slotNum_int 81234567
cardano_node_metrics_epoch_int 250
cardano_node_metrics_slotInEpoch_int 1234
cardano_node_metrics_density_real 0.0498
cardano_node_metrics_peerSelection_Hot 5
cardano_node_metrics_peerSelection_Warm 18
cardano_node_metrics_peerSelection_Cold 120
cardano_node_metrics_connectionManager_inboundConns 0
cardano_node_metrics_connectionManager_outboundConns 23
cardano_node_metrics_txsInMempool_int 2
cardano_node_metrics_rts_gc_current_bytes_used 3221225472
"""
BOOT = """cardano_node_metrics_slotNum_int 0
cardano_node_metrics_blockNum_int 0
"""
class H(http.server.BaseHTTPRequestHandler):
    def log_message(self, *a): pass
    def do_GET(self):
        if self.path != "/metrics":
            self.send_response(404); self.end_headers(); return
        b = (BODY if mode == "synced" else BOOT).encode()
        self.send_response(200); self.send_header("Content-Type", "text/plain; version=0.0.4")
        self.send_header("Content-Length", str(len(b))); self.end_headers(); self.wfile.write(b)
http.server.ThreadingHTTPServer(("127.0.0.1", int(sys.argv[1])), H).serve_forever()
PY

MP=$(freeport); python3 "$WORK/mock.py" "$MP" synced & PIDS+=($!)
BP=$(freeport); python3 "$WORK/mock.py" "$BP" boot & PIDS+=($!)
sleep 0.5

start_dash() { # port metrics_port
  PORT="$1" NODE_METRICS_URL="http://127.0.0.1:$2/metrics" NODE_EKG_ADDR="127.0.0.1:$(freeport)" CARDANO_NETWORK=Preprod "$BIN" >"$WORK/dash-$1.log" 2>&1 &
  PIDS+=($!)
  for _ in $(seq 1 50); do curl -s -o /dev/null "http://127.0.0.1:$1/api/health" && return; sleep 0.1; done
}

echo "== synced node (mock Prometheus)"
D1=$(freeport); start_dash "$D1" "$MP"
B="http://127.0.0.1:$D1"
check "GET /api/health 200" 200 "$(code $B/api/health)"
check "health status ok" ok "$(curl -s $B/api/health | j 'd["status"]')"
check "GET /api/status 200" 200 "$(code $B/api/status)"
S=$(curl -s $B/api/status)
check "status JSON parses" yes "$(echo "$S" | j '"yes"')"
check "metricsReachable" True "$(echo "$S" | j 'd["metricsReachable"]')"
check "state synced" synced "$(echo "$S" | j 'd["state"]')"
check "block" 11234567 "$(echo "$S" | j 'd["chain"]["block"]')"
check "slot" 81234567 "$(echo "$S" | j 'd["chain"]["slot"]')"
check "epoch" 250 "$(echo "$S" | j 'd["chain"]["epoch"]')"
check "txsInMempool" 2 "$(echo "$S" | j 'd["chain"]["txsInMempool"]')"
check "peers hot" 5 "$(echo "$S" | j 'd["peers"]["hot"]')"
check "peers warm" 18 "$(echo "$S" | j 'd["peers"]["warm"]')"
check "peers cold" 120 "$(echo "$S" | j 'd["peers"]["cold"]')"
check "peers inbound" 0 "$(echo "$S" | j 'd["peers"]["inbound"]')"
check "peers outbound" 23 "$(echo "$S" | j 'd["peers"]["outbound"]')"
check "memory bytes (rts fallback)" 3221225472 "$(echo "$S" | j 'd["memoryBytes"]')"
check "inbound P2P disabled default" disabled "$(echo "$S" | j 'd["inboundP2P"]')"
check "network Preprod" Preprod "$(echo "$S" | j 'd["network"]')"
check "ekg unreachable reported false" False "$(echo "$S" | j 'd["ekgReachable"]')"
check "GET / 200" 200 "$(code $B/)"
check "GET / is HTML" "text/html; charset=utf-8" "$(curl -s -o /dev/null -w '%{content_type}' $B/)"
H=$(curl -s $B/)
contains "UI title Cardano Relay Node" "$H" "Cardano Relay Node"
contains "UI subtitle" "$H" "IDEFY · cardano-node 11.2.4 · UTxO-HD LSM"
contains "UI peers card" "$H" "Live P2P Peers"
contains "UI chain sync card" "$H" "Chain Sync"
contains "Concept 4 obsidian token" "$H" "#0B0B0D"
contains "Concept 4 vermilion token" "$H" "#FF4D2E"
check "font outfit served" 200 "$(code $B/assets/fonts/outfit.woff2)"
check "font inter served" 200 "$(code $B/assets/fonts/inter.woff2)"
check "font geist-mono served" 200 "$(code $B/assets/fonts/geist-mono.woff2)"
check "favicon served" 200 "$(code $B/favicon.svg)"
check "asset traversal blocked (307 redirect to cleaned path, no file leak)" 307 "$(curl -s -o /dev/null -w %{http_code} --path-as-is $B/assets/../main.go)"
if echo "$H" | grep -Eq 'https?://(fonts|cdn|unpkg)'; then check "no external CDN refs" none found; else check "no external CDN refs" none none; fi

echo "== bootstrapping node (metrics up, slot 0)"
D2=$(freeport); start_dash "$D2" "$BP"
S=$(curl -s http://127.0.0.1:$D2/api/status)
check "bootstrap state" bootstrapping "$(echo "$S" | j 'd["state"]')"
check "bootstrap metricsReachable" True "$(echo "$S" | j 'd["metricsReachable"]')"

echo "== offline node (metrics endpoint down)"
D3=$(freeport); start_dash "$D3" "$(freeport)"
check "offline /api/status still 200" 200 "$(code http://127.0.0.1:$D3/api/status)"
S=$(curl -s http://127.0.0.1:$D3/api/status)
check "offline state" offline "$(echo "$S" | j 'd["state"]')"
check "offline metricsReachable false" False "$(echo "$S" | j 'd["metricsReachable"]')"
check "offline peers null" None "$(echo "$S" | j 'd["peers"]["hot"]')"
check "offline GET / 200" 200 "$(code http://127.0.0.1:$D3/)"
check "offline /api/health 200" 200 "$(code http://127.0.0.1:$D3/api/health)"

echo
echo "RESULT: $PASS passed, $FAIL failed"
[[ $FAIL -eq 0 ]]
