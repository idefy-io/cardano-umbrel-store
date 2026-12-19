#!/usr/bin/env bash
# Local smoke tests for the dashboard against mocked Dolos MiniBF upstreams.
# Usage: ./smoke-test.sh [path-to-dashboard-binary]
set -uo pipefail
BIN="${1:-/tmp/dash}"
WORK="$(mktemp -d)"
PASS=0; FAIL=0
PIDS=()
cleanup() { for p in "${PIDS[@]:-}"; do kill "$p" 2>/dev/null; done; rm -rf "$WORK"; }
trap cleanup EXIT

check() { # name expected actual
  if [[ "$2" == "$3" ]]; then PASS=$((PASS+1)); echo "PASS  $1"; else FAIL=$((FAIL+1)); echo "FAIL  $1 (expected: $2, got: $3)"; fi
}
contains() { # name haystack needle
  if [[ "$2" == *"$3"* ]]; then PASS=$((PASS+1)); echo "PASS  $1"; else FAIL=$((FAIL+1)); echo "FAIL  $1 (missing: $3)"; fi
}
code() { curl -s -o /dev/null -w '%{http_code}' "$1"; }
jq_() { python3 -c "import sys,json; d=json.load(sys.stdin); print($1)"; }

# Mock MiniBF servers (response shapes from Dolos v1.6.6 crates/minibf routes).
cat > "$WORK/mock.py" <<'PY'
import http.server, json, sys, time
mode = sys.argv[2]
class H(http.server.BaseHTTPRequestHandler):
    def log_message(self, *a): pass
    def send(self, code, obj):
        b = json.dumps(obj).encode()
        self.send_response(code); self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(b))); self.end_headers(); self.wfile.write(b)
    def do_GET(self):
        if self.path == "/health":
            return self.send(200, {"is_healthy": True})
        if self.path == "/blocks/latest":
            if mode == "healthy":
                t = int(time.time()) - 20
                return self.send(200, {"time": t, "height": 3245678, "hash": "ab" * 32, "slot": 81234567,
                                       "epoch": 150, "epoch_slot": 1234, "slot_leader": "", "size": 1000,
                                       "tx_count": 3, "confirmations": 0, "next_block": None, "previous_block": None})
            if mode == "syncing":
                t = int(time.time()) - 86400 * 3
                return self.send(200, {"time": t, "height": 100, "hash": "cd" * 32, "slot": 5000, "epoch": 1, "tx_count": 0})
            if mode == "notip":
                return self.send(503, {"status_code": 503})
        self.send(404, {})
http.server.ThreadingHTTPServer(("127.0.0.1", int(sys.argv[1])), H).serve_forever()
PY
python3 "$WORK/mock.py" 39001 healthy & PIDS+=($!)
python3 "$WORK/mock.py" 39002 syncing & PIDS+=($!)
python3 "$WORK/mock.py" 39003 notip & PIDS+=($!)
sleep 0.5

mkdir -p "$WORK/synced/data" "$WORK/boot/snapshot" "$WORK/restart/data"
echo x > "$WORK/synced/data/state"; head -c 1048576 /dev/zero > "$WORK/synced/data/blob"
touch "$WORK/synced/.idefy-bootstrap-complete" "$WORK/restart/.idefy-bootstrap-complete"
echo partial > "$WORK/boot/snapshot/chunk"; echo x > "$WORK/restart/data/state"

start_dash() { # port minibf datadir
  PORT="$1" DOLOS_MINIBF_URL="$2" DOLOS_DATA_DIR="$3" "$BIN" > "$WORK/dash-$1.log" 2>&1 & PIDS+=($!)
  for _ in $(seq 1 50); do curl -s -o /dev/null "http://127.0.0.1:$1/healthz" && return; sleep 0.1; done
}
start_dash 39101 http://127.0.0.1:39001 "$WORK/synced"
start_dash 39102 http://127.0.0.1:39002 "$WORK/synced"
start_dash 39103 http://127.0.0.1:39003 "$WORK/synced"
start_dash 39104 http://127.0.0.1:39999 "$WORK/boot"
start_dash 39105 http://127.0.0.1:39999 "$WORK/restart"

