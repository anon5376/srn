/* This Source Code Form is subject to the terms of the Mozilla Public
 * License, v. 2.0. If a copy of the MPL was not distributed with this
 * file, You can obtain one at http://mozilla.org/MPL/2.0/. */

/**
 * SrnBridge runs the private `srn proxy` child process that carries srn://
 * loads. The SRN/0.1 protocol (post-quantum handshake, DHT lookup) lives in
 * that Go program; Firefox talks to it over loopback:
 *
 *   srn proxy -listen 127.0.0.1:<network.srn.bridge.port>
 *             -seed <network.srn.seed> -seed-id <network.srn.seed-id>
 *             -parent-stdin
 *   environment: SRN_BRIDGE_TOKEN=<64 hex chars>
 *   first stdout line: "SRN browser bridge on http://127.0.0.1:<port> ..."
 *
 * The parent-process channel observer (netwerk/protocol/srn, C++) adds the
 * token from network.srn.bridge.token to bridge requests made for srn://
 * channels, and cancels any response without a matching Srn-Verified-Peer.
 *
 * Rules this module keeps:
 * - The token is 32 random bytes, fresh for every launch. It reaches the
 *   child only through its environment, never argv (argv is world-readable
 *   via ps). It is stored as a *user* value of a pref that has no default,
 *   which libpref treats as a dynamically named string pref and omits from
 *   the pref values sent to web content processes. Declaring a default for
 *   it (firefox.js, or the default branch) would ship it to every content
 *   process, so don't. It is cleared whenever no bridge is running and at
 *   quit, so prefs.js does not keep a live token.
 * - stdout and stderr (merged) are read continuously, so the child can never
 *   block on a full pipe.
 * - At quit the child's stdin is closed (its -parent-stdin shutdown signal)
 *   and it is killed if it lingers. If Firefox dies, the OS closes the pipe
 *   and the child exits by itself.
 * - Failure is a visible state: SrnBridge.state becomes "failed" with a
 *   reason, "srn-bridge-state" is notified, the console gets an error, and
 *   after the automatic retries are used up a notification bar with a Retry
 *   button appears in the top browser window.
 *
 * States: "stopped" -> "connecting" -> "ready", or "failed" (see `reason`).
 * Every change is notified as the "srn-bridge-state" topic with the state
 * name as data.
 */

const lazy = {};

ChromeUtils.defineESModuleGetters(lazy, {
  AppConstants: "resource://gre/modules/AppConstants.sys.mjs",
  BrowserWindowTracker: "resource:///modules/BrowserWindowTracker.sys.mjs",
  Subprocess: "resource://gre/modules/Subprocess.sys.mjs",
  clearTimeout: "resource://gre/modules/Timer.sys.mjs",
  setTimeout: "resource://gre/modules/Timer.sys.mjs",
});

ChromeUtils.defineLazyGetter(lazy, "log", () =>
  console.createInstance({
    prefix: "SrnBridge",
    maxLogLevel: "Warn",
    maxLogLevelPref: "network.srn.bridge.loglevel",
  })
);

export const PREF_ENABLED = "network.srn.enabled";
export const PREF_PORT = "network.srn.bridge.port";
export const PREF_TOKEN = "network.srn.bridge.token";
export const PREF_PATH = "network.srn.bridge.path";
export const PREF_SEED = "network.srn.seed";
export const PREF_SEED_ID = "network.srn.seed-id";

export const STATE_TOPIC = "srn-bridge-state";
// The C++ channel observer also takes the token from this topic (data = the
// token, "" when there is none); once it has seen the topic it uses that
// value instead of the pref. Both are always updated together.
export const TOKEN_TOPIC = "srn-bridge-token";
// The C++ channel observer notifies this for every bridge response it let
// through (subject = the channel, data = the server id the bridge
// authenticated). Parent process only.
export const VERIFIED_TOPIC = "srn-response-verified";
const NOTIFICATION_ID = "srn-bridge-failed";
const DEFAULT_PORT = 47180;

