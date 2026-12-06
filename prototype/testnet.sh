#!/usr/bin/env bash
# Multi-node SRN testnet on this machine: every node is a separate OS process
# with its own data directory and port, talking only over SRN sessions.
#   Phase 1 (GG1): 5 full nodes, 3 miners mining concurrently -> one common tip
#   Phase 2 (GG2): a fresh node joins late and syncs to the same tip
#   Phase 3 (GG4): a node restarts from its data directory and keeps the chain
#   Phase 4 (GG3): network partition: two isolated groups mine, then reconnect
set -uo pipefail
cd "$(dirname "$0")"
OUT=${OUT:-testnet-run}
MINE=${MINE:-30s}
go build -o srn ./cmd/srn || exit 1
rm -rf "$OUT"; mkdir -p "$OUT"
KEYS=$(mktemp -d "${TMPDIR:-/tmp}/srn-tn-keys.XXXXXX")
PIDS=()
cleanup() { for p in "${PIDS[@]:-}"; do kill "$p" 2>/dev/null; done; rm -rf "$KEYS"; }
trap cleanup EXIT
NAMES=n1,n2,n3,n4,n5,n6,p1,p2,p3,q1,q2,q3
./srn keygen -keys "$KEYS" -names "$NAMES"
./srn genesis -keys "$KEYS" -out "$OUT/params.json" -alloc n1=10
port() { case $1 in n1) echo 47101;; n2) echo 47102;; n3) echo 47103;; n4) echo 47104;; n5) echo 47105;; n6) echo 47106;;
  p1) echo 47201;; p2) echo 47202;; p3) echo 47203;; q1) echo 47301;; q2) echo 47302;; q3) echo 47303;; esac; }
