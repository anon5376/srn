import WebKit

func storeSelfTest() -> Int32 {
    dispatchPrecondition(condition: .onQueue(.main))
    var failures = 0
    func check(_ name: String, _ passed: Bool) {
        if !passed { failures += 1 }
        print("\(passed ? "PASS" : "FAIL")  \(name)")
    }
    let fm = FileManager.default
    let dir = fm.temporaryDirectory.appendingPathComponent("srn-stores-\(UUID().uuidString)", isDirectory: true)
    let a = String(repeating: "a", count: 52), b = String(repeating: "b", count: 52), c = String(repeating: "c", count: 52)
    let site = "srn://notes/", other = "srn://post/"
    let t = Date(timeIntervalSince1970: 1_000_000), later = t.addingTimeInterval(60)
    do {
        try fm.createDirectory(at: dir, withIntermediateDirectories: false)
        defer { try? fm.removeItem(at: dir) }
        let p = Profile(directory: dir)
        let account = String(repeating: "ab", count: 32)
        check("wallet deep link and native page", Wallet.page(URL(string: "srn://wallet.self/post.site")) &&
              SuggestionEngine.normalize("wallet.self/post.site")?.absoluteString == "srn://wallet.self/post.site" &&
              !["https://wallet.self/", "srn://wallet.self:9/", "srn://wallet.self.example/", "srn://wallet.self@other/"]
                .contains(where: { Wallet.page(URL(string: $0)) }))
        let transfer = WalletTransfer(account + "/" + account + "/1/" + String(repeating: "0", count: 32))
        let quote = ["network":"srn-localnet-1", "from":account, "to":account, "id":account, "txid":account, "amount":"0.00000001", "fee":"0.00001000", "total":"0.00001001"]
        check("wallet validates complete native quote", transfer?.checkedQuote(try JSONEncoder().encode(quote)) != nil)
        var wrongNetwork = quote; wrongNetwork["network"] = "other"
        check("wallet rejects changed network", transfer?.checkedQuote(try JSONEncoder().encode(wrongNetwork)) == nil)
        var changedQuote = quote; changedQuote["total"] = "0.00000001"
        check("wallet rejects changed quote", transfer?.checkedQuote(try JSONEncoder().encode(changedQuote)) == nil)
        check("wallet amount and overflow", WalletTransfer.units("184467440737.09551615") == UInt64.max &&
              WalletTransfer.units("184467440737.09551616") == nil && WalletTransfer.units("1e-8") == nil &&
              WalletTransfer(account + "/" + account + "/01/" + String(repeating: "0", count: 32)) == nil)
        check("native wallet confirmation vector", WalletTransfer.confirmation(String(repeating:"0",count:64), String(repeating:"a",count:64)) == "5aabb711848587ca4fafc8c795ee0b46f243737617af0ac15d439cbd655e789a")
        let walletContext = WebContext(profile:p), exchange = BridgeExchange()
        walletContext.trackWallet(exchange); walletContext.cancelWalletRequests()
        let cancelled = exchange.run(port:1, token:"", target:".srn", request:BridgeRequest(method:"GET",target:"/.srn/chain/tip"))
        if case .failure(.cancelled) = cancelled { check("closing wallet cancels exchange", walletContext.walletGeneration == 1) }
        else { check("closing wallet cancels exchange", false) }
        check("wallet accepts only typed reads", Wallet.route("tip", "") == "tip" &&
              Wallet.route("lookup", account.uppercased()) == "account/" + account &&
              Wallet.route("lookup", "blog.post.site") == "name/blog.post.site" &&
              Wallet.route("send", account) == nil &&
              ["x.self", "x.srn", "a/b", "%2f", "xn--x", a].allSatisfy { Wallet.route("lookup", $0) == nil })
        check("wallet rejects invalid saves", p.wallet.apply("add", "a") == nil)
        check("wallet canonicalizes and deduplicates", p.wallet.apply("add", account.uppercased()) == [account] &&
              p.wallet.apply("add", account) == [account])
        p.flush()
        check("wallet persists and private window is isolated", Profile(directory: dir).wallet.apply("list", "") == [account] &&
              Profile(privateFor: p).wallet.apply("list", "") == [])
        check("wallet removes saved address", p.wallet.apply("remove", account) == [])

        let savedFile = dir.appendingPathComponent("wallet-addresses.json")
        try Data(repeating: 32, count: 20000).write(to: savedFile)
        check("oversized wallet file starts empty", WalletAddressStore(dir).apply("list", "") == [])
        check("oversized wallet file preserved", try fm.contentsOfDirectory(atPath: dir.path).contains { $0.hasSuffix(".bak") })

        p.history.recordVisit(url: site, title: "First", at: t)
        p.history.recordVisit(url: other, title: "Post", at: later)
        p.history.recordVisit(url: "https://example.org/", title: "External", at: later)
        p.history.recordVisit(url: "http://example.org/", title: "Plain", at: later)
        p.history.recordVisit(url: "ftp://example.org/", title: "FTP", at: later)
        p.history.recordVisit(url: "file:///tmp/example", title: "File", at: later)
        p.history.recordVisit(url: site, title: nil, at: t.addingTimeInterval(-60))
        check("history accepts SRN and web visits, counts repeats and orders by last visit",
              p.history.entries.map(\.url) == ["http://example.org/", "https://example.org/", other, site] && p.history.entries.last?.visitCount == 2 &&
              p.history.entries.last?.firstVisit == t.addingTimeInterval(-60) && p.history.entries.last?.title == "First")
        p.history.updateTitle(url: site, title: "Editorial")
        check("history searches title and URL case-insensitively and limits results",
              p.history.search("EdItOr").map(\.url) == [site] && p.history.search("SRN", limit: 1).map(\.url) == [other])
        let one = p.bookmarks.add(url: site, title: "My notes")
        let two = p.bookmarks.add(url: other, title: "Post", inBar: false)
        check("bookmarks deduplicate by URL", p.bookmarks.add(url: site, title: "Duplicate") == one && p.bookmarks.all.count == 2)
        p.bookmarks.move(id: two.id, to: -1)
        var edited = two; edited.title = "Posts"; p.bookmarks.update(edited)
        check("bookmarks retain user order and bar membership",
              p.bookmarks.all.map(\.id) == [two.id, one.id] && p.bookmarks.bar == [one] && p.bookmarks.search("POSTS") == [edited])
        p.bookmarks.remove(id: two.id)
        check("bookmark removal", p.bookmarks.all == [one])
        let webBookmark = p.bookmarks.add(url: "https://example.org/", title: "Web")
        check("HTTPS bookmark", p.bookmarks.bookmark(forURL: webBookmark.url) == webBookmark)
        check("zoom steps and endpoints", ZoomStore.steps == [0.5, 0.67, 0.8, 0.9, 1, 1.1, 1.25, 1.5, 1.75, 2, 2.5, 3] &&
              ZoomStore.step(from: 1, up: true) == 1.1 && ZoomStore.step(from: 1.22, up: false) == 1.1 &&
              ZoomStore.step(from: 3, up: true) == 3 && ZoomStore.step(from: 0.5, up: false) == 0.5)
        p.zoom.setZoom(-3, forHost: "test")
        p.zoom.setZoom(8, forHost: "Notes")
        check("zoom clamps and folds host case", p.zoom.zoom(forHost: "test") == 0.5 && p.zoom.zoom(forHost: "notes") == 3)
        p.zoom.setZoom(1, forHost: "test")
        check("continuity first use", p.keys.check(name: "notes", serverID: a) == .firstUse &&
              p.keys.remember(name: "notes", serverID: a, at: t))
        check("matching key refreshes last seen", p.keys.check(name: "notes", serverID: a.uppercased()) == .match &&
              p.keys.remember(name: "Notes", serverID: a, at: later) && p.keys.all.first?.lastSeen == later)
        let before = p.keys.all
        check("changed key cannot silently overwrite a pin", p.keys.check(name: "notes", serverID: b) == .changed(previousID: a, firstSeen: t) &&
              !p.keys.remember(name: "notes", serverID: b, at: later) && p.keys.all == before)
        p.keys.acceptChange(name: "notes", newID: b, at: later)
        check("explicit acceptance saves previous ID", p.keys.all.first?.previousIDs == [a] && p.keys.check(name: "notes", serverID: b) == .match)
        let priv = Profile(privateFor: p)
        check("private profile shares bookmarks and reads parent keys", priv.isPrivate && priv.bookmarks === p.bookmarks &&
              priv.keys.knownNames == ["notes"] && priv.keys.check(name: "notes", serverID: b) == .match)
        priv.keys.acceptChange(name: "notes", newID: c, at: later)
        check("private acceptance never changes the parent", priv.keys.check(name: "notes", serverID: c) == .match &&
              priv.keys.all.first?.previousIDs == [a, b] && p.keys.check(name: "notes", serverID: b) == .match)
        priv.keys.forget(name: "notes")
        check("private forget hides inherited pin only in that window", priv.keys.knownNames.isEmpty &&
              priv.keys.check(name: "notes", serverID: b) == .firstUse && p.keys.knownNames == ["notes"])
        let download = DownloadRecord(id: UUID(), sourceURL: site, filename: "test.txt", path: nil, bytesReceived: 12, bytesExpected: 100,
                                      state: .inProgress, started: t, finished: nil, error: nil)
        let completed = DownloadRecord(id: UUID(), sourceURL: other, filename: "done", path: nil, bytesReceived: 5, bytesExpected: 5,
                                       state: .finished, started: later, finished: later, error: nil)
        p.downloads.add(download); p.downloads.add(completed)
        priv.history.recordVisit(url: "srn://private/", title: "Secret")
        priv.downloads.add(download); priv.zoom.setZoom(2, forHost: "private")
        priv.keys.remember(name: "private", serverID: c)
        priv.flush()
        check("private visits, zoom, downloads and new pins stay separate", priv.history.entries.count == 1 &&
              p.history.search("private").isEmpty && priv.downloads.all.count == 1 && p.downloads.all.count == 2 &&
              p.zoom.zoom(forHost: "private") == 1 && p.keys.knownNames == ["notes"])
        p.flush()
        let r = Profile(directory: dir)
        check("history round trip", r.history.entries == p.history.entries)
        check("bookmarks round trip", r.bookmarks.all == p.bookmarks.all)
        check("download round trip and interrupted transfer recovery", r.downloads.all.first == completed &&
              r.downloads.all.last?.id == download.id && r.downloads.all.last?.state == .failed &&
              r.downloads.all.last?.error == "interrupted" && r.downloads.all.last?.bytesReceived == 12 && r.downloads.all.last?.finished != nil)
        r.flush()
        check("interrupted state persisted on flush", Profile(directory: dir).downloads.all == r.downloads.all)
        let zoomJSON = try JSONDecoder().decode([String: Double].self, from: Data(contentsOf: dir.appendingPathComponent("zoom.json")))
        check("zoom round trip and 1.0 removed from disk", r.zoom.zoom(forHost: "notes") == 3 && zoomJSON == ["notes": 3])
        check("key continuity round trip", r.keys.all == p.keys.all)
        let files = ["history.json", "bookmarks.json", "downloads.json", "zoom.json", "keys.json"]
        func mode(_ url: URL) throws -> Int? { try fm.attributesOfItem(atPath: url.path)[.posixPermissions] as? Int }
        let permissions = try files.map { try mode(dir.appendingPathComponent($0)) }
        check("private file and directory modes", try mode(dir) == 0o700 && permissions.allSatisfy { $0 == 0o600 })
        let corrupt = Data("not JSON".utf8)
        try corrupt.write(to: dir.appendingPathComponent("bookmarks.json"))
        let fresh = Profile(directory: dir)
        let backups = try fm.contentsOfDirectory(at: dir, includingPropertiesForKeys: nil).filter { $0.lastPathComponent.hasPrefix("bookmarks.json.corrupt-") }
        check("only the corrupt store is reset and original bytes are retained", fresh.bookmarks.all.isEmpty && fresh.history.entries == r.history.entries &&
              backups.count == 1 && (try? Data(contentsOf: backups[0])) == corrupt)
        r.history.clear(since: later)
        check("history clears by date", r.history.entries.map(\.url) == [site])
        r.history.remove(url: site)
        check("history removes one URL", r.history.entries.isEmpty)
        p.downloads.clearFinished()
        check("clearing finished downloads leaves active records", p.downloads.all == [download])
        p.downloads.update(id: download.id) { $0.state = .cancelled }
        p.downloads.remove(id: download.id)
        check("download removal", p.downloads.all.isEmpty)
        let tempNames = ["../x", ".hidden", "a/b:c", "", "a\u{001f}b", "a\\b"]
        for name in tempNames {
            let dest = DownloadStore.uniqueDestination(in: dir, suggested: name)
            let filename = dest.lastPathComponent
            check("safe destination for \(name.debugDescription)", dest.deletingLastPathComponent().standardizedFileURL == dir.standardizedFileURL &&
                  !filename.isEmpty && !filename.hasPrefix(".") && filename.rangeOfCharacter(from: CharacterSet(charactersIn: "/:\\").union(.controlCharacters)) == nil &&
                  (!name.isEmpty || filename == "download"))
        }
        try Data().write(to: dir.appendingPathComponent("report.txt"))
        try Data().write(to: dir.appendingPathComponent("report (2).txt"))
        check("download suffix preserves extension", DownloadStore.uniqueDestination(in: dir, suggested: "report.txt").lastPathComponent == "report (3).txt")

        let memory = Profile(directory: nil)
        let notifications = NotificationCounter()
        let token = NotificationCenter.default.addObserver(forName: .storeChanged, object: memory.history, queue: nil) { _ in
            notifications.count += 1
        }
        defer { NotificationCenter.default.removeObserver(token) }
        for i in 0...5000 { memory.history.recordVisit(url: "srn://cap/\(i)", title: nil, at: t.addingTimeInterval(Double(i))) }
        check("history cap keeps the newest 5,000", memory.history.entries.count == 5000 &&
              memory.history.recent(limit: 1).first?.url == "srn://cap/5000" && memory.history.entries.last?.url == "srn://cap/1")
        RunLoop.main.run(until: Date().addingTimeInterval(0.02))
        check("store notifications coalesce", notifications.count == 1)
        let debounceDir = dir.appendingPathComponent("debounce")
        let auto = Profile(directory: debounceDir)
        auto.bookmarks.add(url: site, title: "Debounced")
        RunLoop.main.run(until: Date().addingTimeInterval(0.2))
        auto.bookmarks.add(url: other, title: "Later")
        let bookmarkFile = debounceDir.appendingPathComponent("bookmarks.json")
        check("writes are deferred", !fm.fileExists(atPath: bookmarkFile.path))
        let deadline = Date().addingTimeInterval(3)
        while !fm.fileExists(atPath: bookmarkFile.path), Date() < deadline { RunLoop.main.run(until: Date().addingTimeInterval(0.03)) }
        check("debounce writes latest snapshot without flush", Profile(directory: debounceDir).bookmarks.all == auto.bookmarks.all)

        for (input, expected) in [(a.uppercased(), "srn://\(a)/"), ("NOTES.alice", "https://notes.alice/"),
                                  ("a.b.c.d.e", "https://a.b.c.d.e/"),
                                  ("srn://Notes/", site), ("NoTeS/Path?x=Y#z", "srn://notes/Path?x=Y#z"),
                                  ("https://example.org/a", "https://example.org/a")] {
            check("normalize \(input)", SuggestionEngine.normalize(input)?.absoluteString == expected)
        }
        let invalid = ["", "a..b", "-site", "xn--name", "123", "a.0x1a", "srn://a.b.c.d.e", "not a host", "a_b",
                       "srn://me@notes/", "srn://notes:80/", "srn://%6eotes/", "ftp://notes/", "file:///tmp", "javascript:alert(1)"]
        check("invalid schemes, authorities and labels rejected", invalid.allSatisfy { SuggestionEngine.normalize($0) == nil })
        func visit(_ path: String, _ count: Int, _ age: Double) -> HistoryEntry {
            HistoryEntry(url: "srn://\(path)/", title: "", visitCount: count, firstVisit: t, lastVisit: later.addingTimeInterval(-age * 86400))
        }
        let history = [visit("xnotes", 200, 0), visit("notes-old", 5, 90), visit("notes-new", 3, 0), visit("notes", 1, 0),
                       visit("notebook", 1, 0)]
        let bm = Bookmark(id: UUID(), title: "Notebook", url: "srn://notebook/", added: t, inBar: true)
        let outside = Bookmark(id: UUID(), title: "Notes outside", url: "https://example.org/", added: t, inBar: true)
        let hits = SuggestionEngine.suggest("not", history: history, bookmarks: [bm, outside], knownNames: ["notes", "notify"], limit: 20, now: later)
        check("suggestions rank host prefixes, bookmarks and history frecency", hits.map(\.url) ==
              ["srn://not/", bm.url, "srn://notes-new/", site, "srn://notes-old/", "srn://notify/", "srn://notes.site/", outside.url, "srn://xnotes/"])
        check("suggestions deduplicate sources", hits.filter { $0.url == bm.url }.map(\.kind) == [.bookmark] &&
              hits.filter { $0.url == site }.map(\.kind) == [.history])
        for (input, expected) in [("bad label", "srn://search/?q=bad%20label"),
                                  ("ledger draft.csv", "srn://search/?q=ledger%20draft.csv"),
                                  ("how to host a site", "srn://search/?q=how%20to%20host%20a%20site"),
                                  ("a & b+#雪", "srn://search/?q=a%20%26%20b%2B%23%E9%9B%AA")] {
            let row = SuggestionEngine.suggest(input, history: [], bookmarks: [], knownNames: []).first
            check("search \(input)", row?.kind == .go && row?.url == expected && row?.detail == "Search SRN")
        }
        for input in ["~/Private/ledger.csv", "file://~/ledger draft.csv",
                      "localhost:3000/admin draft", "example.test/folder draft", "a_b", "javascript:alert(1)",
                      "draft\\ledger copy", "topic: draft", "~ledger draft", ".ledger draft", "example.test draft", "LOCALHOST draft",
                      "user@host x", "draft user@host", "ledger.csv draft", "example。test draft",
                      "draft example．test", "draft example｡test", "draft /\u{301}ledger"] {
            let row = SuggestionEngine.suggest(input, history: [], bookmarks: [], knownNames: []).first
            check("invalid address \(input)", row?.kind == .invalid && row?.url == "")
        }
        for (input, expected) in [(" post ", "srn://post/"), ("foo.site", "srn://foo.site/"), ("srn://x", "srn://x/"),
                                  ("127.0.0.1", "https://127.0.0.1/"), ("localhost:3000", "https://localhost:3000/"),
                                  ("https://example.org/a", "https://example.org/a")] {
            let row = SuggestionEngine.suggest(input, history: [], bookmarks: [], knownNames: []).first
            check("open address \(input)", row?.kind == .go && row?.url == expected)
        }
        let external = SuggestionEngine.suggest(outside.url, history: history, bookmarks: [outside], knownNames: ["https://elsewhere"])
        check("HTTPS go row deduplicates its bookmark", external.count == 1 && external.first?.kind == .go && external.first?.url == outside.url &&
              external.first?.detail == "Open over https" && external.first?.isSRN == false)
        let webHistory = SuggestionEngine.suggest("exa", history: p.history.entries, bookmarks: [], knownNames: [])
        check("HTTPS and HTTP history rows show display addresses", webHistory.filter { $0.kind == .history }.map(\.detail) ==
              ["http://example.org/", "example.org"] && webHistory.first?.detail == "Open over SRN" && webHistory.first?.isSRN == true)
        check("plain HTTP go row identifies transport", SuggestionEngine.suggest("http://example.org", history: [], bookmarks: [], knownNames: [])
            .first?.detail == "Open over http (not encrypted)")
        check("built-in site names", SuggestionEngine.suggest("", history: [], bookmarks: [], knownNames: []).map(\.title) ==
              ["main.site", "post.site", "notes.site", "app.site", "blog.post.site"])
        let dotted = visit("blog.post", 1, 0)
        check("history host selects SRN for ambiguous input", SuggestionEngine.suggest("blog.post", history: [dotted], bookmarks: [], knownNames: [])
            .first?.url == dotted.url)
        check("autofill shortest host, explicit scheme and path", SuggestionEngine.autofill("no", history: history, bookmarks: [bm], knownNames: []) == "notes" &&
              SuggestionEngine.autofill("srn://no", history: history, bookmarks: [], knownNames: []) == "srn://notes" &&
              SuggestionEngine.autofill("notes/p", history: [visit("notes/path", 1, 0)], bookmarks: [], knownNames: []) == "notes/path/" &&
              SuggestionEngine.autofill("zzz", history: history, bookmarks: [outside], knownNames: []) == nil)
        check("HTTPS autofill from history and bookmarks", SuggestionEngine.autofill("exa", history: p.history.entries, bookmarks: [], knownNames: []) == "example.org" &&
              SuggestionEngine.autofill("HTTPS://exa", history: [], bookmarks: [outside], knownNames: []) == "HTTPS://example.org")
        let ambiguous = Bookmark(id: UUID(), title: "", url: "https://blog.post/path", added: t, inBar: true)
        check("HTTPS autofill preserves the destination scheme", SuggestionEngine.autofill("blog.post/p", history: [dotted], bookmarks: [ambiguous], knownNames: []) == nil &&
              SuggestionEngine.autofill("https://blog.post/p", history: [dotted], bookmarks: [ambiguous], knownNames: []) == ambiguous.url)
        // Default bookmarks: a new profile gets the four .site bookmarks; an emptied bar stays empty; only untouched
        // entries of the old test set are migrated, and everything the user added or edited is kept.
        let wanted = BookmarkStore.defaults.map { "\($0.title) \($0.url)" }
        func titled(_ p: Profile) -> [String] { p.bookmarks.all.map { "\($0.title) \($0.url)" } }
        let freshDir = dir.appendingPathComponent("fresh", isDirectory: true)
        do {
            let p1 = Profile(directory: freshDir, defaultBookmarks: true)
            check("new profile starts with the four .site bookmarks in the bar", titled(p1) == wanted && p1.bookmarks.bar.count == 4)
            p1.bookmarks.all.forEach { p1.bookmarks.remove(id: $0.id) }
            p1.flush()
            check("an emptied bookmarks bar is not refilled", Profile(directory: freshDir, defaultBookmarks: true).bookmarks.all.isEmpty)
        }
        func legacyProfile(_ name: String, _ marks: [(String, String, Bool)]) throws -> Profile {
            let d = dir.appendingPathComponent(name, isDirectory: true)
            try fm.createDirectory(at: d, withIntermediateDirectories: false)
            let list = marks.map { Bookmark(id: UUID(), title: $0.0, url: $0.1, added: t, inBar: $0.2) }
            try JSONEncoder().encode(list).write(to: d.appendingPathComponent("bookmarks.json"))
            return Profile(directory: d, defaultBookmarks: true)
        }
        let mine = ("Docs", "srn://docs.site/", true)
        let legacy = BookmarkStore.legacyDefaults.map { ($0.title, $0.url, true) }
        check("the untouched old test set becomes the four .site bookmarks; a user bookmark stays",
              titled(try legacyProfile("legacy-all", [mine] + legacy)) == ["Docs srn://docs.site/"] + wanted)
        let partial = try legacyProfile("legacy-partial", [("Notes", "srn://notes.site/", true), ("My home", "srn://main.site/", true),
                                                           ("Example (https)", "https://example.com/", false), mine])
        check("edited or moved old defaults are kept as the user left them",
              titled(partial) == ["Notes srn://notes.site/", "My home srn://main.site/", "Example (https) https://example.com/", "Docs srn://docs.site/"])
        let dropped = try legacyProfile("legacy-example", [("Example (https)", "https://example.com/", true), ("App", "srn://app.site/", true), mine])
        check("an untouched Example (https) default is replaced, never duplicated", titled(dropped) == ["App srn://app.site/", "Docs srn://docs.site/"])
        check("a profile without default bookmarks starts empty", Profile(directory: dir.appendingPathComponent("plain", isDirectory: true)).bookmarks.all.isEmpty)
        check("favicon origins", FaviconStore.origin("srn://Notes.Site/a?b") == "srn://notes.site" &&
              FaviconStore.origin("https://example.org:8443/x") == "https://example.org:8443" && FaviconStore.origin("file:///tmp/x") == nil)
        let suiteName = "srn-home-test-\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suiteName)!
        defer { defaults.removePersistentDomain(forName: suiteName) }
        let settings = Settings(defaults: defaults)
        let child = dir.appendingPathComponent("slow-bridge")
        try """
        #!/bin/sh
        read -r token
        if [ -f "$0.stall" ]; then
            trap '' TERM
            echo $$ > "$0.pid"
            exec /bin/sleep 15
        fi
        while [ ! -f "$0.ready" ]; do sleep 0.05; done
        echo 'SRN browser bridge on http://127.0.0.1:47102'
        exec /bin/cat >/dev/null
        """.write(to: child, atomically: true, encoding: .utf8)
        try fm.setAttributes([.posixPermissions: 0o700], ofItemAtPath: child.path)
        settings.bridgePath = child.path
        let bridge = Bridge(settings: settings, startupTimeout: 1)
        bridge.start()
        let firstToken = bridge.token
        var replies: [Int?] = []
        bridge.whenReady { replies.append($0) }
        let end = Date(timeIntervalSinceNow: 4)
        while replies.isEmpty && Date() < end { RunLoop.main.run(until: Date(timeIntervalSinceNow: 0.05)) }
        check("slow bridge releases waiting load at soft deadline", replies == [nil] && bridge.state == .starting)
        bridge.whenReady { replies.append($0) }
        try Data().write(to: child.appendingPathExtension("ready"))
        while replies.count < 2 && Date() < end { RunLoop.main.run(until: Date(timeIntervalSinceNow: 0.05)) }
        check("same bridge serves next load after soft deadline", replies == [nil, 47102] && bridge.port == 47102 &&
              !firstToken.isEmpty && bridge.token == firstToken)
        let handler = SRNSchemeHandler(bridge: bridge)
        var upload = URLRequest(url: URL(string: site)!)
        upload.httpMethod = "POST"
        upload.httpBodyStream = InputStream(data: Data([1]))
        let task = CapturedSchemeTask(request: upload)
        handler.start(task, in: WebContext(profile: p))
        bridge.stop() // the stream read resumes on the main queue after the bridge has gone
        let loadEnd = Date(timeIntervalSinceNow: 2)
        while !task.done && Date() < loadEnd { RunLoop.main.run(until: Date(timeIntervalSinceNow: 0.05)) }
        check("interrupted load shows bridge recovery guidance", task.status == 502 &&
              String(decoding: task.body, as: UTF8.self).contains("Check the bridge in Settings and try again."))
        try Data().write(to: child.appendingPathExtension("stall"))
        try fm.removeItem(at: child.appendingPathExtension("ready"))
        let stalled = Bridge(settings: settings, startupTimeout: 1, startupHardTimeout: 2)
        var timeoutMessage: String?
        var killedDuringCallback = false
        stalled.onStartupTimeout = { reason in
            timeoutMessage = reason
            guard let text = try? String(contentsOf: child.appendingPathExtension("pid"), encoding: .utf8),
                  let pid = Int32(text.trimmingCharacters(in: .whitespacesAndNewlines)), pid > 0 else { return }
            // NOTE_EXIT observes death even while Foundation's main run loop has yet to reap the child.
            let queue = kqueue()
            guard queue >= 0 else { return }
            defer { close(queue) }
            var watch = kevent(ident: UInt(pid), filter: Int16(EVFILT_PROC), flags: UInt16(EV_ADD),
                               fflags: UInt32(NOTE_EXIT), data: 0, udata: nil)
            var event = kevent(), limit = timespec(tv_sec: 2, tv_nsec: 500_000_000)
            killedDuringCallback = kevent(queue, &watch, 1, &event, 1, &limit) == 1 &&
                event.flags & UInt16(EV_ERROR) == 0 && event.fflags & UInt32(NOTE_EXIT) != 0
        }
        stalled.start()
        let hardEnd = Date(timeIntervalSinceNow: 4)
        while timeoutMessage == nil && Date() < hardEnd { RunLoop.main.run(until: Date(timeIntervalSinceNow: 0.05)) }
        check("stalled bridge restarts at hard deadline", timeoutMessage?.contains("2 seconds") == true &&
              timeoutMessage == stalled.failure && stalled.token.isEmpty)
        check("SIGTERM-resistant child dies while the timeout callback is blocked", killedDuringCallback)
        stalled.stop()
        check("default homepage", settings.homepage == "srn://main.site/")
        settings.homepage = ""
        check("explicit empty homepage opens the start page", Settings(defaults: defaults).homepage.isEmpty)
        check("settings validators", Settings.validateSeed(defaultSeed) == nil && Settings.validateSeed("[::1]:443") == nil &&
              Settings.validateSeed("host:0") != nil && Settings.validateSeed("host:65536") != nil && Settings.validateSeed("hostname") != nil &&
              Settings.validateSeedID(defaultSeedID) == nil && Settings.validateSeedID(defaultSeedID.uppercased()) != nil &&
              Settings.validateBridgePath("") == nil && Settings.validateBridgePath("/bin/sh") == nil && Settings.validateBridgePath(dir.path) != nil &&
              ["", "notes", "post.site", "example.org", "https://example.org"].allSatisfy { Settings.validateHomepage($0) == nil } &&
              ["http://example.org", "file:///tmp", "two words"].allSatisfy { Settings.validateHomepage($0) == "Use an srn or https address." })
    } catch { check("temporary-profile I/O (\(error.localizedDescription))", false) }
    print("SELFTEST-STORES \(failures == 0 ? "OK" : "FAILED") (\(failures) failing)")
    return failures == 0 ? 0 : 1
}

private final class CapturedSchemeTask: NSObject, WKURLSchemeTask {
    let request: URLRequest
    var body = Data()
    var status: Int?
    var done = false

    init(request: URLRequest) { self.request = request }
    func didReceive(_ response: URLResponse) { status = (response as? HTTPURLResponse)?.statusCode }
    func didReceive(_ data: Data) { body.append(data) }
    func didFinish() { done = true }
    func didFailWithError(_ error: Error) { done = true }
}

private final class NotificationCounter {
    var count = 0
}
