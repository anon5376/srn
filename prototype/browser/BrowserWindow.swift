// Browser window: tab strip in the title bar, toolbar with the smart address bar, bookmarks bar,
// find bar and the current tab's web view. Normal and private windows share this class.
import Cocoa
import WebKit

final class BrowserWindow: NSWindowController, NSWindowDelegate, TabOwner, TabStripDelegate, AddressBarDelegate {
    let profile: Profile
    let dataStore: WKWebsiteDataStore
    private(set) var tabs: [Tab] = []
    private(set) var current = 0
    private var closedTabs: [URL] = []

    let strip = TabStripView(frame: .zero)
    /// Reserves the strip's 40 pt at the top of the content. The strip itself lives in the title-bar view while
    /// windowed (content views under a title bar do not get clicks there) and in this slot in full screen.
    private lazy var stripSlot = FillView(profile.isPrivate ? Theme.stripPrivate : Theme.strip)
    let toolbar = FillView(Theme.toolbar)
    let address = AddressBarView(frame: .zero)
    let back = ChromeButton(symbolName: "arrow.left", tip: "Back (⌘[)", target: nil, action: #selector(goBack))
    let forward = ChromeButton(symbolName: "arrow.right", tip: "Forward (⌘])", target: nil, action: #selector(goForward))
    let reload = ChromeButton(symbolName: "arrow.clockwise", tip: "Reload (⌘R)", target: nil, action: #selector(doReload))
    let homeButton = ChromeButton(symbolName: "house", tip: "Home (⇧⌘H)", target: nil, action: #selector(goHome))
    let logButton = ChromeButton(symbolName: "list.bullet.rectangle.portrait", tip: "Connection log (⌥⌘L)", target: nil, action: #selector(showConnectionLog))
    let downloadsButton = ChromeButton(symbolName: "arrow.down.circle", tip: "Downloads (⌥⌘D)", target: nil, action: #selector(showDownloads))
    let bookmarksBar: BookmarksBarView
    let findBar = FindBar()
    let content = FillView(.textBackgroundColor)
    private var barHeight: NSLayoutConstraint!
    private var findHeight: NSLayoutConstraint!
    private(set) var popover: DropPanel?
    var onFinish: ((WKWebView, Error?) -> Void)? { didSet { tabs.forEach { $0.onFinish = onFinish } } }

    var tab: Tab? { tabs.indices.contains(current) ? tabs[current] : nil }
    var web: WKWebView? { tab?.web }
    private var app: AppDelegate? { NSApp.delegate as? AppDelegate }

    init(profile: Profile) {
        self.profile = profile
        dataStore = profile.isPrivate ? .nonPersistent() : .default()
        bookmarksBar = BookmarksBarView(store: profile.bookmarks, favicons: profile.favicons)
        let w = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 1200, height: 800),
                         styleMask: [.titled, .closable, .miniaturizable, .resizable, .fullSizeContentView], backing: .buffered, defer: false)
        w.titlebarAppearsTransparent = true
        w.titleVisibility = .hidden
        w.title = profile.isPrivate ? "Private window" : "SRN Browser"
        w.minSize = NSSize(width: 560, height: 360)
        w.collectionBehavior.insert(.fullScreenPrimary)
        w.tabbingMode = .disallowed
        if !profile.isPrivate { w.setFrameAutosaveName("SRNBrowserWindow") }
        super.init(window: w)
        w.delegate = self
        buildLayout()
        NotificationCenter.default.addObserver(self, selector: #selector(settingsChanged), name: .settingsChanged, object: nil)
        NotificationCenter.default.addObserver(self, selector: #selector(bookmarksChanged), name: .storeChanged, object: profile.bookmarks)
        NotificationCenter.default.addObserver(self, selector: #selector(downloadsChanged), name: .storeChanged, object: profile.downloads)
    }
    required init?(coder: NSCoder) { fatalError() }

    // MARK: Layout

    private func buildLayout() {
        guard let w = window else { return }
        let root = FillView(profile.isPrivate ? Theme.toolbarPrivate : Theme.toolbar)
        root.translatesAutoresizingMaskIntoConstraints = true
        w.contentView = root
        strip.delegate = self
        strip.isPrivate = profile.isPrivate
        address.delegate = self
        address.field.knownSRN = { [weak self] in self?.knownSRN ?? [] }
        for b in [back, forward, reload, homeButton, logButton, downloadsButton] { b.target = self }
        logButton.contentTintColor = Theme.dim
        downloadsButton.contentTintColor = Theme.dim
        toolbar.bottomLine = Theme.separator
        if profile.isPrivate {
            toolbar.fill = Theme.toolbarPrivate
            bookmarksBar.fill = Theme.toolbarPrivate
            address.isPrivate = true
        }

        let tools = hstack([back, forward, reload, homeButton, address, logButton, downloadsButton], spacing: 2)
        tools.setCustomSpacing(10, after: homeButton)
        tools.setCustomSpacing(10, after: address)
        toolbar.addSubview(tools)
        findBar.isHidden = true
        findBar.onFind = { [weak self] text, backwards in self?.find(text, backwards: backwards) }
        findBar.onClose = { [weak self] in self?.hideFind() }
        bookmarksBar.onOpen = { [weak self] u, newTab in if newTab { self?.newTab(url: u, select: false) } else { self?.tab?.load(u) } }
        bookmarksBar.onEdit = { [weak self] b, anchor in self?.editBookmark(b, isNew: false, anchor: anchor) }

        for v in [stripSlot, toolbar, bookmarksBar, findBar, content] as [NSView] { root.addSubview(v) }
        barHeight = bookmarksBar.heightAnchor.constraint(equalToConstant: Settings.shared.showBookmarksBar ? BarMetrics.height : 0)
        findHeight = findBar.heightAnchor.constraint(equalToConstant: 0)
        findHeight.priority = .required
        bookmarksBar.isHidden = !Settings.shared.showBookmarksBar
        NSLayoutConstraint.activate([
            stripSlot.topAnchor.constraint(equalTo: root.topAnchor), stripSlot.heightAnchor.constraint(equalToConstant: 40),
            toolbar.topAnchor.constraint(equalTo: stripSlot.bottomAnchor), toolbar.heightAnchor.constraint(equalToConstant: 44),
            bookmarksBar.topAnchor.constraint(equalTo: toolbar.bottomAnchor), barHeight,
            findBar.topAnchor.constraint(equalTo: bookmarksBar.bottomAnchor),
            content.topAnchor.constraint(equalTo: findBar.bottomAnchor), content.bottomAnchor.constraint(equalTo: root.bottomAnchor),
            tools.leadingAnchor.constraint(equalTo: toolbar.leadingAnchor, constant: 8),
            tools.trailingAnchor.constraint(equalTo: toolbar.trailingAnchor, constant: -8),
            tools.centerYAnchor.constraint(equalTo: toolbar.centerYAnchor),
        ])
        for v in [stripSlot, toolbar, bookmarksBar, findBar, content] as [NSView] {
            v.leadingAnchor.constraint(equalTo: root.leadingAnchor).isActive = true
            v.trailingAnchor.constraint(equalTo: root.trailingAnchor).isActive = true
        }
        // The find bar collapses to zero height when hidden.
        let fh = findBar.constraints.first { $0.firstAttribute == .height && $0.secondItem == nil }
        fh?.isActive = false
        findHeight.isActive = true
        address.setContentHuggingPriority(.defaultLow, for: .horizontal)
    }

    /// Centres the traffic lights in the taller title bar that holds the tab strip.
    func positionTrafficLights() {
        guard let w = window, !w.styleMask.contains(.fullScreen), let close = w.standardWindowButton(.closeButton),
              let container = close.superview?.superview else { return }
        let h: CGFloat = 40
        var f = container.frame
        f.size.height = h
        f.origin.y = w.frame.height - h
        container.frame = f
        for (i, t) in [NSWindow.ButtonType.closeButton, .miniaturizeButton, .zoomButton].enumerated() {
            if let b = w.standardWindowButton(t) { b.setFrameOrigin(NSPoint(x: 14 + CGFloat(i) * 20, y: (h - b.frame.height) / 2)) }
        }
        strip.leadingInset = 84
        place(strip, in: close.superview!, below: close)
    }

    private func place(_ v: NSView, in host: NSView, below sibling: NSView?) {
        guard v.superview !== host else { return }
        v.removeFromSuperview()
        if let sibling { host.addSubview(v, positioned: .below, relativeTo: sibling) } else { host.addSubview(v) }
        v.translatesAutoresizingMaskIntoConstraints = false
        NSLayoutConstraint.activate([
            v.leadingAnchor.constraint(equalTo: host.leadingAnchor), v.trailingAnchor.constraint(equalTo: host.trailingAnchor),
            v.topAnchor.constraint(equalTo: host.topAnchor), v.bottomAnchor.constraint(equalTo: host.bottomAnchor),
        ])
    }

    func windowDidResize(_ n: Notification) { positionTrafficLights() }
    func windowDidBecomeKey(_ n: Notification) { positionTrafficLights() }
    func windowWillEnterFullScreen(_ n: Notification) {
        strip.leadingInset = 10
        place(strip, in: stripSlot, below: nil) // the title bar hides in full screen; the strip stays visible
    }
    func windowDidExitFullScreen(_ n: Notification) { positionTrafficLights() }

    override func showWindow(_ sender: Any?) {
        super.showWindow(sender)
        positionTrafficLights()
    }

    // MARK: Tabs

    /// A new tab: loads url, or the homepage (home), or the start page. With a configuration (window.open from a
    /// page) it hosts WebKit's new web view of that kind instead.
    @discardableResult
    func newTab(url: URL? = nil, select: Bool = true, configuration: WKWebViewConfiguration? = nil, kind: TabKind? = nil,
                afterCurrent: Bool = false, home: Bool = false, deferLoad: Bool = false) -> Tab {
        let k = kind ?? tabKind(for: url) ?? .srn
        let ds = dataStore
        let t = Tab(kind: k, configuration: configuration, profile: profile) { [weak self] k in
            self?.app?.makeConfiguration(kind: k, dataStore: ds) ?? WKWebViewConfiguration()
        }
        t.owner = self
        t.onFinish = onFinish
        let index = afterCurrent && !tabs.isEmpty ? current + 1 : tabs.count
        tabs.insert(t, at: index)
        if index <= current && !tabs.isEmpty && tabs.count > 1 && !select { current += 1 }
        if configuration == nil && !deferLoad {
            if let url { t.load(url) } else if home { t.goHome() } else { t.showStart() }
        }
        if select { selectTab(index) } else { refreshStrip() }
        return t
    }

    func selectTab(_ i: Int) {
        guard tabs.indices.contains(i) else { return }
        popover?.close()
        let old = tab
        current = i
        if old !== tabs[i] || tabs[i].web.superview == nil {
            old?.web.removeFromSuperview()
            host(tabs[i].web)
        }
        refreshStrip()
        refreshChrome()
        if tabs[i].isStartPage || tabs[i].web.url == nil { window?.makeFirstResponder(address.field) } else { window?.makeFirstResponder(tabs[i].web) }
        if !findBar.isHidden { find(findBar.field.stringValue, backwards: false) }
    }

    private func host(_ wv: WKWebView) {
        content.addSubview(wv)
        NSLayoutConstraint.activate([
            wv.leadingAnchor.constraint(equalTo: content.leadingAnchor), wv.trailingAnchor.constraint(equalTo: content.trailingAnchor),
            wv.topAnchor.constraint(equalTo: content.topAnchor), wv.bottomAnchor.constraint(equalTo: content.bottomAnchor),
        ])
    }

    func closeTab(_ i: Int) {
        guard tabs.indices.contains(i) else { return }
        let t = tabs[i]
        if let u = t.web.url, t.canBookmark { closedTabs.append(u); if closedTabs.count > 25 { closedTabs.removeFirst() } }
        t.close()
        tabs.remove(at: i)
        if tabs.isEmpty { window?.close(); return }
        if i < current || current >= tabs.count { current = max(0, current - 1) }
        if i == current || current >= tabs.count { current = min(current, tabs.count - 1) }
        selectTab(current)
    }

    private func refreshStrip() {
        strip.setItems(tabs.map(model), selected: current)
    }

    private func model(_ t: Tab) -> TabItemModel {
        TabItemModel(title: t.displayTitle, identity: t.identity, isLoading: t.web.isLoading && !t.isStartPage)
    }

    // MARK: TabStripDelegate

    func stripSelect(_ index: Int) { if index != current { selectTab(index) } }
    func stripClose(_ index: Int) { closeTab(index) }
    func stripNewTab() { newTab() }
    func stripMove(from: Int, to: Int) {
        guard tabs.indices.contains(from), tabs.indices.contains(to) else { return }
        let sel = tab
        let t = tabs.remove(at: from)
        tabs.insert(t, at: to)
        current = sel.flatMap { s in tabs.firstIndex { $0 === s } } ?? to
        refreshStrip()
    }

    // MARK: TabOwner

    func tabDidChange(_ t: Tab) {
        guard let i = tabs.firstIndex(where: { $0 === t }) else { return }
        strip.update(i, model(t))
        if i == current { refreshChrome() }
    }

    func tab(_ t: Tab, openNewTabWith configuration: WKWebViewConfiguration?, kind: TabKind, request: URLRequest?) -> WKWebView? {
        if let i = tabs.firstIndex(where: { $0 === t }) { current = i }
        let n = newTab(url: nil, select: true, configuration: configuration, kind: kind, afterCurrent: true, deferLoad: request != nil)
        if let request { n.load(request) }
        return n.web
    }

    func tabDidSwapWebView(_ t: Tab, old: WKWebView) {
        guard t === tab else { return }
        let hadFocus = window?.firstResponder === old
        old.removeFromSuperview()
        host(t.web)
        if hadFocus { window?.makeFirstResponder(t.web) }
        refreshChrome()
    }

    func tabWantsClose(_ t: Tab) { if let i = tabs.firstIndex(where: { $0 === t }) { closeTab(i) } }

    func tab(_ t: Tab, confirmExternal url: URL) {
        guard !t.externalPromptOpen, let w = window else {
            t.context.log.record(method: "NAV", url: url.absoluteString, isMainDocument: true, outcome: .blockedNavigation, detail: "another confirmation is already open")
            return
        }
        t.externalPromptOpen = true
        let a = NSAlert()
        a.alertStyle = .informational
        let scheme = url.scheme?.lowercased() ?? ""
        a.messageText = scheme == "mailto" ? "Open this email link in your mail app?" : "Open this \(scheme): link with another app?"
        a.informativeText = "\(url.absoluteString)\n\nSRN Browser does not handle \(scheme): links; macOS will hand it to the app set for them."
        a.addButton(withTitle: "Open")
        a.addButton(withTitle: "Cancel")
        a.beginSheetModal(for: w) { r in
            t.externalPromptOpen = false
            if r == .alertFirstButtonReturn {
                t.context.log.record(method: "NAV", url: url.absoluteString, isMainDocument: true, outcome: .openedExternally, detail: "you confirmed: handed to macOS")
                NSWorkspace.shared.open(url)
            } else {
                t.context.log.record(method: "NAV", url: url.absoluteString, isMainDocument: true, outcome: .blockedNavigation, detail: "you declined to open it")
            }
        }
    }

    func tabWantsAddressFocus(_ t: Tab) { if t === tab { focusAddress() } }

    func tabDidStartDownload(_ t: Tab) {
        downloadsChanged()
        if t === tab { showDownloads() }
    }

    // MARK: Chrome state

    /// True when the identity button shows the SRN mark (only ever for a verified srn page).
    private(set) var markShown = false

    func refreshChrome() {
        guard let t = tab else { return }
        let w = t.web
        back.isEnabled = t.canGoBack
        forward.isEnabled = t.canGoForward
        let loading = w.isLoading && !t.isStartPage
        reload.image = symbol(loading ? "xmark" : "arrow.clockwise", 14, .regular, loading ? "Stop" : "Reload")
        reload.toolTip = loading ? "Stop loading (⌘.)" : "Reload (⌘R)"
        reload.action = loading ? #selector(stopLoading) : #selector(doReload)
        address.showURL(t.addressURL)
        address.setProgress(loading ? max(0.08, w.estimatedProgress) : nil)
        let (image, title, color, tip) = identityBadge(t)
        address.setIdentity(image: image, title: title, color: color, tip: tip)
        markShown = t.identity == .verified && srnMark != nil
        let canMark = t.canBookmark
        address.setStarred(canMark && profile.bookmarks.bookmark(forURL: t.web.url!.absoluteString) != nil, enabled: canMark)
        address.setZoom(t.zoomHost == nil ? 1 : w.pageZoom)
        let s = t.context.log.summary
        // The connection log covers srn pages: WebKit does not show this browser the requests of a classical web page.
        logButton.isEnabled = t.kind == .srn
        logButton.contentTintColor = t.kind == .srn && (s.blocked > 0 || s.failed > 0) ? Theme.caution : Theme.dim
        logButton.toolTip = t.kind == .web ? "The connection log covers srn pages; this is a classical web page"
            : "Connection log: \(s.verified) of \(s.total) requests verified over SRN" + (s.blocked > 0 ? ", \(s.blocked) classical blocked" : "") + " (⌥⌘L)"
        if window?.title != t.displayTitle {
            window?.title = t.displayTitle
            positionTrafficLights() // AppKit re-lays out the title bar when the title changes
        }
    }

    func identityBadge(_ t: Tab) -> (NSImage?, String, NSColor, String) {
        switch t.identity {
        case .verified:
            let v = t.verified
            let img = srnMark.map { tinted($0, Theme.verified, "Verified over SRN") }
            return (img, "", Theme.verified, "Verified over SRN: \(v?.name ?? shortID(v?.peer ?? "")) proved its post-quantum key. Click for details.")
        case .keyChanged:
            return (symbol("key.slash", 13, .semibold, "Key changed"), "Key changed", Theme.warning, "This name now points at a different server key")
        case .notVerified:
            return (symbol("exclamationmark.triangle.fill", 12, .semibold, "Not verified"), "Not verified", Theme.warning, "The server did not prove the identity in the address")
        case .notFound:
            return (symbol("questionmark.circle", 13, .regular, "Not found"), "Not found", Theme.dim, "No site answers at this address")
        case .offline:
            return (symbol("bolt.horizontal.circle", 13, .semibold, "Offline"), "Offline", Theme.warning, Bridge.shared.failure ?? "The SRN bridge is not running")
        case .connecting:
            return (symbol("circle.dotted", 13, .regular, "Connecting"), "", Theme.dim, "Connecting over SRN…")
        case .wallet:
            return (symbol("wallet.pass", 13, .regular, "Built-in wallet"), "Wallet", Theme.dim, "Built into SRN Browser")
        case .start:
            return (symbol("magnifyingglass", 12.5, .regular, "Address"), "", Theme.dim, "Enter a site name, a server key or a web address")
        case .tls:
            return (symbol("lock.fill", 12, .regular, "https"), "", Theme.dim, "https: classical TLS, not post-quantum and not SRN. Click for details.")
        case .tlsMixed:
            return (symbol("lock.trianglebadge.exclamationmark", 13, .regular, "Partly secure"), "", Theme.caution, "https, but part of this page was loaded without encryption")
        case .notSecure:
            return (symbol("lock.slash", 12, .regular, "Not secure"), "Not secure", Theme.warning, "Plain http: no encryption")
        case .httpBlocked:
            return (symbol("lock.slash", 12, .regular, "Not secure"), "Not secure", Theme.warning, "This site has no https; nothing was loaded")
        case .webFailed:
            return (symbol("exclamationmark.circle", 13, .regular, "Can't open"), "", Theme.dim, "This page could not be loaded")
        }
    }

    var badgeTitle: String { tab.map { identityBadge($0).3 } ?? "" }

    func identityInfo() -> IdentityInfo {
        let t = tab
        let site = t?.verified
        let known = site?.name.flatMap { n in t?.context.profile.keys.all.first { $0.name == n } }
        let host = t?.kind == .srn ? t?.web.url?.host?.lowercased() : nil
        return IdentityInfo(state: t?.identity ?? .start, url: t?.web.url, site: site, known: known,
                            alias: host.flatMap { h in aliasTarget(h).map { (host: h, target: $0) } }, tls: t?.tlsInfo,
                            firstVisit: known == nil, pending: t?.context.pendingKeyChange,
                            summary: t?.context.log.summary ?? ConnectionLog.Summary(total: 0, verified: 0, blocked: 0, failed: 0, allOverSRN: true),
                            bridgeFailure: Bridge.shared.failure, nameMode: Bridge.shared.nameMode)
    }

    @objc private func settingsChanged(_ n: Notification) {
        let show = Settings.shared.showBookmarksBar
        barHeight.constant = show ? BarMetrics.height : 0
        bookmarksBar.isHidden = !show
        tabs.forEach { $0.applyInspectable() }
    }
    @objc private func bookmarksChanged() { refreshChrome() }
    @objc private func downloadsChanged() {
        let active = profile.downloads.all.contains { $0.state == .inProgress }
        downloadsButton.image = symbol(active ? "arrow.down.circle.fill" : "arrow.down.circle", 14, .regular, "Downloads")
        downloadsButton.contentTintColor = active ? Theme.accent : Theme.dim
    }

    // MARK: AddressBarDelegate

    func addressBarCommit(_ text: String, suggestion: Suggestion?) {
        let target = suggestion.flatMap { URL(string: $0.url) } ?? addressBarResolve(text)
        guard let url = target, tabKind(for: url) != nil else { NSSound.beep(); return }
        // srn and http(s) both open in this tab; the tab swaps its web view when the kind changes.
        if tab == nil { newTab(url: url) } else { tab?.load(url) }
        window?.makeFirstResponder(web)
    }

    func addressBarSuggestions(for text: String) -> [Suggestion] {
        SuggestionEngine.suggest(text, history: profile.history.entries, bookmarks: profile.bookmarks.all, knownNames: knownNames)
    }

    func addressBarResolve(_ text: String) -> URL? {
        SuggestionEngine.normalize(text, knownSRN: knownSRN) ?? SuggestionEngine.searchURL(text)
    }

    func addressBarAutofill(for text: String) -> String? {
        SuggestionEngine.autofill(text, history: profile.history.entries, bookmarks: profile.bookmarks.all, knownNames: knownNames)
    }

    private var knownNames: [String] {
        var seen = Set<String>()
        return (SuggestionEngine.siteNames + profile.keys.knownNames).filter { seen.insert($0).inserted }
    }

    /// Hosts this profile knows as srn (typed without a scheme, they open over srn, not https).
    private var knownSRN: Set<String> {
        var s = Set(knownNames)
        for e in profile.history.entries.prefix(2000) where e.url.hasPrefix("srn://") { if let h = URL(string: e.url)?.host { s.insert(h) } }
        for b in profile.bookmarks.all where b.url.hasPrefix("srn://") { if let h = URL(string: b.url)?.host { s.insert(h) } }
        return s
    }

    func addressBarDidCancel() { window?.makeFirstResponder(web) }
    func addressBarIdentityClicked(_ sender: NSView) { showIdentity() }
    func addressBarStarClicked(_ sender: NSView) { bookmarkPage() }

    // MARK: Popovers

    @objc func showIdentity() {
        popover?.close()
        let v = IdentityView(identityInfo())
        v.onShowLog = { [weak self] in self?.popover?.close(); self?.showConnectionLog() }
        popover = showPanel(v, from: address.identity)
    }

    @objc func showConnectionLog() {
        guard let t = tab, t.kind == .srn else { return }
        popover?.close()
        popover = showPanel(ConnectionLogView(log: t.context.log), from: logButton, align: .trailing)
    }

    @objc func showDownloads() {
        popover?.close()
        popover = showPanel(DownloadsView(store: profile.downloads), from: downloadsButton, align: .trailing)
    }

    @objc func bookmarkPage() {
        guard let t = tab, let u = t.web.url, t.canBookmark else { NSSound.beep(); return }
        if let b = profile.bookmarks.bookmark(forURL: u.absoluteString) {
            editBookmark(b, isNew: false, anchor: address.star)
        } else {
            let b = profile.bookmarks.add(url: u.absoluteString, title: t.displayTitle, inBar: true)
            t.fetchFaviconIfBookmarked()
            editBookmark(b, isNew: true, anchor: address.star)
        }
    }

    private func editBookmark(_ b: Bookmark, isNew: Bool, anchor: NSView?) {
        guard let anchor else { return }
        popover?.close()
        let v = BookmarkEditView(store: profile.bookmarks, bookmark: b, isNew: isNew) { [weak self] in self?.popover?.close() }
        popover = showPanel(v, from: anchor, align: anchor === address.star ? .trailing : .leading)
    }

    // MARK: Find

    @objc func showFind() {
        findBar.isHidden = false
        findHeight.constant = 38
        window?.makeFirstResponder(findBar.field)
        findBar.field.currentEditor()?.selectAll(nil)
    }
    @objc func findNext() { if findBar.isHidden { showFind() } else { find(findBar.field.stringValue, backwards: false) } }
    @objc func findPrevious() { if findBar.isHidden { showFind() } else { find(findBar.field.stringValue, backwards: true) } }
    func hideFind() {
        findBar.isHidden = true
        findHeight.constant = 0
        window?.makeFirstResponder(web)
    }
    private func find(_ text: String, backwards: Bool) {
        tab?.find(text, backwards: backwards) { [weak self] found, n in self?.findBar.show(found: found, matches: n) }
    }

    // MARK: Menu actions (reached through the responder chain)

    @objc func newTabAction(_ s: Any?) { newTab() }
    @objc func closeTabAction(_ s: Any?) { closeTab(current) }
    @objc func reopenClosedTab(_ s: Any?) {
        guard let u = closedTabs.popLast() else { NSSound.beep(); return }
        newTab(url: u)
    }
    @objc func focusAddress() {
        window?.makeFirstResponder(address.field)
    }
    @objc func goBack() { tab?.goBack() }
    @objc func goForward() { tab?.goForward() }
    @objc func doReload() { if tab?.isStartPage == true { tab?.showStart() } else { web?.reload() } }
    @objc func stopLoading() { tab?.stop() }
    @objc func goHome() { tab?.goHome() }
    @objc func zoomIn() { tab?.zoom(1) }
    @objc func zoomOut() { tab?.zoom(-1) }
    @objc func actualSize() { tab?.zoom(0) }
    @objc func toggleBookmarksBar() { Settings.shared.showBookmarksBar.toggle() }
    @objc func selectNextTab() { if !tabs.isEmpty { selectTab((current + 1) % tabs.count) } }
    @objc func selectPreviousTab() { if !tabs.isEmpty { selectTab((current - 1 + tabs.count) % tabs.count) } }
    @objc func selectTabNumber(_ sender: NSMenuItem) { selectTab(sender.tag == 9 ? tabs.count - 1 : sender.tag - 1) }
    @objc func showHistory() { app?.showHistory(nil) }
    @objc func showInspector() {
        if !Settings.shared.inspectorEnabled { Settings.shared.inspectorEnabled = true }
        tab?.applyInspectable()
        guard let w = web else { return }
        let sel = NSSelectorFromString("_inspector")
        if w.responds(to: sel), let insp = w.perform(sel)?.takeUnretainedValue() as? NSObject {
            let show = NSSelectorFromString("show")
            if insp.responds(to: show) { insp.perform(show) }
        }
    }

    func validateMenuItem(_ item: NSMenuItem) -> Bool {
        switch item.action {
        case #selector(goBack): return tab?.canGoBack == true
        case #selector(goForward): return tab?.canGoForward == true
        case #selector(reopenClosedTab(_:)): return !closedTabs.isEmpty
        case #selector(bookmarkPage): return tab?.canBookmark == true
        case #selector(showConnectionLog): return tab?.kind == .srn
        case #selector(toggleBookmarksBar): item.title = Settings.shared.showBookmarksBar ? "Hide Bookmarks Bar" : "Show Bookmarks Bar"; return true
        case #selector(selectTabNumber(_:)): return item.tag == 9 ? !tabs.isEmpty : item.tag <= tabs.count
        case #selector(stopLoading): return web?.isLoading == true
        default: return true
        }
    }

    func windowWillClose(_ notification: Notification) {
        popover?.close()
        if let h = HistoryWindowController.shared, h.store === profile.history, profile.isPrivate {
            h.close()
            HistoryWindowController.shared = nil
        }
        tabs.forEach { $0.close() }
        tabs = []
        NotificationCenter.default.removeObserver(self)
        app?.windowClosed(self)
    }
}
