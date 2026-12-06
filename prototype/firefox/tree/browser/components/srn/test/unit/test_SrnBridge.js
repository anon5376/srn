/* Any copyright is dedicated to the Public Domain.
https://creativecommons.org/publicdomain/zero/1.0/ */

"use strict";

/**
 * SrnBridge supervises the `srn proxy` child. These tests replace the child
 * with a /bin/sh script that behaves like the bridge (or fails like it) and
 * records what it was given: its argv and the SRN_BRIDGE_TOKEN it saw.
 */

const {
  SrnBridge,
  PREF_PATH,
  PREF_PORT,
  PREF_SEED,
  PREF_SEED_ID,
  PREF_TOKEN,
  STATE_TOPIC,
  TOKEN_TOPIC,
} = ChromeUtils.importESModule(
  "moz-src:///browser/components/srn/SrnBridge.sys.mjs"
);
const { TestUtils } = ChromeUtils.importESModule(
  "resource://testing-common/TestUtils.sys.mjs"
);

const PORT = 47199;
const SEED = "127.0.0.1:47100";
const SEED_ID = "ab".repeat(32);

let gDir;
let gScripts = 0;

/**
 * Writes an executable fake bridge. `body` is shell code run after the
 * recording preamble; $port is the port from -listen, $out the prefix of
 * this script's marker files.
 */
async function writeFakeBridge(body) {
  let n = ++gScripts;
  let out = PathUtils.join(gDir, `run${n}`);
  let path = PathUtils.join(gDir, `fake-srn-${n}`);
  let script = `#!/bin/sh
out='${out}'
printf '%s\\n' "$@" > "$out.argv"
printf '%s' "$SRN_BRIDGE_TOKEN" > "$out.token"
port="\${3#127.0.0.1:}"
${body}
`;
  await IOUtils.writeUTF8(path, script);
  await IOUtils.setPermissions(path, 0o755);
  return { path, out };
}

// Prints the ready line, then 1 MiB on stdout and some stderr. If the parent
// did not drain the pipe, the write would block at the pipe's capacity and
// the .drained marker would never appear. Then waits for stdin to close
// (what -parent-stdin does in the real bridge) and exits 0.
const BEHAVE = `
echo "SRN browser bridge on http://127.0.0.1:$port  (path form: http://127.0.0.1:$port/<server id>/ ; proxy form: http://<id>.srn/)"
head -c 1048576 /dev/zero | tr '\\0' 'x'
echo
echo "a line on stderr" >&2
touch "$out.drained"
cat > /dev/null
touch "$out.stdin-closed"
exit 0
`;

function recordStates() {
  let states = [];
  let observer = (_subject, _topic, data) => states.push(data);
  Services.obs.addObserver(observer, STATE_TOPIC);
  return {
    states,
    done() {
      Services.obs.removeObserver(observer, STATE_TOPIC);
    },
  };
}

function waitForState(state) {
  return TestUtils.topicObserved(STATE_TOPIC, (_s, data) => data == state);
}

// The last token published on TOKEN_TOPIC; the pref must stay empty.
let gTopicToken = null;
function topicObserver(_subject, _topic, data) {
  gTopicToken = data;
}

function readToken() {
  Assert.equal(Services.prefs.getStringPref(PREF_TOKEN, ""), "", "the token is never a pref");
  return gTopicToken ?? "";
}

add_setup(async function () {
  gDir = do_get_tempdir().path;
  Services.obs.addObserver(topicObserver, TOKEN_TOPIC);
  Services.prefs.setIntPref(PREF_PORT, PORT);
  Services.prefs.setStringPref(PREF_SEED, SEED);
  Services.prefs.setStringPref(PREF_SEED_ID, SEED_ID);
  SrnBridge.readyTimeoutMs = 10000;
  SrnBridge.retryDelaysMs = [];
  SrnBridge.stopGraceMs = 3000;
  registerCleanupFunction(async () => {
    await SrnBridge.stop();
    Services.obs.removeObserver(topicObserver, TOKEN_TOPIC);
    for (let pref of [PREF_PATH, PREF_PORT, PREF_SEED, PREF_SEED_ID]) {
      Services.prefs.clearUserPref(pref);
    }
  });
});

