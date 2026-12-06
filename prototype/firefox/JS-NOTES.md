# srn:// in Firefox: JS part

Scope: the browser side of `CONTRACT.md`, the "JS part". It covers the bridge supervisor, the startup and quit hooks, the site identity UI, the Fluent strings and the default prefs. The protocol handler and response verification are C++ (`netwerk/protocol/srn`, patches 10–16).

Nothing here has run inside Firefox yet, because the base build was still going. What has run:

- every patch passes `git apply --check` against `3b9fb2f9da`;
- `apply.sh --dry-run` accepts the whole stack (patches 10–23 plus `tree/`);
- the real `SrnBridge.sys.mjs` and the real xpcshell test file pass under Node, with Gecko's globals and `Subprocess` shimmed.

## Files

| file | what |
|---|---|
| `tree/browser/components/srn/SrnBridge.sys.mjs` | bridge supervisor (`moz-src:///browser/components/srn/SrnBridge.sys.mjs`) |
| `tree/browser/components/srn/moz.build` | `MOZ_SRC_FILES`, xpcshell manifest |
| `tree/browser/components/srn/test/unit/{xpcshell.toml,test_SrnBridge.js}` | xpcshell test with a fake bridge (`/bin/sh`), mac and linux |
| `tree/browser/locales/en-US/browser/srn.ftl` | all user-visible strings (packaged by the `%browser/**/*.ftl` glob in `browser/locales/jar.mn`) |
| `patches/20-srn-browser-component.patch` | `DIRS += ["srn"]`; two category lines in `BrowserComponents.manifest` |
| `patches/21-srn-default-prefs.patch` | `firefox.js`: `network.srn.bridge.path`, `network.srn.seed`, `network.srn.seed-id` |
| `patches/22-srn-identity-js.patch` | `browser-siteIdentity.js` (legacy identity panel) and `browser-trustPanel.js` (trust panel, on by default in this tree) |
| `patches/23-srn-identity-markup.patch` | `identityPanel.inc.xhtml`, `securityInformation.inc.xhtml`, `controlcenter/panel.css`, and the `srn.ftl` link in `browser.xhtml` |

No `components.conf` is needed. `SrnBridge` is a plain module that the category manager calls, and there is no XPCOM component.

## Startup and quit

`BrowserComponents.manifest` gets two lines:

```
category browser-before-ui-startup        moz-src:///browser/components/srn/SrnBridge.sys.mjs SrnBridge.init
category browser-quit-application-granted moz-src:///browser/components/srn/SrnBridge.sys.mjs SrnBridge.uninit
```

`browser-before-ui-startup` runs from `BrowserGlue._beforeUIStartup`, before the first window opens and before session restore loads tabs. This is the standard place for this kind of hook, and `BrowserGlue.sys.mjs` itself is not touched. `init()` returns at once, because the launch is async.

## How the bridge is found and launched

- Binary: `network.srn.bridge.path` if it is set (it must be an absolute path). Otherwise `srn` (`srn.exe` on Windows) in `GreBinD`, which is the directory of the Firefox executable (`Firefox.app/Contents/MacOS` on macOS). `build.sh` copies it there.
- Command: `srn proxy -listen 127.0.0.1:<network.srn.bridge.port> -seed <network.srn.seed> -seed-id <network.srn.seed-id> -parent-stdin`, launched with `Subprocess.call`, `environmentAppend: true` and `stderr: "stdout"`.
- Prefs are validated before launch: port 1–65535, seed `host:port` or `[v6]:port`, seed id 64 hex characters. A bad value fails with a reason naming the pref, and nothing is launched. The validation also stops a pref value from posing as a flag to the bridge.
- Token: 32 bytes from `crypto.getRandomValues`, hex encoded, fresh on every launch. It is handed over three ways before the launch:
  - the child gets it only as `SRN_BRIDGE_TOKEN` in its environment, never in argv (the test checks this);
  - `network.srn.bridge.token` is set as a user value;
  - it is published on the `srn-bridge-token` observer topic, which the C++ observer prefers once it has seen it.

  Pref and topic are always updated together, and both are cleared when no bridge is running.

## Supervision

