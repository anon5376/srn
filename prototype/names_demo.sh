#!/usr/bin/env bash
# SRN Names v0.2 end to end on this machine (spec §5c, research/names-council.md):
# two chain nodes (n1 mines, n2 follows: the second header source), an `srn web`
# site, a name registered with commit-reveal and a 2-of-3 recovery policy, a
# delegated record key and a publisher that re-signs 1-hour records, then
# srn://<name>/ through `srn fetch` and `srn proxy` with names proven against a
# verified PoW header chain (SPV), a K_cur-signed transfer cancelled by the
# cold pair, and a cold-pair recovery that cuts the old records off.
# Short demo windows (genesis -names-v2-demo): commit 10..300 blocks, confirm 10,
# recovery delay 30 (production: 69..720, 69, 5,040 at 120 s blocks).
set -uo pipefail
cd "$(dirname "$0")"
OUT=${OUT:-names-run}
NAME=${NAME:-hello}
TIERS_HEIGHT=100
go build -o srn ./cmd/srn || exit 1
rm -rf "$OUT"; mkdir -p "$OUT/site"
echo "<h1>hello from an SRN name</h1>" > "$OUT/site/index.html"
KEYS=$(mktemp -d "${TMPDIR:-/tmp}/srn-names-keys.XXXXXX")
PIDS=()
cleanup() { for p in "${PIDS[@]:-}"; do kill "$p" 2>/dev/null; done; rm -rf "$KEYS"; }
trap cleanup EXIT
fails=0
check() { if eval "$2"; then echo "PASS $1"; else echo "FAIL $1"; fails=$((fails+1)); fi; }
retry() { # retry SECONDS CMD...: rerun CMD every 2 s until it succeeds
  local until=$((SECONDS + $1)); shift
  while ! "$@" > "$OUT/retry.out" 2>&1; do [[ $SECONDS -ge $until ]] && { cat "$OUT/retry.out"; return 1; }; sleep 2; done; cat "$OUT/retry.out"; }

./srn keygen -keys "$KEYS" -names n1,n2,site,rec1,rec2,n1b,bot
./srn genesis -keys "$KEYS" -out "$OUT/params.json" -alloc n1=10 -names-v2-demo -names-tiers-height "$TIERS_HEIGHT" || exit 1
pid() { python3 -c "import json;print(json.load(open('$KEYS/$1.pub.json'))['root_id'])"; }
N1ID=$(pid n1); N2ID=$(pid n2); SITEID=$(pid site); BOTID=$(pid bot)
CH=127.0.0.1:47501; CH2=127.0.0.1:47504
./srn chain -keys "$KEYS" -name n1 -listen $CH -params "$OUT/params.json" -log "$OUT/n1.log" -dump "$OUT/n1.json" -seed-name none 2> "$OUT/n1.err" &
PIDS+=($!); sleep 3
./srn chain -keys "$KEYS" -name n2 -listen $CH2 -params "$OUT/params.json" -log "$OUT/n2.log" -dump "$OUT/n2.json" -mine=false \
  -seed $CH -seed-name n1 2> "$OUT/n2.err" &
PIDS+=($!)
./srn web -keys "$KEYS" -name site -listen 127.0.0.1:47502 -dir "$OUT/site" -params "$OUT/params.json" -log "$OUT/site.log" \
  -seed $CH -seed-name n1 > "$OUT/site.out" 2> "$OUT/site.err" &
PIDS+=($!); sleep 3
cat "$OUT/site.out"
C=(-keys "$KEYS" -node $CH -node-id "$N1ID" -params "$OUT/params.json")
# SPV: n1 is the pinned node, n2 the separately run full validator; both must
# report the same tip. The chainwork-rate check (defence in depth) fails closed
# until a checkpoint is -rate-window old: 6 h in production, 20 s on this
# minutes-old demo chain.
V=(-validator "$CH2@$N2ID" -rate-window 20s -state-dir "$OUT/bridge-state")
SPV=(-names-params "$OUT/params.json" "${V[@]}")

