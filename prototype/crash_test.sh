#!/usr/bin/env bash
# GG4 payee persistence: the service agent is paid, then crashes (SIGKILL) before
# claiming; restarted from its data directory, it must claim the saved token.
set -euo pipefail
cd "$(dirname "$0")"
RUN=${RUN:-crash-run}
go build -o srn ./cmd/srn
rm -rf "$RUN"; mkdir -p "$RUN"
KEYS=$(mktemp -d "${TMPDIR:-/tmp}/srn-keys.XXXXXX")
PIDS=(); cleanup() { for p in "${PIDS[@]:-}"; do kill "$p" 2>/dev/null || true; done; rm -rf "$KEYS"; }; trap cleanup EXIT
wait_for() { for ((i=0;i<${3:-120}*5;i++)); do grep -q "$2" "$1" 2>/dev/null && return 0; sleep 0.2; done; echo "timeout: $2 in $1"; return 1; }
./srn keygen -keys "$KEYS" -names chain,relay,agent-a,agent-b
./srn genesis -keys "$KEYS" -out "$RUN/params.json" -alloc agent-a=100,agent-b=1,relay=1
./srn chain -keys "$KEYS" -name chain -params "$RUN/params.json" -log "$RUN/chain.log" -dump "$RUN/chain.json" -ready "$RUN/chain.addr" 2>"$RUN/chain.err" & PIDS+=($!)
wait_for "$RUN/chain.addr" . 60; SEED=$(cat "$RUN/chain.addr"); wait_for "$RUN/chain.log" block_mined 60
./srn relay -keys "$KEYS" -name relay -params "$RUN/params.json" -log "$RUN/relay.log" -seed "$SEED" 2>"$RUN/relay.err" & PIDS+=($!)
SRN_TEST_SKIP_CLOSE_CLAIM=1 ./srn agent -keys "$KEYS" -name agent-b -brain stub:beta -listen 127.0.0.1:47450 -data "$RUN/data-b" \
  -params "$RUN/params.json" -log "$RUN/agent-b-1.log" -seed "$SEED" 2>"$RUN/b1.err" & B=$!; PIDS+=($B)
wait_for "$RUN/relay.log" chain_connected; wait_for "$RUN/agent-b-1.log" chain_connected
./srn agent -keys "$KEYS" -name agent-a -brain stub:alpha -task "crash test" -questions 3 -params "$RUN/params.json" \
  -log "$RUN/agent-a.log" -seed "$SEED" 2>"$RUN/a.err" & A=$!; PIDS+=($A)
wait_for "$RUN/agent-b-1.log" session_close_requested 180
echo "B served $(grep -c request_served "$RUN/agent-b-1.log") paid requests; saved tokens: $(ls "$RUN/data-b/tokens")"
kill -9 $B; echo "B crashed (SIGKILL) before claiming"
sleep 1
./srn agent -keys "$KEYS" -name agent-b -brain stub:beta -listen 127.0.0.1:47450 -data "$RUN/data-b" \
  -params "$RUN/params.json" -log "$RUN/agent-b-2.log" -seed "$SEED" 2>"$RUN/b2.err" & PIDS+=($!)
wait_for "$RUN/agent-b-2.log" claim_confirmed 180
wait $A && echo "agent A saw both channels settled"
grep -o '"type":"recover_claim","data":{[^}]*}' "$RUN/agent-b-2.log"
grep -o '"type":"claim_confirmed","data":{"balance_after":[0-9]*,"balance_before":[0-9]*' "$RUN/agent-b-2.log"
echo "GG4 payee persistence: PASS"
