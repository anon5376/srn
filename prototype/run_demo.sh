#!/usr/bin/env bash
# SRN end-to-end demo on localhost. From a clean checkout:
#   ./prototype/run_demo.sh            # agent A = Claude (claude CLI), agent B = GPT (codex CLI)
#   OFFLINE=1 ./prototype/run_demo.sh  # deterministic stub brains (does NOT meet the model-family criterion)
# Needs: Go >= 1.26 (crypto/mldsa, crypto/mlkem). Real brains need logged-in `claude` and `codex` CLIs.
set -euo pipefail
cd "$(dirname "$0")"
RUN=${RUN:-run}
TOPIC=${TOPIC:-"post-quantum payment channels for AI agents"}
QUESTIONS=${QUESTIONS:-3}
if [[ "${OFFLINE:-0}" == 1 ]]; then BRAIN_A=${BRAIN_A:-stub:alpha}; BRAIN_B=${BRAIN_B:-stub:beta}
else BRAIN_A=${BRAIN_A:-claude}; BRAIN_B=${BRAIN_B:-codex}; fi

say() { printf '\n== %s\n' "$*"; }

say "build"
go build -o srn ./cmd/srn
FORBIDDEN=$(go list -deps ./cmd/srn | grep -E '^crypto/(tls|x509|ecdsa|ed25519|ecdh|rsa|elliptic|dsa)$|^net/http$' || true)
if [[ -n "$FORBIDDEN" ]]; then echo "FAIL: classical crypto / TLS packages linked: $FORBIDDEN"; exit 1; fi
echo "binary links no crypto/tls, x509, rsa, ecdsa, ed25519, ecdh, elliptic, dsa, net/http"

rm -rf "$RUN"; mkdir -p "$RUN"
# Fresh random per-run keys, kept outside the evidence directory and deleted at the end,
# so the signed logs cannot be re-forged later by anyone (including us).
KEYS=$(mktemp -d "${TMPDIR:-/tmp}/srn-keys.XXXXXX")
CHAIN_NODES=${CHAIN_NODES:-1}
EXTRA=""; for i in $(seq 2 "$CHAIN_NODES"); do EXTRA="$EXTRA,chain$i"; done
./srn keygen -keys "$KEYS" -names chain,relay,agent-a,agent-b$EXTRA
./srn genesis -keys "$KEYS" -out "$RUN/params.json" -alloc agent-a=100,agent-b=1,relay=1

PIDS=()
cleanup() { for p in "${PIDS[@]:-}"; do kill "$p" 2>/dev/null || true; done; rm -rf "$KEYS"; }
trap cleanup EXIT

wait_for() { # file pattern timeout
  local f=$1 pat=$2 t=${3:-120}
  for ((i=0;i<t*5;i++)); do grep -q "$pat" "$f" 2>/dev/null && return 0; sleep 0.2; done
  echo "timeout waiting for $pat in $f"; return 1
}

say "start chain node (miner, DHT seed)"
./srn chain -keys "$KEYS" -name chain -params "$RUN/params.json" -log "$RUN/chain.log" -dump "$RUN/chain.json" -ready "$RUN/chain.addr" 2> "$RUN/chain.err" &
PIDS+=($!); CHAIN_PID=$!
wait_for "$RUN/chain.addr" . 60
SEED=$(cat "$RUN/chain.addr"); echo "chain node at $SEED"
wait_for "$RUN/chain.log" '"block_mined"' 60
EXTRA_PIDS=()
for i in $(seq 2 "$CHAIN_NODES"); do  # more independent full nodes; chain2 also mines
  MINE=false; [[ $i == 2 ]] && MINE=true
  ./srn chain -keys "$KEYS" -name chain$i -mine=$MINE -data "$RUN/data-chain$i" -params "$RUN/params.json" -log "$RUN/chain$i.log" \
    -dump "$RUN/chain$i.json" -seed "$SEED" -seed-name chain 2> "$RUN/chain$i.err" &
  PIDS+=($!); EXTRA_PIDS+=($!)
done
[[ "$CHAIN_NODES" -gt 1 ]] && { wait_for "$RUN/chain2.log" '"synced"' 60 || true; echo "$CHAIN_NODES full nodes running (chain, chain2 mine)"; }

say "start relay node and service agent B ($BRAIN_B)"
./srn relay -keys "$KEYS" -name relay -params "$RUN/params.json" -log "$RUN/relay.log" -seed "$SEED" -price 20 2> "$RUN/relay.err" &
PIDS+=($!); RELAY_PID=$!
B_FLAGS=(); [[ "${NAT_B:-0}" == 1 ]] && B_FLAGS=(-nat -allow-private-relays)
./srn agent -keys "$KEYS" -name agent-b ${B_FLAGS[@]+"${B_FLAGS[@]}"} -brain "$BRAIN_B" -capability qa.answer -params "$RUN/params.json" -log "$RUN/agent-b.log" -seed "$SEED" 2> "$RUN/agent-b.err" &
PIDS+=($!); B_PID=$!
wait_for "$RUN/relay.log" '"chain_connected"' 120
wait_for "$RUN/agent-b.log" '"chain_connected"' 120
if [[ "${NAT_B:-0}" == 1 ]]; then wait_for "$RUN/agent-b.log" '"nat_endpoint"' 120; echo "agent B has no listener; reachable only via relay: $(grep -o '"endpoint":"relay:[^"]*' "$RUN/agent-b.log" | head -1 | cut -c13-40)..."; fi

say "run client agent A ($BRAIN_A): discover, authenticate, open channels, paid requests via relay, settle"
./srn agent -keys "$KEYS" -name agent-a -brain "$BRAIN_A" -capability qa.answer -task "$TOPIC" -questions "$QUESTIONS" \
  -params "$RUN/params.json" -log "$RUN/agent-a.log" -seed "$SEED" 2> "$RUN/agent-a.err" || { echo "agent A failed:"; tail -5 "$RUN/agent-a.err"; exit 1; }

wait_for "$RUN/relay.log" '"claim_confirmed"' 120
wait_for "$RUN/agent-b.log" '"claim_confirmed"' 120

say "stop nodes (chain node writes its chain dump)"
kill -TERM "$RELAY_PID" "$B_PID" 2>/dev/null || true
for p in ${EXTRA_PIDS[@]+"${EXTRA_PIDS[@]}"}; do kill -TERM "$p" 2>/dev/null || true; done
kill -TERM "$CHAIN_PID"; wait "$CHAIN_PID" 2>/dev/null || true
for p in ${EXTRA_PIDS[@]+"${EXTRA_PIDS[@]}"}; do wait "$p" 2>/dev/null || true; done
wait "$RELAY_PID" "$B_PID" 2>/dev/null || true
PIDS=()

say "independent verification (srn verify-log)"
./srn verify-log -dir "$RUN"
