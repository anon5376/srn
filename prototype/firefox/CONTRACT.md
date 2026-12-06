# srn:// in Firefox: interface contract

Goal: a local fork of Firefox (branch `srn` of `$SRN_FIREFOX`, base commit `3b9fb2f9da`, mozilla-central) where `srn://<52-char base32 id>/path` is a built-in URL scheme. Pages load over SRN/0.1 (post-quantum, no TLS). Each srn site is its own origin, `srn://<id>`.

The SRN protocol itself stays in the Go binary `srn` (from `prototype/`). Firefox talks to it over loopback:

```
srn proxy -listen 127.0.0.1:<port> -seed <addr> -seed-id <hex> -parent-stdin
   env SRN_BRIDGE_TOKEN=<random hex>
   stdout first line: "SRN browser bridge on http://127.0.0.1:<port> ..."
   request:  GET /<host id>/<path?query> HTTP/1.1  with header  Srn-Bridge-Token: <token>
   response: the site's response, plus  Srn-Verified-Peer: <host id>  and  Srn-Bridge-Session: <hex>
             (added only after the handshake pinned to <host id> succeeded; copies sent by the site are removed)
   errors:   403 (bad token), 502 text/plain (no DHT endpoint / handshake failed), no Srn-Verified-Peer
   exits when its stdin closes
```

The bridge source is `prototype/internal/web/web.go` (`Proxy`). `prototype/browser/SRNBrowser.swift` is a working reference client (WebKit) for the same contract.

## Where files go

Code agents do not edit the Firefox tree, because a base build runs there. They write:
- new Gecko files under `prototype/firefox/tree/<path in gecko>` (mirror paths, e.g. `prototype/firefox/tree/netwerk/protocol/srn/nsSrnProtocolHandler.cpp`);
- edits to existing Gecko files as unified diffs in `prototype/firefox/patches/<NN>-<name>.patch`, `-p1` against `3b9fb2f9da`, each passing `git -C $SRN_FIREFOX apply --check`. Make them from copies, never by editing the tree.

`prototype/firefox/apply.sh` (build agent) copies `tree/` over the checkout and applies `patches/` in order.

## Prefs (names are fixed)

| pref | kind | default | who |
|---|---|---|---|
| `network.srn.enabled` | static (StaticPrefList.yaml), bool, mirror always | true | C++ |
| `network.srn.bridge.port` | static (StaticPrefList.yaml), uint32, mirror always | 47180 | C++ declares; JS reads |
| ~~`network.srn.bridge.token`~~ | not a pref (decided after review: prefs reach content processes) | — | JS publishes the token on the parent-only observer topic `srn-bridge-token`, and only after the bridge reports ready (port bound, so a squatter on the port never gets it); "" clears it |
| `network.srn.bridge.path` | string | "" (= `srn` next to the Firefox executable, `GreBinD`) | JS |
| `network.srn.seed` | string | `129.203.158.81:47100` | JS |
| `network.srn.seed-id` | string | `fce1fd0089c849b38ea5f51b6c3df5d84e37b77eb16bb35294928fe8d678cc7b` | JS |

The port is fixed, not random, so content processes know it without reading a runtime pref (dynamic prefs may be sanitized in web content processes). The token never leaves the parent process.

## C++ part (netwerk/protocol/srn): owner = C++ agent

1. `nsSrnProtocolHandler` registered statically in a `components.conf` with `protocol_config` (scheme `srn`, default port -1). Flags must make srn a loadable, linkable, potentially trustworthy (secure-context) scheme with normal relative-URL resolution and per-host origins. Justify each flag in a comment.
2. `NewChannel(uri, loadInfo)`: validate host (52 chars, base32 lowercase a-z2-7); build `http://127.0.0.1:<port>/<host><path?query>`; create an HTTP channel with the same loadInfo; `SetOriginalURI(srnURI)`; `loadInfo->SetResultPrincipalURI(srnURI)` so the document URL and the origin are srn://; LOAD_ANONYMOUS (no cookies or auth: all sites share the loopback host, so cookies would cross sites); redirection limit 0 (a site redirect must not escape to plain http). This runs in content processes too.
3. Parent-process observer (`http-on-modify-request` / `http-on-examine-response`, or the closest current equivalent): for HTTP channels whose originalURI scheme is `srn` and whose URI is the bridge's 127.0.0.1:port, add `Srn-Bridge-Token`; on response, cancel the channel unless `Srn-Verified-Peer` equals the srn host (case-insensitive). Never add the token to any other channel: an https page fetching 127.0.0.1:47180 must get 403.
4. Static prefs in `modules/libpref/init/StaticPrefList.yaml` (patch), `DIRS += ['srn']` in `netwerk/protocol/moz.build` (patch).
5. A small xpcshell test under `netwerk/test/unit/` (new file + `xpcshell.toml` patch) that checks the URI parses with the right host and origin and that `newChannel` produces a channel whose URI is the loopback bridge URL and whose originalURI is the srn URI.

## JS part: owner = JS agent

1. `browser/components/srn/SrnBridge.sys.mjs`: starts the bridge at browser startup with `Subprocess.sys.mjs`, generates a 32-byte token (`crypto.getRandomValues`), sets `network.srn.bridge.token` before launch, waits for the stdout line, tracks state `connecting | ready | failed(reason)` and notifies `srn-bridge-state` through `Services.obs`. Stops it at quit. Starts lazily if startup registration is impractical, but before the first srn:// load.
2. Startup hook: the least invasive standard mechanism (a `components.conf` category entry, or one line in `BrowserGlue.sys.mjs`).
3. Site identity: an srn:// page shows a secure lock and, in the identity popup, "Connection is post-quantum (SRN/0.1: ML-KEM-1024, ML-DSA-65, AES-256-GCM). The server proved it holds the key named in the address. No certificate authority involved." plus the server id. A loaded srn document is always verified (the C++ observer cancels unverified responses). Strings in Fluent (`.ftl`), not hard-coded.
4. URL bar: typing `srn://<id>/` or pasting it navigates rather than searches; check `URIFixup` and the urlbar providers.
5. Default prefs (`browser/app/profile/firefox.js` patch) for the JS-owned prefs above.
6. `moz.build` / `jar.mn` wiring so the new files are packaged (patches).

## Build part: owner = build agent

`./mach bootstrap` (desktop Firefox, full build, not artifact: the C++ part needs it), `mozconfig` with at most 2 jobs (`MOZ_PARALLEL_BUILD=2`, `CARGO_BUILD_JOBS=2`), objdir `obj-srn`, a base build of the unmodified tree, then `prototype/firefox/apply.sh` and `prototype/firefox/build.sh` (apply, build, copy the Go `srn` binary next to the Firefox executable in the built app). Mac rule: heavy work only at load ≤ 10; pause if load stays above.