echo "== healthy upstream"
check "healthz 200" 200 "$(code http://127.0.0.1:39101/healthz)"
check "healthz body" ok "$(curl -s http://127.0.0.1:39101/healthz)"
check "GET / 200" 200 "$(code http://127.0.0.1:39101/)"
contains "GET / is HTML" "$(curl -s http://127.0.0.1:39101/)" "<title>IDEFY"
contains "GET / has auto-refresh" "$(curl -s http://127.0.0.1:39101/)" "setInterval(refresh, 10000)"
check "GET /api/status 200" 200 "$(code http://127.0.0.1:39101/api/status)"
S=$(curl -s http://127.0.0.1:39101/api/status)
check "state synced" synced "$(echo "$S" | jq_ 'd["state"]')"
check "network Preprod" Preprod "$(echo "$S" | jq_ 'd["network"]')"
check "tip slot" 81234567 "$(echo "$S" | jq_ 'd["tip"]["slot"]')"
check "tip epoch" 150 "$(echo "$S" | jq_ 'd["tip"]["epoch"]')"
check "tip height" 3245678 "$(echo "$S" | jq_ 'd["tip"]["height"]')"
check "tip hash" "$(printf 'ab%.0s' {1..32})" "$(echo "$S" | jq_ 'd["tip"]["hash"]')"
check "disk available" True "$(echo "$S" | jq_ 'd["disk"]["available"]')"
check "disk used >= 1 MiB" True "$(echo "$S" | jq_ 'd["disk"]["used_bytes"] >= 1048576')"
check "disk budget 150 GB" 150000000000 "$(echo "$S" | jq_ 'd["disk"]["budget_bytes"]')"
check "bootstrap marker" True "$(echo "$S" | jq_ 'd["bootstrap_complete_marker"]')"
check "4 internal endpoints listed" 4 "$(echo "$S" | jq_ 'len(d["endpoints"])')"
contains "security note: LAN off" "$(echo "$S" | jq_ '" ".join(d["security_notes"])')" "LAN exposure"
contains "security note: no keys" "$(echo "$S" | jq_ '" ".join(d["security_notes"])')" "No signing keys"

echo "== healthy upstream, tip 3 days old"
check "state syncing" syncing "$(curl -s http://127.0.0.1:39102/api/status | jq_ 'd["state"]')"

echo "== upstream up but no tip (HTTP 503)"
S=$(curl -s http://127.0.0.1:39103/api/status)
check "state syncing (no tip)" syncing "$(echo "$S" | jq_ 'd["state"]')"
check "tip null" None "$(echo "$S" | jq_ 'd["tip"]')"

echo "== unreachable upstream, fresh install bootstrapping"
check "healthz still 200" 200 "$(code http://127.0.0.1:39104/healthz)"
check "GET / still 200" 200 "$(code http://127.0.0.1:39104/)"
check "GET /api/status still 200 (degraded)" 200 "$(code http://127.0.0.1:39104/api/status)"
S=$(curl -s http://127.0.0.1:39104/api/status)
check "state bootstrapping" bootstrapping "$(echo "$S" | jq_ 'd["state"]')"
check "minibf unreachable" False "$(echo "$S" | jq_ 'd["minibf_reachable"]')"
check "tip null" None "$(echo "$S" | jq_ 'd["tip"]')"
contains "upstream error recorded" "$(echo "$S" | jq_ '" ".join(d.get("upstream_errors", []))')" "GET /health"

echo "== unreachable upstream, bootstrap previously complete"
check "state unreachable" unreachable "$(curl -s http://127.0.0.1:39105/api/status | jq_ 'd["state"]')"

echo "== unknown path"
check "unknown path 404" 404 "$(code http://127.0.0.1:39101/nope)"

echo
echo "RESULT: $PASS passed, $FAIL failed"
[[ $FAIL -eq 0 ]]
