// App delegate: windows (normal and private), the shared WebKit configuration, menus.
import Cocoa
import WebKit

final class AppDelegate: NSObject, NSApplicationDelegate, NSMenuDelegate {
    var windows: [BrowserWindow] = []
    var rules: WKContentRuleList?
    let handler = SRNSchemeHandler()
    private var pendingBridgeTimeout: String?
    var pendingURLs: [URL] = []
    var launched = false
    /// Set while --selftest-ui runs: a quit request in the middle (for example from outside input) is a failure.
    var uiTestRunning = false
    private let historyMenu = NSMenu(title: "History")
    private let bookmarksMenu = NSMenu(title: "Bookmarks")

    /// A fresh configuration per web view, by kind.
    /// srn: the srn scheme, the classical-web block list, no WebRTC, the blocked-load reporter and the interstitial
    /// button bridge (both in isolated worlds). web: plain WebKit networking (TLS), no srn scheme (an https page cannot
    /// load srn:// content), no block list, and the interstitial bridge for the http warning page.
    func makeConfiguration(kind: TabKind, dataStore: WKWebsiteDataStore) -> WKWebViewConfiguration {
        let c = WKWebViewConfiguration()
        c.websiteDataStore = dataStore
        c.preferences.javaScriptCanOpenWindowsAutomatically = false
        UIMessageRouter.install(on: c.userContentController)
        guard kind == .srn else { return c }
        c.userContentController.addScriptMessageHandler(WalletMessages(), contentWorld: .page, name: "wallet")
        c.setURLSchemeHandler(handler, forURLScheme: "srn")
        c.preferences.isFraudulentWebsiteWarningEnabled = false // Safe Browsing would contact classical servers
        if let r = rules { c.userContentController.add(r) }
        // Best effort: no WebRTC, so a page cannot open peer connections around SRN.
        c.userContentController.addUserScript(WKUserScript(
            source: "try{delete window.RTCPeerConnection;delete window.webkitRTCPeerConnection;delete window.RTCDataChannel}catch(e){}",
            injectionTime: .atDocumentStart, forMainFrameOnly: false))
        ClassicalBlockReporter.install(on: c.userContentController)
        return c
    }

    @discardableResult
    func newWindow(private isPrivate: Bool = false, url: URL? = nil) -> BrowserWindow {
        let w = BrowserWindow(profile: isPrivate ? Profile.makePrivate() : Profile.main)
        windows.append(w)
        if let last = windows.dropLast().last?.window, let win = w.window {
            win.setFrameTopLeftPoint(NSPoint(x: last.frame.minX + 26, y: last.frame.maxY - 26))
        }
        if let url { w.newTab(url: url) } else { w.newTab(home: true) } // a new window opens the homepage; new tabs the start page
        w.showWindow(nil)
        if let reason = pendingBridgeTimeout {
            pendingBridgeTimeout = nil
            if Bridge.shared.port == nil { showBridgeTimeout(reason) }
        }
        return w
    }

    func windowClosed(_ w: BrowserWindow) { windows.removeAll { $0 === w } }

    var keyBrowser: BrowserWindow? {
        (NSApp.keyWindow?.windowController as? BrowserWindow) ?? (NSApp.mainWindow?.windowController as? BrowserWindow) ?? windows.last
    }

    @objc func newWindowAction(_ s: Any?) { newWindow() }
    @objc func newPrivateWindow(_ s: Any?) { newWindow(private: true) }
    @objc func showWallet(_ sender: Any?) { open(Wallet.home, newTab: true) }
    @objc func newTabAction(_ s: Any?) { if let w = keyBrowser { w.newTab() } else { newWindow() } }
    @objc func showSettings(_ s: Any?) { SettingsWindowController.show() }
    @objc func showHistory(_ s: Any?) {
        // Only a browser window that is key or main counts; from Settings or Bookmarks, show the normal profile's history.
        let focused = (NSApp.keyWindow?.windowController as? BrowserWindow) ?? (NSApp.mainWindow?.windowController as? BrowserWindow)
        let opener = focused ?? windows.first { !$0.profile.isPrivate }
        let p = opener?.profile ?? Profile.main
        // Opens go to the window that showed this history (its profile), never to whatever window has focus later.
        HistoryWindowController.show(store: p.history) { [weak self, weak opener] u in
            if let opener { opener.newTab(url: u); opener.window?.makeKeyAndOrderFront(nil) }
            else if !p.isPrivate { self?.open(u, newTab: true) }
        }
    }
    @objc func showBookmarks(_ s: Any?) {
        BookmarksWindowController.show(store: Profile.main.bookmarks) { [weak self] u in self?.open(u, newTab: true) }
    }