// The bridge prints this once it is listening (prototype/cmd/srn/main.go).
const READY_LINE = /^SRN browser bridge on http:\/\/127\.0\.0\.1:(\d+)(?=\s|\/|$)/;
// Seed address: host:port or [ipv6]:port. Rejecting anything else also keeps a
// pref value from looking like a flag to the child's argument parser.
const SEED_ADDR = /^(?:[A-Za-z0-9](?:[A-Za-z0-9.-]*[A-Za-z0-9])?|\[[0-9A-Fa-f:.]+\]):\d{1,5}$/;
const SEED_ID = /^[0-9a-f]{64}$/;
// A raw server id (the host of srn://<id>/); any other srn host is a name.
const SERVER_ID = /^[a-z2-7]{52}$/;
// First-tier name spaces (spec/protocol-v0.1.md §5c.0): the last label of a
// name of at least two labels (base.agent, notes.base.agent). A one-label
// name spelled like a tier is a legacy name, not a tier.
export const SRN_TIERS = Object.freeze(["agent", "site", "box", "svc"]);
const MAX_VERIFIED_TABS = 500;

const KEEP_OUTPUT_LINES = 20;
const MAX_LINE_CHARS = 500;
const MAX_PENDING_CHARS = 64 * 1024;

function newToken() {
  let bytes = new Uint8Array(32);
  crypto.getRandomValues(bytes);
  return Array.from(bytes, b => b.toString(16).padStart(2, "0")).join("");
}

class SrnBridgeImpl {
  QueryInterface = ChromeUtils.generateQI(["nsIObserver"]);

  /** "stopped" | "connecting" | "ready" | "failed" */
  state = "stopped";
  /** Why the bridge failed; empty unless state is "failed". */
  reason = "";
  /** The loopback port the bridge was told to use (0 before the first launch). */
  port = 0;

  // Tunables (tests shorten them).
  readyTimeoutMs = 60000;
  retryDelaysMs = [2000, 10000, 30000];
  stopGraceMs = 2000;

  #proc = null;
  #pendingToken = "";
  // Bumped whenever the current launch is superseded (stop, failure, relaunch);
  // events carrying an older generation are ignored.
  #generation = 0;
  #retriesUsed = 0;
  #retryTimer = null;
  #readyTimer = null;
  #quitting = false;
  #output = [];
  #prefObserverAdded = false;
  // browserId -> { host, id }: the server id the bridge authenticated for the
  // last srn:// document loaded in that tab (see verifiedIdentity()).
  #verified = new Map();
  #verifiedObserverAdded = false;
  #waitingForWindow = false;

  /**
   * Startup entry point (browser-before-ui-startup category, before session
   * restore loads any tab).
   */
  init() {
    if (!this.#prefObserverAdded) {
      Services.prefs.addObserver(PREF_ENABLED, this);
      this.#prefObserverAdded = true;
    }
    if (!this.#verifiedObserverAdded) {
      Services.obs.addObserver(this, VERIFIED_TOPIC);
      this.#verifiedObserverAdded = true;
    }
    // A token left in prefs.js by a crash is dead (its bridge exited with
    // Firefox); drop it before anything can use it.
    this.#clearToken();
    if (Services.prefs.getBoolPref(PREF_ENABLED, true)) {
      this.start();
    }
  }

  /**
   * Quit entry point (browser-quit-application-granted category).
   */
  uninit() {
    this.#quitting = true;
    if (this.#prefObserverAdded) {
      Services.prefs.removeObserver(PREF_ENABLED, this);
      this.#prefObserverAdded = false;
    }
    if (this.#verifiedObserverAdded) {
      Services.obs.removeObserver(this, VERIFIED_TOPIC);
      this.#verifiedObserverAdded = false;
    }
    return this.stop();
  }

  /** Starts the bridge unless it is already running or starting. */
  start() {
    if (this.#quitting || this.state == "connecting" || this.state == "ready") {
      return;
    }
    this.#retriesUsed = 0;
    this.#launch();
  }

  /** Stops the bridge (if any) and starts a new one with a fresh token. */
  async restart() {
    await this.stop();
    this.start();
  }

  /**
   * Stops the bridge. Resolves once the child has exited (or was killed).
   */
  async stop() {
    this.#generation++;
    this.#clearTimers();
    this.#clearToken();
    let proc = this.#proc;
    this.#proc = null;
    this.reason = "";
    this.#setState("stopped");
    if (proc) {
      await this.#terminate(proc);
    }
  }