add_task(async function test_ready_token_argv_drain_and_stop() {
  let fake = await writeFakeBridge(BEHAVE);
  Services.prefs.setStringPref(PREF_PATH, fake.path);

  let rec = recordStates();
  let ready = waitForState("ready");
  SrnBridge.start();
  Assert.equal(SrnBridge.state, "connecting", "connecting right away");
  await ready;
  rec.done();
  Assert.deepEqual(rec.states, ["connecting", "ready"], "state transitions");
  Assert.equal(SrnBridge.port, PORT, "port from network.srn.bridge.port");

  let token = readToken();
  Assert.ok(/^[0-9a-f]{64}$/.test(token), "token is 32 bytes as hex");
  Assert.ok(
    !Services.prefs.prefHasDefaultValue(PREF_TOKEN),
    "the token pref has no default (defaults are sent to content processes)"
  );
  Assert.equal(
    await IOUtils.readUTF8(fake.out + ".token"),
    token,
    "the child got the same token through SRN_BRIDGE_TOKEN"
  );

  let argv = (await IOUtils.readUTF8(fake.out + ".argv")).trimEnd().split("\n");
  Assert.deepEqual(argv, [
    "proxy",
    "-listen",
    `127.0.0.1:${PORT}`,
    "-seed",
    SEED,
    "-seed-id",
    SEED_ID,
    "-parent-stdin",
  ]);
  Assert.ok(!argv.some(a => a.includes(token)), "token is not in argv");

  await TestUtils.waitForCondition(
    () => IOUtils.exists(fake.out + ".drained"),
    "the child wrote 1 MiB after the ready line (its output is drained)"
  );

  rec = recordStates();
  await SrnBridge.stop();
  rec.done();
  Assert.deepEqual(rec.states, ["stopped"]);
  Assert.equal(readToken(), "", "token cleared once the bridge is stopped");
  Assert.ok(
    await IOUtils.exists(fake.out + ".stdin-closed"),
    "the child saw stdin close and exited by itself"
  );
});

add_task(async function test_fresh_token_per_launch() {
  let fake = await writeFakeBridge(BEHAVE);
  Services.prefs.setStringPref(PREF_PATH, fake.path);

  let ready = waitForState("ready");
  SrnBridge.start();
  await ready;
  let first = readToken();

  ready = waitForState("ready");
  await SrnBridge.restart();
  await ready;
  let second = readToken();
  Assert.ok(/^[0-9a-f]{64}$/.test(second));
  Assert.notEqual(first, second, "each launch gets a new token");
  await SrnBridge.stop();
});

add_task(async function test_exit_before_ready_fails_with_reason() {
  let fake = await writeFakeBridge(`
echo "srn: listen tcp 127.0.0.1:$port: bind: address already in use" >&2
exit 1
`);
  Services.prefs.setStringPref(PREF_PATH, fake.path);

  let rec = recordStates();
  let failed = waitForState("failed");
  SrnBridge.start();
  await failed;
  rec.done();
  Assert.deepEqual(rec.states, ["connecting", "failed"]);
  Assert.stringContains(SrnBridge.reason, "code 1");
  Assert.stringContains(SrnBridge.reason, "address already in use");
  Assert.equal(readToken(), "", "no token while no bridge runs");
});

add_task(async function test_retries_then_gives_up() {
  let fake = await writeFakeBridge(`echo "srn: dial: connection refused"; exit 1`);
  Services.prefs.setStringPref(PREF_PATH, fake.path);
  SrnBridge.retryDelaysMs = [50, 50];

  let rec = recordStates();
  SrnBridge.start();
  await TestUtils.waitForCondition(
    () => rec.states.filter(s => s == "failed").length == 3,
    "first launch and two retries all failed"
  );
  rec.done();
  Assert.deepEqual(rec.states, [
    "connecting",
    "failed",
    "connecting",
    "failed",
    "connecting",
    "failed",
  ]);
  Assert.stringContains(SrnBridge.reason, "connection refused");
  SrnBridge.retryDelaysMs = [];
  await SrnBridge.stop();
});

