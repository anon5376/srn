// One browser tab: its current WKWebView, its WebContext (per-tab proofs and connection log) and navigation policy.
//
// A tab is dual-stack. Each web view has one kind, fixed by its configuration: an srn view (scheme handler,
// classical-web block list, CSP reporter) or a web view (plain WebKit networking with TLS, HTTPS-only).
// Crossing kinds swaps the web view; the previous view is parked, so Back returns to it with its own history.
import Cocoa
import WebKit

protocol TabOwner: AnyObject {
    func tabDidChange(_ tab: Tab)
    /// A new tab of the given kind, adjacent and selected. With a configuration (window.open from the page) it hosts
    /// WebKit's new web view; otherwise it loads request (a whole request, so a form's POST body survives).
    func tab(_ tab: Tab, openNewTabWith configuration: WKWebViewConfiguration?, kind: TabKind, request: URLRequest?) -> WKWebView?
    func tabWantsClose(_ tab: Tab)
    func tab(_ tab: Tab, confirmExternal url: URL)
    func tabDidStartDownload(_ tab: Tab)
    func tabWantsAddressFocus(_ tab: Tab)
    /// The tab replaced its web view (crossing between srn and web, or Back/Forward across that swap).
    func tabDidSwapWebView(_ tab: Tab, old: WKWebView)
}

/// What the identity button shows for a tab.
enum IdentityState: Equatable {
    case start, wallet, connecting, offline, verified, notVerified, notFound, keyChanged   // srn tabs
    case tls, tlsMixed, notSecure, httpBlocked, webFailed                          // web tabs
}

/// What WebKit's server trust says about an https page (classical TLS; no SRN proof).
struct TLSInfo: Equatable {
    let host: String
    let subject: String?
    let issuer: String?
    let key: String?
}

final class Tab: NSObject, WKNavigationDelegate, WKUIDelegate {
    private(set) var web: WKWebView
    private(set) var kind: TabKind
    /// Each web view has its own context (proofs, connection log, pending key change), so a parked view keeps its
    /// own evidence and prompts while another view is showing.
    private var contexts: [ObjectIdentifier: WebContext] = [:]
    var context: WebContext { contexts[ObjectIdentifier(web)]! }
    let profile: Profile
    weak var owner: TabOwner?
    private let makeConfiguration: (TabKind) -> WKWebViewConfiguration
    private(set) var isStartPage = false
    /// Our own generated pages and the history entries they created (so back/forward to them keeps their meaning,
    /// while an about:blank, blob: or data: page a site navigated to is not one of them).
    private final class WeakItem { weak var item: WKBackForwardListItem?; init(_ i: WKBackForwardListItem) { item = i } }
    private enum Generated { case start, httpWarning, webError }
    /// One of our pages in history; a warning page keeps the http URL and the nonce its buttons must carry.
    private struct GeneratedItem { let ref: WeakItem; let kind: Generated; var url: URL?; var nonce: String? }
    private var generatedNavigation: (nav: WKNavigation, kind: Generated, url: URL?, nonce: String?)?
    private var generatedItems: [GeneratedItem] = [] // weak: a freed entry's address can never match a new one
    private var observers: [NSKeyValueObservation] = []
    var onFinish: ((WKWebView, Error?) -> Void)?
    /// At most one confirmation sheet per tab, so a page cannot queue dialogs.
    var externalPromptOpen = false

    /// Views of the other kind this tab showed before a swap (Back returns to them), and after (Forward). A parked
    /// view keeps the proof of the document it shows (a parked view never navigates, so it stays valid).
    private struct Parked {
        let web: WKWebView; let kind: TabKind; let committed: (host: String, site: VerifiedSite?)?; let committedURL: URL?; let start: Bool
    }
    private var backViews: [Parked] = []
    private var forwardViews: [Parked] = []

    // HTTPS-only state (web views).
    /// Endpoints ("host:port") the user chose to open over plain http in this tab.
    private var httpAllowed: Set<String> = []
    /// Endpoints whose https upgrade failed in this tab: their http links show the warning page directly.
    private var failedUpgrades: Set<String> = []
    /// The upgrade in flight: the http URL we rewrote, so a failure or an https -> http redirect loop shows the warning.
    private var upgrade: URL?
    /// Upgrades within one navigation (redirect chains across hosts): bounded, so a loop ends at the warning page.
    private var upgradeHops = 0
    /// The URL of the document WebKit last committed in the current view (serverTrust belongs to it).
    private var committedURL: URL?
    private static func endpoint(_ u: URL) -> String { "\(u.host?.lowercased() ?? ""):\(u.port ?? 80)" }
    /// A loadSimulatedRequest of ours: its navigation is allowed through the policy once.
    private var simulatedURL: URL?
    /// The homepage load in flight: when it does not verify, the tab falls back to the start page.
    private var homeAttempt: URL?
    /// The navigation in flight is a new one (not back/forward or reload): when it commits, the views ahead are dropped.
    /// Waiting for the commit keeps them when the click only starts a download.
    private var dropForwardOnCommit = false

    private static var byWebView: [ObjectIdentifier: () -> Tab?] = [:]
    static func tab(for web: WKWebView?) -> Tab? { web.flatMap { byWebView[ObjectIdentifier($0)]?() } }

