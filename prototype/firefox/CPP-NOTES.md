# srn:// in Firefox: C++ part

This covers the protocol handler, the parent-process bridge observer, the static prefs, and the edits to Gecko they need. It follows `CONTRACT.md`. The places where it goes past the contract (patches 13 to 16, the observer topic) are marked, with the reasons.

Status: built and tested since 2026-12-06 (BUILD-NOTES.md, "Integration result" and later sections). Before the first build: the handler (`nsSrnProtocolHandler.cpp`) and the patched `nsHttpChannel.cpp` were checked with `clang++ -fsyntax-only` against the base build's generated headers (`obj-srn/dist/include`), using the flags from `mach compileflags` and Gecko's warning set (`-Wall` and others), plus a shim for the two new `StaticPrefs` getters. Both compile with no warnings. A negative control (a broken call in the patched file) fails as it should. Every patch passes `git apply --check` on `3b9fb2f9da`. clang-format with Gecko's config reports nothing. The xpcshell test has not run.

## Files

New files (`tree/`, copied over the checkout):

| path | what |
|---|---|
| `netwerk/protocol/srn/nsSrnProtocolHandler.h/.cpp` | `nsSrnProtocolHandler` (all processes) and `SrnBridgeObserver` (parent only) |
| `netwerk/protocol/srn/components.conf` | static registration: `protocol_config` for `srn`, plus the observer as a `profile-after-change` category service, `MAIN_PROCESS_ONLY` |
| `netwerk/protocol/srn/moz.build` | `UNIFIED_SOURCES`, `XPCOM_MANIFESTS`, `FINAL_LIBRARY = "xul"` |
| `netwerk/test/unit/test_srn_protocol.js` | xpcshell test |

Patches (`patches/`, `-p1` against `3b9fb2f9da`, disjoint files):

| patch | file | why |
|---|---|---|
| `10-netwerk-srn-dirs.patch` | `netwerk/protocol/moz.build` | `DIRS += ["srn"]` |
| `11-static-prefs.patch` | `modules/libpref/init/StaticPrefList.yaml` | `network.srn.enabled` (RelaxedAtomicBool, true) and `network.srn.bridge.port` (RelaxedAtomicUint32, 47180). Both use `mirror: always`. They are atomic because `NewChannel` may run off the main thread. |
| `12-xpcshell-test.patch` | `netwerk/test/unit/xpcshell.toml` | registers the test |
| `13-nsnetutil-srn-standard-url.patch` | `netwerk/base/nsNetUtil.cpp` | srn parses as `nsStandardURL` (see "URI parsing"). Required for per-host origins. |
| `14-quota-srn-origin.patch` | `dom/quota/OriginParser.cpp` | lets QuotaManager parse `srn+++<id>` storage directories on the next startup. Beyond the contract; it can be dropped (see "Storage"). |
| `15-prefs-restrict-srn-token.patch` | `modules/libpref/Preferences.cpp` | keeps `network.srn.bridge.token` out of web content processes. Beyond the contract; it can be dropped, but without it the token leaks (see "Token"). |
| `16-http-lna-srn-bridge.patch` | `netwerk/protocol/http/nsHttpChannel.cpp` | Local Network Access: srn loads must not prompt, and srn pages must not inherit "localhost" trust. Beyond the contract; it can be dropped, but without it srn breaks or opens a LAN hole (see "LNA"). Uses `StaticPrefs::network_srn_bridge_port()`, so it needs patch 11. |
| `17-csm-srn-result-principal.patch` | `dom/security/nsContentSecurityManager.cpp` | `CheckForIncoherentResultPrincipal` blocks an http channel with a non-http result principal. The exemption takes only the shape the handler builds: original URI `srn://<h>`, result principal host `<h>`, URI `http://127.0.0.1:<bridge port>/<h>/…`. If the srn identity, the result principal and the bridge path disagree, the document is still blocked (`NS_ERROR_CONTENT_BLOCKED`). Test: `test_document_result_principal`. |
| `19-mcb-srn-non-srn-loads.patch` | `dom/security/nsMixedContentBlocker.cpp`, `dom/locales/en-US/chrome/security/security.properties` | Mixed content on srn documents (see "Mixed content"): plain `http://` subresources are blocked, as on https pages but with no upgrade and no pref to allow them; the console says the load was blocked on an srn:// page. An allowed non-srn load that goes to the network (https image, script, frame, fetch; http to localhost) sets the loaded-mixed flags, so the identity UI drops the SRN mark (JS-NOTES, "srn-mixed"). |
| `26-websocket-srn-no-ws.patch` | `dom/websocket/WebSocket.cpp` | `ws://` from an srn document (or a worker or frame derived from one) fails like `ws://` from https: `InitializeConnection` returns `NS_ERROR_DOM_SECURITY_ERR`, the page gets error and close events, and the console says it was blocked on an srn:// page. A socket that does open (wss:, or ws: to a loopback host) sets the loaded-mixed-active flag, so the SRN mark goes. |

