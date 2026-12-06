# SRN Browser: architecture and module contract

Native macOS (AppKit + WKWebView), Swift 5 mode, Apple frameworks only. `build.sh` compiles every
`browser/*.swift` into one module, so files share types without imports. `main.swift` is the only file
with top-level code.

## Dual stack (srn + https)

A tab shows one web view at a time, and each web view has one **kind**, fixed by its configuration
(`AppDelegate.makeConfiguration(kind:dataStore:)`):

| | srn view | web view |
|---|---|---|
| Networking | `SRNSchemeHandler` → loopback bridge → SRN/0.1 | plain WebKit (TLS); no srn scheme handler |
| Classical-web block list, CSP, `ClassicalBlockReporter`, WebRTC removal | yes | no |
| Identity | SRN mark only for a verified page (acceptance rule, key continuity) | padlock (`.tls`) for https with WebKit's server trust and only secure content; never the SRN mark |
| Plain http | blocked (subresources and navigations) | HTTPS-only: upgraded to https; if that fails or loops, a warning page (`httpWarningPage`) with "Continue over http" per tab and host |
| Connection log | every request | disabled (WebKit does not expose a web page's requests) |

Decisions (owner request "make it so browser will work on all https and srn"):
- **https subresources on an srn page stay blocked.** The block list and CSP are unchanged, so an srn page shows only
  content that came over SRN, and the SRN mark keeps meaning "all of this page came over SRN". Self-tested live.
- A **user click** on an http(s) link in an srn page opens a new web tab in this browser (`.openWebTab`, logged as
  `openedWebTab`, no Referer, no opener); a script navigation stays blocked. A user click on an srn link in a web page
  loads it in the same tab (`.switchToSRN`); scripts cannot cross.
- **Crossing kinds swaps the web view** (`Tab.load`); up to 3 previous views are parked, so Back/Forward cross the
  swap and each view keeps its own history and per-entry proofs.
- Address bar (`SuggestionEngine.normalize`): `srn://`/`http(s)://` as typed; a raw id, a `.site`/`.agent`/`.box`/`.svc`
  name, an alias, a name the profile knows as srn, or a single label → srn; a DNS host (`example.com`), IP or
  `host:port` → https. Suggestions cover srn and web history/bookmarks; rows show the SRN mark or a globe.
- **.site aliases** (TODO remove once the names are on chain): `siteAliases` in Core.swift is the only table.
  The URL and origin stay `srn://post.site/…`; the scheme handler asks the bridge for `bridgeHost(host)` and checks the
  acceptance rule and key continuity against it. The identity panel says the name is not on chain and which server
  key or name was verified.
- **Bookmarks bar** (`BookmarksBar.swift`): each item is a 16 pt icon and a label truncated at 132 pt; the icon is
  the site's favicon when its page declared one (`<link rel=icon>`, read in WebKit's client world, redrawn at 32 px,
  stored per origin in `favicons.json`; only from normal windows, only for a verified srn page or an https page with
  only secure content, only for bookmarked sites, at most daily; no `/favicon.ico` guess), else the SRN mark (srn) or
  a globe (web) in one grey, never the verified green. Items that do not fit go into a "»" menu (⌘ shows "in New
  Tab"); drag reorders; right-click: Open, Open in New Tab, Edit…, Delete; the tooltip shows the full address. The
  first icon sits under the Back button; one hairline under the bar, none between it and the toolbar. A new main
  profile starts with Post, Notes, Blog, App (`srn://post.site/`, `notes.site`, `blog.post.site`, `app.site`); the
  old untouched test set (Notes, SRN home, Blog, Example (https)) is migrated entry by entry, user edits kept.
- Homepage default `srn://main.site/` (new windows); new tabs and a homepage that does not verify show the built-in
  start page `browser/start.html` (bundled in Resources).
- The app is "SRN Browser" everywhere; the version appears only as "Version x" in About. The app icon is
  `browser/icon/SRNBrowser.icns`, made from `assets/srn-logo.svg` by `browser/icon/make-icon.swift` (AppKit + iconutil).
  `build.sh` writes to `../dist` only (never /Applications) and marks it `.metadata_never_index`.

Self-tests: `--selftest-headers`, `--selftest-stores` (no network); `--selftest srn://<host>/ out.png` (one srn site,
.site aliases included); `--selftest-web DIR [--dark]` (homepage, typed example.com → https padlock without the SRN
mark, plain http warning, post.site alias with a blocked https image and fetch, Back/Forward across the swap, the app
name in menus and About); `--selftest-ui DIR [--dark]` (screenshots, plus bookmarks bar checks: the four default
.site bookmarks with icons and full-address tooltips, overflow at narrow widths, reorder, context menu, favicon
capture; shot `09-bookmarks-narrow` is the bar at 640 pt).

## Threading rule

Everything below runs on the **main thread** (a `BridgeExchange` does its blocking socket I/O on a global queue and completes on main;
WKDownloadDelegate and WKScriptMessageHandler callbacks arrive on main). Stores may write files on a private
serial queue, but only from a value snapshot taken on main. Public store methods start with
`dispatchPrecondition(condition: .onQueue(.main))`.

## Files and owners

| File | Owner | Contents |
|---|---|---|
| `Core.swift` | backend | constants, host syntax, `acceptResponse`, `bridgeTarget`, `bridgeURL`, `htmlEscape`, `displayAddress`, notification names |
| `BridgeClient.swift` | backend (A) | `BridgeAuth`, `BridgeExchange`: the SRNAUTH1/2/3 handshake and response proof of `spec/bridge-auth.md` |
| `BridgeSelfTest.swift` | backend (A) | the spec's interoperability vector and a fake loopback bridge (run by `--selftest-headers`) |
| `Bridge.swift` | backend (A) | `Bridge` supervisor |
| `SchemeHandler.swift` | backend (A) | `SRNSchemeHandler`, `WebContext`, `continuityDecision`, CSP header |
| `ConnectionLog.swift` | backend (A) | `ConnectionLog`, `ConnectionEntry`, `ClassicalBlockReporter` |
| `LinkPolicy.swift` | backend (A) | `decideNavigation`, `isUserInitiated` |
| `SelfTest.swift` | backend (A) | `--selftest-headers` (no network) |
| `Stores.swift` | backend (B) | `Settings`, `Profile`, `HistoryStore`, `BookmarkStore`, `FaviconStore`, `DownloadStore`, `ZoomStore`, `KeyContinuityStore` |
| `Downloads.swift` | backend (B) | `DownloadManager` (WKDownloadDelegate) |
| `Suggestions.swift` | backend (B) | `SuggestionEngine` |
| `StoreSelfTest.swift` | backend (B) | `--selftest-stores` (temp directory, no network) |
| `main.swift`, `App.swift`, `BrowserWindow.swift`, `BookmarksBar.swift`, `Tab.swift`, `TabStrip.swift`, `AddressBar.swift`, `Popovers.swift`, `Managers.swift`, `FindBar.swift`, `Pages.swift`, `Theme.swift`, `LiveSelfTest.swift` | UI (lead) | views, windows, menus, generated HTML, the live `--selftest` |

Backend code never imports Cocoa view classes except where noted (`NSWorkspace` and `NSSavePanel` in `DownloadManager`).
`Pages.swift` (UI) provides `errorPage(_ url: URL?, _ why: String) -> String` and
`keyChangePage(url: URL, name: String, previousID: String, newID: String, firstSeen: Date, nonce: String) -> String`
for the scheme handler.

## Interfaces (exact signatures; both sides code against these)

### Core.swift
```swift
extension Notification.Name {
    static let bridgeChanged          // Bridge state changed (object: nil)
    static let verifiedChanged        // a WebContext's verified map changed (object: WebContext)
    static let settingsChanged        // Settings changed (object: nil, userInfo ["bridge": Bool] true when seed/seedID/bridgePath changed)
    static let storeChanged           // a store changed (object: the store instance), coalesced per runloop turn
    static let connectionLogChanged   // object: ConnectionLog, coalesced per runloop turn
    static let keyChangeDetected      // object: WebContext; userInfo ["change": PendingKeyChange]
}
func displayAddress(_ s: String) -> String   // "srn://x/p" -> "x/p", "https://x/" -> "x"; a lone trailing "/" dropped; http unchanged
enum TabKind { case srn, web }; func tabKind(for: URL?) -> TabKind?
let siteAliases: [String: String]; func aliasTarget(_:) -> String?; func bridgeHost(_:) -> String
```

### Bridge.swift
```swift
final class Bridge {
    static let shared: Bridge
    enum State: Equatable { case stopped, starting, ready(port: Int), restarting(reason: String, retryIn: TimeInterval), failed(reason: String) }
    private(set) var state: State
    var port: Int? { get }            // only when .ready
    var failure: String? { get }      // reason when .failed or .restarting
    private(set) var token: String    // fresh 32-byte hex token for every child process
    private(set) var nameMode: String? // text after "SRN names: " from the child's output, e.g. "SPV ..." or "pinned-node ..."
    private(set) var executablePath: String
    func start()
    func stop()                        // no auto-restart after this
    func restart(reason: String)
    func whenReady(_ f: @escaping (Int?) -> Void)  // main queue; nil on stop, failure or 20 s startup timeout; new callers wait during backoff
}
```
Supervisor rules: launch errors and exits before a port announcement immediately return nil to that attempt's waiters. Each waiter's 20 s deadline includes time spent in backoff. A child that announces no port within 20 s is terminated. Launch error, startup timeout or unexpected exit -> `.restarting`, backoff 0.5, 1, 2, 4, 8, 16, 30 s (reset after 60 s ready);
`.settingsChanged` with `bridge == true` -> restart with the new values; custom bridge path must be an absolute
path to an executable regular file, otherwise `.failed("bridge path … is not an executable file")` with no retry.
The child runs `srn proxy -token-stdin -parent-stdin` and gets the token only as one line on its private stdin pipe, which stays
open (closing it ends the child); `SRN_BRIDGE_TOKEN` is removed from its environment. The old child is terminated before
the new one starts. Post `.bridgeChanged` on every state change.

### Stores.swift
```swift
final class Settings {
    static let shared: Settings
    var seedAddr: String          // UserDefaults "SeedAddr", default defaultSeed
    var seedID: String            // "SeedID", default defaultSeedID
    var bridgePath: String        // "BridgePath", "" = bundled Contents/MacOS/srn
    var homepage: String          // "Homepage", default "srn://main.site/"; an explicit "" = the start page; srn or https
    var inspectorEnabled: Bool    // "InspectorEnabled", default false
    var showBookmarksBar: Bool    // "ShowBookmarksBar", default true
    var bridgeExecutable: URL { get }       // bundled or custom
    static func validateSeed(_ s: String) -> String?     // nil = ok, else a user-facing error ("host:port", port 1-65535)
    static func validateSeedID(_ s: String) -> String?   // 64 lowercase hex
    static func validateBridgePath(_ s: String) -> String? // "" ok, else absolute + executable regular file
    static func validateHomepage(_ s: String) -> String? // "" or a valid srn:// URL / srn host
}

final class Profile {
    static let main: Profile                 // files in ~/Library/Application Support/SRN Browser/
    static func makePrivate() -> Profile     // per private window: in-memory history, downloads, zoom; keys = overlay over main.keys; bookmarks = main.bookmarks
    init(directory: URL?, defaultBookmarks: Bool = false)  // nil = all in memory (tests use a temp dir); main: defaults on
    let isPrivate: Bool
    let history: HistoryStore
    let bookmarks: BookmarkStore
    let downloads: DownloadStore
    let zoom: ZoomStore
    let keys: KeyContinuityStore
    let favicons: FaviconStore               // private windows share main's, read-only in practice
    func flush()                             // synchronous write of pending changes (called on quit)
}

struct HistoryEntry: Codable, Equatable { var url: String; var title: String; var visitCount: Int; var firstVisit: Date; var lastVisit: Date }
final class HistoryStore {
    var entries: [HistoryEntry] { get }                    // newest lastVisit first
    func recordVisit(url: String, title: String?, at: Date = Date())  // srn:// URLs only; others ignored
    func updateTitle(url: String, title: String)
    func search(_ query: String, limit: Int = 500) -> [HistoryEntry]  // case-insensitive over url+title; "" = all
    func recent(limit: Int) -> [HistoryEntry]
    func remove(url: String)
    func clear(since: Date? = nil)                           // nil = everything
}   // cap 5,000 entries (drop least recent)

struct Bookmark: Codable, Equatable, Identifiable { let id: UUID; var title: String; var url: String; var added: Date; var inBar: Bool }
final class BookmarkStore {
    var all: [Bookmark] { get }                              // user order
    var bar: [Bookmark] { get }                              // all.filter(\.inBar)
    func bookmark(forURL url: String) -> Bookmark?
    @discardableResult func add(url: String, title: String, inBar: Bool = true) -> Bookmark  // existing url -> returns it
    func update(_ b: Bookmark)
    func remove(id: UUID)
    func move(id: UUID, to index: Int)
    func search(_ query: String) -> [Bookmark]
    static let defaults                                      // Post, Notes, Blog, App (.site); only into a profile with no bookmarks.json
    static let legacyDefaults                                // old test set -> replacement; only untouched entries migrate
}

struct Favicon: Codable, Equatable { var png: Data; var updated: Date }
final class FaviconStore {                                   // keyed by origin "srn://notes.site"; cap 256, 32 KB each
    static func origin(_ url: String) -> String?
    func icon(forURL url: String) -> NSImage?                // 16 pt
    func needsRefresh(forURL url: String) -> Bool            // missing or older than a day
    func set(png: Data, forURL url: String)
}

enum DownloadState: String, Codable { case inProgress, finished, failed, cancelled }
struct DownloadRecord: Codable, Equatable, Identifiable {
    let id: UUID; var sourceURL: String; var filename: String; var path: String?
    var bytesReceived: Int64; var bytesExpected: Int64      // -1 = unknown
    var state: DownloadState; var started: Date; var finished: Date?; var error: String?
}
final class DownloadStore {
    var all: [DownloadRecord] { get }                        // newest first; inProgress found at load becomes failed("interrupted")
    func add(_ r: DownloadRecord)
    func update(id: UUID, _ mutate: (inout DownloadRecord) -> Void)
    func remove(id: UUID)
    func clearFinished()                                     // removes all but inProgress
    static func uniqueDestination(in dir: URL, suggested: String) -> URL // sanitised (no "/", ":", control chars, leading "."), "download" fallback, " (2)" suffixes
}

final class ZoomStore {
    static let steps: [Double]            // [0.5, 0.67, 0.8, 0.9, 1.0, 1.1, 1.25, 1.5, 1.75, 2.0, 2.5, 3.0]
    static func step(from z: Double, up: Bool) -> Double
    func zoom(forHost host: String) -> Double                // 1.0 default
    func setZoom(_ z: Double, forHost host: String)          // clamps to steps range; 1.0 removes the entry
}

struct KnownKey: Codable, Equatable { var name: String; var serverID: String; var firstSeen: Date; var lastSeen: Date; var previousIDs: [String] }
enum KeyCheck: Equatable { case firstUse, match, changed(previousID: String, firstSeen: Date) }
final class KeyContinuityStore {
    var all: [KnownKey] { get }                              // sorted by name
    func check(name: String, serverID: String) -> KeyCheck   // pure read (ids compared lowercase)
    @discardableResult func remember(name: String, serverID: String, at: Date = Date()) -> Bool
        // firstUse: stores; match: refreshes lastSeen; changed: does NOTHING and returns false
    func acceptChange(name: String, newID: String, at: Date = Date())   // user confirmed: old id appended to previousIDs
    func forget(name: String)
    var knownNames: [String] { get }
}
```
Persistence: one JSON file per store (`history.json`, `bookmarks.json`, `favicons.json`, `downloads.json`, `zoom.json`,
`keys.json`), atomic writes, debounced 0.5 s, file mode 0600, directory 0700. A corrupt file is moved aside to
`<name>.corrupt-<unix time>` and the store starts empty (never crash). Private overlay key store: reads fall
through to the main store, writes stay in memory.

### Downloads.swift
```swift
final class DownloadManager: NSObject, WKDownloadDelegate {
    static let shared: DownloadManager
    func track(_ download: WKDownload, profile: Profile)     // sets delegate; normal: unique file in ~/Downloads; private: save panel, Cancel records .cancelled
    func cancel(id: UUID)
    func reveal(id: UUID)                                    // NSWorkspace.activateFileViewerSelecting
    func open(id: UUID)                                      // NSWorkspace.open (finished only)
    var activeCount: Int { get }
}
```
Progress updates to the store at most 4 times a second per download.

### Suggestions.swift
```swift
enum SuggestionKind: String { case go, history, bookmark, name, invalid }
struct Suggestion: Equatable { let kind: SuggestionKind; let title: String; let url: String; let detail: String }
enum SuggestionEngine {
    static let siteNames: [String]        // ["main.site", "post.site", "notes.site", "app.site", "blog.post.site"]; no bare names
    static func normalize(_ input: String) -> URL?
        // "notes.alice" / raw id / "srn://…" -> srn URL (host validated with classifyHost, lowercased);
        // "http(s)://…" -> that URL; anything else nil
    static func suggest(_ input: String, history: [HistoryEntry], bookmarks: [Bookmark], knownNames: [String],
                        limit: Int = 8, now: Date = Date()) -> [Suggestion]
        // first row: .go for normalize(input) (or .invalid with a reason when input is non-empty and not an address);
        // then bookmarks, history (frecency: visits weighted by recency), names; deduplicated by url; prefix matches on
        // host rank above substring matches
    static func autofill(_ input: String, history: [HistoryEntry], bookmarks: [Bookmark], knownNames: [String]) -> String?
        // Firefox-style inline completion: the shortest known host (or host/path) that starts with input; nil if none
}
```

### SchemeHandler.swift
```swift
struct PendingKeyChange: Equatable { let name: String; let previousID: String; let newID: String; let firstSeen: Date; let url: URL; let nonce: String }
final class WebContext {
    static func register(_ c: WebContext, for webView: WKWebView)
    static func context(for webView: WKWebView) -> WebContext?   // weak registry
    init(profile: Profile)
    let profile: Profile
    let log: ConnectionLog
    private(set) var verified: [String: VerifiedSite]   // per tab: host -> last accepted main-document proof
    var pendingKeyChange: PendingKeyChange?
    func verifiedSite(for url: URL?) -> VerifiedSite?   // srn URL whose host is in `verified`
}
enum ContinuityDecision: Equatable { case proceed, interstitial(previousID: String, firstSeen: Date), reject(String) }
func continuityDecision(host: String, site: VerifiedSite, keys: KeyContinuityStore) -> ContinuityDecision
    // raw-id host -> .proceed (the id is the key); name host with nil peer -> .reject;
    // name host: firstUse/match -> .proceed (caller calls remember); changed -> .interstitial
final class SRNSchemeHandler: NSObject, WKURLSchemeHandler { }
```
Scheme handler duties (beyond the existing acceptance rule, redirect handling and cookie rules, which must not
change): look up `WebContext.context(for: webView)` (fallback: a context on `Profile.main`, fail closed); log every
completed or failed request to `context.log` (outcome, status, peer, name, session, bytes, duration); apply `continuityDecision` to every
accepted response for a name host. For a remembered name, a body, a Cookie or Authorization header, or a method
other than GET/HEAD requires a bodiless GET of the same URL before forwarding; the probe and the request after it carry
`Srn-Expect-Peer` with the remembered key, so the bridge answers a signed 412 instead of sending them to another key.
The probe must pass name and peer verification and match the remembered key. Failures show a local page. Each request is one `BridgeExchange` (spec/bridge-auth.md): SRNAUTH1, a constant-time check of SRNAUTH2 before any
other byte is written, SRNAUTH3, one HTTP/1.1 request with `Accept-Encoding: identity`, never the token and never a
legacy fallback. Every response, including 412 and bridge-local 502, must carry exactly one valid digest and proof;
identity fields are trusted only after the proof verifies and `acceptResponse` matches them to the bridge host, before
the body (at most 64 MiB) is read; the body must match the digest before WebKit sees any of it. A verified reply with
no identity is bridge-local: its text appears only in the local error page. Stopping the scheme task cancels the socket.
A main-document `.interstitial` sets `context.pendingKeyChange`, answers with
`keyChangePage(...)` (status 200, URL = the srn URL, not verified) and posts `.keyChangeDetected`; a subresource with
a changed key is answered 502 with an error page; nothing is remembered until the user accepts. Add
`Content-Security-Policy: default-src srn: data: blob: 'unsafe-inline' 'unsafe-eval' 'wasm-unsafe-eval'; form-action srn:`
to every page response (in addition to the site's own CSP), so a classical load is refused before it starts and
reported through `securitypolicyviolation`.

### ConnectionLog.swift
```swift
enum ConnectionOutcome: String { case verified, rejected, keyChanged, bridgeError, invalidAddress, blockedClassical, blockedNavigation, openedExternally }
struct ConnectionEntry: Identifiable, Equatable {
    let id: Int; let time: Date; let method: String; let url: String; let isMainDocument: Bool
    let outcome: ConnectionOutcome; let status: Int?; let peer: String?; let name: String?; let session: String?
    let bytes: Int; let duration: TimeInterval?; let detail: String?
}
final class ConnectionLog {
    private(set) var entries: [ConnectionEntry]          // oldest first, cap 1,000
    private(set) var pageURL: String?
    func beginPage(url: String)                         // main-frame navigation start: clears entries
    func record(method: String, url: String, isMainDocument: Bool, outcome: ConnectionOutcome, status: Int? = nil,
                peer: String? = nil, name: String? = nil, session: String? = nil, bytes: Int = 0,
                duration: TimeInterval? = nil, detail: String? = nil)
    struct Summary: Equatable { let total: Int; let verified: Int; let blocked: Int; let failed: Int; let allOverSRN: Bool }
    var summary: Summary { get }                         // allOverSRN: every request that left the browser went to the bridge
    func clear()
}
enum ClassicalBlockReporter {
    static func install(on controller: WKUserContentController)
        // isolated WKContentWorld "srn-chrome" user script: listens for trusted securitypolicyviolation events and
        // posts {uri, directive, page}; the handler records .blockedClassical into WebContext.context(for: message.webView)
    static func entryFields(from body: Any) -> (url: String, directive: String)?   // accepts valid reports for HTTP(S), WS(S), or FTP URLs
}
```

### LinkPolicy.swift
```swift
struct NavigationRequest { let url: URL?; let navigationType: WKNavigationType; let isMainFrame: Bool; let isUserInitiated: Bool }
enum NavigationDecision: Equatable { case allow, block(String), openWebTab(URL), switchToSRN(URL), upgradeToHTTPS(URL), httpWarning(URL), confirmExternal(URL) }
func decideNavigation(_ r: NavigationRequest) -> NavigationDecision
    // srn:, about:blank, about:srcdoc, blob: -> allow; data: -> allow in subframes only;
    // srn view: http(s) main-frame user click -> openWebTab; every other http(s)/ws(s)/file/ftp/javascript/… -> block(reason)
    // web view: https allow; http main frame -> upgradeToHTTPS, httpWarning (upgrade failed), allow (user chose http);
    //   srn main-frame user click -> switchToSRN; mailto:/tel: user click -> confirmExternal; NavigationRequest carries kind, httpAllowed, upgradeFailed
func isUserInitiated(_ action: WKNavigationAction) -> Bool
    // WebKit's `_isUserInitiated` when it responds to it, else false (fail closed)
```

## UI responsibilities (lead)
Tabs and windows (normal + private), tab strip in the title bar, address bar with suggestions popup and
autofill, bookmarks bar/menu/manager, history window, downloads popover, find bar, per-site zoom, full screen,
Web Inspector toggle, settings window, start page, identity popover, key-change interstitial (accept/back
buttons through an isolated-world script that checks `event.isTrusted` and the nonce), connection log popover,
outbound-link confirmation (one pending dialog per tab), the live `--selftest`.
