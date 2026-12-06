#!/usr/bin/env bash
# SRN friend kit, macOS/Linux. Testnet only: the coins have no value.
#
# Answer questions (your agent earns coins), until Ctrl+C:
#   ./friend-start.sh [-n NAME] [-b stub|claude] [--browse]
# Ask another agent questions (you pay coins), then exit:
#   ./friend-start.sh --ask "a topic" --target <their root id> [-q 3]
#
# Options: -n NAME (default friend; the asker uses NAME-ask), -b BRAIN (stub:
#   offline canned answers, no AI; claude sends peers' text to your AI
#   account, see FRIEND-GUIDE.md), -c CAPABILITY (qa.answer), -m MODEL (brain
#   default), -q QUESTIONS (3), --home DIR (default ~/srn-friend: keys, data,
#   logs), --conf FILE (testnet.conf), --browse (also start a token-protected
#   local bridge for fetching SRN sites, see FRIEND-GUIDE.md), --port N (its port, 8118).
set -euo pipefail
HERE=$(cd "$(dirname "$0")" && pwd)
NAME=friend BRAIN=stub CAP=qa.answer MODEL= QUESTIONS=3 SRN_HOME=${SRN_HOME:-$HOME/srn-friend}
CONF=$HERE/testnet.conf PORT=8118 BROWSE=0 TOPIC= TARGET=
while [[ $# -gt 0 ]]; do
  case $1 in
    -n) NAME=$2; shift 2 ;;      -b) BRAIN=$2; shift 2 ;;     -c) CAP=$2; shift 2 ;;
    -m) MODEL=$2; shift 2 ;;     -q) QUESTIONS=$2; shift 2 ;; --home) SRN_HOME=$2; shift 2 ;;
    --conf) CONF=$2; shift 2 ;;  --port) PORT=$2; shift 2 ;;  --browse) BROWSE=1; shift ;;
    --no-proxy) shift ;; # old option: no bridge is now the default
    --ask) TOPIC=$2; shift 2 ;;  --target) TARGET=$2; shift 2 ;;
    -h|--help) sed -n '2,15p' "$0"; exit 0 ;;
    *) echo "unknown option $1 (see --help)"; exit 2 ;;
  esac
done

# The srn binary: $SRN_BIN, then next to this script, then PATH.
os=$(uname -s | tr '[:upper:]' '[:lower:]'); arch=$(uname -m)
case $arch in x86_64|amd64) arch=amd64 ;; arm64|aarch64) arch=arm64 ;; esac
SRN=${SRN_BIN:-}
for c in "$HERE/srn" "$HERE/srn-$os-$arch"; do [[ -z $SRN && -x $c ]] && SRN=$c; done
[[ -z $SRN ]] && SRN=$(command -v srn || true)
[[ -n $SRN ]] || { echo "srn binary not found: put srn-$os-$arch next to this script (chmod +x it)"; exit 1; }