add_task(async function test_no_ready_line_times_out() {
  let fake = await writeFakeBridge(`
cat > /dev/null
touch "$out.stdin-closed"
`);
  Services.prefs.setStringPref(PREF_PATH, fake.path);
  SrnBridge.readyTimeoutMs = 300;

  let failed = waitForState("failed");
  SrnBridge.start();
  await failed;
  Assert.stringContains(SrnBridge.reason, "no ready line");
  await TestUtils.waitForCondition(
    () => IOUtils.exists(fake.out + ".stdin-closed"),
    "the silent child was told to exit"
  );
  SrnBridge.readyTimeoutMs = 10000;
});

add_task(async function test_wrong_port_fails() {
  let fake = await writeFakeBridge(`
echo "SRN browser bridge on http://127.0.0.1:$((port + 1))  (path form)"
cat > /dev/null
`);
  Services.prefs.setStringPref(PREF_PATH, fake.path);

  let failed = waitForState("failed");
  SrnBridge.start();
  await failed;
  Assert.stringContains(SrnBridge.reason, `expected ${PORT}`);
  Assert.equal(readToken(), "");
});

add_task(async function test_missing_binary_fails() {
  Services.prefs.setStringPref(
    PREF_PATH,
    PathUtils.join(gDir, "no-such-srn-binary")
  );
  let failed = waitForState("failed");
  SrnBridge.start();
  await failed;
  Assert.stringContains(SrnBridge.reason, "cannot start");
  Assert.equal(readToken(), "");
});

add_task(async function test_bad_prefs_fail_without_launching() {
  let fake = await writeFakeBridge(BEHAVE);

  Services.prefs.setStringPref(PREF_PATH, "relative/srn");
  let failed = waitForState("failed");
  SrnBridge.start();
  await failed;
  Assert.stringContains(SrnBridge.reason, "absolute path");

  Services.prefs.setStringPref(PREF_PATH, fake.path);
  Services.prefs.setStringPref(PREF_SEED, "-hint=x:1");
  failed = waitForState("failed");
  SrnBridge.start();
  await failed;
  Assert.stringContains(SrnBridge.reason, PREF_SEED);
  Services.prefs.setStringPref(PREF_SEED, SEED);

  Services.prefs.setStringPref(PREF_SEED_ID, "not-hex");
  failed = waitForState("failed");
  SrnBridge.start();
  await failed;
  Assert.stringContains(SrnBridge.reason, PREF_SEED_ID);
  Services.prefs.setStringPref(PREF_SEED_ID, SEED_ID);

  Assert.ok(
    !(await IOUtils.exists(fake.out + ".argv")),
    "the child was never started"
  );
});

add_task(function test_tier_of_name_hosts() {
  // First-tier spaces: the last label of a name with at least two labels.
  for (let [host, tier] of [
    ["base.agent", "agent"],
    ["notes.base.agent", "agent"],
    ["hello.site", "site"],
    ["inbox.box", "box"],
    ["translate.svc", "svc"],
  ]) {
    Assert.equal(SrnBridge.tierOf(host), tier, host);
  }
  // No tier: legacy names, a bare tier label (a legacy one-label name),
  // unknown last labels, raw server ids, malformed or missing hosts.
  for (let host of [
    "alice",
    "notes.alice",
    "agent",
    "site",
    "base.agents",
    "agent.base",
    "base.agent.srn",
    ".agent",
    "base..agent",
    "a".repeat(52),
    "",
    undefined,
  ]) {
    Assert.equal(SrnBridge.tierOf(host), "", String(host));
  }
});
