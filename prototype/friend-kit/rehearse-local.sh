#!/usr/bin/env bash
# Rehearse the friend kit on a LOCAL chain with the same commands the friend and
# the owner run: friend-start.sh for both agents, owner-fund style transfers,
# paid questions in both directions through a relay, claims, balances.
#   friend-kit/rehearse-local.sh              # both brains stub (the kit default): offline, deterministic answers
#   BRAIN=claude friend-kit/rehearse-local.sh # both brains claude (needs an isolating claude CLI)
# The friend also starts the token-protected bridge (--browse); the owner starts none.
# Logs go to friend-kit/rehearsal/ (OUT=...); keys live in a temp dir that is deleted.
set -euo pipefail
cd "$(dirname "$0")/.."                       # prototype/
KIT=$PWD/friend-kit; OUT=${OUT:-$KIT/rehearsal}; BRAIN=${BRAIN:-stub}
RUN=$(mktemp -d "${TMPDIR:-/tmp}/srn-rehearsal.XXXXXX")
PIDS=()
save_logs() { # everything but the keys' secret seeds
  rm -rf "$OUT"; mkdir -p "$OUT"
  cp "$RUN"/*.out "$RUN"/*.log "$RUN"/*.err "$RUN"/params.json "$OUT/" 2>/dev/null || true
  for h in "$RUN"/*-home; do [[ -d $h ]] || continue
    for f in "$h"/logs/*; do [[ -s $f ]] && cp "$f" "$OUT/"; done; cp "$h"/keys/*.pub.json "$OUT/" 2>/dev/null || true; done
}
cleanup() { for p in "${PIDS[@]:-}"; do kill -TERM "$p" 2>/dev/null || true; done; wait 2>/dev/null || true; save_logs; rm -rf "$RUN"; }
trap cleanup EXIT
say() { printf '\n== %s  %s\n' "$(date +%H:%M:%S)" "$*"; }
wait_for() { local f=$1 pat=$2 t=${3:-180}; for ((i = 0; i < t; i++)); do grep -q "$pat" "$f" 2>/dev/null && return 0; sleep 1; done; echo "timeout: $pat in $f"; return 1; }
field() { tr -d '\n ' | sed -n "s/.*\"$1\":\"\([0-9a-f]*\)\".*/\1/p"; }

say "build srn, local chain seed + relay (stand-ins for public)"
go build -o "$RUN/srn" ./cmd/srn
export SRN_BIN=$RUN/srn
S=$RUN/srn; IK=$RUN/infra-keys
$S keygen -keys "$IK" -names chain,relay >/dev/null
$S genesis -keys "$IK" -out "$RUN/params.json" -alloc chain=1000,relay=1
$S chain -keys "$IK" -name chain -params "$RUN/params.json" -log "$RUN/chain.log" -dump "$RUN/chain.json" -ready "$RUN/chain.addr" 2> "$RUN/chain.err" &
PIDS+=($!)
wait_for "$RUN/chain.addr" . 60; wait_for "$RUN/chain.log" '"block_mined"' 60
SEED=$(cat "$RUN/chain.addr"); SEED_ID=$($S id -keys "$IK" -name chain | field root_id)
$S relay -keys "$IK" -name relay -params "$RUN/params.json" -log "$RUN/relay.log" -seed "$SEED" -seed-id "$SEED_ID" -price 20 2> "$RUN/relay.err" &
PIDS+=($!)
wait_for "$RUN/relay.log" '"chain_connected"' 120
printf 'SEED_ADDR=%s\r\nSEED_ID=%s\r\nPARAMS=params.json\r\n' "$SEED" "$SEED_ID" > "$RUN/testnet.conf"   # CRLF on purpose
echo "seed $SEED id $SEED_ID (testnet.conf written with CRLF line ends)"
fund() { $S transfer -keys "$IK" -from chain -to "$1" -amount "$2" -node "$SEED" -node-id "$SEED_ID" -params "$RUN/params.json"; }
bal() { $S status -id "$SEED_ID" -addr "$SEED" -account "$1" | sed 's/.*balance=//'; }

say "friend and owner start their answering agents (friend-start.sh, brain $BRAIN, NAT mode)"
FH=$RUN/friend-home OH=$RUN/owner-home
"$KIT/friend-start.sh" -n friend -b "$BRAIN" --home "$FH" --conf "$RUN/testnet.conf" --browse --port 18118 > "$RUN/friend-serve.out" 2>&1 &
PIDS+=($!); FS=$!
"$KIT/friend-start.sh" -n owner -b "$BRAIN" --home "$OH" --conf "$RUN/testnet.conf" > "$RUN/owner-serve.out" 2>&1 &
PIDS+=($!); OS=$!
wait_for "$RUN/friend-serve.out" READY 240; wait_for "$RUN/owner-serve.out" READY 240
cat "$RUN/friend-serve.out"
FID=$($S id -keys "$FH/keys" -name friend | field root_id); FW=$($S id -keys "$FH/keys" -name friend | field wallet)
OID=$($S id -keys "$OH/keys" -name owner | field root_id); OW=$($S id -keys "$OH/keys" -name owner | field wallet)

say "bridge: none by default; with --browse it needs its per-launch token, which is not on any command line"
if grep -q bridge "$RUN/owner-serve.out" || [[ $(pgrep -f "$S proxy" | wc -l) -ne 1 ]]; then
  echo "FAIL: the default launch started a bridge"; exit 1; fi
TOK=$(cat "$FH/keys/bridge-token")
c0=$(curl -s -m 30 -o /dev/null -w '%{http_code}' http://127.0.0.1:18118/)
c1=$(curl -s -m 30 -o /dev/null -w '%{http_code}' -H "Srn-Bridge-Token: $TOK" http://127.0.0.1:18118/)
c2=$(curl -s -m 30 -o /dev/null -w '%{http_code}' -H "Srn-Bridge-Token: $TOK" -x http://127.0.0.1:18118 "http://$FID.srn/" || true)
echo "no token: $c0; with token: $c1; proxy form with token (unknown host, so not 403): $c2"
[[ $c0 == 403 && $c1 == 200 && $c2 != 403 ]] || { echo "FAIL: bridge token check"; exit 1; }
if pgrep -f "$TOK" >/dev/null; then echo "FAIL: bridge token visible in a process command line"; exit 1; fi
unset TOK

say "unfunded ask is refused by the script (and creates the asker identity)"
if "$KIT/friend-start.sh" -n owner -b "$BRAIN" --home "$OH" --conf "$RUN/testnet.conf" --ask x --target "$FID" > "$RUN/guard.out" 2>&1; then
  echo "FAIL: unfunded ask was not refused"; exit 1; fi
tail -2 "$RUN/guard.out"
"$KIT/friend-start.sh" -n friend -b "$BRAIN" --home "$FH" --conf "$RUN/testnet.conf" --ask x --target "$OID" > /dev/null 2>&1 || true
FAW=$($S id -keys "$FH/keys" -name friend-ask | field wallet); OAW=$($S id -keys "$OH/keys" -name owner-ask | field wallet)

say "owner funds the four wallets (srn transfer from the genesis wallet, as owner-fund.sh prints)"
fund "$FW" 1; fund "$OW" 1; fund "$FAW" 5; fund "$OAW" 5
RW=$($S id -keys "$IK" -name relay | field wallet)
for w in FW OW FAW OAW RW; do printf -v "B0_$w" '%s' "$(bal "${!w}")"; done

say "owner's agent asks the friend's agent (paid, via the relay)"
"$KIT/friend-start.sh" -n owner -b "$BRAIN" --home "$OH" --conf "$RUN/testnet.conf" -q 3 \
  --ask "post-quantum signatures & payment channels for \"AI agents\"" --target "$FID" | tee "$RUN/owner-asks.out"
say "friend's agent asks the owner's agent"
"$KIT/friend-start.sh" -n friend -b "$BRAIN" --home "$FH" --conf "$RUN/testnet.conf" -q 2 \
  --ask "running a home server behind NAT" --target "$OID" | tee "$RUN/friend-asks.out"

say "wait for both answering agents' claims to confirm on chain"
FL=$(ls "$FH"/logs/friend-2*.log | grep -v err | head -1); OL=$(ls "$OH"/logs/owner-2*.log | grep -v err | head -1)
wait_for "$FL" '"claim_confirmed"' 240; wait_for "$OL" '"claim_confirmed"' 240
for ((i = 0; i < 120 && $(grep -c '"claim_confirmed"' "$RUN/relay.log") < 2; i++)); do sleep 1; done
sleep 3

say "balances (base units; 1 coin = 100,000,000)"
printf '%-22s %14s %14s %12s\n' wallet before after change
for w in FW OW FAW OAW RW; do
  b=B0_$w; a=$(bal "${!w}"); printf '%-22s %14s %14s %12s\n' "$w ${!w:0:8}" "${!b}" "$a" "$((a - ${!b}))"
done | sed 's/^FW /friend (answers) /; s/^OW /owner (answers) /; s/^FAW /friend-ask /; s/^OAW /owner-ask /; s/^RW /relay /'
echo "paid answers received: by owner-ask $(cat "$OH"/logs/owner-ask-*.log | grep -c '"response_received"'), by friend-ask $(cat "$FH"/logs/friend-ask-*.log | grep -c '"response_received"')"
echo "claims confirmed: friend $(grep -c '"claim_confirmed"' "$FL"), owner $(grep -c '"claim_confirmed"' "$OL"), relay $(grep -c '"claim_confirmed"' "$RUN/relay.log")"

say "stop agents; keep logs in $OUT"
kill -TERM "$FS" "$OS"; wait "$FS" "$OS" 2>/dev/null || true
PIDS=("${PIDS[@]:0:2}") # chain, relay