echo "== register '$NAME': commit with recovery keys rec1,rec2, wait 10 blocks, reveal"
./srn name commit "${C[@]}" -from n1 -name "$NAME" -recovery rec1,rec2 || exit 1
retry 90 ./srn name reveal "${C[@]}" -from n1 -name "$NAME" > "$OUT/legacy-reveal.out" || {
  cat "$OUT/legacy-reveal.out"
  echo "FAIL could not reveal legacy name '$NAME' before tier activation at $TIERS_HEIGHT"; exit 1
}
cat "$OUT/legacy-reveal.out"
REVEAL_TX=$(awk '$1 == "txid" {print $2}' "$OUT/legacy-reveal.out")
REVEAL_HEIGHT=$(python3 -c '
import json, sys
with open(sys.argv[1]) as log:
    for line in log:
        event = json.loads(line)
        if event["type"] == "block_mined" and sys.argv[2] in event["data"]["txs"]:
            print(event["data"]["height"])
            break
' "$OUT/n1.log" "$REVEAL_TX")
if [[ ! $REVEAL_HEIGHT =~ ^[0-9]+$ ]] || (( REVEAL_HEIGHT >= TIERS_HEIGHT )); then
  echo "FAIL legacy reveal for '$NAME' at height ${REVEAL_HEIGHT:-unknown}, expected below $TIERS_HEIGHT"; exit 1
fi
echo "PASS legacy reveal for '$NAME' at height $REVEAL_HEIGHT below $TIERS_HEIGHT"

echo "== delegate a record key (K_cur = n1's wallet signs once), start the publisher (re-signs every 15 s here, 30 min in production)"
./srn name delegate "${C[@]}" -from n1 -name "$NAME" -out "$OUT/rk.json" || exit 1
./srn name publish "${C[@]}" -delegation "$OUT/rk.json" -name "$NAME,blog.$NAME" -server site -endpoint 127.0.0.1:47502 -refresh 15s \
  > "$OUT/publish.out" 2> "$OUT/publish.err" &
PUBPID=$!; PIDS+=($PUBPID); sleep 3

./srn agent -keys "$KEYS" -name bot -brain stub:base -listen 127.0.0.1:47505 -params "$OUT/params.json" \
  -seed $CH -seed-name n1 -log "$OUT/bot.log" > "$OUT/bot.out" 2> "$OUT/bot.err" &
PIDS+=($!)

tiers_active() {
  local status
  status=$(./srn status -id "$N1ID" -addr "$CH") || return 1
  [[ $status =~ height=([0-9]+) ]] && (( BASH_REMATCH[1] >= TIERS_HEIGHT ))
}
echo "== wait for tier activation at block $TIERS_HEIGHT; verify the legacy name after activation"
retry 180 tiers_active || exit 1

resolved_as() { # JSON file, server id, tier, URN
  python3 -c '
import json, sys
with open(sys.argv[1]) as f:
    r = json.load(f)
sys.exit(not (r["verified"] and [r["server_hex"], r["tier"], r["urn"]] == sys.argv[2:]))
' "$@"
}

echo "== resolve (SPV: n1 and n2 agree on the tip, names proof against it; waits until the registration is 10 blocks deep)"
retry 90 ./srn name resolve "${C[@]}" "${V[@]}" -name "$NAME" | tee "$OUT/resolve.json"
check "resolve names the site's id" "grep -q '\"server_hex\": \"$SITEID\"' $OUT/resolve.json"
check "legacy name has empty tier and URN after activation" 'resolved_as "$OUT/resolve.json" "$SITEID" "" ""'
check "resolve ran in SPV mode" "grep -q '\"mode\": \"SPV' $OUT/resolve.json"
check "seq high-water mark persisted" "grep -q '$NAME' $OUT/bridge-state/name-seq.json"
check "header anchor persisted" "test -s $OUT/bridge-state/headers-srn-localnet-1.json"

echo "== srn fetch srn://$NAME/"
./srn fetch -v -seed $CH -seed-id "$N1ID" "${SPV[@]}" "srn://$NAME/" > "$OUT/fetch.body" 2> "$OUT/fetch.err"; grep -E "^HTTP|verified" "$OUT/fetch.err"; cat "$OUT/fetch.body"
check "fetch body" "grep -q 'hello from an SRN name' $OUT/fetch.body"
check "fetch verified name over SPV" "grep -q '(verified name $NAME -> .*SPV' $OUT/fetch.err"

echo "== srn proxy + curl"
TOK=$(python3 -c "import secrets;print(secrets.token_hex(16))")
SRN_BRIDGE_TOKEN=$TOK ./srn proxy -listen 127.0.0.1:47503 -seed $CH -seed-id "$N1ID" -allow-private "${SPV[@]}" > "$OUT/proxy.out" 2> "$OUT/proxy.err" &
PIDS+=($!); sleep 2
cat "$OUT/proxy.out"
B=http://127.0.0.1:47503
echo "\$ curl -si -H 'Srn-Bridge-Token: …' $B/$NAME/"
curl -si -H "Srn-Bridge-Token: $TOK" "$B/$NAME/" | tee "$OUT/curl-name.txt"; echo
check "path form: Srn-Verified-Name" "grep -qi '^Srn-Verified-Name: $NAME' $OUT/curl-name.txt"
SITEHOST=$(python3 -c "import base64;print(base64.b32encode(bytes.fromhex('$SITEID')).decode().rstrip('=').lower())")
check "path form: Srn-Verified-Peer is the site" "grep -qi '^Srn-Verified-Peer: $SITEHOST' $OUT/curl-name.txt"
curl -si -H "Srn-Bridge-Token: $TOK" "$B/blog.$NAME/" > "$OUT/curl-sub.txt"
check "subname: Srn-Verified-Name: blog.$NAME" "grep -qi '^Srn-Verified-Name: blog.$NAME' $OUT/curl-sub.txt"
curl -si -H "Srn-Bridge-Token: $TOK" -x $B "http://$NAME.srn/" > "$OUT/curl-proxyform.txt"
check "proxy form http://$NAME.srn/" "grep -qi '^Srn-Verified-Name: $NAME' $OUT/curl-proxyform.txt"
curl -si -H "Srn-Bridge-Token: $TOK" "$B/$SITEHOST/" > "$OUT/curl-id.txt"
check "raw id: 200, no Srn-Verified-Name" "head -1 $OUT/curl-id.txt | grep -q ' 200' && ! grep -qi '^Srn-Verified-Name' $OUT/curl-id.txt"
curl -si -H "Srn-Bridge-Token: $TOK" "$B/nosuchname/" > "$OUT/curl-unknown.txt"
check "unknown name: 502 SRN: name not found" "head -1 $OUT/curl-unknown.txt | grep -q ' 502' && grep -q 'SRN: name not found' $OUT/curl-unknown.txt"
curl -si "$B/$NAME/" > "$OUT/curl-notoken.txt"
check "no token: 403" "head -1 $OUT/curl-notoken.txt | grep -q ' 403'"

echo "== tiered registrations after activation"
for nm in late base.agent hello.site; do
  ./srn name commit "${C[@]}" -from n1 -name "$nm" -recovery rec1,rec2 || exit 1
done
if ./srn name reveal "${C[@]}" -from n1 -name late > "$OUT/late.out" 2>&1; then
  echo "FAIL chain accepted bare name late"; exit 1
fi
check "chain rejects a new bare name at reveal" "grep -q 'name_reveal: .*known tier' $OUT/late.out"
for nm in base.agent hello.site; do
  retry 90 ./srn name reveal "${C[@]}" -from n1 -name "$nm" || exit 1
done

./srn name delegate "${C[@]}" -from n1 -name base.agent -out "$OUT/bot-rk.json" || exit 1
./srn name publish "${C[@]}" -delegation "$OUT/bot-rk.json" -name base.agent,notes.base.agent -server bot -once || exit 1
./srn name set-record "${C[@]}" -key-from n1 -name hello.site -server site -endpoint 127.0.0.1:47502 || exit 1
for nm in base.agent notes.base.agent; do
  retry 90 ./srn name resolve "${C[@]}" "${V[@]}" -name "$nm" > "$OUT/$nm.json" || exit 1
  check "$nm resolves to the agent with its tier and URN" 'resolved_as "$OUT/$nm.json" "$BOTID" agent "srn:agent:${nm%.agent}"'
done

retry 90 ./srn name resolve "${C[@]}" "${V[@]}" -name hello.site > "$OUT/hello.site.json" || exit 1
check "hello.site resolves with its tier and URN" 'resolved_as "$OUT/hello.site.json" "$SITEID" site srn:site:hello'
./srn fetch -v -seed "$CH" -seed-id "$N1ID" "${SPV[@]}" srn://hello.site/ > "$OUT/site.body" 2> "$OUT/site.fetch.err" || exit 1
check "hello.site fetch returns the site body" "cmp '$OUT/site/index.html' '$OUT/site.body'"
check "hello.site fetch verifies the name and peer" "grep -Fq '(verified name hello.site -> $SITEHOST; SPV' '$OUT/site.fetch.err'"
curl -fsS -D "$OUT/site.headers" -o /dev/null -H "Srn-Bridge-Token: $TOK" "$B/hello.site/" || exit 1
check "proxy path verifies hello.site" "tr -d '\r' < '$OUT/site.headers' | grep -Fxiq 'Srn-Verified-Name: hello.site'"

# Use the real agent's signed card with a different advertised server.
python3 -c 'import json,sys; rows=map(json.loads,open(sys.argv[1])); print(json.dumps(next(r["data"]["card"] for r in rows if r["type"] == "node_start")))' "$OUT/bot.log" > "$OUT/bot-card.json" || exit 1
if ./srn name publish "${C[@]}" -delegation "$OUT/bot-rk.json" -name base.agent -server site -agent-card "$OUT/bot-card.json" -once > "$OUT/wrong-card.out" 2>&1; then
  echo "FAIL published agent card for another server"; exit 1
fi
check ".agent refuses the signed card of another server" "grep -Fq 'agent card belongs to another server' '$OUT/wrong-card.out'"

echo "== the publisher keeps re-signing (new seq each round)"
cat "$OUT/publish.out"
increasing_publications() {
  python3 -c '
import sys
previous = None
count = 0
for line in sys.stdin:
    fields = line.split()
    if fields[1:3] == ["published", sys.argv[1]]:
        seq = int(fields[3].removeprefix("seq="))
        if previous is not None and seq <= previous:
            sys.exit(1)
        previous = seq
        count += 1
sys.exit(count < 2)
' "$NAME" < "$OUT/publish.out"
}
check "publisher republished with a higher seq" increasing_publications

echo "== K_cur + rec1 sign a transfer to n1b: it waits 30 blocks; the cold pair rec1+rec2 cancels it"
./srn name policy "${C[@]}" -from n1 -name "$NAME" -action transfer -auth n1,rec1 -new-owner n1b || exit 1
./srn name resolve "${C[@]}" "${V[@]}" -name "$NAME" > "$OUT/resolve-pending.json"
check "pending transfer shown, name still resolves to the site" "grep -q '\"pending_change\": true' $OUT/resolve-pending.json && grep -q '$SITEID' $OUT/resolve-pending.json"
./srn name cancel "${C[@]}" -from n1 -name "$NAME" -auth rec1,rec2 || exit 1
./srn name resolve "${C[@]}" "${V[@]}" -name "$NAME" > "$OUT/resolve-cancelled.json"
check "cancelled: nothing pending" "grep -q '\"pending_change\": false' $OUT/resolve-cancelled.json"

echo "== cold-pair recovery to a new K_cur (n1b): immediate, new epoch; the old records stop verifying"
./srn name policy "${C[@]}" -from n1 -name "$NAME" -action recover -auth rec1,rec2 -new-owner n1b || exit 1
sleep 3
./srn name resolve "${C[@]}" "${V[@]}" -name "$NAME" > "$OUT/resolve-recovered.json" 2>&1
check "after recovery: not verifiable (fails closed)" "grep -q 'not verifiable' $OUT/resolve-recovered.json"
sleep 16
check "publisher stopped: its delegation is for the old epoch" "! kill -0 $PUBPID 2>/dev/null && grep -q 're-delegate' $OUT/publish.err"
./srn name delegate "${C[@]}" -from n1b -name "$NAME" -out "$OUT/rk2.json" || exit 1
./srn name publish "${C[@]}" -delegation "$OUT/rk2.json" -name "$NAME" -server site -endpoint 127.0.0.1:47502 -once >> "$OUT/publish.out" || exit 1
retry 60 ./srn name resolve "${C[@]}" "${V[@]}" -name "$NAME" > "$OUT/resolve-new-epoch.json"
check "new K_cur's records resolve after the confirmation depth" "grep -q '$SITEID' $OUT/resolve-new-epoch.json"
echo
[[ $fails == 0 ]] && echo "NAMES V0.2 E2E: ALL PASS" || echo "NAMES V0.2 E2E: $fails FAILED"
exit $fails
