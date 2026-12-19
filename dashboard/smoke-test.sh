#!/usr/bin/env bash
# Local smoke tests for the dashboard (v0.3) against mocked Dolos MiniBF & TCP relays.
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
        if self.path.startswith("/blocks/") and "/previous" in self.path and mode == "healthy":
            now_t = int(time.time())
            prev = []
            for i in range(1, 5):
                prev.append({"time": now_t - 20 - i*20, "height": 3245678 - i, "hash": f"{i:02x}" * 32,
                             "slot": 81234567 - i*20, "epoch": 150, "size": 900 + i*120, "tx_count": i})
            return self.send(200, prev)
        self.send(404, {})
http.server.ThreadingHTTPServer(("127.0.0.1", int(sys.argv[1])), H).serve_forever()
PY
python3 "$WORK/mock.py" 39001 healthy & PIDS+=($!)
python3 "$WORK/mock.py" 39002 syncing & PIDS+=($!)
python3 "$WORK/mock.py" 39003 notip & PIDS+=($!)
sleep 0.5

mkdir -p "$WORK/synced/data" "$WORK/boot/snapshot/immutable" "$WORK/restart/data" "$WORK/noconfig/data" "$WORK/empty"
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cp "$HERE/dolos.toml.fixture" "$WORK/synced/dolos.toml"
cp "$WORK/synced/dolos.toml" "$WORK/boot/dolos.toml"
touch "$WORK/noconfig/.idefy-bootstrap-complete"; echo x > "$WORK/noconfig/data/state"
echo x > "$WORK/synced/data/state"; head -c 1048576 /dev/zero > "$WORK/synced/data/blob"
touch "$WORK/synced/.idefy-bootstrap-complete" "$WORK/restart/.idefy-bootstrap-complete"
echo partial > "$WORK/boot/snapshot/chunk"; echo x > "$WORK/restart/data/state"
head -c 3145728 /dev/zero > "$WORK/boot/snapshot/immutable/00001.chunk"
head -c 1048576 /dev/zero > "$WORK/boot/snapshot/immutable/00002.chunk"
touch -d "5 minutes ago" "$WORK/boot/snapshot/immutable/00001.chunk"

start_dash() { # port minibf datadir
  PORT="$1" DOLOS_MINIBF_URL="$2" DOLOS_DATA_DIR="$3" RELAY_PROXY_LISTEN="127.0.0.1:0" RELAYS_CONFIG_PATH="$WORK/relays-$1.json" "$BIN" > "$WORK/dash-$1.log" 2>&1 & PIDS+=($!)
  for _ in $(seq 1 50); do curl -s -o /dev/null "http://127.0.0.1:$1/healthz" && return; sleep 0.1; done
}
start_dash 39101 http://127.0.0.1:39001 "$WORK/synced"
start_dash 39102 http://127.0.0.1:39002 "$WORK/synced"
start_dash 39103 http://127.0.0.1:39003 "$WORK/synced"
start_dash 39104 http://127.0.0.1:39999 "$WORK/boot"
start_dash 39105 http://127.0.0.1:39999 "$WORK/restart"
start_dash 39106 http://127.0.0.1:39001 "$WORK/noconfig"
start_dash 39107 http://127.0.0.1:39999 "$WORK/empty"
start_dash 39108 http://127.0.0.1:39001 "$WORK/does-not-exist"

echo "== healthy upstream"
check "healthz 200" 200 "$(code http://127.0.0.1:39101/healthz)"
check "healthz body" ok "$(curl -s http://127.0.0.1:39101/healthz)"
check "GET / 200" 200 "$(code http://127.0.0.1:39101/)"
contains "GET / is HTML" "$(curl -s http://127.0.0.1:39101/)" "<title>Cardano Node — IDEFY</title>"
contains "GET / embeds IDEFY wordmark + brand mark" "$(curl -s http://127.0.0.1:39101/)" "assets/brand/idefy-mark-vermilion.svg"
contains "GET / links favicon" "$(curl -s http://127.0.0.1:39101/)" 'rel="icon"'
check "favicon.svg 200" 200 "$(code http://127.0.0.1:39101/favicon.svg)"
check "favicon.svg content-type" "image/svg+xml" "$(curl -s -o /dev/null -w '%{content_type}' http://127.0.0.1:39101/favicon.svg)"
check "favicon.ico 200" 200 "$(code http://127.0.0.1:39101/favicon.ico)"
for f in outfit inter geist-mono; do
  check "font $f served" 200 "$(code http://127.0.0.1:39101/assets/fonts/$f.woff2)"
