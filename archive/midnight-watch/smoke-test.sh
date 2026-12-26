#!/usr/bin/env bash
set -euo pipefail

DIR="$(cd "$(dirname "$0")" && pwd)"
TMP="$(mktemp -d)"
PIDS=()
cleanup() {
  for p in "${PIDS[@]:-}"; do kill "$p" 2>/dev/null || true; done
  rm -rf "$TMP"
}
trap cleanup EXIT

echo "== Building midnight-watch binary"
(cd "$DIR" && CGO_ENABLED=0 go build -o "$TMP/midnight-watch" .)

PORT=$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1]); s.close()')
DATA_DIR="$TMP/data"
mkdir -p "$DATA_DIR"

PORT="$PORT" DATA_DIR="$DATA_DIR" "$TMP/midnight-watch" >"$TMP/app.log" 2>&1 &
PIDS+=($!)

for _ in $(seq 1 40); do
  curl -sf "http://127.0.0.1:$PORT/healthz" >/dev/null && break
  sleep 0.25
done

# Wait up to 15s for live Preview RPC backfill & committee to populate
for _ in $(seq 1 30); do
  BCOUNT=$(curl -s "http://127.0.0.1:$PORT/api/blocks" | python3 -c 'import sys,json; print(json.load(sys.stdin).get("count",0))')
  CAVAIL=$(curl -s "http://127.0.0.1:$PORT/api/committee" | python3 -c 'import sys,json; print(json.load(sys.stdin).get("available",False))')
  if [[ "$BCOUNT" -ge 10 && "$CAVAIL" == "True" ]]; then break; fi
  sleep 0.5
done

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

B="http://127.0.0.1:$PORT"
HTML=$(curl -s "$B/")
HEALTH=$(curl -s "$B/api/health")
STATUS=$(curl -s "$B/api/status")
BLOCKS=$(curl -s "$B/api/blocks")
COMM=$(curl -s "$B/api/committee")
SETTINGS=$(curl -s "$B/api/settings")

echo "== Static & Brand Checks"
contains "HTML has Midnight Network Watch title" "$HTML" "Midnight Network Watch"
contains "HTML has early test release pill" "$HTML" "Early test release · Watches the network"
contains "HTML footer version is 0.1.2" "$HTML" "v0.1.2"
contains "HTML has official IDEFY The Break SVG" "$HTML" 'viewBox="0 0 155 338"'
not_contains "Zero Google Fonts CDN" "$HTML" "fonts.googleapis.com"
not_contains "Zero jsdelivr/unpkg CDN" "$HTML" "cdn.jsdelivr.net"
not_contains "Zero external script src" "$HTML" '<script src="http'

echo "== Live API Checks (Midnight Preview)"
check "/healthz 200" 200 "$(curl -s -o /dev/null -w '%{http_code}' "$B/healthz")"
check "appVersion is 0.1.2" "0.1.2" "$(echo "$HEALTH" | python3 -c 'import sys,json; print(json.load(sys.stdin).get("appVersion",""))')"
check "mode is public-rpc-monitor" "public-rpc-monitor" "$(echo "$STATUS" | python3 -c 'import sys,json; print(json.load(sys.stdin)["mode"])')"
check "connected true" "True" "$(echo "$STATUS" | python3 -c 'import sys,json; print(json.load(sys.stdin)["connected"])')"
check "network preview" "preview" "$(echo "$STATUS" | python3 -c 'import sys,json; print(json.load(sys.stdin)["network"])')"
check "bestBlock > 0" "True" "$(echo "$STATUS" | python3 -c 'import sys,json; print(json.load(sys.stdin)["bestBlock"] > 0)')"
check "finalizedBlock > 0" "True" "$(echo "$STATUS" | python3 -c 'import sys,json; print(json.load(sys.stdin)["finalizedBlock"] > 0)')"
check "blocks count >= 10" "True" "$(echo "$BLOCKS" | python3 -c 'import sys,json; print(json.load(sys.stdin)["count"] >= 10)')"
check "committee available" "True" "$(echo "$COMM" | python3 -c 'import sys,json; print(json.load(sys.stdin)["available"])')"
check "federatedSeats > 0" "True" "$(echo "$COMM" | python3 -c 'import sys,json; print(json.load(sys.stdin)["federatedSeats"] > 0)')"

echo "== Settings Masking & 0600 Permission Check"
POST_RES=$(curl -s -X POST "$B/api/settings" -H "Content-Type: application/json" -d '{"network":"mainnet","blockfrostToken":"midnightmainnet_smoke_secret_4321"}')
not_contains "POST response masks raw secret" "$POST_RES" "smoke_secret"
contains "POST response shows masked suffix" "$POST_RES" "4321"
GET_RES=$(curl -s "$B/api/settings")
not_contains "GET /api/settings masks raw secret" "$GET_RES" "smoke_secret"
PERM=$(stat -c '%a' "$DATA_DIR/settings.json")
check "settings.json permissions 600" "600" "$PERM"

echo "== Summary: PASS=$PASS FAIL=$FAIL"
[[ "$FAIL" -eq 0 ]]