## URI parsing (why patch 13)

An unknown scheme goes to `DefaultURI` (rust-url) at the end of `NS_NewURI`. That gives correct WHATWG non-special parsing: an opaque host, relative references that resolve. But `ContentPrincipal::GenerateOriginNoSuffixFromURI` (`caps/ContentPrincipal.cpp`) only builds a `scheme://host` origin from an `nsIStandardURL`, and otherwise fails. Every srn page would then get an opaque or null origin, and all srn sites would collapse into one non-origin. So `NS_NewURI` gets an explicit branch, next to `ftp`:

```cpp
if (scheme.EqualsLiteral("srn")) {
  return NewStandardURI(aSpec, aCharset, aBaseURI, -1, aURI);  // URLTYPE_AUTHORITY
}
```

With that branch:
- the host is lower-cased and IDN-normalized by `nsStandardURL` (`NormalizeIDN` runs for every scheme), so `srn://ABC…` and `srn://abc…` are one origin;
- relative references, dot segments, `?q` and `#ref` resolve normally;
- the origin is `srn://<id>` (`principal.origin`, `window.origin`, `URL.origin`, the last via `URI_HAS_WEB_EXPOSED_ORIGIN`);
- the site origin equals the origin, since only http(s) use eTLD+1, so Fission isolates each srn id in its own process when isolation applies;
- IPC serialization is the ordinary `StandardURLParams`, and the parent's re-parse (`network.ipc.reparse_deserialized_uri`) gives the same result.

srn is not a "special" scheme to `nsStandardURL`, so backslashes in the path are kept (http turns them into `/`). `NewBridgeURI` handles that difference (below).

## Protocol flags

Set in `components.conf`, with a comment on each:

- `URI_STD` (0): documentary. An authority-based URL with relative references.
- `URI_LOADABLE_BY_ANYONE`: any page may link to, navigate to or embed srn, as with https. CheckLoadURI, CORS, mixed content and CSP still run, against the srn URI.
- `URI_IS_POTENTIALLY_TRUSTWORTHY`: srn pages are secure contexts. The transport is authenticated and encrypted end to end, the bridge pins the handshake to the host id, and the observer cancels anything unverified. The flag alone does not make `http://` subresources on srn pages mixed content: stock `nsMixedContentBlocker` applies only when the requesting page is https (`parentIsHttps`), and stock `WebSocket` refuses `ws:` only under an https page. An earlier version of these notes said http subresources on srn pages were blocked; they were not, until patches 19 and 26 (see "Mixed content", tested in `tests/test_srn_browser.py`).
- `URI_HAS_WEB_EXPOSED_ORIGIN`: the origin serializes as `srn://<id>`, not `"null"`.
- Not set: `URI_NORELATIVE` and `URI_NOAUTH` (srn has an authority; `URI_NOAUTH` has no effect on parsing in m-c anyway); `URI_IS_LOCAL_RESOURCE`, `URI_IS_UI_RESOURCE` and `URI_DANGEROUS_TO_LOAD` (this is network content from untrusted sites); `URI_INHERITS_SECURITY_CONTEXT` (srn pages have their own origin); `ALLOWS_PROXY*` (the handler never proxies). `default_port` is -1.

Process isolation needs nothing extra: `IsolationBehaviorForURI` gives `WebContent` for an unknown scheme with a content principal.

## NewChannel (all processes)