done
check "font content-type woff2" "font/woff2" "$(curl -s -o /dev/null -w '%{content_type}' http://127.0.0.1:39101/assets/fonts/outfit.woff2)"
check "brand mark served" 200 "$(code http://127.0.0.1:39101/assets/brand/idefy-mark-vermilion.svg)"
check "asset traversal blocked (307 redirect to cleaned path, no file leak)" 307 "$(curl -s -o /dev/null -w '%{http_code}' --path-as-is http://127.0.0.1:39101/assets/../main.go)"
check "no external CDN refs in HTML" 0 "$(curl -s http://127.0.0.1:39101/ | grep -cE '(src|href)=\"https?://' || true)"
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


echo "== v0.2: dolos.toml parsing (read-only config in data dir)"
S=$(curl -s http://127.0.0.1:39101/api/status)
check "dashboard_version 0.3.0" 0.3.0 "$(echo "$S" | jq_ 'd["dashboard_version"]')"
check "configured available" True "$(echo "$S" | jq_ 'd["configured"]["available"]')"
check "upstream peer_address parsed" "preprod-node.world.dev.cardano.org:30000" "$(echo "$S" | jq_ 'd["configured"]["upstream_peer_address"]')"
check "mithril aggregator parsed" "https://aggregator.release-preprod.api.mithril.network/aggregator" "$(echo "$S" | jq_ 'd["configured"]["mithril_aggregator"]')"
check "minibf listen parsed" "[::]:3000" "$(echo "$S" | jq_ 'd["configured"]["minibf_listen_address"]')"
check "ouroboros listen parsed" "dolos.socket" "$(echo "$S" | jq_ 'd["configured"]["ouroboros_listen_path"]')"
check "max_history parsed" 2592000 "$(echo "$S" | jq_ 'd["configured"]["max_history_seconds"]')"

echo "== v0.2: connections (truthful status sources)"
check "6 connection items" 6 "$(echo "$S" | jq_ 'len(d["connections"]["items"])')"
check "config_read true" True "$(echo "$S" | jq_ 'd["connections"]["config_read"]')"
check "upstream target from toml" "preprod-node.world.dev.cardano.org:30000" "$(echo "$S" | jq_ '[c["target"] for c in d["connections"]["items"] if c["id"]=="upstream"][0]')"
contains "upstream source says configured" "$(echo "$S" | jq_ '[c["source"] for c in d["connections"]["items"] if c["id"]=="upstream"][0]')" "configured"
contains "upstream sync inferred from tip age" "$(echo "$S" | jq_ '[c["source"] for c in d["connections"]["items"] if c["id"]=="upstream"][0]')" "inferred from tip age"
check "minibf probed reachable" "probed reachable" "$(echo "$S" | jq_ '(lambda c: c["source"]+" "+c["status"])([c for c in d["connections"]["items"] if c["id"]=="minibf"][0])')"
check "minikupo labelled configured" configured "$(echo "$S" | jq_ '[c["source"] for c in d["connections"]["items"] if c["id"]=="minikupo"][0]')"
check "utxorpc target" "dolos:50051" "$(echo "$S" | jq_ '[c["target"] for c in d["connections"]["items"] if c["id"]=="utxorpc"][0]')"
check "n2c socket not observed" not_observed "$(echo "$S" | jq_ '[c["status"] for c in d["connections"]["items"] if c["id"]=="n2c"][0]')"
check "no peer count field invented" False "$(echo "$S" | jq_ 'any("peer_count" in c for c in d["connections"]["items"])')"

echo "== v0.2: bootstrap complete -> snapshot bytes omitted"
check "bootstrap complete" True "$(echo "$S" | jq_ 'd["bootstrap"]["complete"]')"
check "bootstrap bytes omitted when complete" True "$(echo "$S" | jq_ '"snapshot_bytes" not in d["bootstrap"]')"
check "bootstrap percent null (not measurable)" None "$(echo "$S" | jq_ 'd["bootstrap"]["percent_complete"]')"

echo "== v0.2: missing dolos.toml falls back gracefully"
S=$(curl -s http://127.0.0.1:39106/api/status)
check "no-config status 200" 200 "$(code http://127.0.0.1:39106/api/status)"
check "configured unavailable" False "$(echo "$S" | jq_ 'd["configured"]["available"]')"
check "config_read false" False "$(echo "$S" | jq_ 'd["connections"]["config_read"]')"
check "upstream not_configured" not_configured "$(echo "$S" | jq_ '[c["status"] for c in d["connections"]["items"] if c["id"]=="upstream"][0]')"

echo "== v0.2: Mithril bootstrap snapshot byte tracking"
S=$(curl -s http://127.0.0.1:39104/api/status)
check "boot state bootstrapping" bootstrapping "$(echo "$S" | jq_ 'd["state"]')"
check "bootstrap in progress" True "$(echo "$S" | jq_ 'd["bootstrap"]["in_progress"]')"
check "snapshot present" True "$(echo "$S" | jq_ 'd["bootstrap"]["snapshot_present"]')"
check "snapshot bytes = 3 MiB + 1 MiB + 8 B" 4194312 "$(echo "$S" | jq_ 'd["bootstrap"]["snapshot_bytes"]')"
check "snapshot files 3" 3 "$(echo "$S" | jq_ 'd["bootstrap"]["snapshot_files"]')"
check "elapsed >= 290 s (oldest snapshot file ~5 min old)" True "$(echo "$S" | jq_ 'd["bootstrap"]["elapsed_seconds"] >= 290')"
check "bootstrap stage snapshot" snapshot "$(echo "$S" | jq_ 'd["bootstrap"]["stage"]')"
check "boot connections read toml" True "$(echo "$S" | jq_ 'd["connections"]["config_read"]')"

echo "== v0.2: tip-history ring buffer"
S=$(curl -s http://127.0.0.1:39101/api/status)
check "history capacity 60" 60 "$(echo "$S" | jq_ 'd["tip_history"]["capacity"]')"
check "history interval 10 s" 10 "$(echo "$S" | jq_ 'd["tip_history"]["interval_seconds"]')"
check "history has samples" True "$(echo "$S" | jq_ 'len(d["tip_history"]["samples"]) >= 1')"
check "history sample slot" 81234567 "$(echo "$S" | jq_ 'd["tip_history"]["samples"][-1]["slot"]')"
check "history sample state" synced "$(echo "$S" | jq_ 'd["tip_history"]["samples"][-1]["state"]')"
N1=$(echo "$S" | jq_ 'len(d["tip_history"]["samples"])')
sleep 11
N2=$(curl -s http://127.0.0.1:39101/api/status | jq_ 'len(d["tip_history"]["samples"])')
check "background sampler adds a sample after ~10 s" True "$([[ $N2 -gt $N1 ]] && echo True || echo False)"
check "history bounded by capacity" True "$(curl -s http://127.0.0.1:39101/api/status | jq_ 'len(d["tip_history"]["samples"]) <= 60')"

echo "== v0.2: missing data dir / empty data dir: no crashes"
check "missing data dir status 200" 200 "$(code http://127.0.0.1:39108/api/status)"
check "missing data dir healthz 200" 200 "$(code http://127.0.0.1:39108/healthz)"
check "missing data dir disk unavailable" False "$(curl -s http://127.0.0.1:39108/api/status | jq_ 'd["disk"]["available"]')"
check "empty data dir -> bootstrapping (fresh install, no marker)" bootstrapping "$(curl -s http://127.0.0.1:39107/api/status | jq_ 'd["state"]')"
check "empty data dir configured unavailable" False "$(curl -s http://127.0.0.1:39107/api/status | jq_ 'd["configured"]["available"]')"
ALIVE=0; for p in 39101 39102 39103 39104 39105 39106 39107 39108; do [[ "$(code http://127.0.0.1:$p/healthz)" == 200 ]] && ALIVE=$((ALIVE+1)); done
check "all 8 dashboard instances still alive" 8 "$ALIVE"


echo "== v0.3: recent_blocks (5 tiles from MiniBF /blocks/latest + /previous)"
S=$(curl -s http://127.0.0.1:39101/api/status)
check "recent_blocks has 5 blocks" 5 "$(echo "$S" | jq_ 'len(d.get("recent_blocks", []))')"
check "recent_blocks[0] height matches tip" 3245678 "$(echo "$S" | jq_ 'd["recent_blocks"][0]["height"]')"
check "recent_blocks[4] height is tip-4" 3245674 "$(echo "$S" | jq_ 'd["recent_blocks"][4]["height"]')"

echo "== v0.3: SSRF / validation rejects loopback, metadata, malformed by default"
check "reject loopback 127.0.0.1 by default" 400 "$(curl -s -o /dev/null -w '%{http_code}' -X POST http://127.0.0.1:39101/api/relays -H 'Content-Type: application/json' -d '{"name":"Loop","address":"127.0.0.1:3001"}')"
check "reject localhost by default" 400 "$(curl -s -o /dev/null -w '%{http_code}' -X POST http://127.0.0.1:39101/api/relays -H 'Content-Type: application/json' -d '{"name":"Local","address":"localhost:3001"}')"
check "reject cloud metadata 169.254.169.254" 400 "$(curl -s -o /dev/null -w '%{http_code}' -X POST http://127.0.0.1:39101/api/relays -H 'Content-Type: application/json' -d '{"name":"Meta","address":"169.254.169.254:80"}')"
check "reject unspecified 0.0.0.0" 400 "$(curl -s -o /dev/null -w '%{http_code}' -X POST http://127.0.0.1:39101/api/relays -H 'Content-Type: application/json' -d '{"name":"Zero","address":"0.0.0.0:3001"}')"
check "reject malformed host without port" 400 "$(curl -s -o /dev/null -w '%{http_code}' -X POST http://127.0.0.1:39101/api/relays -H 'Content-Type: application/json' -d '{"name":"Bad","address":"not-a-host"}')"
check "reject deleting built-in relay" 400 "$(curl -s -o /dev/null -w '%{http_code}' -X DELETE http://127.0.0.1:39101/api/relays/cf-preprod)"

echo "== v0.3: live TCP failover proxy (primary -> drop -> secondary -> manual -> stall -> persist)"
cat > "$WORK/mock_relay.py" <<'PY'
import socket, sys, threading
port = int(sys.argv[1])
tag = sys.argv[2].encode()
s = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
s.bind(("127.0.0.1", port))
s.listen(16)
def handle(c):
    try:
        while True:
            data = c.recv(1024)
            if not data:
                break
            c.sendall(tag + b":" + data)
    except Exception:
        pass
    finally:
        c.close()
while True:
    c, _ = s.accept()
    threading.Thread(target=handle, args=(c,), daemon=True).start()
PY

python3 "$WORK/mock_relay.py" 39301 PRIMARY & PRIMARY_PID=$!; PIDS+=($PRIMARY_PID)
python3 "$WORK/mock_relay.py" 39302 SECONDARY & SECONDARY_PID=$!; PIDS+=($SECONDARY_PID)
sleep 0.3

cat > "$WORK/failover-relays.json" <<'JSON'
{
  "relays": [
    {"id": "r1", "name": "Mock Primary", "address": "127.0.0.1:39301", "custom": false},
    {"id": "r2", "name": "Mock Secondary", "address": "127.0.0.1:39302", "custom": false}
  ]
}
JSON

PORT=39109 DOLOS_MINIBF_URL="http://127.0.0.1:39001" DOLOS_DATA_DIR="$WORK/synced"   RELAY_PROXY_LISTEN="127.0.0.1:39210" RELAYS_CONFIG_PATH="$WORK/failover-relays.json"   RELAY_PROBE_INTERVAL_SECONDS=1 STALL_THRESHOLD_SECONDS=10 FAILOVER_COOLDOWN_SECONDS=2   ALLOW_LOOPBACK_RELAYS=1 "$BIN" > "$WORK/dash-39109.log" 2>&1 &
DASH_FO_PID=$!; PIDS+=($DASH_FO_PID)
for _ in $(seq 1 50); do curl -s -o /dev/null "http://127.0.0.1:39109/healthz" && break; sleep 0.1; done
sleep 1.2

tcp_ping() {
  python3 -c 'import socket; s=socket.create_connection(("127.0.0.1", 39210), 2); s.sendall(b"ping"); s.settimeout(2); print(s.recv(64).decode()); s.close()'
}

check "proxy routes traffic to primary" "PRIMARY:ping" "$(tcp_ping)"
RP=$(curl -s http://127.0.0.1:39109/api/relays)
check "active relay is r1" r1 "$(echo "$RP" | jq_ 'd["active_relay_id"]')"
check "standby r2 probed healthy" healthy "$(echo "$RP" | jq_ '[r["status"] for r in d["relays"] if r["id"]=="r2"][0]')"
check "bytes_in tracked on primary" True "$(echo "$RP" | jq_ '[r["bytes_in"] for r in d["relays"] if r["id"]=="r1"][0] > 0')"

# Kill primary and confirm automatic failover to secondary
kill "$PRIMARY_PID" 2>/dev/null; wait "$PRIMARY_PID" 2>/dev/null || true
sleep 0.3
check "killing primary auto-fails over to secondary" "SECONDARY:ping" "$(tcp_ping)"
RP=$(curl -s http://127.0.0.1:39109/api/relays)
check "active relay switched to r2" r2 "$(echo "$RP" | jq_ 'd["active_relay_id"]')"
check "failover_count incremented to 1" 1 "$(echo "$RP" | jq_ 'd["failover_count"]')"

# Restart primary so both are healthy, then test manual failover + active tunnel close
python3 "$WORK/mock_relay.py" 39301 PRIMARY & PRIMARY_PID=$!; PIDS+=($PRIMARY_PID)
sleep 1.3
CLOSED_BY_FO=$(python3 -c '
import socket, threading, time, urllib.request
s = socket.create_connection(("127.0.0.1", 39210), 2)
s.sendall(b"hold")
assert s.recv(64) == b"SECONDARY:hold"
def trigger():
    time.sleep(0.2)
    req = urllib.request.Request("http://127.0.0.1:39109/api/relays/failover", data=b"{}", headers={"Content-Type":"application/json"}, method="POST")
    urllib.request.urlopen(req, timeout=2).read()
threading.Thread(target=trigger, daemon=True).start()
s.settimeout(3)
try:
    rem = s.recv(64)
    print("CLOSED" if rem == b"" else "DATA")
except Exception:
    print("CLOSED")
s.close()
')
check "manual failover closes active local tunnel" CLOSED "$CLOSED_BY_FO"
RP=$(curl -s http://127.0.0.1:39109/api/relays)
check "manual failover switched back to r1" r1 "$(echo "$RP" | jq_ 'd["active_relay_id"]')"
check "manual failover reason recorded" manual "$(echo "$RP" | jq_ 'd["last_failover_reason"]')"
check "proxy now routes back to primary" "PRIMARY:ping" "$(tcp_ping)"

# Tip-stall watchdog test (syncing mock has tip 3 days old > 10s stall threshold)
cat > "$WORK/stall-relays.json" <<'JSON'
{
  "relays": [
    {"id": "r1", "name": "Mock Primary", "address": "127.0.0.1:39301", "custom": false},
    {"id": "r2", "name": "Mock Secondary", "address": "127.0.0.1:39302", "custom": false}
  ]
}
JSON
PORT=39110 DOLOS_MINIBF_URL="http://127.0.0.1:39002" DOLOS_DATA_DIR="$WORK/synced"   RELAY_PROXY_LISTEN="127.0.0.1:0" RELAYS_CONFIG_PATH="$WORK/stall-relays.json"   RELAY_PROBE_INTERVAL_SECONDS=1 STALL_THRESHOLD_SECONDS=10 FAILOVER_COOLDOWN_SECONDS=2   ALLOW_LOOPBACK_RELAYS=1 "$BIN" > "$WORK/dash-39110.log" 2>&1 &
PIDS+=($!)
for _ in $(seq 1 50); do curl -s -o /dev/null "http://127.0.0.1:39110/healthz" && break; sleep 0.1; done
sleep 1.2
STALL_S=$(curl -s http://127.0.0.1:39110/api/status)
check "tip-stall watchdog triggered failover" tip_stall "$(echo "$STALL_S" | jq_ 'd["relay_pool"]["last_failover_reason"]')"
check "tip-stall switched active to r2" r2 "$(echo "$STALL_S" | jq_ 'd["relay_pool"]["active_relay_id"]')"

# Custom relay CRUD + persistence across restart
ADD_RES=$(curl -s -X POST http://127.0.0.1:39109/api/relays -H 'Content-Type: application/json' -d '{"name":"Custom LAN","address":"192.168.50.10:3001"}')
CUST_ID=$(echo "$ADD_RES" | jq_ '[r["id"] for r in d["relays"] if r["name"]=="Custom LAN"][0]')
check "custom relay added" True "$([[ "$CUST_ID" == custom-* ]] && echo True || echo False)"
REORD_BODY=$(printf '{"order":["%s","r1","r2"]}' "$CUST_ID")
REORD_CODE=$(curl -s -o /dev/null -w '%{http_code}' -X PUT http://127.0.0.1:39109/api/relays -H 'Content-Type: application/json' -d "$REORD_BODY")
check "reorder relays 200" 200 "$REORD_CODE"

# Restart dashboard on 39109 and verify custom relay + order persisted
kill "$DASH_FO_PID" 2>/dev/null; wait "$DASH_FO_PID" 2>/dev/null || true
PORT=39109 DOLOS_MINIBF_URL="http://127.0.0.1:39001" DOLOS_DATA_DIR="$WORK/synced"   RELAY_PROXY_LISTEN="127.0.0.1:39210" RELAYS_CONFIG_PATH="$WORK/failover-relays.json"   RELAY_PROBE_INTERVAL_SECONDS=1 ALLOW_LOOPBACK_RELAYS=1 "$BIN" > "$WORK/dash-39109-r2.log" 2>&1 &
DASH_FO_PID=$!; PIDS+=($DASH_FO_PID)
for _ in $(seq 1 50); do curl -s -o /dev/null "http://127.0.0.1:39109/healthz" && break; sleep 0.1; done
RP2=$(curl -s http://127.0.0.1:39109/api/relays)
check "custom relay persisted at index 0 across restart" "$CUST_ID" "$(echo "$RP2" | jq_ 'd["relays"][0]["id"]')"
DEL_CODE=$(curl -s -o /dev/null -w '%{http_code}' -X DELETE "http://127.0.0.1:39109/api/relays/$CUST_ID")
check "delete custom relay 200" 200 "$DEL_CODE"
check "custom relay removed from pool" 2 "$(curl -s http://127.0.0.1:39109/api/relays | jq_ 'len(d["relays"])')"

# Memory footprint check (< 128 MB RSS)
RSS_KB=$(awk '/VmRSS:/ {print $2}' "/proc/$DASH_FO_PID/status" 2>/dev/null || echo 0)
echo "INFO  v0.3 dashboard VmRSS: ${RSS_KB} kB"
check "memory footprint well under 128 MB RSS" True "$([[ "$RSS_KB" -gt 0 && "$RSS_KB" -lt 65536 ]] && echo True || echo False)"

echo "== v0.3: hooks/pre-start upgrade safety"
UPG_DIR="$WORK/upg-app"
mkdir -p "$UPG_DIR/data/dolos"
cp "$HERE/dolos.toml.fixture" "$UPG_DIR/dolos.toml"
cp "$HERE/dolos.toml.fixture" "$UPG_DIR/data/dolos/dolos.toml"
for g in byron.json shelley.json alonzo.json conway.json; do echo '{}' > "$UPG_DIR/$g"; done
APP_DATA_DIR="$UPG_DIR" bash "$HERE/../idefy-cardano-dolos/hooks/pre-start"
check "pre-start creates data/dashboard" True "$([[ -d "$UPG_DIR/data/dashboard" ]] && echo True || echo False)"
contains "pre-start upgrades seed dolos.toml to dashboard:30010" "$(cat "$UPG_DIR/config/dolos.toml")" 'peer_address = "dashboard:30010"'
contains "pre-start upgrades existing data dolos.toml to dashboard:30010" "$(cat "$UPG_DIR/data/dolos/dolos.toml")" 'peer_address = "dashboard:30010"'

echo "== unknown path"
check "unknown path 404" 404 "$(code http://127.0.0.1:39101/nope)"

echo
echo "RESULT: $PASS passed, $FAIL failed"
[[ $FAIL -eq 0 ]]
