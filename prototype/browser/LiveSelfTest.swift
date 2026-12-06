// Live self-tests against the real network:
//   --selftest URL out.png   load an srn URL in a private window, report what the user would see, save screenshots, quit
//   --selftest-web DIR [--dark] dual-stack sequence: homepage, typed https, plain http warning, .site alias with a blocked
//                              https subresource, Back/Forward across the web-view swap, app name in menus and About
//   --selftest-ui DIR [--dark] walk the main UI states and save a screenshot of each (for design review)
import Cocoa
import WebKit

extension AppDelegate {
    func selfTest(url: String, png: String) {
        let w = newWindow(private: true)
        guard let tab = w.tab else { exit(2) }
        var done = false
        func report(_ line: String, code: Int32) {
            guard !done else { return }
            done = true
            print(line)
            fflush(stdout)
            Bridge.shared.stop()
            exit(code)
        }
        DispatchQueue.main.asyncAfter(deadline: .now() + 90) { report("SELFTEST timeout", code: 2) }
        let host = URL(string: url.contains("://") ? url : "srn://" + url)?.host?.lowercased() ?? ""
        let target = bridgeHost(host) // a .site alias is checked against the live name or server key behind it
        w.onFinish = { web, err in
            guard web.url?.scheme == "srn" else { return } // start page first
            w.onFinish = nil
            if let err { report("SELFTEST navigation error: \(err.localizedDescription)", code: 1); return }
            // First-use upload rule, live: forget this name's key in the private window only, then send a non-GET.
            // It must go out as a bodyless HEAD probe, save the key, and follow pinned to it (Srn-Expect-Peer).
            let named: Bool
            if case .name? = classifyHost(target) { named = true; tab.context.profile.keys.forget(name: target) } else { named = false }
            let js = """
            let firstUse = 0;
            if (\(named)) { try { firstUse = (await fetch('/srn-selftest-first-use', {method: 'OPTIONS'})).status; } catch (e) { firstUse = -1; } }
            let probe = 'blocked';
            try { await fetch('https://example.com/', {mode: 'no-cors'}); probe = 'LOADED'; } catch (e) {}
            let ws = 'blocked';
            try { const s = new WebSocket('wss://example.com/'); await new Promise(r => { s.onopen = () => { ws = 'OPEN'; r(); }; s.onerror = r; setTimeout(r, 1500); }); } catch (e) {}
            const imgs = [...document.images].map(i => i.complete && i.naturalWidth > 0);
            return JSON.stringify({title: document.title, origin: location.origin, links: document.links.length,
              css: document.styleSheets.length, imgsOK: imgs.filter(Boolean).length, imgs: imgs.length, httpProbe: probe, wsProbe: ws, firstUse,
              text: document.body.innerText.slice(0, 100)});
            """
            web.callAsyncJavaScript(js, arguments: [:], in: nil, in: .page) { result in
                let page: String
                switch result { case .success(let v): page = "\(v)"; case .failure(let e): page = "jsError(\(e.localizedDescription))" }
                // Outbound-link rule, live: a page-initiated https navigation must stay blocked and logged.
                let before = web.url
                web.evaluateJavaScript("location.href = 'https://example.com/'; 1") { _, _ in }
                DispatchQueue.main.asyncAfter(deadline: .now() + 1.0) {
                    let navBlocked = web.url == before
                    let s = tab.context.log.summary
                    let entries = tab.context.log.entries
                    let classical = entries.filter { $0.outcome == .blockedClassical }.count
                    let navLogged = entries.contains { $0.outcome == .blockedNavigation && $0.url.hasPrefix("https://example.com") }
                    let probeAt = entries.firstIndex { $0.method == "HEAD" && $0.detail == "key check before sending" && $0.outcome == .verified }
                    let sentAt = entries.firstIndex { $0.method == "OPTIONS" && $0.url.hasSuffix("/srn-selftest-first-use") }
                    let firstUse = !named ? "n/a" : probeAt != nil && sentAt.map { $0 > probeAt! } == true
                        && entries[sentAt!].outcome == .verified && tab.context.profile.keys.lookup(target) != nil
                        ? "probed-then-pinned" : "FAILED(probe=\(probeAt != nil) sent=\(sentAt.map { "\(entries[$0].outcome)" } ?? "-"))"
                    let budget = ResponseBudget.shared.inUse
                    let v = tab.verified
                    let key: String = {
                        guard let n = v?.name, let p = v?.peer else { return v?.peer != nil ? "raw-id" : "-" }
                        switch tab.context.profile.keys.check(name: n, serverID: p) {
                        case .match: return "remembered"
                        case .firstUse: return "first-use"
                        case .changed: return "CHANGED"
                        }
                    }()
                    snapshotWindow(w) { img in
                        let wrote = writePNG(img, png)
                        let base = (png as NSString).deletingPathExtension
                        savePNG(w.toolbar, base + "-toolbar.png")
                        let iv = IdentityView(w.identityInfo())
                        iv.setFrameSize(iv.fittingSize)
                        iv.layoutSubtreeIfNeeded()
                        savePNG(iv, base + "-identity.png")
                        let shown = w.address.field.stringValue
                        w.window?.makeFirstResponder(w.address.field)
                        let focused = w.address.field.currentEditor()?.string ?? "(not focused)"
                        w.window?.makeFirstResponder(web)
                        let after = w.address.field.stringValue
                        let ident = identityLines(w.identityInfo())
                        report("SELFTEST url=\(web.url!.absoluteString) alias=\(aliasTarget(host) ?? "-") verified=\(v != nil) name=\(v?.name ?? "-") peer=\(v?.peer ?? "-") session=\(v?.session ?? "-")"
                               + " address=\"\(shown)\" addressFocused=\"\(focused)\" addressAfterBlur=\"\(after)\" mark=\(w.markShown) badge=\"\(w.badgeTitle)\" identity=\"\(([ident.title] + ident.lines).joined(separator: " | "))\""
                               + " key=\(key) log=\(s.total)/\(s.verified)verified/\(s.blocked)blocked/\(s.failed)failed allOverSRN=\(s.allOverSRN) classicalLogged=\(classical)"
                               + " pageNavToHttps=\(navBlocked ? "blocked" : "LEFT") navLogged=\(navLogged) firstUseUpload=\(firstUse)"
                               + " responseBudgetInUse=\(budget) page=\(page)"
                               + " screenshot=\(wrote ? "ok" : "FAILED")",
                               code: v != nil && navBlocked && wrote && (host.isEmpty || v?.name == target || v?.peer == target)
                                   && !firstUse.hasPrefix("FAILED") && budget == 0
                                   && page.contains("\"httpProbe\":\"blocked\"") && page.contains("\"wsProbe\":\"blocked\"") ? 0 : 1)
                    }
                }
            }
        }
        if let u = SuggestionEngine.normalize(url), u.scheme == "srn" { tab.load(u) } else { report("SELFTEST invalid url \(url)", code: 2) }
    }