    init(kind: TabKind, configuration: WKWebViewConfiguration? = nil, profile: Profile,
         makeConfiguration: @escaping (TabKind) -> WKWebViewConfiguration) {
        self.kind = kind
        self.makeConfiguration = makeConfiguration
        self.profile = profile
        web = WKWebView(frame: .zero, configuration: configuration ?? makeConfiguration(kind))
        super.init()
        attach(web)
        observe(web)
        NotificationCenter.default.addObserver(self, selector: #selector(contextChanged(_:)), name: .verifiedChanged, object: nil)
        NotificationCenter.default.addObserver(self, selector: #selector(contextChanged(_:)), name: .keyChangeDetected, object: nil)
        NotificationCenter.default.addObserver(self, selector: #selector(contextChanged(_:)), name: .bridgeChanged, object: nil)
    }

    deinit {
        Tab.byWebView[ObjectIdentifier(web)] = nil
        NotificationCenter.default.removeObserver(self)
    }

    /// Wires a new web view to this tab (delegates, registries, inspector).
    private func attach(_ w: WKWebView) {
        let c = WebContext(profile: profile)
        contexts[ObjectIdentifier(w)] = c
        WebContext.register(c, for: w)
        Tab.byWebView[ObjectIdentifier(w)] = { [weak self] in self }
        w.navigationDelegate = self
        w.uiDelegate = self
        w.allowsBackForwardNavigationGestures = true
        w.allowsMagnification = true
        w.translatesAutoresizingMaskIntoConstraints = false
        if #available(macOS 13.3, *) { w.isInspectable = Settings.shared.inspectorEnabled }
    }

    /// Observes the current web view only; parked views stay silent.
    private func observe(_ w: WKWebView) {
        let c: () -> Void = { [weak self] in self?.changed() }
        observers = [
            w.observe(\.url) { _, _ in c() }, w.observe(\.isLoading) { _, _ in c() },
            w.observe(\.canGoBack) { _, _ in c() }, w.observe(\.canGoForward) { _, _ in c() },
            w.observe(\.estimatedProgress) { _, _ in c() }, w.observe(\.hasOnlySecureContent) { _, _ in c() },
            w.observe(\.serverTrust) { _, _ in c() },
            w.observe(\.title) { [weak self] w, _ in self?.titleChanged(w.title); c() },
        ]
    }

    private func detach(_ w: WKWebView) {
        contexts[ObjectIdentifier(w)]?.cancelWalletRequests()
        w.stopLoading()
        w.navigationDelegate = nil
        w.uiDelegate = nil
        w.removeFromSuperview()
        Tab.byWebView[ObjectIdentifier(w)] = nil
        contexts[ObjectIdentifier(w)] = nil
    }

    func close() {
        observers = []
        for v in [web] + backViews.map(\.web) + forwardViews.map(\.web) { detach(v) }
        backViews = []
        forwardViews = []
    }

    @objc private func contextChanged(_ n: Notification) {
        // Bridge changes, and changes of the showing view's own context; a parked view's context stays silent.
        if n.name == .bridgeChanged || (n.object as AnyObject?) === contexts[ObjectIdentifier(web)] { changed() }
    }
    private func changed() { owner?.tabDidChange(self) }

    private func titleChanged(_ t: String?) {
        guard let t, !t.isEmpty, let u = web.url, historyWorthy else { return }
        context.profile.history.updateTitle(url: u.absoluteString, title: t)
    }

    func applyInspectable() {
        if #available(macOS 13.3, *) {
            for v in [web] + backViews.map(\.web) + forwardViews.map(\.web) { v.isInspectable = Settings.shared.inspectorEnabled }
        }
    }

    // MARK: Swapping web views

    /// Replaces the current view with a fresh one of another kind; the old one is parked for Back.
    private func swap(to k: TabKind) {
        let old = web
        old.stopLoading()
        backViews.append(parked(old))
        if backViews.count > 3 { detach(backViews.removeFirst().web) } // a few views back is enough; each holds a web process
        // Forward views stay until the new page commits (the load may turn out to be a download).
        let fresh = WKWebView(frame: .zero, configuration: makeConfiguration(k))
        attach(fresh)
        activate(Parked(web: fresh, kind: k, committed: nil, committedURL: nil, start: false), old: old)
    }

    /// Parks the current view: it keeps its document, but media stops and camera/microphone capture ends.
    private func parked(_ w: WKWebView) -> Parked {
        w.pauseAllMediaPlayback()
        w.setAllMediaPlaybackSuspended(true)
        w.setCameraCaptureState(.none)
        w.setMicrophoneCaptureState(.none)
        return Parked(web: w, kind: kind, committed: committed, committedURL: committedURL, start: isStartPage)
    }

    /// A new navigation abandons the views ahead of this one (like a browser's forward history).
    private func dropForward() {
        forwardViews.forEach { detach($0.web) }
        forwardViews = []
    }

    private func activate(_ p: Parked, old: WKWebView) {
        web = p.web
        kind = p.kind
        p.web.setAllMediaPlaybackSuspended(false)
        observe(p.web)
        upgrade = nil
        upgradeHops = 0
        dropForwardOnCommit = false
        // The parked view's own state: the document it shows and its proof, unchanged since it was parked.
        isStartPage = p.start
        committed = p.committed
        committedURL = p.committedURL
        owner?.tabDidSwapWebView(self, old: old)
        applyZoom()
        changed()
    }

    var canGoBack: Bool { web.canGoBack || !backViews.isEmpty }

    /// The Stop button: also ends an https upgrade chain, so a later failure is never blamed on it.
    func stop() {
        web.stopLoading()
        upgrade = nil
        upgradeHops = 0
        dropForwardOnCommit = false
    }
    var canGoForward: Bool { web.canGoForward || !forwardViews.isEmpty }

    func goBack() {
        if web.canGoBack { walletDestination = web.backForwardList.backItem?.url; web.goBack(); return }
        guard let prev = backViews.popLast() else { return }
        let old = web
        old.stopLoading()
        forwardViews.append(parked(old))
        activate(prev, old: old)
    }

    func goForward() {
        if web.canGoForward { walletDestination = web.backForwardList.forwardItem?.url; web.goForward(); return }
        guard let next = forwardViews.popLast() else { return }
        let old = web
        old.stopLoading()
        backViews.append(parked(old))
        activate(next, old: old)
    }

    // MARK: State for the UI

    /// The proof for the document that is actually showing: captured when a main-frame navigation commits,
    /// so a later response for the same host that never becomes the page (a download, a cancelled load) cannot
    /// lend it the SRN mark.
    private var committed: (host: String, site: VerifiedSite?)?
    /// Proof per history entry, so back/forward from WebKit's page cache (no new response) shows that entry's own
    /// proof, never the latest one for the host. Unknown entries get none (fail closed).
    private var itemProofs: [ObjectIdentifier: VerifiedSite] = [:]
    private var freshResponse = false
    /// Whether the main-frame navigation in flight was started by the user (a click, the address bar, a bookmark):
    /// only those may turn into a download.
    private var mainNavUserInitiated = false
    private var nativeLoad = false
    private var walletDestination: URL?
    var verified: VerifiedSite? {
        guard kind == .srn, let h = web.url?.host?.lowercased(), web.url?.scheme == "srn", let c = committed, c.host == h else { return nil }
        return c.site
    }

    private func generated(_ item: WKBackForwardListItem?) -> Generated? {
        guard let item else { return nil }
        return generatedItems.first { $0.ref.item === item }?.kind
    }
    private var currentGenerated: Generated? { generated(web.backForwardList.currentItem) }
    var isHTTPWarning: Bool { kind == .web && currentGenerated == .httpWarning }
    var isWebError: Bool { kind == .web && currentGenerated == .webError }
    /// A real page of this tab (not one of our generated pages): what history, bookmarks and reopen-tab may keep.
    private var historyWorthy: Bool {
        guard !isStartPage, currentGenerated == nil, let u = web.url else { return false }
        return kind == .srn ? verified != nil : ["https", "http"].contains(u.scheme ?? "")
    }
    /// Keeps the bookmarks bar's icon for this site: when the page passed its check (verified srn, or https with
    /// only secure content), is in a normal window and its site has a bookmark, read the icon it declares, at most
    /// once a day per site.
    func fetchFaviconIfBookmarked() {
        let p = context.profile
        guard !p.isPrivate, historyWorthy, [.verified, .tls].contains(identity), let u = web.url?.absoluteString,
              let origin = FaviconStore.origin(u), p.favicons.needsRefresh(forURL: u),
              p.bookmarks.all.contains(where: { FaviconStore.origin($0.url) == origin }) else { return }
        let view = web
        FaviconGrabber.grab(view) { png in
            // Still the same site's page: the icon belongs to it.
            guard let png, FaviconStore.origin(view.url?.absoluteString ?? "") == origin else { return }
            p.favicons.set(png: png, forURL: u)
        }
    }
    var canBookmark: Bool { !isStartPage && currentGenerated == nil && tabKind(for: web.url) != nil }

    var displayTitle: String {
        if isStartPage { return context.profile.isPrivate ? "Private tab" : "New tab" }
        if let t = web.title, !t.isEmpty { return t }
        if let u = web.url { return displayAddress(u.absoluteString) }
        return "Loading…"
    }

    var identity: IdentityState {
        if isStartPage || web.url == nil { return Bridge.shared.port == nil && Bridge.shared.failure != nil ? .offline : .start }
        if kind == .web { return webIdentity }
        if Wallet.page(web.url) { return .wallet }
        if web.url?.scheme != "srn" { return .notVerified } // blob:, data: or about: pages a site made: never "start", never verified
        if let p = context.pendingKeyChange, let h = web.url?.host?.lowercased(), bridgeHost(h) == p.name { return .keyChanged }
        if verified != nil { return .verified }
        if Bridge.shared.port == nil { return Bridge.shared.failure == nil ? .connecting : .offline }
        if web.isLoading { return .connecting }
        // A lookup failure (unknown name, malformed address) is not an attack: show it neutrally.
        let u = web.url?.absoluteString
        if let e = context.log.entries.last(where: { $0.isMainDocument && $0.url == u }),
           e.outcome == .invalidAddress || (e.detail ?? "").lowercased().contains("name not found") { return .notFound }
        return .notVerified
    }

    private var webIdentity: IdentityState {
        switch currentGenerated {
        case .httpWarning?: return .httpBlocked
        case .webError?: return .webFailed
        default: break
        }
        switch web.url?.scheme?.lowercased() {
        case "https":
            // The padlock needs WebKit's validated server trust for the committed page, the address showing must be
            // that page (web.url moves to a new address before it commits), and no insecure content.
            guard showsCommittedHTTPS, web.serverTrust != nil else { return web.isLoading ? .connecting : .notSecure }
            return web.hasOnlySecureContent ? .tls : .tlsMixed
        case "http": return web.isLoading && upgrade != nil ? .connecting : .notSecure
        default: return .notVerified
        }
    }

    /// Certificate facts for the identity panel of an https page (nil for anything else).
    /// True when the address showing is the https document WebKit committed (same scheme, host and port).
    private var showsCommittedHTTPS: Bool {
        guard let u = web.url, let c = committedURL, u.scheme == "https", c.scheme == "https" else { return false }
        return u.host?.lowercased() == c.host?.lowercased() && u.port == c.port
    }

    var tlsInfo: TLSInfo? {
        guard kind == .web, showsCommittedHTTPS, let trust = web.serverTrust, let host = web.url?.host else { return nil }
        let chain = (SecTrustCopyCertificateChain(trust) as? [SecCertificate]) ?? []
        guard let leaf = chain.first else { return TLSInfo(host: host, subject: nil, issuer: nil, key: nil) }
        var key: String?
        if let k = SecCertificateCopyKey(leaf), let a = SecKeyCopyAttributes(k) as? [CFString: Any] {
            let bits = (a[kSecAttrKeySizeInBits] as? Int).map { " \($0)" } ?? ""
            let type = a[kSecAttrKeyType] as? String
            if type == (kSecAttrKeyTypeRSA as String) { key = "RSA\(bits)" }
            else if type == (kSecAttrKeyTypeECSECPrimeRandom as String) { key = "ECDSA P-\(bits.trimmingCharacters(in: .whitespaces))" }
        }
        return TLSInfo(host: host, subject: SecCertificateCopySubjectSummary(leaf) as String?,
                       issuer: chain.count > 1 ? SecCertificateCopySubjectSummary(chain[1]) as String? : nil, key: key)
    }

    /// The address bar text source: the page URL, or "" on the start page.
    var addressURL: String {
        guard let u = web.url, !isStartPage else { return "" }
        return u.absoluteString
    }

    // MARK: Loading

    /// Loads an srn, https or http URL, swapping the web view when it belongs to the other kind.
    func load(_ url: URL, userInitiated: Bool = true) { load(URLRequest(url: url), userInitiated: userInitiated) }

    /// The request form keeps a form's method and body (an https upgrade of a POST replays the same submission).
    func load(_ request: URLRequest, userInitiated: Bool = true, upgrading: Bool = false) {
        guard let url = request.url, let k = tabKind(for: url) else { NSSound.beep(); return }
        homeAttempt = nil
        if !upgrading { upgrade = nil; upgradeHops = 0 } // a new load ends any earlier upgrade chain
        if k != kind { swap(to: k) } // the old view (start page included) stays behind for Back
        dropForwardOnCommit = true
        isStartPage = false
        walletDestination = userInitiated && Wallet.page(url) ? url : nil
        nativeLoad = userInitiated
        web.load(request)
        // Leave the address field (if this tab is showing), so it shows the trimmed address of the new page.
        if let w = web.window, w.firstResponder is NSTextView { w.makeFirstResponder(web) }
    }

    func showStart() {
        homeAttempt = nil
        if kind != .srn { swap(to: .srn) } // the start page's links are srn links
        dropForwardOnCommit = true
        isStartPage = true
        if let n = web.loadHTMLString(startPage(isPrivate: context.profile.isPrivate), baseURL: nil) { generatedNavigation = (n, .start, nil, nil) }
        changed()
    }

    /// Opens the homepage (default srn://main.site); when it cannot load and verify, shows the start page instead.
    func goHome() {
        let h = Settings.shared.homepage
        guard !h.isEmpty, let u = SuggestionEngine.normalize(h), tabKind(for: u) != nil else { showStart(); return }
        load(u)
        homeAttempt = u
    }

    /// Called when a load ends: a homepage that did not verify (srn) or failed falls back to the start page.
    private func checkHomeFallback(failed: Bool) {
        guard homeAttempt != nil else { return }
        homeAttempt = nil
        // Judge the page that finally loaded (a redirect to another host is fine): srn must verify, web must be a real
        // https page (not our warning or error page).
        let ok = !failed && (kind == .web ? currentGenerated == nil && web.url?.scheme == "https" : verified != nil || identity == .keyChanged || identity == .wallet)
        if !ok { showStart() }
    }

    private func showGenerated(_ g: Generated, url: URL, html: String, nonce: String? = nil) {
        simulatedURL = url
        let n = web.loadSimulatedRequest(URLRequest(url: url), responseHTML: html)
        generatedNavigation = (n, g, url, nonce)
    }

    private func showHTTPWarning(_ url: URL, reason: String) {
        let nonce = UUID().uuidString
        context.log.beginPage(url: url.absoluteString)
        context.log.record(method: "NAV", url: url.absoluteString, isMainDocument: true, outcome: .blockedNavigation,
                           detail: "plain http: not loaded (https-only); " + reason)
        showGenerated(.httpWarning, url: url, html: httpWarningPage(url: url, reason: reason, nonce: nonce), nonce: nonce)
    }

    // MARK: Zoom

    /// Per-site zoom key: the srn host, or "https:"/"http:" + host for web pages (so the two never share a setting).
    var zoomHost: String? {
        guard !isStartPage, let u = web.url, let h = u.host?.lowercased(), let s = u.scheme?.lowercased() else { return nil }
        switch s { case "srn": return h; case "https", "http": return s + ":" + h; default: return nil }
    }

    func applyZoom() {
        let z = zoomHost.map { context.profile.zoom.zoom(forHost: $0) } ?? 1.0
        if abs(web.pageZoom - z) > 0.001 { web.pageZoom = z }
    }

    func zoom(_ dir: Int) {
        let z = dir == 0 ? 1.0 : ZoomStore.step(from: web.pageZoom, up: dir > 0)
        web.pageZoom = z
        if let h = zoomHost { context.profile.zoom.setZoom(z, forHost: h) }
        changed()
    }

    // MARK: Navigation policy (LinkPolicy.swift decides; this applies and logs)

    private func request(_ action: WKNavigationAction, isMain: Bool) -> NavigationRequest {
        let ep = action.request.url.map(Tab.endpoint) ?? ""
        // A loop: the exact http URL we upgraded comes back (an https -> http redirect), or a chain of upgrades in one
        // navigation reaches 3. Another http URL on the same endpoint (a second click) is upgraded on its own.
        let same = upgrade.map(Tab.withoutFragment) == action.request.url.map(Tab.withoutFragment)
        let looping = upgrade != nil && web.isLoading && (same || upgradeHops >= 3)
        return NavigationRequest(url: action.request.url, navigationType: action.navigationType, isMainFrame: isMain,
                                 isUserInitiated: isUserInitiated(action), kind: kind,
                                 walletEntryAllowed: walletDestination == action.request.url || (action.sourceFrame.isMainFrame &&
                                    ((Wallet.page(web.url) && Wallet.page(action.sourceFrame.request.url)) ||
                                     (isStartPage && action.navigationType == .linkActivated && isUserInitiated(action)))),
                                 httpAllowed: httpAllowed.contains(ep), upgradeFailed: failedUpgrades.contains(ep) || looping)
    }

    func webView(_ webView: WKWebView, decidePolicyFor action: WKNavigationAction,
                 decisionHandler: @escaping (WKNavigationActionPolicy) -> Void) {
        guard webView === web else { decisionHandler(.cancel); return } // a parked view stays where it is
        let isMain = action.targetFrame?.isMainFrame ?? true
        if isMain, let s = simulatedURL, action.request.url == s {
            simulatedURL = nil // our own warning or error page
            decisionHandler(.allow)
            return
        }
        if isMain {
            mainNavUserInitiated = nativeLoad || isUserInitiated(action) || action.navigationType == .backForward || action.navigationType == .reload
            nativeLoad = false
        }
        let decision = decideNavigation(request(action, isMain: isMain))
        if isMain { walletDestination = nil }
        if isMain, case .allow = decision { dropForwardOnCommit = action.navigationType != .backForward && action.navigationType != .reload }
        if action.shouldPerformDownload {
            // <a download>: only a real user click starts it, and only for URLs this view may load.
            let schemes = kind == .srn ? ["srn", "blob", "data"] : ["https", "http", "blob", "data"]
            if case .allow = decision, isUserInitiated(action), schemes.contains(action.request.url?.scheme ?? "") {
                decisionHandler(.download)
            } else if case .httpWarning(let u) = decision, isUserInitiated(action) {
                decisionHandler(.cancel) // https failed here before: the same consent page as a click on the link
                showHTTPWarning(u, reason: "an earlier https attempt failed in this tab")
            } else if case .upgradeToHTTPS(let u) = decision, isUserInitiated(action) {
                decisionHandler(.cancel) // https-only: the same file over https
                web.startDownload(using: URLRequest(url: u)) { [weak self] d in
                    guard let self else { return }
                    DownloadManager.shared.track(d, profile: self.profile)
                    self.owner?.tabDidStartDownload(self)
                }
            } else {
                decisionHandler(.cancel)
                context.log.record(method: "GET", url: action.request.url?.absoluteString ?? "?", isMainDocument: isMain, outcome: .blockedNavigation,
                                   detail: "download without a user click was not started")
            }
            return
        }
        // 1: a fragment-only change (#anchor, location.hash) is the same document: keep the log and in-flight loads.
        if case .allow = decision, isMain, action.navigationType != .reload, action.navigationType != .formSubmitted,
           action.navigationType != .formResubmitted, (action.request.httpMethod ?? "GET").uppercased() == "GET",
           let u = action.request.url, let cur = web.url, u.fragment != nil, Tab.withoutFragment(u) == Tab.withoutFragment(cur) {
            decisionHandler(.allow)
            return
        }
        handle(decision, request: action.request, isMain: isMain, decisionHandler: decisionHandler)
    }

    private func handle(_ decision: NavigationDecision, request: URLRequest, isMain: Bool, decisionHandler: (WKNavigationActionPolicy) -> Void) {
        let url = request.url
        switch decision {
        case .allow:
            if isMain, let u = url, tabKind(for: u) != nil {
                isStartPage = false
                context.pendingKeyChange = nil
                context.log.beginPage(url: u.absoluteString)
            }
            decisionHandler(.allow)
        case .block(let why):
            decisionHandler(.cancel)
            context.log.record(method: "NAV", url: url?.absoluteString ?? "?", isMainDocument: isMain, outcome: .blockedNavigation, detail: why)
        case .openWebTab(let u):
            decisionHandler(.cancel)
            context.log.record(method: "NAV", url: u.absoluteString, isMainDocument: true, outcome: .openedWebTab,
                               detail: "you clicked a web link: opened in a new tab (classical TLS, not SRN)")
            _ = owner?.tab(self, openNewTabWith: nil, kind: .web, request: URLRequest(url: u))
        case .switchToSRN(let u):
            decisionHandler(.cancel)
            DispatchQueue.main.async { [weak self] in self?.load(u) }
        case .upgradeToHTTPS(let u):
            decisionHandler(.cancel)
            let userInitiated = mainNavUserInitiated
            let original = url
            let hops = upgrade != nil && web.isLoading ? upgradeHops + 1 : 1
            var secure = request // same method, body and headers (a POST form stays a POST)
            secure.url = u
            DispatchQueue.main.async { [weak self] in
                guard let self else { return }
                self.load(secure, userInitiated: userInitiated, upgrading: true)
                self.upgrade = original
                self.upgradeHops = hops
            }
        case .httpWarning(let u):
            decisionHandler(.cancel)
            let reason = upgrade != nil ? "the https address sent the browser back to http" : "an earlier https attempt failed in this tab"
            upgrade = nil
            DispatchQueue.main.async { [weak self] in self?.showHTTPWarning(u, reason: reason) }
        case .confirmExternal(let u):
            decisionHandler(.cancel)
            owner?.tab(self, confirmExternal: u)
        }
    }

    static func withoutFragment(_ u: URL) -> String {
        var c = URLComponents(url: u, resolvingAgainstBaseURL: false)
        c?.fragment = nil
        return c?.string ?? u.absoluteString
    }

    func webView(_ webView: WKWebView, decidePolicyFor response: WKNavigationResponse,
                 decisionHandler: @escaping (WKNavigationResponsePolicy) -> Void) {
        guard webView === web else { decisionHandler(.cancel); return }
        let http = response.response as? HTTPURLResponse
        let attachment = (http?.value(forHTTPHeaderField: "Content-Disposition") ?? "").lowercased().hasPrefix("attachment")
        if response.isForMainFrame { freshResponse = true }
        let downloadable = kind == .srn ? ["srn"] : ["https", "http"]
        if downloadable.contains(response.response.url?.scheme ?? ""), response.isForMainFrame, !response.canShowMIMEType || attachment {
            if mainNavUserInitiated {
                decisionHandler(.download)
            } else {
                decisionHandler(.cancel)
                context.log.record(method: "GET", url: response.response.url?.absoluteString ?? "?", isMainDocument: true, outcome: .blockedNavigation,
                                   detail: "the page tried to start a download without a click; not started")
            }
        } else if !response.isForMainFrame && (!response.canShowMIMEType || attachment) {
            // A hidden frame must not drop files into Downloads.
            decisionHandler(.cancel)
        } else {
            decisionHandler(.allow)
        }
    }

    func webView(_ webView: WKWebView, navigationAction: WKNavigationAction, didBecome download: WKDownload) {
        DownloadManager.shared.track(download, profile: context.profile)
        owner?.tabDidStartDownload(self)
    }

    func webView(_ webView: WKWebView, navigationResponse: WKNavigationResponse, didBecome download: WKDownload) {
        DownloadManager.shared.track(download, profile: context.profile)
        owner?.tabDidStartDownload(self)
    }

    func webView(_ webView: WKWebView, createWebViewWith c: WKWebViewConfiguration, for action: WKNavigationAction,
                 windowFeatures: WKWindowFeatures) -> WKWebView? {
        guard webView === web else { return nil }
        let decision = decideNavigation(request(action, isMain: true))
        switch decision {
        case .allow where Wallet.page(action.request.url):
            _ = owner?.tab(self, openNewTabWith: nil, kind: .srn, request: action.request)
            return nil
        case .allow where tabKind(for: action.request.url) == kind:
            return owner?.tab(self, openNewTabWith: c, kind: kind, request: nil) // same kind: WebKit's view (keeps window.opener)
        case .allow where kind == .web && (action.request.url?.absoluteString ?? "about:blank").lowercased() == "about:blank":
            return owner?.tab(self, openNewTabWith: c, kind: .web, request: nil) // window.open('') then location: sign-in pop-ups
        case .openWebTab(let u):
            context.log.record(method: "NAV", url: u.absoluteString, isMainDocument: true, outcome: .openedWebTab,
                               detail: "you clicked a web link: opened in a new tab (classical TLS, not SRN)")
            _ = owner?.tab(self, openNewTabWith: nil, kind: .web, request: URLRequest(url: u))
        case .upgradeToHTTPS, .httpWarning:
            // The new tab runs its own https-only flow on the http address (upgrade, then the warning if that fails).
            if isUserInitiated(action) { _ = owner?.tab(self, openNewTabWith: nil, kind: .web, request: action.request) } // POST body included
        case .switchToSRN(let u):
            _ = owner?.tab(self, openNewTabWith: nil, kind: .srn, request: URLRequest(url: u))
        case .confirmExternal(let u):
            owner?.tab(self, confirmExternal: u)
        case .block(let why):
            context.log.record(method: "NAV", url: action.request.url?.absoluteString ?? "?", isMainDocument: true, outcome: .blockedNavigation, detail: "new window: " + why)
        default: break
        }
        return nil
    }

    func webView(_ webView: WKWebView, runOpenPanelWith parameters: WKOpenPanelParameters, initiatedByFrame frame: WKFrameInfo,
                 completionHandler: @escaping ([URL]?) -> Void) {
        guard webView === web, let w = web.window else { completionHandler(nil); return }
        let panel = NSOpenPanel()
        panel.allowsMultipleSelection = parameters.allowsMultipleSelection
        panel.canChooseDirectories = parameters.allowsDirectories
        panel.canChooseFiles = true
        panel.message = "Choose a file to send to \(frame.securityOrigin.host)"
        panel.beginSheetModal(for: w) { r in completionHandler(r == .OK ? panel.urls : nil) }
    }

    func webViewDidClose(_ webView: WKWebView) { if webView === web { owner?.tabWantsClose(self) } }

    func webView(_ webView: WKWebView, runJavaScriptAlertPanelWithMessage message: String, initiatedByFrame frame: WKFrameInfo,
                 completionHandler: @escaping () -> Void) {
        guard webView === web else { completionHandler(); return }
        let a = NSAlert()
        a.messageText = "\(frame.securityOrigin.host) says"
        a.informativeText = message
        if let w = web.window { a.beginSheetModal(for: w) { _ in completionHandler() } } else { completionHandler() }
    }

    func webView(_ webView: WKWebView, runJavaScriptConfirmPanelWithMessage message: String, initiatedByFrame frame: WKFrameInfo,
                 completionHandler: @escaping (Bool) -> Void) {
        guard webView === web else { completionHandler(false); return }
        let a = NSAlert()
        a.messageText = "\(frame.securityOrigin.host) asks"
        a.informativeText = message
        a.addButton(withTitle: "OK"); a.addButton(withTitle: "Cancel")
        if let w = web.window { a.beginSheetModal(for: w) { completionHandler($0 == .alertFirstButtonReturn) } } else { completionHandler(false) }
    }

    func webView(_ webView: WKWebView, didStartProvisionalNavigation navigation: WKNavigation!) { if webView === web { context.cancelWalletRequests(); changed() } }

    func webView(_ webView: WKWebView, didCommit navigation: WKNavigation!) {
        guard webView === web else { return }
        simulatedURL = nil
        committedURL = webView.url
        if dropForwardOnCommit { dropForward(); dropForwardOnCommit = false }
        let current = webView.backForwardList.currentItem
        let item = current.map(ObjectIdentifier.init)
        generatedItems.removeAll { $0.ref.item == nil }
        if let navigation, let g = generatedNavigation, navigation === g.nav {
            if let current {
                generatedItems.removeAll { $0.ref.item === current }
                generatedItems.append(GeneratedItem(ref: WeakItem(current), kind: g.kind, url: g.url, nonce: g.nonce))
            }
            isStartPage = g.kind == .start
            generatedNavigation = nil
        } else if let current {
            // Back/forward to one of our own pages keeps its meaning. A real response on that entry (a reload of a
            // warning or error page that now loads the site) means it is no longer ours.
            if kind == .web, generated(current) != nil, freshResponse { generatedItems.removeAll { $0.ref.item === current } }
            isStartPage = webView.url?.scheme != "srn" && generated(current) == .start
        } else {
            isStartPage = false
        }
        if webView.url?.scheme == "https" || webView.url?.scheme == "http", currentGenerated == nil, upgrade?.host?.lowercased() == webView.url?.host?.lowercased() {
            upgrade = nil // the https upgrade answered
        }
        if currentGenerated == nil { upgrade = nil; upgradeHops = 0 }
        let proof: VerifiedSite? = kind != .srn ? nil : freshResponse ? context.verifiedSite(for: webView.url) : item.flatMap { itemProofs[$0] }
        if let item { itemProofs[item] = proof } // nil removes: an entry without its own proof stays unverified
        freshResponse = false
        committed = webView.url.flatMap { u in u.host.map { ($0.lowercased(), proof) } }
        applyZoom()
        changed()
    }

    func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
        guard webView === web else { return }
        if historyWorthy, let u = webView.url {
            context.profile.history.recordVisit(url: u.absoluteString, title: webView.title)
        }
        fetchFaviconIfBookmarked()
        checkHomeFallback(failed: false)
        changed()
        onFinish?(webView, nil)
    }

    func webView(_ webView: WKWebView, didFail navigation: WKNavigation!, withError error: Error) {
        guard webView === web else { return }
        checkHomeFallback(failed: true)
        changed()
        onFinish?(webView, error)
    }

    func webView(_ webView: WKWebView, didFailProvisionalNavigation navigation: WKNavigation!, withError error: Error) {
        guard webView === web else { return }
        dropForwardOnCommit = false
        changed()
        // Cancelled navigations (policy .cancel, a download, a newer load) are not failures for the user.
        let ns = error as NSError
        if ns.domain == NSURLErrorDomain && ns.code == NSURLErrorCancelled { return }
        if ns.domain == "WebKitErrorDomain" && (ns.code == 102 || ns.code == 104) { return } // frame load interrupted / policy change
        if kind == .web {
            let failing = (ns.userInfo[NSURLErrorFailingURLErrorKey] as? URL) ?? webView.url
            if let original = upgrade {
                // HTTPS-only: the upgrade (or the https redirect chain it started) failed, so the plain-http address
                // goes behind the warning page.
                upgrade = nil
                upgradeHops = 0
                failedUpgrades.insert(Tab.endpoint(original))
                homeAttempt = nil
                showHTTPWarning(original, reason: ns.localizedDescription)
                onFinish?(webView, error)
                return
            }
            if let failing, ["https", "http"].contains(failing.scheme ?? "") {
                context.log.record(method: "GET", url: failing.absoluteString, isMainDocument: true, outcome: .bridgeError, detail: ns.localizedDescription)
                if homeAttempt == nil { showGenerated(.webError, url: failing, html: webErrorPage(url: failing, error: error)) }
            }
        }
        checkHomeFallback(failed: true)
        onFinish?(webView, error)
    }

    func webViewWebContentProcessDidTerminate(_ webView: WKWebView) {
        guard webView === web else { return }
        context.log.record(method: "—", url: webView.url?.absoluteString ?? "", isMainDocument: true, outcome: .bridgeError, detail: "the page's web process stopped; reloaded")
        webView.reload()
    }

    // MARK: Interstitial buttons (message from the isolated "srn-ui" world)

    func handleInterstitial(action: String, nonce: String, frame: WKFrameInfo, from webView: WKWebView?) {
        guard webView === web else { return }
        // "Edit address" on an error page only moves focus to the address bar: harmless, no nonce needed.
        if action == "edit" { if frame.isMainFrame { owner?.tabWantsAddressFocus(self) }; return }
        guard frame.isMainFrame else { return }
        if kind == .web {
            // The warning page's nonce belongs to its own history entry, so a warning restored by Back still works.
            guard let cur = web.backForwardList.currentItem,
                  let g = generatedItems.first(where: { $0.ref.item === cur && $0.kind == .httpWarning }),
                  let url = g.url, g.nonce == nonce, web.url == url else { return }
            switch action {
            case "continue":
                httpAllowed.insert(Tab.endpoint(url))
                load(url)
            case "back":
                if canGoBack { goBack() } else { showStart() }
            default: break
            }
            return
        }
        guard let p = context.pendingKeyChange, p.nonce == nonce, let h = web.url?.host?.lowercased(), bridgeHost(h) == p.name else { return }
        switch action {
        case "accept":
            context.profile.keys.acceptChange(name: p.name, newID: p.newID)
            context.pendingKeyChange = nil
            load(p.url)
        case "back":
            context.pendingKeyChange = nil
            if canGoBack { goBack() } else { showStart() }
        default: break
        }
    }

    /// --selftest-web: the nonce of the warning page showing, if it is bound to the current history entry.
    func webSelfTestWarningNonce() -> String? {
        guard kind == .web, let cur = web.backForwardList.currentItem else { return nil }
        return generatedItems.first { $0.ref.item === cur && $0.kind == .httpWarning && $0.url == web.url }?.nonce
    }

    // MARK: Find in page

    func find(_ text: String, backwards: Bool, completion: @escaping (Bool, Int) -> Void) {
        guard !text.isEmpty else { completion(false, 0); return }
        let cfg = WKFindConfiguration()
        cfg.backwards = backwards
        cfg.caseSensitive = false
        cfg.wraps = true
        web.find(text, configuration: cfg) { [weak self] r in
            self?.web.callAsyncJavaScript("const t = (document.body && document.body.innerText || '').toLowerCase(); let n = 0, i = 0; while ((i = t.indexOf(q, i)) !== -1) { n++; i += q.length; } return n;",
                                         arguments: ["q": text.lowercased()], in: nil, in: .defaultClient) { res in
                let n = (try? res.get()) as? Int ?? ((try? res.get()) as? NSNumber)?.intValue ?? 0
                completion(r.matchFound, n)
            }
        }
    }
}

/// Routes messages from the isolated "srn-ui" world (interstitial buttons) to the tab that owns the web view.
final class UIMessageRouter: NSObject, WKScriptMessageHandler {
    static let shared = UIMessageRouter()
    static let world = WKContentWorld.world(name: "srn-ui")