States are `stopped`, `connecting`, `ready` and `failed`. `SrnBridge.reason` holds the failure reason. Every change is notified on the `srn-bridge-state` topic, with the state name as data.

- **Ready.** The first stdout line matching `^SRN browser bridge on http://127.0.0.1:<port>` sets the state to ready. If the line names a different port, the launch fails.
- **Draining.** Merged stdout and stderr are read in a loop until EOF, for the child's whole life. Gecko's `InputPipe` buffers only 32 KiB and then stops reading, so without this loop the child would block on write. Only the last 20 lines are kept (each capped at 500 characters), for failure reasons. They are logged only at debug level, because they may contain visited server ids.
- **Ready timeout.** If no ready line arrives within 60 s, the launch fails. Startup does key generation, an id proof-of-work and a dial to the seed, so it can be slow.
- **Retries.** An exit or a timeout is retried after 2 s, 10 s and 30 s. A bridge that was ready gets a fresh set of retries. Errors that a retry cannot fix are not retried: a missing binary, bad prefs, a wrong port.
- **Visible failure.** When the retries are used up, `console.error` gets the reason, and a notification bar ("The SRN bridge failed, so srn:// sites cannot load: …") appears with a Retry button. If no window exists yet, the bar waits for the first one. It closes when the bridge becomes ready. On an srn address that did not load, the identity panel's security view also says why: still starting, failed (with the reason), turned off, or bridge up but the server unreachable or unverified.
- **Stop and quit.** Stopping closes the child's stdin (its own `-parent-stdin` exit signal), waits 2 s, then sends SIGTERM and SIGKILL 500 ms later. It also clears the token. If Firefox crashes, the OS closes the pipe and the child exits. A token left in prefs.js by a crash is cleared in `init()`.
- `network.srn.enabled` is observed: turning it off stops the bridge, turning it on starts it.
- API: `SrnBridge.start()`, `stop()`, `restart()`, `whenReady()` (resolves `false` on the first failure, even if a retry follows), `state`, `reason`, `port`, `recentOutput`.

## Why the token pref has no default (a deviation from the contract table)

The contract table lists `network.srn.bridge.token` with default `""`. I did not declare it in `firefox.js`, on purpose. libpref (`Pref::ToDomPref`, `ShouldSanitizePreference`) always sends **default** values to content processes. For sanitized prefs it withholds only the **user** value, and an undeclared string pref counts as dynamically named and is sanitized for web content processes.

- A default in `firefox.js`, or a token stored on the default branch, would ship the token to every content process.
- Patch 15 from the C++ agent adds the pref to `sRestrictFromWebContentProcesses`. That also withholds only user values, so the no-default rule is still needed.

Reading the pref with a fallback of `""` behaves exactly like the table says. The test asserts `!prefHasDefaultValue("network.srn.bridge.token")`.

Note that user values do reach non-web content processes (extension, privileged-about, file). They are privileged, but the contract line "the token never leaves the parent process" is not strictly true with a pref. The topic path never leaves the parent, so dropping the pref in favour of the topic alone would make it strictly true. That is the C++ agent's and the lead's call.

## Identity UI

A tab counts as **srn-verified** when the exposable URI is `srn://<host>/…` with a host, the selected browser's `documentURI` scheme is `srn`, and no mixed content was loaded and the state is not broken. The argument rests on the C++ observer cancelling every bridge response whose `Srn-Verified-Peer` does not equal the host. A committed srn document therefore passed that check, and a failed load commits `about:neterror` instead.

For a verified srn tab:

- **Legacy identity panel.** The identity box gets `verifiedDomain`, the secure lock. The connection is reported as `"secure"`, so the existing secure styling, labels and enabled subview apply unchanged. The main view adds "Connection is post-quantum (SRN/0.1)."
- **Trust panel.** `#isSecurePage()` is true, so the address bar shows the secure trust icon. The connection is `"secure"`, and the header label reads "Post-quantum connection".
- **Security subview, shared by both panels.** It shows the contract text ("Connection is post-quantum (SRN/0.1: ML-KEM-1024, ML-DSA-65, AES-256-GCM). The server proved it holds the key named in the address. No certificate authority involved."), then "Server id" and the 52-character host in monospace. The CA "Verified by" block is hidden, because no certificate exists.
- **How it is switched.** A boolean `srn` attribute and a `srnbridge` attribute go on the popups, read through new `[when-srn]` and `[when-srnbridge]` selectors in `panel.css`. The included markup uses classes, not ids, because `securityInformation.inc.xhtml` is included in both panel templates.
- **srn-mixed.** An srn document that also loaded anything from outside SRN (patch 19 reports it with the loaded-mixed-content flags) is not srn-verified. It shows the warning icon instead of the mark: trust icon classes `srn-mixed warning`, without `insecure`, so there is no "Not secure" label; the legacy box gets class `srnMixed`. The connection state is `"srn-mixed"`, and the popups get an `srnmixed` attribute. The header reads "Not all of this page came over SRN", and the security view explains it (`srn-identity-mixed-description`). Firefox's mixed-content text (`mixedcontent`) is suppressed on srn pages, because it talks about insecure parts of https pages. Plain `http://` and `ws://` from an srn page are blocked (patches 19 and 26), and a blocked load leaves the mark in place: nothing from outside SRN loaded.
- No tooltip is set for srn: the existing one names a CA.

## URL bar

No patch. `URIFixup.getFixupURIInfo` treats a scheme as loadable when `Services.io.getProtocolHandler(scheme)` is not the default handler. With the C++ handler registered statically, typed or pasted `srn://<id>/` becomes a URL and is not searched. `UrlbarProviderHeuristicFallback` then makes a URL result, because it only requires a host for http, https, ftp and chrome. This depends on the handler being registered in the parent before the first query, which a static `components.conf` gives.

## Known limits

1. **Port squatting.** Another local process that holds 127.0.0.1:47180 first makes our bridge fail, but the C++ observer would still send the token there during the connecting window. Such a process can also forge `Srn-Verified-Peer`, with or without the token. The token protects the bridge from web pages; it does not protect the browser from a local process. Two partial fixes:
   - JS could publish the token only at `ready` instead of before launch. The task brief requires "before launch", so I kept that.
   - The bridge could return an HMAC under the token in each response, which C++ would check. That is a protocol change.
2. **Early tabs.** Restored srn:// tabs, or an srn URL given on the command line, that load before `ready` get "connection refused" and need a reload. Nothing auto-reloads them.
3. ~~Third-party https subresources on an srn page still show the PQ lock.~~ Fixed: they give the srn-mixed state (patch 19 and "srn-mixed" above).
4. Changing the seed prefs needs `SrnBridge.restart()` or a browser restart. Only `network.srn.enabled` is observed.
5. Only one Firefox instance per machine can run the bridge on the fixed port. A second instance fails with "address already in use" and shows the bar.
6. `network.srn.bridge.path` lets anyone who can write prefs.js choose a binary that Firefox runs. That is the same trust as the profile directory itself.

## How to test once built

1. `./mach xpcshell-test browser/components/srn/test/unit/` covers: state transitions; a 64-hex token equal in pref, topic and the child's environment and absent from argv; output drained (the fake writes 1 MiB after the ready line); stop through stdin close; a fresh token per launch; exit-before-ready, retries, ready timeout, wrong port, missing binary and bad prefs each failing with a reason; the token cleared after every failure.
2. In the built app, with `srn` copied next to the executable:
   - Browser Console: `ChromeUtils.importESModule("moz-src:///browser/components/srn/SrnBridge.sys.mjs").SrnBridge.state` should be `"ready"` within seconds.
   - `ps -o args= -p <pid>` should show no token.
   - Type one of the three public-VM `srn://<id>/` addresses into the URL bar. It should load, not search; show the lock; and the panel's security view should show the PQ text and the server id.
3. Failure: set `network.srn.bridge.path` to `/nonexistent` and call `SrnBridge.restart()`. The notification bar should appear. An srn tab's security view should then say "The SRN bridge is not running … Reason: cannot start …".
4. Quit: after quitting, `pgrep -f "srn proxy"` should be empty, and `network.srn.bridge.token` should be absent from `prefs.js`.