    /// --selftest-web: the dual-stack rules, live, in a private window. Prints one line per check and exits 0 only if all pass.
    func webSelfTest(dir: String, dark: Bool) {
        uiTestRunning = true
        NSApp.appearance = NSAppearance(named: dark ? .darkAqua : .aqua)
        let suffix = dark ? "-dark" : "-light"
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
        let w = newWindow(private: true) // a new window opens the homepage (srn://main.site)
        w.window?.setFrame(NSRect(x: 100, y: 80, width: 1280, height: 820), display: true)
        var lines: [String] = [], failed = false
        func check(_ what: String, _ ok: Bool, _ detail: String) {
            if !ok { failed = true }
            lines.append("\(ok ? "PASS" : "FAIL")  \(what): \(detail)")
        }
        func finish() {
            print(lines.joined(separator: "\n") + "\nSELFTEST-WEB \(failed ? "FAILED" : "OK")")
            fflush(stdout)
            Bridge.shared.stop()
            exit(failed ? 1 : 0)
        }
        DispatchQueue.main.asyncAfter(deadline: .now() + 240) { check("timeout", false, "the sequence did not finish in 240 s"); finish() }
        func wait(_ timeout: Double, _ cond: @escaping () -> Bool, _ next: @escaping () -> Void) {
            let start = Date()
            func poll() {
                if !cond() && Date().timeIntervalSince(start) < timeout { DispatchQueue.main.asyncAfter(deadline: .now() + 0.25, execute: poll) }
                else { DispatchQueue.main.asyncAfter(deadline: .now() + 0.8, execute: next) }
            }
            DispatchQueue.main.asyncAfter(deadline: .now() + 0.4, execute: poll)
        }
        func shot(_ name: String, identity: Bool = false, _ next: @escaping () -> Void) {
            if identity { w.showIdentity() }
            DispatchQueue.main.asyncAfter(deadline: .now() + (identity ? 0.8 : 0.1)) {
                snapshotWindow(w) { img in
                    let path = (dir as NSString).appendingPathComponent(name + suffix + ".png")
                    check("screenshot \(name)", writePNG(img, path), path)
                    w.popover?.close()
                    next()
                }
            }
        }
        func ident() -> String { let i = identityLines(w.identityInfo()); return ([i.title] + i.lines).joined(separator: " | ") }
        guard let t = w.tab else { exit(2) }
        let postKey = siteAliases["post.site"] ?? ""

        // 0: the homepage srn://main.site, through the .site table, verified at post's server key.
        wait(60, { t.web.url?.host == "main.site" && !t.web.isLoading && t.identity != .connecting }) {
            check("homepage", t.web.url?.absoluteString == "srn://main.site/" && t.verified?.peer == postKey && w.markShown,
                  "url=\(t.web.url?.absoluteString ?? "-") peer=\(t.verified?.peer ?? "-") mark=\(w.markShown) address=\"\(w.address.field.stringValue)\"")
            shot("20-home") {
                // 1: typing "example.com" opens https in this tab (web view swapped), padlock, no SRN mark.
                w.addressBarCommit("example.com", suggestion: nil)
                wait(40, { t.kind == .web && t.web.url?.host == "example.com" && !t.web.isLoading }) {
                    check("typed example.com goes to https", t.web.url?.absoluteString == "https://example.com/" && t.kind == .web,
                          "url=\(t.web.url?.absoluteString ?? "-") kind=\(t.kind)")
                    check("https padlock, no SRN mark", t.identity == .tls && !w.markShown && t.tlsInfo != nil,
                          "identity=\(t.identity) mark=\(w.markShown) badge=\"\(w.badgeTitle)\"")
                    check("https address display", w.address.field.stringValue == "example.com", "\"\(w.address.field.stringValue)\"")
                    check("https identity panel", ident().contains("Not post-quantum") && ident().contains("example.com"), ident())
                    check("no connection log for web pages", !w.logButton.isEnabled, "log button enabled=\(w.logButton.isEnabled)")
                    shot("21-https", identity: true) {
                        // 2: plain http: the https upgrade fails (nothing listens on port 47999), so the warning page shows.
                        w.addressBarCommit("http://127.0.0.1:47999/", suggestion: nil)
                        wait(30, { t.identity == .httpBlocked }) {
                            check("plain http shows the warning", t.identity == .httpBlocked && t.web.url?.absoluteString == "http://127.0.0.1:47999/",
                                  "identity=\(t.identity) url=\(t.web.url?.absoluteString ?? "-") address=\"\(w.address.field.stringValue)\"")
                            t.web.evaluateJavaScript("!!document.getElementById('srn-continue')") { r, _ in
                                check("warning page offers continue over http", (r as? Bool) == true, "\(r ?? "nil")")
                                shot("22-http-warning") {
                                    // 3: post.site (srn, via the table) swaps back to an srn view; an https image and fetch stay blocked.
                                    w.addressBarCommit("post.site", suggestion: nil)
                                    wait(60, { t.kind == .srn && t.web.url?.host == "post.site" && !t.web.isLoading && t.identity != .connecting }) {
                                        check("post.site opens over srn at post's key", t.verified?.peer == postKey && t.verified?.name == nil && w.markShown,
                                              "url=\(t.web.url?.absoluteString ?? "-") peer=\(t.verified?.peer ?? "-") name=\(t.verified?.name ?? "-") mark=\(w.markShown)")
                                        check("srn address display", w.address.field.stringValue == "post.site", "\"\(w.address.field.stringValue)\"")
                                        check("alias honest in identity panel", ident().contains("Alias: post.site is not on chain yet"), ident())
                                        let js = "const i = new Image(); i.id = 'probe'; i.src = 'https://example.com/favicon.ico?srn-probe'; document.body.appendChild(i);"
                                            + "let f = 'blocked'; try { await fetch('https://example.com/?srn-probe', {mode: 'no-cors'}); f = 'LOADED'; } catch (e) {}"
                                            + "await new Promise(r => setTimeout(r, 1200)); return f + ',' + (i.naturalWidth > 0 ? 'IMG-LOADED' : 'img-blocked');"
                                        t.web.callAsyncJavaScript(js, arguments: [:], in: nil, in: .page) { r in
                                            let out = (try? r.get()).map { "\($0)" } ?? "jsError"
                                            let logged = t.context.log.entries.filter { $0.outcome == .blockedClassical }.count
                                            check("https subresource on an srn page is blocked", out == "blocked,img-blocked" && logged >= 1 && w.markShown,
                                                  "page=\(out) blockedClassical=\(logged) mark=\(w.markShown)")
                                            shot("23-srn-alias", identity: true) {
                                                // 4: Back returns to the parked web view (the warning page), Forward to the srn page with its proof.
                                                t.goBack()
                                                wait(10, { t.kind == .web }) {
                                                    check("back across the swap", t.kind == .web && t.identity == .httpBlocked, "kind=\(t.kind) identity=\(t.identity)")
                                                    // The restored warning keeps its nonce: a trusted-path call with it is accepted, a wrong one is not.
                                                    let nonceOK = t.webSelfTestWarningNonce()
                                                    check("restored warning keeps its nonce", nonceOK != nil, "nonce=\(nonceOK ?? "nil")")
                                                    t.goForward()
                                                    wait(10, { t.kind == .srn }) {
                                                        check("forward across the swap keeps the proof", t.kind == .srn && t.identity == .verified && w.markShown,
                                                              "kind=\(t.kind) identity=\(t.identity) mark=\(w.markShown)")
                                                        let s = t.context.log.summary
                                                        check("forward restores that page's own connection log", s.verified >= 1 && s.blocked >= 2,
                                                              "verified=\(s.verified) blocked=\(s.blocked)")
                                                        // 5: the app name everywhere is exactly "SRN Browser".
                                                        let info = Bundle.main.infoDictionary ?? [:]
                                                        let appMenu = NSApp.mainMenu?.items.first?.submenu?.items.map(\.title) ?? []
                                                        let all = (NSApp.mainMenu?.items ?? []).flatMap { [$0.title] + ($0.submenu?.items.map(\.title) ?? []) }
                                                        check("bundle name", info["CFBundleName"] as? String == "SRN Browser" && info["CFBundleDisplayName"] as? String == "SRN Browser",
                                                              "\(info["CFBundleName"] ?? "-") / \(info["CFBundleDisplayName"] ?? "-")")
                                                        check("menus say SRN Browser", appMenu.contains("About SRN Browser") && appMenu.contains("Quit SRN Browser")
                                                              && !all.contains { $0.contains("2.0") }, appMenu.joined(separator: ", "))
                                                        self.showAbout(nil)
                                                        DispatchQueue.main.asyncAfter(deadline: .now() + 0.8) {
                                                            let about = NSApp.windows.first { $0.isVisible && !($0.windowController is BrowserWindow) && $0.parent == nil
                                                                && $0.contentView.map { allText($0).contains("SRN Browser") } == true }
                                                            let text = about?.contentView.map(allText) ?? []
                                                            check("About panel", text.contains("SRN Browser") && text.contains("Version 0.2") && !text.contains { $0.contains("2.0") },
                                                                  text.joined(separator: " | "))
                                                            if let v = about?.contentView { savePNG(v, (dir as NSString).appendingPathComponent("24-about" + suffix + ".png")) }
                                                            about?.close()
                                                            finish()
                                                        }
                                                    }
                                                }
                                            }
                                        }
                                    }
                                }
                            }
                        }
                    }
                }
            }
        }
    }