`srn://<id>/<p>?<q>#<r>` becomes `http://127.0.0.1:<network.srn.bridge.port>/<id>/<p>?<q>`:

1. `NewBridgeURI` refuses the URI unless the scheme is srn, the host is exactly 52 characters of `[a-z2-7]`, there is no port, and there is no user info. It builds the spec from the escaped `pathQueryRef`, minus the ref, and parses it as http. It then requires the parsed bridge URI to be host `127.0.0.1`, the configured port, and a path starting with `/<id>/`. The http parser collapses `..`, `%2e%2e` and backslashes, so without this check `srn://A/a\..\..\B/x` would become a request for server B.
2. `NS_NewChannelInternal(bridgeURI, aLoadInfo)` creates the HTTP channel with the same loadInfo: `nsHttpChannel` in the parent, `HttpChannelChild` in content.
3. `SetOriginalURI(srnURI)` and `loadInfo->SetResultPrincipalURI(srnURI)`. Every security check (`nsContentSecurityManager`, CORS, mixed content), `nsDocShell::OnLoadingSite`, `Document::Reset` and `GetChannelResultPrincipal` use `NS_GetFinalChannelURI`, so the document URL and the principal are srn.
4. Load flags: `LOAD_ANONYMOUS | INHIBIT_CACHING | LOAD_BYPASS_CACHE | LOAD_BYPASS_SERVICE_WORKER`.
5. `SetRedirectionLimit(0)` and `SetAllowAltSvc(false)`.

Callers may overwrite the flags after `NewChannel`: `NS_NewChannelInternal(..., aLoadFlags)` calls `SetLoadFlags`, and so does the docshell. The parent observer therefore re-applies them.

## SrnBridgeObserver (parent only)

Started by the `profile-after-change` category. `NewChannel` in the parent also calls `EnsureRegistered()`, which covers xpcshell (no category startup there) and any srn load before profile-after-change. It observes:

| topic | action |
|---|---|
| `http-on-opening-request` | fires synchronously in `nsHttpChannel::AsyncOpen`, before cookies are added and before the cache opens. Re-applies the flags, `redirectionLimit = 0` and `allowAltSvc = false`. |
| `http-on-modify-request` | re-applies the policy, removes any `Cookie` and `Authorization` headers, cancels if a non-direct proxy was chosen, cancels with `NS_ERROR_CONNECTION_REFUSED` if there is no token, otherwise sets `Srn-Bridge-Token` with merge=false, which replaces any value the page set |
| `http-on-examine-response`, `-cached-response`, `-merged-response` | cancels unless `Srn-Verified-Peer` equals the srn host (case-insensitive, whole value) |
| `srn-bridge-token` | in-memory token handover (see "Token") |
| `xpcom-shutdown` | unregisters |

Matching (`MatchBridgeChannel`): the channel's `originalURI` has scheme srn, and its `URI` equals (ignoring the ref) the bridge URI that `NewBridgeURI` derives from that srn URI with the current port. An https or srn page that fetches `http://127.0.0.1:47180/…` directly has an http original URI, so it never gets the token and the bridge answers 403. A channel moved elsewhere (a redirect, an extension) does not match either. The check runs per channel and is cheap: one `SchemeIs` for non-srn channels.

Cancel codes, for the error page: bridge 502 (no DHT endpoint or handshake failed) gives `NS_ERROR_UNKNOWN_HOST`; 403 (token rejected, so the listener on the port is not our bridge or the token is stale) gives `NS_ERROR_CONNECTION_REFUSED`; anything else unverified gives `NS_ERROR_NET_INADEQUATE_SECURITY`. A cancelled channel delivers no body.

Redirects: with limit 0, a 3xx fails with `NS_ERROR_REDIRECT_LOOP`. `DoNotRender3xxBody` is true for that code, so neither the body nor the target is loaded. Following redirects would be wrong anyway: `Location` resolves against the bridge URL, so even `/x` would leave `/<id>/`.

## Token

The contract has the JS set the ordinary string pref `network.srn.bridge.token` and the C++ read it in the parent. The C++ does that (`Preferences::GetCString`, read per request). Two problems I found in Gecko:

1. **Content processes.** `ShouldSanitizePreference` (`modules/libpref/Preferences.cpp`) strips string prefs from web content processes only if they have no default value. If the JS side ever adds a default for this pref in `firefox.js`, every web content process receives the live token. Even without a default, extension and privileged-about processes always receive it. Patch 15 adds the pref to `sRestrictFromWebContentProcesses`, which covers web content processes whether or not there is a default. **JS agent: do not give `network.srn.bridge.token` a default in firefox.js.**
2. **about:support and prefs.js.** `Troubleshoot.sys.mjs` lists modified `network.*` prefs under "Important Modified Preferences", so the token appears in about:support, which people paste into bug reports. A user pref also gets written to prefs.js. SrnBridge.sys.mjs clears it at startup and quit, which limits but does not remove the exposure.

To fix both without changing the contract, the observer also accepts the token in memory:

```js
Services.obs.notifyObservers(null, "srn-bridge-token", token);   // "" clears
```

Once that topic has been seen, the pref is ignored. Observer notifications never leave the process. I recommend the JS side switch to the topic and stop setting the pref; the C++ needs no change for that. Until it switches, patch 15 is the mitigation.

The bridge drops `Srn-Bridge-Token` before forwarding a request to the site (`internal/web/web.go`, `Proxy.handle`), so sites never see it.

## LNA (patch 16)

Firefox's Local Network Access (`network.lna.blocking` is true by default) checks every request against the address space of the document that made it. Every srn request goes to 127.0.0.1, so there are two problems:

1. An srn iframe or subresource from a public page, or from an srn page, would trip the loopback check. Only top-level navigations are exempt, and the same-origin exemption compares against the bridge URL. The result is prompts or blocked loads.
2. An srn document's own address space comes from its peer address, 127.0.0.1, so it would be "Local". A malicious srn page could then reach LAN devices and localhost services (CUPS, dev servers) with no LNA prompt, which ordinary websites cannot do.

Patch 16 adds `IsSrnBridgeChannel(originalURI, URI)` to `nsHttpChannel.cpp`: original scheme srn, URI `http://127.0.0.1:<bridge port>`. For such a channel:
- `InitTransaction` grants only the loopback permission (`mLocalHostPermission`);
- `UpdateCurrentIpAddressSpace` records the document as `Public`.

srn pages then reach the bridge without prompts, and their requests to localhost and private addresses go through LNA like any website's.

## Storage (patch 14)

At runtime, `IsPrincipalInfoValid` only re-parses the spec with `NS_NewURI`, so IndexedDB, localStorage and the Cache API work for `srn://<id>` once patch 13 is in. At the next startup, though, QuotaManager parses the origin directories on disk with `OriginParser`, which only knows a fixed scheme list. Patch 14 adds `srn`, which has the same scheme+host shape as http. I have not tested what QuotaManager does with an unknown directory without the patch.

## Attacks considered

- **Reading another srn site's data.** Different ids are different origins (patch 13). There are no cookies or HTTP auth (`LOAD_ANONYMOUS`, and the Cookie/Authorization headers are removed in the parent), so responses carry no user credentials. The HTTP cache is not used, so nothing is shared through cache keys on the common loopback URL. Cross-origin reads from srn A to srn B go through ordinary CORS: the CORS checks use the final (srn) URI, so B must opt in with `Access-Control-Allow-Origin: srn://A`. Preflights work, because the preflight channel is created from the final URI, which is srn, so it passes through `NewChannel` and gets the token.
- **Getting the token.** It exists only in the parent: in the pref (sanitized for web content by patch 15) or in memory (the topic). It is added only in the parent, only to channels that pass `MatchBridgeChannel`, and only with a direct connection. A page cannot read its own request headers. The bridge strips the token before forwarding. A page can set its own `Srn-Bridge-Token` header on an srn request, but the parent overwrites it; on a direct bridge request it would be a guess at 256 bits.
- **Redirecting to plain http.** A 3xx is never followed (limit 0, enforced in the parent). Alt-Svc is disabled on bridge channels, so a site cannot re-route later bridge traffic. Navigating away (`location = "http://…"`, links, meta refresh) is a new top-level load, as on any site. It leaves the srn origin and the secure context. `http://` subresources and `ws://` sockets inside srn pages are blocked (patches 19 and 26).
- **Forging the verified header.** The bridge deletes any `Srn-Verified-Peer` or `Srn-Bridge-Session` the site sends, and adds its own only after the handshake pinned to `<id>` succeeded. The observer compares the whole header value with the srn host from the original URI. A site at id X can only produce "X", which is only accepted for srn://X. Path tricks that would address another id are refused before any request is sent.
- **Climbing out of the path prefix.** `NewBridgeURI` re-checks the `/<id>/` prefix after http parsing (test: `test_cannot_escape_host_prefix`).
- **Reaching the LAN from an srn page.** Covered by patch 16.