    static func install(on c: WKUserContentController) {
        let js = """
        (() => {
          const d = document.documentElement && document.documentElement.dataset;
          if (d && d.srnError) {
            const wireEdit = () => { const b = document.getElementById('srn-edit'); if (b) b.addEventListener('click', e => {
              if (e.isTrusted) window.webkit.messageHandlers.srnInterstitial.postMessage({action: 'edit', nonce: ''}); }); };
            if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', wireEdit); else wireEdit();
          }
          const n = d && d.srnInterstitial;
          if (!n) return;
          const wire = () => {
            for (const [id, act] of [['srn-back', 'back'], ['srn-accept', 'accept'], ['srn-continue', 'continue']]) {
              const b = document.getElementById(id);
              if (b) b.addEventListener('click', e => {
                if (!e.isTrusted) return;
                window.webkit.messageHandlers.srnInterstitial.postMessage({action: act, nonce: n});
              });
            }
          };
          if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', wire); else wire();
        })();
        """
        c.addUserScript(WKUserScript(source: js, injectionTime: .atDocumentEnd, forMainFrameOnly: true, in: world))
        c.add(shared, contentWorld: world, name: "srnInterstitial")
    }

    func userContentController(_ c: WKUserContentController, didReceive m: WKScriptMessage) {
        guard m.world == UIMessageRouter.world, let body = m.body as? [String: Any],
              let action = body["action"] as? String, let nonce = body["nonce"] as? String,
              let tab = Tab.tab(for: m.webView) else { return }
        tab.handleInterstitial(action: action, nonce: nonce, frame: m.frameInfo, from: m.webView)
    }
}