    /// Walks the states the design review needs and saves one PNG per state into dir.
    func uiSelfTest(dir: String, dark: Bool) {
        uiTestRunning = true
        NSApp.appearance = NSAppearance(named: dark ? .darkAqua : .aqua)
        let suffix = dark ? "-dark" : "-light"
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
        let tmp = FileManager.default.temporaryDirectory.appendingPathComponent("srn-ui-\(UUID().uuidString)")
        let profile = Profile(directory: tmp, defaultBookmarks: true) // a new profile: the default bookmarks bar
        profile.history.recordVisit(url: "srn://app.site/", title: "App")
        profile.history.recordVisit(url: "https://example.org/", title: "Example Domain")
        profile.history.recordVisit(url: "srn://fmmh6wc6om52rpk57nansdzed5w2ovsx62vg225kutmnpfs6a7oa/", title: "Notes (by id)")
        // A remembered key for blog.post that is not its real key, so visiting it shows the key-change interstitial.
        profile.keys.remember(name: "blog.post", serverID: "aaaabbbbccccddddeeeeffffgggghhhhiiiijjjjkkkkllllmmmm")
        let w = BrowserWindow(profile: profile)
        windows.append(w)
        w.window?.setFrame(NSRect(x: 80, y: 80, width: 1280, height: 820), display: true)
        w.newTab()
        w.showWindow(nil) // no activation: the test must not take the keyboard from other apps
        w.window?.orderFrontRegardless() // in front (not key), so WebKit runs the start page's animation frames
        var results: [String] = []
        var failed = false
        func shot(_ name: String, _ next: @escaping () -> Void) {
            snapshotWindow(w) { img in
                let path = (dir as NSString).appendingPathComponent(name + suffix + ".png")
                if writePNG(img, path) { results.append(path) } else { results.append("could not write \(path)"); failed = true }
                next()
            }
        }
        func waitIdle(_ t: Tab?, _ timeout: Double = 40, host: String? = nil, _ next: @escaping () -> Void) {
            let start = Date()
            func poll() {
                let wrongPage = host != nil && t?.web.url?.host != host
                if let t, (t.web.isLoading || t.web.url == nil || wrongPage) && Date().timeIntervalSince(start) < timeout {
                    DispatchQueue.main.asyncAfter(deadline: .now() + 0.25, execute: poll)
                } else {
                    DispatchQueue.main.asyncAfter(deadline: .now() + 0.8, execute: next)
                }
            }
            DispatchQueue.main.asyncAfter(deadline: .now() + 0.5, execute: poll)
        }
        func finish() {
            let shots = results.filter { $0.hasSuffix(".png") }
            print("SELFTEST-UI \(failed ? "FAILED" : "OK") wrote \(shots.count) screenshots:\n" + results.joined(separator: "\n"))
            fflush(stdout)
            profile.flush()
            try? FileManager.default.removeItem(at: tmp)
            Bridge.shared.stop()
            exit(failed ? 1 : 0)
        }
        DispatchQueue.main.asyncAfter(deadline: .now() + 240) { print("SELFTEST-UI timeout"); failed = true; finish() }

        // Tab overflow (no network): 25 tabs in the narrowest window; the selected last tab must stay reachable.
        do {
            let strip = TabStripView(frame: NSRect(x: 0, y: 0, width: 560, height: 40))
            strip.leadingInset = 84
            strip.setItems((0..<25).map { TabItemModel(title: "Tab \($0)", identity: .start, isLoading: false) }, selected: 24)
            strip.layoutSubtreeIfNeeded()
            let last = strip.items[24]
            let ok = !last.isHidden && last.frame.maxX <= strip.bounds.width && !strip.overflow.isHidden
            results.append("tab overflow (25 tabs at 560 pt): \(ok ? "selected tab visible, All tabs menu shown" : "FAILED last tab at \(last.frame) hidden=\(last.isHidden)")")
            if !ok { failed = true }
        }
        // Bookmarks bar (no network): the defaults are the four .site bookmarks, each with an icon and its full
        // address in the tooltip, and items that do not fit go into the overflow menu.
        do {
            let bar = w.bookmarksBar
            w.window?.layoutIfNeeded()
            bar.layoutSubtreeIfNeeded()
            let got = bar.items.map { "\($0.label.stringValue) \($0.bookmark.url)" }
            let want = BookmarkStore.defaults.map { "\($0.title) \($0.url)" }
            let iconsOK = bar.items.allSatisfy { $0.iconView.image != nil }
            let tipsOK = bar.items.allSatisfy { $0.toolTip?.contains($0.bookmark.url) == true }
            let ok = got == want && iconsOK && tipsOK && bar.overflow.isHidden && bar.items.allSatisfy { !$0.isHidden }
            results.append("bookmarks bar defaults: \(ok ? "Post, Notes, Blog, App (.site), icons, full-address tooltips, no overflow at 1280 pt" : "FAILED \(got) icons=\(iconsOK) tips=\(tipsOK) overflow=\(!bar.overflow.isHidden)")")
            if !ok { failed = true }
            // The defaults fit a bar at the window's minimum width; with three more (one long) a 420 pt bar overflows.
            let fitBar = BookmarksBarView(store: profile.bookmarks, favicons: profile.favicons)
            fitBar.frame = NSRect(x: 0, y: 0, width: 560, height: BarMetrics.height)
            fitBar.layoutSubtreeIfNeeded()
            let fitsAll = fitBar.overflow.isHidden
            let tight = Profile(directory: nil)
            let tightBar = BookmarksBarView(store: tight.bookmarks, favicons: tight.favicons)
            for b in profile.bookmarks.bar { tight.bookmarks.add(url: b.url, title: b.title) }
            tight.bookmarks.add(url: "srn://notes.site/key-continuity", title: "Key continuity and the post-quantum handshake, explained")
            tight.bookmarks.add(url: "https://example.org/", title: "Example Domain")
            tight.bookmarks.add(url: "srn://app.site/settings", title: "App settings")
            tightBar.reload()
            tightBar.frame = NSRect(x: 0, y: 0, width: 420, height: BarMetrics.height)
            tightBar.layoutSubtreeIfNeeded()
            let shown = tightBar.items.filter { !$0.isHidden }
            let menu = tightBar.overflowMenu().items.filter { !$0.isAlternate }.map(\.title)
            let truncated = tightBar.items.first { $0.bookmark.url.hasSuffix("key-continuity") }
            let ok2 = fitsAll && !tightBar.overflow.isHidden && !tightBar.hiddenItems.isEmpty && menu.count == tightBar.hiddenItems.count &&
                (shown.last?.frame.maxX ?? .infinity) <= tightBar.overflow.frame.minX && truncated?.isTruncated == true &&
                (truncated?.preferredWidth ?? .infinity) <= BarMetrics.maxLabel + 40
            // Drag to reorder ends in move(_:before:); right-click gives the four actions.
            let ids = tight.bookmarks.bar.map(\.id)
            tightBar.move(ids[3], before: ids[0])
            let movedFirst = tight.bookmarks.bar.first?.id == ids[3]
            tightBar.move(ids[3], before: nil)
            let movedLast = tight.bookmarks.bar.last?.id == ids[3]
            let menuTitles = tightBar.contextMenu(for: tight.bookmarks.bar[0], anchor: nil).items.map { $0.isSeparatorItem ? "-" : $0.title }
            let ok3 = movedFirst && movedLast && menuTitles == ["Open", "Open in New Tab", "-", "Edit…", "Delete"]
            results.append("bookmarks bar reorder and menu: \(ok3 ? "moves before an item and to the end; menu \(menuTitles)" : "FAILED first=\(movedFirst) last=\(movedLast) menu=\(menuTitles)")")
            if !ok3 { failed = true }
            results.append("bookmarks bar overflow: \(ok2 ? "4 defaults fit at 560 pt; at 420 pt \(shown.count) shown, » menu holds \(menu)" : "FAILED fitsAll=\(fitsAll) overflow=\(!tightBar.overflow.isHidden) hidden=\(tightBar.hiddenItems.count) menu=\(menu)")")
            if !ok2 { failed = true }
        }
        // Favicon capture (no network): the same grabber the tabs use, on a page that declares a data: SVG icon.
        let iconPage = WKWebView(frame: NSRect(x: 0, y: 0, width: 200, height: 200))
        let iconLoad = FaviconProbe()
        iconPage.navigationDelegate = iconLoad
        iconLoad.loaded = {
            FaviconGrabber.grab(iconPage) { png in
                let ok = png.flatMap { NSImage(data: $0) }.map { $0.representations.first?.pixelsWide == 32 } ?? false
                results.append("favicon from <link rel=icon>: \(ok ? "read and redrawn at 32 px" : "FAILED")")
                if !ok { failed = true }
                if let png { profile.favicons.set(png: png, forURL: "https://example.org/") } // test profile only: shows a favicon item in shot 09
                withExtendedLifetime((iconPage, iconLoad)) {} // the page must outlive its script call
            }
        }
        let svg = "<svg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 16 16'><rect width='16' height='16' rx='4' fill='%23E2572B'/><circle cx='8' cy='8' r='3.5' fill='white'/></svg>"
        iconPage.loadHTMLString("<!doctype html><link rel=icon sizes=any href=\"data:image/svg+xml,\(svg)\"><p>icon</p>", baseURL: nil)
        waitIdle(w.tab) {
          // The start page's particle opening ends at about 1.7 s (4 s fallback when WebKit throttles animation frames).
          let t0 = Date()
          func openingDone(_ next: @escaping () -> Void) {
              // Done = no intro class and no particle canvas. The test window is never activated, and WebKit throttles CSS
              // transitions there, so the last 0.5 s fade is then skipped to capture the final state the user sees.
              w.tab?.web.evaluateJavaScript("(() => { const busy = document.documentElement.classList.contains('intro') || !!document.getElementById('dots');"
                  + "if (!busy) { const s = document.createElement('style'); s.textContent = '*{transition:none!important}'; document.head.appendChild(s); } return busy; })()") { r, _ in
                  if (r as? Bool) == false || Date().timeIntervalSince(t0) > 8 {
                      results.append(String(format: "start page opening finished after %.1f s (%@)", Date().timeIntervalSince(t0), (r as? Bool) == false ? "done" : "STILL RUNNING"))
                      if (r as? Bool) != false { failed = true }
                      DispatchQueue.main.asyncAfter(deadline: .now() + 0.6, execute: next)
                  } else { DispatchQueue.main.asyncAfter(deadline: .now() + 0.2) { openingDone(next) } }
              }
          }
          openingDone {
            shot("01-start") {
                w.tab?.load(URL(string: "srn://notes.site/")!)
                w.newTab(url: URL(string: "srn://post.site/")!, select: false)
                w.newTab(url: URL(string: "srn://app.site/")!, select: false)
                results.append("tabs=\(w.tabs.count) selected=\(w.current) (want 3, 0)")
                if w.tabs.count != 3 || w.current != 0 { failed = true }
                // Clicks in the title-bar strip must reach the tabs: send a synthetic click (into this window only,
                // the real pointer does not move) to tab 2, check it got selected, then click tab 1 again.
                func click(_ i: Int) {
                    guard let win = w.window, w.strip.items.indices.contains(i) else { return }
                    let item = w.strip.items[i]
                    let p = item.convert(NSPoint(x: item.bounds.midX, y: item.bounds.midY), to: nil)
                    func ev(_ t: NSEvent.EventType) -> NSEvent? {
                        NSEvent.mouseEvent(with: t, location: p, modifierFlags: [], timestamp: ProcessInfo.processInfo.systemUptime,
                                           windowNumber: win.windowNumber, context: nil, eventNumber: 0, clickCount: 1, pressure: 1)
                    }
                    if let up = ev(.leftMouseUp) { NSApp.postEvent(up, atStart: false) }
                    if let down = ev(.leftMouseDown) { win.sendEvent(down) }
                }
                w.window?.layoutIfNeeded()
                w.strip.layoutSubtreeIfNeeded()
                click(1)
                let reached = w.current == 1
                click(0)
                results.append("tab strip click: \(reached && w.current == 0 ? "selects the clicked tab" : "DID NOT select (current=\(w.current))")")
                if !reached || w.current != 0 { failed = true }
                waitIdle(w.tab, host: "notes.site") {
                    w.tab?.web.evaluateJavaScript("fetch('https://example.com/x.js').catch(()=>{}); new Image().src='http://tracker.example/p.gif'; 1") { _, _ in }
                    DispatchQueue.main.asyncAfter(deadline: .now() + 2.5) {
                        results.append("selected before shot 02: \(w.current)")
                        shot("02-verified-tabs") {
                            w.window?.makeFirstResponder(w.address.field)
                            w.address.field.stringValue = "e"
                            w.address.field.currentEditor()?.selectedRange = NSRange(location: 1, length: 0)
                            NotificationCenter.default.post(name: NSControl.textDidChangeNotification, object: w.address.field,
                                                            userInfo: ["NSFieldEditor": w.address.field.currentEditor() as Any])
                            DispatchQueue.main.asyncAfter(deadline: .now() + 0.6) {
                                shot("03-suggestions") {
                                    w.window?.makeFirstResponder(w.web)
                                    w.showIdentity()
                                    DispatchQueue.main.asyncAfter(deadline: .now() + 0.8) {
                                        shot("04-identity") {
                                            w.popover?.close()
                                            w.showConnectionLog()
                                            DispatchQueue.main.asyncAfter(deadline: .now() + 0.8) {
                                                shot("05-connection-log") {
                                                    w.popover?.close()
                                                    w.tab?.load(URL(string: "srn://blog.post.site/")!) // key continuity under the alias target blog.post
                                                    waitIdle(w.tab) {
                                                        let ok = w.tab?.identity == .keyChanged
                                                        results.append("key-change interstitial shown: \(ok)")
                                                        if !ok { failed = true }
                                                        shot("06-key-change") {
                                                            w.tab?.load(URL(string: "srn://nosuch-site-zz/")!)
                                                            waitIdle(w.tab) {
                                                                shot("07-failed") {
                                                                    // The bar at a narrow window with long user bookmarks: truncation and the » menu.
                                                                    profile.bookmarks.add(url: "srn://notes.site/key-continuity", title: "Key continuity and the post-quantum handshake, explained")
                                                                    profile.bookmarks.add(url: "https://example.org/", title: "Example Domain")
                                                                    profile.bookmarks.add(url: "srn://app.site/settings", title: "App settings")
                                                                    var f = w.window!.frame; f.size.width = 640
                                                                    w.window?.setFrame(f, display: true)
                                                                    DispatchQueue.main.asyncAfter(deadline: .now() + 0.6) {
                                                                    let ok = !w.bookmarksBar.overflow.isHidden && !w.bookmarksBar.hiddenItems.isEmpty
                                                                    results.append("narrow window (640 pt): » menu \(ok ? "shown" : "NOT SHOWN") with \(w.bookmarksBar.hiddenItems.count) bookmarks")
                                                                    if !ok { failed = true }
                                                                    w.bookmarksBar.items.first { !$0.isHidden && $0.bookmark.url == "srn://notes.site/" }?.hovering = true // shows the hover highlight
                                                                    shot("09-bookmarks-narrow") {
                                                                    let p = w.newTab(url: nil)
                                                                    _ = p
                                                                    let pw = self.newWindow(private: true)
                                                                    pw.window?.setFrame(NSRect(x: 120, y: 60, width: 1280, height: 820), display: true)
                                                                    waitIdle(pw.tab) {
                                                                        snapshotWindow(pw) { img in
                                                                            let path = (dir as NSString).appendingPathComponent("08-private" + suffix + ".png")
                                                                            writePNG(img, path)
                                                                            results.append(path)
                                                                            finish()
                                                                        }
                                                                    }
                                                                    }
                                                                    }
                                                                }
                                                            }
                                                        }
                                                    }
                                                }
                                            }
                                        }
                                    }
                                }
                            }
                        }
                    }
                }
            }
          }
        }
    }
}