## Mixed content (patches 19, 26)

srn documents are secure contexts, so plaintext loads from them are blocked as on https pages. The rule is decided by the document that makes the request, not by the top window, the same way Firefox treats an https frame.

| from an srn document | result | identity state of an srn top page |
|---|---|---|
| `srn://` (any id) | loads | SRN mark |
| `data:`, `blob:`, `about:`, `javascript:` and other local schemes | as before | SRN mark |
| `https://` image, script, frame, fetch; `wss://` | loads | srn-mixed (no mark, warning icon) |
| `http://` image or media | blocked; `STATE_BLOCKED_MIXED_DISPLAY_CONTENT`; console "Blocked loading insecure display content … on an srn:// page" | SRN mark (nothing from outside SRN loaded) |
| `http://` script, style, frame, fetch, font, worker, … | blocked; `STATE_BLOCKED_MIXED_ACTIVE_CONTENT`; console "… insecure active content … on an srn:// page" | SRN mark |
| `ws://` | fails (error and close events); console as above | SRN mark |
| `http://`/`ws://` to `localhost`, `127.0.0.0/8`, `[::1]` | loads, as from https (LNA still applies, patch 16) | srn-mixed |
| `http://` with CSP `upgrade-insecure-requests`, or under HTTPS-Only | upgraded to https before it leaves, then loads | srn-mixed |

Tested in `tests/test_srn_browser.py` (fake bridge): srn image, https image, wss, http image, http script, ws, and the srn frames inside an https page below. The other rows (local schemes, loopback, upgrades, http frames) are from reading the code.