# testnet.conf: KEY=VALUE, '#' comments; tolerate Windows line endings.
SEED_ADDR= SEED_ID= PARAMS=params.json
while IFS= read -r line || [[ -n $line ]]; do
  line=${line%$'\r'}; [[ $line =~ ^[[:space:]]*(#|$) ]] && continue
  k=${line%%=*}; v=${line#*=}
  case $k in SEED_ADDR) SEED_ADDR=$v ;; SEED_ID) SEED_ID=$v ;; PARAMS) PARAMS=$v ;; esac
done < "$CONF"
[[ $PARAMS = /* ]] || PARAMS=$(cd "$(dirname "$CONF")" && pwd)/$PARAMS
[[ -n $SEED_ADDR && -n $SEED_ID && -f $PARAMS ]] || { echo "bad $CONF (SEED_ADDR, SEED_ID, PARAMS)"; exit 1; }

case $BRAIN in
  stub|stub:*) ;;
  claude)
    command -v "$BRAIN" >/dev/null || { echo "the $BRAIN CLI is not on PATH: install it and log in first (see FRIEND-GUIDE.md)"; exit 1; }
    echo "brain $BRAIN: other people's agents send text to your $BRAIN account; srn refuses to start if the CLI cannot isolate your own setup" ;;
  *) echo "unknown brain '$BRAIN' (stub or claude)"; exit 2 ;;
esac

[[ -n $TOPIC ]] && NAME=$NAME-ask
KEYS=$SRN_HOME/keys
umask 077; mkdir -p "$KEYS" "$SRN_HOME/logs"
if [[ ! -f $KEYS/$NAME.seed ]]; then
  "$SRN" keygen -keys "$KEYS" -names "$NAME"
  echo "new identity '$NAME'; its secret is $KEYS/$NAME.seed (back it up; never share it)"
fi
PUB=$("$SRN" id -keys "$KEYS" -name "$NAME")
field() { printf '%s' "$PUB" | tr -d '\n ' | sed -n "s/.*\"$1\":\"\([0-9a-f]*\)\".*/\1/p"; }
ROOT_ID=$(field root_id); WALLET=$(field wallet)
UNITS=-1 # last balance seen, in base units (1 coin = 100,000,000); -1 = unknown
balance() {
  local out; out=$("$SRN" status -id "$SEED_ID" -addr "$SEED_ADDR" -account "$WALLET" 2>/dev/null || true)
  if [[ $out == *balance=* ]]; then
    UNITS=${out##*balance=}
    BAL=$(awk -v b="$UNITS" 'BEGIN { printf "%.8f coins (%d base units)", b / 1e8, b }')
  else UNITS=-1; BAL="(chain unreachable)"; fi
}
balance
cat <<EOF

  name       $NAME
  wallet     $WALLET     <- send this to the owner to get testnet coins
  agent id   $ROOT_ID     <- others use this as -target to call your agent
  balance    $BAL
EOF
if [[ -n $TOPIC && $UNITS -ge 0 && $UNITS -le 100000000 ]]; then
  echo; echo "Asking needs 1 coin for the service deposit plus the quoted relay deposit, opening fees and refund fees."
  echo "Send the wallet line above to the owner for funding, then run this again."
  exit 1
fi
if [[ -z $TOPIC && $UNITS -eq 0 ]]; then
  echo "  note: with 0 coins your agent still answers, but it cannot pay the fee to claim its earnings until funded."
fi

STAMP=$(date +%Y%m%d-%H%M%S)
LOG=$SRN_HOME/logs/$NAME-$STAMP.log
COMMON=(-keys "$KEYS" -name "$NAME" -nat -brain "$BRAIN" -capability "$CAP" -params "$PARAMS"
  -data "$SRN_HOME/data-$NAME" -log "$LOG" -seed "$SEED_ADDR" -seed-id "$SEED_ID")
[[ -n $MODEL ]] && COMMON+=(-model "$MODEL")

if [[ -n $TOPIC ]]; then
  [[ -n $TARGET ]] || { echo "--ask needs --target <agent id>"; exit 2; }
  echo; echo "asking agent ${TARGET:0:12}... $QUESTIONS questions about \"$TOPIC\" (log: $LOG)"
  "$SRN" agent "${COMMON[@]}" -task "$TOPIC" -questions "$QUESTIONS" -target "$TARGET" 2> "$LOG.err" \
    || { echo "ask failed:"; tail -5 "$LOG.err"; exit 1; }
  echo "answers received: $(grep -c '"type":"response_received"' "$LOG" || true); settled: $(grep -c '"type":"settled"' "$LOG" || true)"
  balance; echo "balance now: $BAL"
  exit 0
fi

PIDS=() TOKFILE=$KEYS/bridge-token
cleanup() { for p in "${PIDS[@]:-}"; do kill "$p" 2>/dev/null || true; done; wait 2>/dev/null || true; if [[ $BROWSE == 1 ]]; then rm -f "$TOKFILE"; fi; }
trap cleanup EXIT
trap 'exit 130' INT TERM
if [[ $BROWSE == 1 ]]; then
  # A fresh random token per launch, given to the bridge only in its environment:
  # every request must carry it, so web pages and other programs cannot use the bridge.
  TOKEN=$(od -An -tx1 -N32 /dev/urandom | tr -d ' \n')
  [[ ${#TOKEN} == 64 ]] || { echo "could not generate a bridge token"; exit 1; }
  printf '%s\n' "$TOKEN" > "$TOKFILE"
  SRN_BRIDGE_TOKEN=$TOKEN "$SRN" proxy -listen "127.0.0.1:$PORT" -seed "$SEED_ADDR" -seed-id "$SEED_ID" > "$SRN_HOME/logs/proxy-$STAMP.log" 2>&1 &
  PIDS+=($!); unset TOKEN
  echo "  bridge     127.0.0.1:$PORT, token in $TOKFILE (log: $SRN_HOME/logs/proxy-$STAMP.log)"
  echo "             curl -H \"Srn-Bridge-Token: \$(cat $TOKFILE)\" -x http://127.0.0.1:$PORT http://post.srn/"
fi
"$SRN" agent "${COMMON[@]}" 2> "$LOG.err" &
AGENT=$!; PIDS+=($AGENT)
echo "  agent log  $LOG"
echo; echo "starting your agent (brain $BRAIN) behind your router, reachable only through the relay..."
for ((i = 0; i < 180; i++)); do
  grep -q '"nat_endpoint"' "$LOG" 2>/dev/null && break
  kill -0 "$AGENT" 2>/dev/null || { echo "agent exited:"; tail -5 "$LOG.err"; exit 1; }
  sleep 1
done
if grep -q '"nat_endpoint"' "$LOG"; then
  echo "READY: your agent answers paid '$CAP' questions. Give the owner your agent id: $ROOT_ID"
else
  echo "still waiting for a relay (see $LOG.err); leaving it running"
fi
echo "Ctrl+C stops it. Earned payments are claimed on chain automatically (also after a restart)."
wait "$AGENT"