    /// The name is exactly "SRN Browser"; the version appears only as "Version x" (CFBundleShortVersionString).
    @objc func showAbout(_ s: Any?) {
        let v = Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String ?? "?"
        let credits = NSAttributedString(string: "Opens srn:// sites over SRN/0.1 (post-quantum) and web sites over https (classical TLS).",
                                         attributes: [.font: NSFont.systemFont(ofSize: 11), .foregroundColor: NSColor.secondaryLabelColor])
        NSApp.orderFrontStandardAboutPanel(options: [.applicationName: "SRN Browser", .applicationVersion: v, .version: "", .credits: credits])
        NSApp.activate(ignoringOtherApps: true)
    }

    func open(_ url: URL, newTab: Bool) {
        guard let w = keyBrowser ?? windows.first(where: { !$0.profile.isPrivate }) else { newWindow(url: url); return }
        if newTab { w.newTab(url: url) } else { w.tab?.load(url) }
        w.window?.makeKeyAndOrderFront(nil)
    }

    private func showBridgeTimeout(_ reason: String) {
        guard let window = keyBrowser?.window else { pendingBridgeTimeout = reason; return }
        let alert = NSAlert()
        alert.messageText = reason
        alert.informativeText = "Check the bridge executable in Settings. SRN Browser will retry."
        alert.beginSheetModal(for: window)
    }