private final class FaviconProbe: NSObject, WKNavigationDelegate {
    var loaded: (() -> Void)?
    func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) { loaded?(); loaded = nil }
}

/// Every string shown in a view tree (labels and text views), for checks on native panels.
func allText(_ v: NSView) -> [String] {
    var out: [String] = []
    if let f = v as? NSTextField, !f.stringValue.isEmpty { out.append(f.stringValue) }
    if let t = v as? NSTextView, !t.string.isEmpty { out.append(t.string) }
    return out + v.subviews.flatMap(allText)
}

@discardableResult
func writePNG(_ img: NSImage?, _ path: String) -> Bool {
    guard let img, let tiff = img.tiffRepresentation, let rep = NSBitmapImageRep(data: tiff),
          let data = rep.representation(using: .png, properties: [:]) else { return false }
    return (try? data.write(to: URL(fileURLWithPath: path))) != nil
}

/// Draws a view hierarchy into the current graphics context at a given origin (window coordinates, unflipped).
private func drawView(_ v: NSView, at origin: NSPoint) {
    guard v.bounds.width > 0, let rep = v.bitmapImageRepForCachingDisplay(in: v.bounds) else { return }
    v.cacheDisplay(in: v.bounds, to: rep)
    rep.draw(in: NSRect(origin: origin, size: v.bounds.size), from: .zero, operation: .sourceOver, fraction: 1, respectFlipped: true, hints: nil)
}