Stricter than https pages on purpose: `security.mixed_content.upgrade_display_content` does not upgrade http images on srn pages, and `security.mixed_content.block_display_content` / `block_active_content` set to false do not let them through. Turning plain http into https silently would trade a page that came only over SRN for one that also relies on a CA; blocking keeps the page whole and the mark honest. The blocked flags do not drop the mark (the identity box keeps Firefox's `mixedActiveBlocked` class next to it). Loads made by the browser or an extension, pings, beacons and CSP reports are exempt from the mark as before.

`NoteNonSrnLoadFromSrnDocument` (patch 19) now runs from a scope guard at the end of `ShouldLoad`, only when the decision is ACCEPT, so a blocked load never drops the mark. WebSockets are left out there: `WebSocketImpl::Init` runs the content policy check before upgrade-insecure-requests or HTTPS-Only rewrite `ws:` to `wss:`, and the `ws:` refusal comes later in `InitializeConnection`. So patch 26 reports the socket from `InitializeConnection`, the one place that knows whether and where the socket opens.

Frames:
- **srn frame inside an https page.** The frame load is fine (srn is potentially trustworthy). Inside the frame, plain http is blocked and sets the blocked flags on the https top window, as an https frame would; https content loads and adds nothing, because the mark logic leaves an https top window alone. The https page keeps its lock (`STATE_IS_SECURE`, not broken, no loaded-mixed flags). Before this change an http image inside such a frame loaded with no flag at all, so the https lock stayed on a page with plaintext content in it. WebSocket already refused `ws:` here, because `WebSocketImpl::IsSecure` sees the https ancestor (from the code; this case is not in the test).
- **srn frame inside an http page.** The frame loads as any subframe of an http page. Inside it, plain http is still blocked (the frame is the requester), so the frame's content stays all-SRN or https. The flags land on the http top window, whose identity is "not secure" whatever they say, and no SRN mark is shown, because the mark belongs to srn top-level documents only.
- **http frame inside an srn page.** Blocked (`TYPE_SUBDOCUMENT` is active content; the "no https ancestor" carve-out in `ShouldLoad` does not apply to srn requesters). An https frame inside an srn page loads and drops the mark.

## Known limits

- **Squatting on the port.** If another local process binds 127.0.0.1:47180 before the bridge, it receives the token, can forge `Srn-Verified-Peer` for any id, and the srn lock would then be a lie. The token proves the browser to the bridge; nothing proves the bridge to the browser. Fix (Go and C++): the bridge returns `Srn-Bridge-Auth: HMAC-SHA256(token, host || session || status)` and the observer checks it. The C++ side is about 30 lines with `nsICryptoHash`/HMAC; it needs a contract change.
- **A compromised content process** can create an HttpChannelChild with a forged srn `originalURI` and so get bridge requests for any id. It already has broad network access, and Fission does not make the parent check a content process's `originalURI`. Out of scope.
- **No redirects at all,** including same-site ones such as `/dir` to `/dir/`. The Swift client turns srn redirects into meta refreshes. A better option for Firefox would be: in `http-on-examine-response`, for a verified 3xx whose `Location`, resolved against the srn URI, is an srn URL, call `nsIHttpChannel::redirectTo(srnURI)`. That would need a non-zero limit for that one internal redirect. Not done.
- **No HTTP cache.** Every subresource costs a fresh SRN session through the bridge. That is slow, but it was chosen to keep the security argument simple. To cache safely, the cache key needs the srn identity; the anonymous loopback URL already contains the id, but the observer would also have to verify `http-on-examine-cached-response` (already wired) and keep entries out of non-srn partitions.
- **Referer.** `ReferrerInfo` computes the referrer against the bridge URL. srn requests probably send origin-only referrers or none. Not checked.
- **Service workers and Push** do not work on srn (they need http/https).
- **103 Early Hints** in a site response would be resolved against the bridge URL. Preloads to the bridge get 403. Preloads to other hosts are no worse than the page loading them. Not tested.
- **The bridge port is fixed.** A runtime change to `network.srn.bridge.port` reaches content processes through the static pref mirror, but in-flight channels compare against the new value and lose their match. Do not change it while browsing.
- `network.srn.enabled = false` makes srn channels fail with `NS_ERROR_UNKNOWN_PROTOCOL`, but URIs still parse as standard URLs.

## Testing once built

```
cd $SRN_FIREFOX
python3.14 ./mach xpcshell-test netwerk/test/unit/test_srn_protocol.js
```

The test covers:
- parsing: lower-cased host, `nsIStandardURL`, relative resolution, `//other-id`;
- flags;
- origins: `principal.origin`, isolation between ids, potentially trustworthy, `URL.origin`;
- the channel shape: URI is the bridge URL without the ref, originalURI and resultPrincipalURI are srn, anonymous, no cache, `redirectionLimit == 0`, no Alt-Svc, the result principal is `srn://<id>`;
- invalid hosts, ports and user info refused;
- path-prefix escapes refused or kept under `/<id>/`;
- end to end against an httpd.js fake bridge on a random port: token sent and no cookie; unverified, wrong-peer and 502 responses cancelled with no body; redirects not followed and the target never requested; a plain http channel to the bridge gets no token (403); the topic token overrides the pref; no token means no request.

Manual checks in the built browser, with the bridge running:
1. Open `srn://xgykkvgo7dmno745ivmiqyeehobku6umgosxrqlp3bgulpbm735a/`. The page loads, the address bar shows srn://…, and the console prints `window.origin` as `srn://xgyk…`. `isSecureContext` should be `true`.
2. Click a relative link: it stays on srn://<same id>/…
3. From an https page's console, `fetch("http://127.0.0.1:47180/xgyk…/")` should return 403 (an LNA prompt may come first; that is expected for non-srn code).
4. From an srn page's console, `fetch("http://192.168.1.1/")` should trigger the LNA prompt (patch 16).
5. In the Network panel (parent devtools), bridge requests show `Srn-Bridge-Token` and responses show `Srn-Verified-Peer`.
6. Stop the bridge process. srn loads then fail with "Unable to connect" (connection refused), not with stale content.