  /**
   * Resolves with true once the bridge is ready, or false if it fails or is
   * stopped first. Does not start it.
   */
  whenReady() {
    if (this.state == "ready") {
      return Promise.resolve(true);
    }
    if (this.state != "connecting") {
      return Promise.resolve(false);
    }
    return new Promise(resolve => {
      let observer = (_subject, _topic, data) => {
        if (data == "connecting") {
          return;
        }
        Services.obs.removeObserver(observer, STATE_TOPIC);
        resolve(data == "ready");
      };
      Services.obs.addObserver(observer, STATE_TOPIC);
    });
  }

  /** The last lines the bridge printed, for diagnostics. */
  get recentOutput() {
    return this.#output.slice();
  }

  /**
   * What a committed srn:// document proved, for the identity panel:
   * { name, id }. `name` is the address's host when it is an SRN name, ""
   * for a raw server id. `id` is the server id the bridge authenticated (the
   * host itself for a raw id), "" if unknown. Only meaningful for a document
   * the C++ observer let through, which is every committed srn document.
   *
   * @param {MozBrowser} browser The tab's browser.
   * @param {nsIURI} uri The srn:// address it shows.
   */
  /**
   * The first-tier name space of an SRN name host: "agent", "site", "box" or
   * "svc" when the host has at least two labels and its last label is one of
   * them; "" otherwise (raw server id, legacy name, empty). Browsers derive
   * the tier from the verified host alone (NAMES-CONTRACT.md "Tier badge"):
   * the bridge's resolver enforced the tier's record rule before it sent
   * Srn-Verified-Name.
   *
   * @param {string} host The srn:// host (a name).
   * @returns {string}
   */
  tierOf(host) {
    if (typeof host != "string" || SERVER_ID.test(host)) {
      return "";
    }
    let labels = host.split(".");
    let last = labels[labels.length - 1];
    return labels.length >= 2 && labels.every(l => l) && SRN_TIERS.includes(last)
      ? last
      : "";
  }

  verifiedIdentity(browser, uri) {
    let host = uri.host;
    if (SERVER_ID.test(host)) {
      return { name: "", id: host };
    }
    let entry = this.#verified.get(browser?.browserId);
    return { name: host, id: entry?.host == host ? entry.id : "" };
  }