/// A picture of the whole window as the user sees it: native chrome (with traffic lights), the page
/// (WebKit snapshot, since web content is not drawn by cacheDisplay), and any popover or suggestion panel on top.
func snapshotWindow(_ w: BrowserWindow, _ done: @escaping (NSImage?) -> Void) {
    guard let win = w.window, let contentView = win.contentView else { done(nil); return }
    contentView.layoutSubtreeIfNeeded()
    let cfg = WKSnapshotConfiguration()
    let web = w.web
    let finish: (NSImage?) -> Void = { pageImg in
        let size = win.frame.size
        let out = NSImage(size: size)
        out.lockFocus()
        win.effectiveAppearance.performAsCurrentDrawingAppearance {
            NSColor.windowBackgroundColor.setFill()
            NSRect(origin: .zero, size: size).fill()
            let frameView = contentView.superview ?? contentView
            drawView(frameView, at: .zero)
            if let pageImg, let web, web.window != nil {
                let r = web.convert(web.bounds, to: nil)
                pageImg.draw(in: r)
            }
            for child in (win.childWindows ?? []) where child.isVisible {
                if let cv = child.contentView {
                    let fv = cv.superview ?? cv
                    let o = NSPoint(x: child.frame.minX - win.frame.minX, y: child.frame.minY - win.frame.minY)
                    NSGraphicsContext.saveGraphicsState()
                    let sh = NSShadow()
                    sh.shadowColor = NSColor.black.withAlphaComponent(0.25)
                    sh.shadowBlurRadius = 14
                    sh.shadowOffset = NSSize(width: 0, height: -4)
                    sh.set()
                    NSColor.black.withAlphaComponent(0.01).setFill()
                    NSBezierPath(roundedRect: NSRect(origin: o, size: child.frame.size).insetBy(dx: 2, dy: 2), xRadius: 12, yRadius: 12).fill()
                    NSGraphicsContext.restoreGraphicsState()
                    drawView(fv, at: o)
                }
            }
        }
        out.unlockFocus()
        done(out)
    }
    if let web, web.window != nil { web.takeSnapshot(with: cfg) { img, _ in finish(img) } } else { finish(nil) }
}