start() { # name seedname mine minefor
  local n=$1 s=$2 mine=$3 mf=$4 seedargs=()
  [[ -n "$s" ]] && seedargs=(-seed 127.0.0.1:$(port "$s") -seed-name "$s")
  [[ ${#seedargs[@]} -eq 0 ]] && seedargs=(-seed-name none)
  ./srn chain -keys "$KEYS" -name "$n" -listen 127.0.0.1:$(port "$n") -data "$OUT/data-$n" -params "$OUT/params.json" \
    -log "$OUT/$n-$(date +%s).log" -dump "$OUT/$n.json" -mine="$mine" -mine-for "$mf" "${seedargs[@]}" 2> "$OUT/$n.err" &
  eval "PID_$n=$!"; PIDS+=($!)
}
status() { ./srn status -keys "$KEYS" -name "$1" -addr 127.0.0.1:$(port "$1") 2>&1; }
tips() { for n in "$@"; do status "$n"; done; }
same() { # prints PASS/FAIL if all given nodes report the same tip
  local t; t=$(for n in "$@"; do status "$n" | sed 's/^[^ ]* //'; done | sort -u)
  local c; c=$(echo "$t" | grep -c .)
  if [[ $c -eq 1 && "$t" == height=* && "$t" != "height=0 "* ]]; then echo "PASS ($t)"; else echo "FAIL"; echo "$t"; fi
}
converge() { # wait up to 60 s for convergence
  for i in $(seq 1 30); do r=$(same "$@"); [[ $r == PASS* ]] && { echo "$r"; return 0; }; sleep 2; done; echo "$r"; return 1; }

echo "== Phase 1: 5 nodes, miners n1 n2 n3 mining for $MINE"
start n1 "" true "$MINE"; sleep 2
start n2 n1 true "$MINE"; start n3 n1 true "$MINE"; start n4 n1 false 0; start n5 n2 false 0
secs=${MINE%s}; sleep $((secs + 6))
tips n1 n2 n3 n4 n5
echo -n "GG1 common tip: "; converge n1 n2 n3 n4 n5; G1=$?
for n in n1 n2 n3; do echo "$n mined $(cat "$OUT"/$n-*.log | grep -c '"block_mined"') blocks"; done
echo -n "GG1 every miner contributed: "; ok=PASS; for n in n1 n2 n3; do [[ $(cat "$OUT"/$n-*.log | grep -c '"block_mined"') -gt 0 ]] || ok=FAIL; done; echo $ok

echo "== Phase 2: late joiner n6 (fresh data, seeds from n3)"
start n6 n3 false 0
echo -n "GG2 late joiner synced: "; converge n1 n6; G2=$?

echo "== Phase 3: restart n2 from its data directory"
kill -TERM $PID_n2; wait $PID_n2 2>/dev/null
start n2 n1 false 0; sleep 4
grep -h '"chain_loaded"' "$OUT"/n2-*.log | tail -1 | sed 's/.*"data":/loaded: /' | cut -c1-80
echo -n "GG4 restart keeps chain: "; converge n1 n2; G4=$?

echo "== Phase 4: partition. Group P (p1..p3) and group Q (q1..q3) never see each other, both mine $MINE"
start p1 "" true "$MINE"; start q1 "" true "$MINE"; sleep 2
start p2 p1 true "$MINE"; start p3 p1 false 0; start q2 q1 false 0; start q3 q1 false 0
sleep $((secs + 6))
echo "before heal:"; tips p1 p2 p3 q1 q2 q3
echo "heal: restart q1 with p1 as its seed (q1 keeps its own chain on disk)"
kill -TERM $PID_q1; wait $PID_q1 2>/dev/null
start q1 p1 false 0
echo -n "GG3 all six converge after heal: "; converge p1 p2 p3 q1 q2 q3; G3=$?
grep -h '"reorg"' "$OUT"/*.log | wc -l | sed 's/^ */reorg events logged: /'

echo "== Phase 5: Internet-style join. Node 'w1' has its OWN key directory (no access to others' keys),"
echo "   listens on 0.0.0.0, advertises its address, joins knowing only a seed address + id, and mines."
K2=$(mktemp -d "${TMPDIR:-/tmp}/srn-w1-keys.XXXXXX"); PIDS+=()
./srn keygen -keys "$K2" -names w1
N1ID=$(python3 -c "import json;print(json.load(open('$KEYS/n1.pub.json'))['root_id'])")
W1ADDR=$(python3 -c "import json;print(json.load(open('$K2/w1.pub.json'))['wallet'])")
./srn chain -keys "$K2" -name w1 -listen 0.0.0.0:47401 -advertise 127.0.0.1:47401 -data "$OUT/data-w1" -params "$OUT/params.json" \
  -log "$OUT/w1-$(date +%s).log" -dump "$OUT/w1.json" -mine=true -seed 127.0.0.1:47101 -seed-id "$N1ID" 2> "$OUT/w1.err" &
PIDS+=($!)
sleep 8
echo "faucet: n1 sends 2 coins to w1's wallet through w1's own node"
W1ID=$(python3 -c "import json;print(json.load(open('$K2/w1.pub.json'))['root_id'])")
./srn transfer -keys "$KEYS" -from n1 -to "$W1ADDR" -amount 2 -node 127.0.0.1:47401 -node-id "$W1ID" -params "$OUT/params.json" 2>&1 | tail -1
sleep 3
B=$(./srn status -id "$W1ID" -name w1 -addr 127.0.0.1:47401 -account "$W1ADDR" 2>&1); echo "$B"
echo -n "GG7 internet-style join + faucet: "
if [[ "$B" == *"balance=200000000"* || "$B" =~ balance=2[0-9]{8} ]]; then echo PASS; G7=0; else echo FAIL; G7=1; fi
echo -n "   n4 (other group, never saw w1's keys) agrees on w1's tip: "
T1=$(./srn status -id "$W1ID" -name w1 -addr 127.0.0.1:47401 | sed 's/^[^ ]* //'); sleep 4
T4=$(status n4 | sed 's/^[^ ]* //'); T1=$(./srn status -id "$W1ID" -name w1 -addr 127.0.0.1:47401 | sed 's/^[^ ]* //')
[[ "$T1" == "$T4" ]] && echo "PASS ($T4)" || echo "FAIL ($T1 vs $T4)"
rm -rf "$K2"

echo
echo "SUMMARY GG1=$([[ $G1 == 0 ]] && echo PASS || echo FAIL) GG2=$([[ $G2 == 0 ]] && echo PASS || echo FAIL) GG4=$([[ $G4 == 0 ]] && echo PASS || echo FAIL) GG3=$([[ $G3 == 0 ]] && echo PASS || echo FAIL) GG7-join=$([[ ${G7:-1} == 0 ]] && echo PASS || echo FAIL)"