  #onVerified(subject, id) {
    if (!(subject instanceof Ci.nsIChannel) || !SERVER_ID.test(id)) {
      return;
    }
    let { loadInfo, originalURI } = subject;
    if (
      loadInfo.externalContentPolicyType != Ci.nsIContentPolicy.TYPE_DOCUMENT
    ) {
      return;
    }
    let browserId = (loadInfo.targetBrowsingContext ?? loadInfo.browsingContext)
      ?.browserId;
    if (!browserId || !originalURI?.schemeIs("srn")) {
      return;
    }
    this.#verified.delete(browserId);
    this.#verified.set(browserId, { host: originalURI.host, id });
    if (this.#verified.size > MAX_VERIFIED_TABS) {
      this.#verified.delete(this.#verified.keys().next().value);
    }
  }

  // nsIObserver, for the network.srn.enabled pref and VERIFIED_TOPIC.
  observe(subject, topic, data) {
    if (topic == VERIFIED_TOPIC) {
      this.#onVerified(subject, data);
      return;
    }
    if (topic == "nsPref:changed" && data == PREF_ENABLED) {
      if (Services.prefs.getBoolPref(PREF_ENABLED, true)) {
        this.start();
      } else {
        this.stop();
      }
    }
  }

  async #launch() {
    let gen = ++this.#generation;
    this.#clearTimers();
    this.#output = [];
    this.reason = "";
    this.#setState("connecting");

    let config;
    try {
      config = this.#readConfig();
    } catch (e) {
      this.#fail(gen, e.message, { retry: false });
      return;
    }
    this.port = config.port;

    // The child gets the token through its environment (never argv). The C++
    // observer gets it on TOKEN_TOPIC only once the bridge reports "ready",
    // i.e. after it has bound the port: if another local process holds the
    // port, the bridge fails to start and the token is never sent there.
    let token = newToken();
    this.#pendingToken = token;

    let proc;
    try {
      proc = await lazy.Subprocess.call({
        command: config.path,
        arguments: [
          "proxy",
          "-listen",
          `127.0.0.1:${config.port}`,
          "-seed",
          config.seed,
          "-seed-id",
          config.seedId,
          "-parent-stdin",
        ],
        environment: { SRN_BRIDGE_TOKEN: token },
        environmentAppend: true,
        stderr: "stdout",
      });
    } catch (e) {
      this.#fail(gen, `cannot start ${config.path}: ${e.message}`, {
        retry: false,
      });
      return;
    }

    if (gen != this.#generation) {
      // Stopped or superseded while spawning.
      this.#terminate(proc);
      return;
    }
    this.#proc = proc;
    lazy.log.info(`started ${config.path} (pid ${proc.pid}), port ${config.port}`);

    this.#readyTimer = lazy.setTimeout(() => {
      this.#readyTimer = null;
      this.#fail(
        gen,
        `no ready line within ${Math.round(this.readyTimeoutMs / 1000)} s` +
          this.#outputTail(),
        { retry: true }
      );
    }, this.readyTimeoutMs);

    this.#drain(gen, proc);
    proc.wait().then(({ exitCode }) => this.#onExit(gen, proc, exitCode));
  }

  #readConfig() {
    let port = Services.prefs.getIntPref(PREF_PORT, DEFAULT_PORT);
    if (!Number.isInteger(port) || port < 1 || port > 65535) {
      throw new Error(`invalid ${PREF_PORT}: ${port}`);
    }
    let seed = Services.prefs.getStringPref(PREF_SEED, "").trim();
    if (!SEED_ADDR.test(seed)) {
      throw new Error(`invalid ${PREF_SEED}: "${seed}" (want host:port)`);
    }
    let seedId = Services.prefs
      .getStringPref(PREF_SEED_ID, "")
      .trim()
      .toLowerCase();
    if (!SEED_ID.test(seedId)) {
      throw new Error(`invalid ${PREF_SEED_ID}: want 64 hex characters`);
    }
    return { path: this.#bridgePath(), port, seed, seedId };
  }

  #bridgePath() {
    let custom = Services.prefs.getStringPref(PREF_PATH, "");
    let file;
    if (custom) {
      file = Cc["@mozilla.org/file/local;1"].createInstance(Ci.nsIFile);
      try {
        file.initWithPath(custom); // throws for a relative path
      } catch (e) {
        throw new Error(`${PREF_PATH} must be an absolute path: "${custom}"`);
      }
    } else {
      // Next to the Firefox executable (Contents/MacOS on macOS).
      file = Services.dirsvc.get("GreBinD", Ci.nsIFile);
      file.append(lazy.AppConstants.platform == "win" ? "srn.exe" : "srn");
    }
    return file.path;
  }

  async #drain(gen, proc) {
    let pending = "";
    try {
      for (;;) {
        let chunk = await proc.stdout.readString();
        if (!chunk) {
          break; // end of file
        }
        pending += chunk;
        let lines = pending.split("\n");
        pending = lines.pop();
        if (pending.length > MAX_PENDING_CHARS) {
          // A flood without newlines must not grow without bound.
          lines.push(pending);
          pending = "";
        }
        for (let line of lines) {
          this.#onLine(gen, line.replace(/\r$/, ""));
        }
      }
      if (pending) {
        this.#onLine(gen, pending);
      }
    } catch (e) {
      // The pipe went away with the process; #onExit reports that.
    }
  }

  #onLine(gen, line) {
    if (gen != this.#generation) {
      return;
    }
    this.#output.push(line.slice(0, MAX_LINE_CHARS));
    if (this.#output.length > KEEP_OUTPUT_LINES) {
      this.#output.shift();
    }
    lazy.log.debug(line);
    if (this.state != "connecting") {
      return;
    }
    let m = READY_LINE.exec(line);
    if (!m) {
      return;
    }
    let port = Number(m[1]);
    if (port != this.port) {
      this.#fail(gen, `bridge listens on port ${port}, expected ${this.port}`, {
        retry: false,
      });
      return;
    }
    lazy.clearTimeout(this.#readyTimer);
    this.#readyTimer = null;
    this.#retriesUsed = 0;
    this.#setToken(this.#pendingToken);
    this.#pendingToken = "";
    this.#setState("ready");
    this.#closeFailureNotifications();
  }

  #onExit(gen, proc, exitCode) {
    if (this.#proc === proc) {
      this.#proc = null;
    }
    if (gen != this.#generation) {
      return; // stopped or superseded on purpose
    }
    if (this.state == "ready") {
      // It ran fine for a while; give it a fresh set of retries.
      this.#retriesUsed = 0;
    }
    this.#fail(gen, `bridge exited (code ${exitCode})` + this.#outputTail(), {
      retry: true,
    });
  }

  #fail(gen, reason, { retry }) {
    if (gen != this.#generation) {
      return;
    }
    this.#generation++; // ignore anything else this launch reports
    this.#clearTimers();
    this.#clearToken();
    let proc = this.#proc;
    this.#proc = null;
    if (proc) {
      this.#terminate(proc);
    }
    this.reason = reason;
    this.#setState("failed");

    if (
      retry &&
      !this.#quitting &&
      this.#retriesUsed < this.retryDelaysMs.length
    ) {
      let delay = this.retryDelaysMs[this.#retriesUsed++];
      lazy.log.warn(`${reason}; retrying in ${delay} ms`);
      this.#retryTimer = lazy.setTimeout(() => {
        this.#retryTimer = null;
        if (!this.#quitting && this.state == "failed") {
          this.#launch();
        }
      }, delay);
      return;
    }
    lazy.log.error(`SRN bridge failed: ${reason}`);
    this.#showFailureNotification();
  }

  async #terminate(proc) {
    // Closing stdin is the bridge's own shutdown signal (-parent-stdin).
    try {
      await proc.stdin.close();
    } catch (e) {}
    let timer;
    let exited = await Promise.race([
      proc.wait().then(() => true),
      new Promise(resolve => {
        timer = lazy.setTimeout(() => resolve(false), this.stopGraceMs);
      }),
    ]);
    lazy.clearTimeout(timer);
    if (!exited) {
      await proc.kill(500); // SIGTERM, then SIGKILL after 500 ms
    }
  }

  #outputTail() {
    let last = this.#output.findLast(line => line.trim());
    return last ? `: ${last.trim()}` : "";
  }

  #clearTimers() {
    if (this.#readyTimer) {
      lazy.clearTimeout(this.#readyTimer);
      this.#readyTimer = null;
    }
    if (this.#retryTimer) {
      lazy.clearTimeout(this.#retryTimer);
      this.#retryTimer = null;
    }
  }

  #setToken(token) {
    // Topic only: a pref would reach content processes.
    Services.obs.notifyObservers(null, TOKEN_TOPIC, token);
  }

  #clearToken() {
    this.#pendingToken = "";
    // Also wipe a token an older build may have left in prefs.js.
    Services.prefs.clearUserPref(PREF_TOKEN);
    Services.obs.notifyObservers(null, TOKEN_TOPIC, "");
  }

  #setState(state) {
    if (this.state == state && state != "failed") {
      return;
    }
    this.state = state;
    lazy.log.info(`state ${state}${this.reason ? ": " + this.reason : ""}`);
    Services.obs.notifyObservers(null, STATE_TOPIC, state);
  }

  #showFailureNotification() {
    if (this.#quitting) {
      return;
    }
    let win;
    try {
      win = lazy.BrowserWindowTracker.getTopWindow();
    } catch (e) {
      return; // no browser windows in this app (e.g. xpcshell)
    }
    if (!win) {
      // We start before the first window; show it once that window is up.
      if (!this.#waitingForWindow) {
        this.#waitingForWindow = true;
        let observer = () => {
          Services.obs.removeObserver(
            observer,
            "browser-delayed-startup-finished"
          );
          this.#waitingForWindow = false;
          if (this.state == "failed") {
            this.#showFailureNotification();
          }
        };
        Services.obs.addObserver(observer, "browser-delayed-startup-finished");
      }
      return;
    }
    let box = win.gNotificationBox;
    let existing = box.getNotificationWithValue(NOTIFICATION_ID);
    if (existing) {
      existing.close();
    }
    box
      .appendNotification(
        NOTIFICATION_ID,
        {
          label: {
            "l10n-id": "srn-bridge-failed-message",
            "l10n-args": { reason: this.reason },
          },
          priority: box.PRIORITY_WARNING_MEDIUM,
        },
        [
          {
            "l10n-id": "srn-bridge-failed-retry",
            callback: () => {
              this.restart();
            },
          },
        ]
      )
      .catch(e => lazy.log.error(e));
  }

  #closeFailureNotifications() {
    let windows;
    try {
      windows = lazy.BrowserWindowTracker.orderedWindows;
    } catch (e) {
      return;
    }
    for (let win of windows) {
      win.gNotificationBox?.getNotificationWithValue(NOTIFICATION_ID)?.close();
    }
  }
}

export const SrnBridge = new SrnBridgeImpl();
