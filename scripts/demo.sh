#!/usr/bin/env bash
# The whole story on a live shop: break it, investigate, kill the agent with SIGKILL, resume,
# approve the fix, watch it recover. Usage: scripts/demo.sh [incident] [run-id]
# You are asked to approve the fix. Set APPROVE_AS=demo-script to record it unattended; the
# recording then names the script, not a person.
set -euo pipefail
cd "$(dirname "$0")/.."
inc=${1:-inc-04} run=${2:-live-$(date +%m%d-%H%M%S)} addr=127.0.0.1:7341
mkdir -p bin data
go build -o bin/ ./cmd/...
log=$(mktemp)
./bin/shop run -incident "$inc" -addr "$addr" >"$log" 2>&1 &
shop=$!
trap 'kill $shop 2>/dev/null || true; rm -f "$log" "$log.agent"' EXIT
echo "Waiting for the shop to break..."
for _ in $(seq 120); do grep -q '^alert' "$log" && break; kill -0 $shop; sleep .5; done
grep '^alert' "$log"
sleep 15 # let the evidence build up

./bin/oncall investigate -live "$addr" -run "$run" >"$log.agent" 2>&1 &
agent=$!
for _ in $(seq 240); do
  [ "$(grep -c -- '->' "$log.agent" || true)" -ge 1 ] && break
  kill -0 $agent 2>/dev/null || break
  sleep .25
done
kill -9 $agent 2>/dev/null && echo "Agent killed with SIGKILL after its first step."
wait $agent 2>/dev/null || true
cat "$log.agent"
./bin/oncall resume -run "$run"
if [ -n "${APPROVE_AS:-}" ]; then
  echo yes | ./bin/oncall approve -run "$run" -live "$addr" -by "$APPROVE_AS"
else
  ./bin/oncall approve -run "$run" -live "$addr"
fi
echo "Run ID: $run"