    func applicationDidFinishLaunching(_ n: Notification) {
        buildMenu()
        Bridge.shared.onStartupTimeout = { [weak self] reason in self?.showBridgeTimeout(reason) }
        Bridge.shared.start()
        // Block every classical-web load inside pages (subresources, frames, sockets).
        let json = ["^https?://", "^wss?://", "^ftp://"]
            .map { #"{"trigger":{"url-filter":"\#($0)"},"action":{"type":"block"}}"# }
            .joined(separator: ",")
        WKContentRuleListStore.default().compileContentRuleList(forIdentifier: "srn-only", encodedContentRuleList: "[" + json + "]") { list, err in
            if let err {
                // Fail closed: without the block list the srn-only guarantee does not hold.
                NSLog("content rules: \(err)")
                let a = NSAlert(); a.messageText = "SRN Browser could not install its http(s) block list"; a.runModal()
                exit(3)
            }
            self.rules = list
            self.launched = true
            let args = CommandLine.arguments
            if let i = args.firstIndex(of: "--selftest"), args.count > i + 2 {
                self.selfTest(url: args[i + 1], png: args[i + 2])
                return
            }
            if let i = args.firstIndex(of: "--selftest-web"), args.count > i + 1 {
                self.webSelfTest(dir: args[i + 1], dark: args.contains("--dark"))
                return
            }
            if let i = args.firstIndex(of: "--selftest-ui"), args.count > i + 1 {
                self.uiSelfTest(dir: args[i + 1], dark: args.contains("--dark"))
                return
            }
            let w = self.newWindow(url: self.pendingURLs.first)
            for u in self.pendingURLs.dropFirst() { w.newTab(url: u) }
            self.pendingURLs = []
            NSApp.activate(ignoringOtherApps: true)
        }
    }

    // srn:// links clicked in other apps open in a new tab.
    func application(_ app: NSApplication, open urls: [URL]) {
        let srn = urls.filter { $0.scheme == "srn" }
        guard launched else { pendingURLs += srn; return }
        for u in srn { open(u, newTab: true) }
    }

    func applicationShouldHandleReopen(_ s: NSApplication, hasVisibleWindows flag: Bool) -> Bool {
        if !flag && launched { newWindow() }
        return true
    }

    func applicationWillTerminate(_ n: Notification) {
        if uiTestRunning { print("SELFTEST-UI FAILED: the app was asked to quit before the test finished"); fflush(stdout); Bridge.shared.stop(); exit(1) }
        Profile.main.flush()
        Bridge.shared.stop()
    }
    func applicationShouldTerminateAfterLastWindowClosed(_ s: NSApplication) -> Bool { true }

    // MARK: Menus

    func buildMenu() {
        let main = NSMenu()
        func menu(_ title: String, _ items: [NSMenuItem], _ m: NSMenu? = nil) {
            let m = m ?? NSMenu(title: title)
            items.forEach { m.addItem($0) }
            let top = NSMenuItem(title: title, action: nil, keyEquivalent: "")
            top.submenu = m
            main.addItem(top)
        }
        func item(_ t: String, _ a: Selector?, _ k: String, _ mods: NSEvent.ModifierFlags = .command, target: AnyObject? = nil, tag: Int = 0) -> NSMenuItem {
            let i = NSMenuItem(title: t, action: a, keyEquivalent: k)
            i.keyEquivalentModifierMask = mods
            i.target = target
            i.tag = tag
            return i
        }
        menu("SRN Browser", [item("About SRN Browser", #selector(showAbout(_:)), "", target: self), .separator(),
                             item("Settings…", #selector(showSettings(_:)), ",", target: self), .separator(),
                             item("Hide SRN Browser", #selector(NSApplication.hide(_:)), "h"),
                             item("Hide Others", #selector(NSApplication.hideOtherApplications(_:)), "h", [.command, .option]),
                             item("Show All", #selector(NSApplication.unhideAllApplications(_:)), ""), .separator(),
                             item("Quit SRN Browser", #selector(NSApplication.terminate(_:)), "q")])
        menu("File", [item("New Tab", #selector(newTabAction(_:)), "t", target: self),
                      item("New Window", #selector(newWindowAction(_:)), "n", target: self),
                      item("New Private Window", #selector(newPrivateWindow(_:)), "n", [.command, .shift], target: self), .separator(),
                      item("Wallet", #selector(showWallet(_:)), "", target: self),
                      item("Open Location…", #selector(BrowserWindow.focusAddress), "l"),
                      item("Reopen Closed Tab", #selector(BrowserWindow.reopenClosedTab(_:)), "t", [.command, .shift]), .separator(),
                      item("Close Tab", #selector(BrowserWindow.closeTabAction(_:)), "w"),
                      item("Close Window", #selector(NSWindow.performClose(_:)), "w", [.command, .shift])])
        menu("Edit", [item("Undo", Selector(("undo:")), "z"), item("Redo", Selector(("redo:")), "z", [.command, .shift]), .separator(),
                      item("Cut", #selector(NSText.cut(_:)), "x"), item("Copy", #selector(NSText.copy(_:)), "c"),
                      item("Paste", #selector(NSText.paste(_:)), "v"), item("Select All", #selector(NSText.selectAll(_:)), "a"), .separator(),
                      item("Find…", #selector(BrowserWindow.showFind), "f"),
                      item("Find Next", #selector(BrowserWindow.findNext), "g"),
                      item("Find Previous", #selector(BrowserWindow.findPrevious), "g", [.command, .shift])])
        menu("View", [item("Reload Page", #selector(BrowserWindow.doReload), "r"),
                      item("Stop Loading", #selector(BrowserWindow.stopLoading), "."), .separator(),
                      item("Zoom In", #selector(BrowserWindow.zoomIn), "+"), item("Zoom In", #selector(BrowserWindow.zoomIn), "="),
                      item("Zoom Out", #selector(BrowserWindow.zoomOut), "-"), item("Actual Size", #selector(BrowserWindow.actualSize), "0"), .separator(),
                      item("Show Bookmarks Bar", #selector(BrowserWindow.toggleBookmarksBar), "b", [.command, .shift]), .separator(),
                      item("Site Identity", #selector(BrowserWindow.showIdentity), "i", [.command, .control]),
                      item("Connection Log", #selector(BrowserWindow.showConnectionLog), "l", [.command, .option]),
                      item("Downloads", #selector(BrowserWindow.showDownloads), "d", [.command, .option]), .separator(),
                      item("Web Inspector", #selector(BrowserWindow.showInspector), "i", [.command, .option]), .separator(),
                      item("Enter Full Screen", #selector(NSWindow.toggleFullScreen(_:)), "f", [.command, .control])])
        // The second "Zoom In" (⌘=) is a hidden alternate so both ⌘+ and ⌘= work.
        if let v = main.items.last?.submenu, v.items.count > 4 { v.items[4].isHidden = true; v.items[4].allowsKeyEquivalentWhenHidden = true }
        historyMenu.delegate = self
        menu("History", [], historyMenu)
        bookmarksMenu.delegate = self
        menu("Bookmarks", [], bookmarksMenu)
        var tabItems = [item("Minimize", #selector(NSWindow.performMiniaturize(_:)), "m"), item("Zoom", #selector(NSWindow.performZoom(_:)), ""), .separator(),
                        item("Show Next Tab", #selector(BrowserWindow.selectNextTab), "\t", .control),
                        item("Show Previous Tab", #selector(BrowserWindow.selectPreviousTab), "\t", [.control, .shift]),
                        item("Show Next Tab", #selector(BrowserWindow.selectNextTab), "}", [.command, .shift]),
                        item("Show Previous Tab", #selector(BrowserWindow.selectPreviousTab), "{", [.command, .shift]), .separator()]
        for n in 1...9 { tabItems.append(item(n == 9 ? "Last Tab" : "Tab \(n)", #selector(BrowserWindow.selectTabNumber(_:)), "\(n)", tag: n)) }
        let windowMenu = NSMenu(title: "Window")
        menu("Window", tabItems, windowMenu)
        for i in windowMenu.items where i.keyEquivalent == "}" || i.keyEquivalent == "{" { i.isHidden = true; i.allowsKeyEquivalentWhenHidden = true }
        NSApp.windowsMenu = windowMenu
        NSApp.mainMenu = main
    }

    func menuNeedsUpdate(_ m: NSMenu) {
        m.removeAllItems()
        let p = keyBrowser?.profile ?? Profile.main
        func add(_ t: String, _ a: Selector?, _ k: String = "", _ mods: NSEvent.ModifierFlags = .command, target: AnyObject? = nil) {
            let i = NSMenuItem(title: t, action: a, keyEquivalent: k)
            i.keyEquivalentModifierMask = mods
            i.target = target
            m.addItem(i)
        }
        func site(_ title: String, _ url: String) {
            let i = NSMenuItem(title: String((title.isEmpty ? displayAddress(url) : title).prefix(60)), action: #selector(openMenuURL(_:)), keyEquivalent: "")
            i.target = self
            i.representedObject = url
            i.toolTip = displayAddress(url)
            m.addItem(i)
        }
        if m === historyMenu {
            add("Back", #selector(BrowserWindow.goBack), "[")
            add("Forward", #selector(BrowserWindow.goForward), "]")
            add("Home", #selector(BrowserWindow.goHome), "h", [.command, .shift])
            m.addItem(.separator())
            add("Reopen Closed Tab", #selector(BrowserWindow.reopenClosedTab(_:)), "t", [.command, .shift])
            add("Show All History", #selector(showHistory(_:)), "y", target: self)
            let recent = p.history.recent(limit: 12)
            if !recent.isEmpty {
                m.addItem(.separator())
                let h = NSMenuItem(title: p.isPrivate ? "Recently visited (this private window)" : "Recently visited", action: nil, keyEquivalent: "")
                h.isEnabled = false
                m.addItem(h)
                recent.forEach { site($0.title, $0.url) }
            }
        } else {
            add("Bookmark This Page…", #selector(BrowserWindow.bookmarkPage), "d")
            add("Show All Bookmarks", #selector(showBookmarks(_:)), "b", [.command, .option], target: self)
            m.addItem(.separator())
            let all = p.bookmarks.all
            if all.isEmpty {
                let i = NSMenuItem(title: "No bookmarks yet", action: nil, keyEquivalent: "")
                i.isEnabled = false
                m.addItem(i)
            }
            all.prefix(40).forEach { site($0.title, $0.url) }
        }
    }

    @objc func openMenuURL(_ sender: NSMenuItem) {
        guard let s = sender.representedObject as? String, let u = URL(string: s) else { return }
        if let w = keyBrowser { w.tab?.load(u) } else { newWindow(url: u) }
    }
}

/// Renders a view (on an opaque window-background fill) to a PNG, for self-test screenshots of native UI.
func savePNG(_ v: NSView, _ path: String) {
    guard v.bounds.width > 0, v.bounds.height > 0, let rep = v.bitmapImageRepForCachingDisplay(in: v.bounds) else { return }
    v.cacheDisplay(in: v.bounds, to: rep)
    var bg = NSColor.windowBackgroundColor.cgColor
    v.effectiveAppearance.performAsCurrentDrawingAppearance { bg = NSColor.windowBackgroundColor.cgColor } // light or dark, as shown
    let out = NSImage(size: v.bounds.size)
    out.lockFocus()
    NSColor(cgColor: bg)!.setFill()
    NSRect(origin: .zero, size: v.bounds.size).fill()
    rep.draw(in: NSRect(origin: .zero, size: v.bounds.size), from: .zero, operation: .sourceOver, fraction: 1, respectFlipped: true, hints: nil)
    out.unlockFocus()
    if let tiff = out.tiffRepresentation, let r = NSBitmapImageRep(data: tiff), let d = r.representation(using: .png, properties: [:]) {
        try? d.write(to: URL(fileURLWithPath: path))
    }
}
