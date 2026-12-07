// --selftest-headers: acceptance-rule and syntax checks with no network.
import WebKit

/// --selftest-headers: feeds verified identity fields through acceptResponse (the same function the
/// scheme handler uses) and checks host syntax, the bridge request path and the address trimming.
func headerSelfTest() -> Int32 {
    let id = "xgykkvgo7dmno745ivmiqyeehobku6umgosxrqlp3bgulpbm735a"
    let other = "fmmh6wc6om52rpk57nansdzed5w2ovsx62vg225kutmnpfs6a7oa"
    var fails = 0
    func check(_ what: String, _ ok: Bool, _ detail: String) {
        if !ok { fails += 1 }
        print("\(ok ? "PASS" : "FAIL")  \(what): \(detail)")
    }
    for (code, expected) in [("site_private_address", "private network"), ("name_not_found_chain", "no active registration"),
                             ("name_no_record", "no site record"), ("name_lookup_disabled", "without name lookup"),
                             ("name_lookup_failed", "The directory couldn't be reached. Try again."),
                             ("unknown", "SRN request failed")] {
        let html = errorPage(nil, "bridge diagnostic", code: code)
        check("bridge error " + code, html.contains(expected) && !html.contains("bridge is unavailable"), expected)
    }
    let waiters = Bridge.Waiters()
    var failedAttempt: [Int?] = [], duringBackoff: [Int?] = [], nextAttempt: [Int?] = []
    for _ in 0..<2 { waiters.append(until: .now()) { failedAttempt.append($0) } }
    let exited = waiters.takeAll()
    waiters.append(until: .now()) { duringBackoff.append($0) }
    waiters.append(until: .now() + 20) { nextAttempt.append($0) }
    for waiter in exited { waiter(nil) }
    check("bridge exit", failedAttempt == [nil, nil] && duringBackoff.isEmpty && nextAttempt.isEmpty,
          "early exit releases only the failed attempt's waiters immediately")
    RunLoop.main.run(until: Date(timeIntervalSinceNow: 0.05))
    for waiter in waiters.takeAll() { waiter(9) }
    check("bridge waiter deadline", failedAttempt == [nil, nil] && duringBackoff == [nil] && nextAttempt == [9],
          "each waiter completes once on attempt failure, its own deadline, or readiness")
    // Identity fields reach this rule only after their bridge proof verified (BridgeSelfTest.swift).
    let cases: [(String, String, String?, String?, Bool)] = [
        ("verified id", id, id, nil, true),
        ("upper-case peer value", id, id.uppercased(), nil, false),
        ("verified name", "notes.alice", id, "notes.alice", true),
        ("mismatched name", "notes.alice", id, "bob", false),
        ("parent name for a subname host", "notes.alice", id, "alice", false),
        ("name with different case", "alice", id, "Alice", false),
        ("name host, peer only", "notes.alice", id, nil, false),
        ("name host, name only", "notes.alice", nil, "notes.alice", false),
        ("missing identity, id host", id, nil, nil, false),
        ("missing identity, name host", "notes.alice", nil, nil, false),
        ("id host, different verified peer", id, other, nil, false),
        ("id host, name only", id, nil, id, false),
        ("id host with a name", id, id, "notes.alice", false),
        ("invalid host", "bad_host", "bad_host", "bad_host", false),
    ]
    for (what, host, peer, name, want) in cases {
        let got = acceptResponse(host: host, peer: peer, name: name, session: "ab12")
        let shown = got.map { "accepted (name=\($0.name ?? "-") peer=\($0.peer.map { String($0.prefix(8)) + "…" } ?? "-"))" } ?? "rejected -> error page"
        check("accept \(what)", (got != nil) == want, "host=\(host.count > 20 ? String(host.prefix(8)) + "…" : host) \(shown)")
    }
    let hosts: [(String, SRNHost?)] = [
        (id, .id(id)), ("alice", .name("alice")), ("notes.alice", .name("notes.alice")), ("a.b.c.d", .name("a.b.c.d")),
        ("my-site9.alice", .name("my-site9.alice")), (String(repeating: "a", count: 52) + ".x", .name(String(repeating: "a", count: 52) + ".x")),
        (String(repeating: "a", count: 51) + "1", .name(String(repeating: "a", count: 51) + "1")),
        ("a.b.c.d.e", nil), ("-alice", nil), ("alice-", nil), ("al_ice", nil), ("", nil), ("alice.", nil), (".alice", nil),
        ("Alice", nil), (String(repeating: "a", count: 64), nil), ([String](repeating: String(repeating: "a", count: 50), count: 4).joined(separator: "."), nil),
    ]
    for (h, want) in hosts {
        let got = classifyHost(h)
        let label = h.count > 24 ? "\(h.prefix(10))…(\(h.count) chars)" : "\"\(h)\""
        check("host \(label)", got == want, got.map { if case .id = $0 { return "raw id" } else { return "name" } } ?? "invalid")
    }
    for (u, want) in [("srn://notes.alice/a/b?x=1", "http://127.0.0.1:9/notes.alice/a/b?x=1"),
                      ("srn://\(id)", "http://127.0.0.1:9/\(id)/")] {
        let url = URL(string: u)!
        let got = bridgeURL(url, host: url.host!.lowercased(), port: 9).absoluteString
        check("bridge path", got == want, "\(u) -> \(got)")
    }
    for (alias, target) in [("main.site", id), ("post.site", id), ("notes.site", other),
                            ("app.site", "kejhafexq4q7dg6ll7swtbldwkegblpvaitj4kiz477ci3xjqfea"), ("blog.post.site", "blog.post")] {
        let url = URL(string: "srn://\(alias)/a?q=1")!
        let host = bridgeHost(alias.uppercased())
        let proof = acceptResponse(host: host, peer: isRawID(target) ? target : id, name: isRawID(target) ? nil : target, session: "s")
        check("alias \(alias)", aliasTarget(alias) == target && host == target &&
              bridgeURL(url, host: host, port: 9).absoluteString == "http://127.0.0.1:9/\(target)/a?q=1" &&
              proof?.peer == (isRawID(target) ? target : id) && proof?.name == (isRawID(target) ? nil : target),
              "mapped bridge address and proof")
    }
    check("other SRN host", aliasTarget("example") == nil && bridgeHost("example") == "example", "unchanged")
    for (u, kind) in [("srn://post.site", TabKind.srn), ("HTTPS://example.com/", .web), ("http://example.com/", .web)] {
        check("tab kind \(u)", tabKind(for: URL(string: u)) == kind, "\(kind)")
    }
    check("local URLs have no tab kind", [nil, URL(string: "about:blank"), URL(string: "data:,hi"), URL(string: "blob:hi")].allSatisfy {
        tabKind(for: $0) == nil
    }, "no switch")
    for (u, want) in [("srn://notes.alice/p", "notes.alice/p"), ("srn://\(id)/", "\(id)"), ("srn://blog.post/", "blog.post"),
                      ("https://example.com/", "example.com"), ("https://example.com/a/b", "example.com/a/b"),
                      ("https://example.com/?q=1", "example.com/?q=1"), ("http://example.com/", "http://example.com/"),
                      ("srn://notes/why.html", "notes/why.html"), ("srn://notes/dir/", "notes/dir/"), ("", "")] {
        check("address trim", displayAddress(u) == want, "\"\(u)\" shows as \"\(displayAddress(u))\"")
    }
    let profile = Profile(directory: nil)
    let addresses: [(String, String?)] = [
        ("example.com", "https://example.com/"), ("Example.COM/a?b", "https://example.com/a?b"),
        ("localhost:3000", "https://localhost:3000/"), ("127.0.0.1", "https://127.0.0.1/"),
        ("[::1]:8443/p", "https://[::1]:8443/p"), ("[::1]", "https://[::1]/"),
        ("post.site", "srn://post.site/"), ("notes.base.agent", "srn://notes.base.agent/"), (id, "srn://\(id)/"),
        ("post", "srn://post/"), ("blog.post", "https://blog.post/"), ("srn://Post.Site/x", "srn://post.site/x"),
        ("http://x.test", "http://x.test"), ("mailto:a@b", nil), ("javascript:alert(1)", nil), ("two words", nil), ("", nil)
    ]
    for (input, expected) in addresses {
        check("normalize \(input)", SuggestionEngine.normalize(input)?.absoluteString == expected, expected ?? "invalid")
    }
    check("remembered dotted SRN name", SuggestionEngine.normalize("blog.post", knownSRN: ["blog.post"])?.absoluteString == "srn://blog.post/",
          "known SRN host precedes DNS")
    let keys = profile.keys, name = "notes.alice"
    let firstSeen = Date(timeIntervalSince1970: 123)
    let first = VerifiedSite(peer: id, name: name, session: "first")
    let replacement = VerifiedSite(peer: other, name: name, session: "second")
    check("continuity raw ID", continuityDecision(host: id, site: VerifiedSite(peer: id, name: nil, session: "raw"), keys: keys) == .proceed,
          "raw ID is the key")
    check("continuity first use", continuityDecision(host: name, site: first, keys: keys) == .proceed && keys.all.isEmpty,
          "decision leaves the key store untouched")
    check("continuity match", keys.remember(name: name, serverID: id, at: firstSeen) &&
          continuityDecision(host: name, site: first, keys: keys) == .proceed, "remembered peer accepted")
    let probes: [(String, String, [String: String], Bool, ContinuityProbe?)] = [
        (name, "GET", ["Accept": "text/html"], false, nil), (name, "HEAD", [:], false, nil),
        (name, "GET", ["cOoKiE": ""], false, .pinned(id)), (name, "HEAD", ["AUTHORIZATION": "example"], false, .pinned(id)),
        (name, "GET", [:], true, .pinned(id)), (name, "POST", [:], false, .pinned(id)), (name, "DELETE", [:], false, .pinned(id)),
        ("unknown", "POST", [:], true, .firstUse), ("unknown", "PUT", [:], false, .firstUse), ("unknown", "GET", [:], false, nil),
        (id, "POST", ["Cookie": "example"], true, nil)
    ]
    for (host, method, headers, body, expected) in probes {
        let got = continuityProbeNeeded(method: method, headers: headers, hasBody: body, host: host, keys: keys)
        check("probe decision", got == expected,
              "\(method) \(host) headers=\(headers.keys.sorted()) body=\(body) probe=\(got.map { "\($0)" } ?? "none")")
    }
    let path = bridgeTarget(URL(string: "srn://notes.alice/path?q=1")!, host: name)
    let probe = continuityProbeRequest(host: name, target: path, probe: .pinned(id))
    let probeWire = bridgeRequestBytes(probe, port: 9).map { String(decoding: $0, as: UTF8.self) }
    check("probe wire request", probe.method == "GET" && probe.body == nil && probe.headers.isEmpty &&
          probeWire == "GET /notes.alice/path?q=1 HTTP/1.1\r\nHost: 127.0.0.1:9\r\nSrn-Expect-Peer: \(id)\r\n"
            + "Accept-Encoding: identity\r\nConnection: close\r\n\r\n", "same target, pinned key, no body, no token")
    let firstUse = continuityProbeRequest(host: "unknown", target: "/unknown/form", probe: .firstUse)
    let firstWire = bridgeRequestBytes(firstUse, port: 9).map { String(decoding: $0, as: UTF8.self) }
    check("first-use probe wire request", firstWire == "HEAD /unknown/ HTTP/1.1\r\nHost: 127.0.0.1:9\r\n"
            + "Accept-Encoding: identity\r\nConnection: close\r\n\r\n", "bodyless HEAD, no page headers, no pin yet")
    let upload = BridgeRequest(method: "POST", target: "/unknown/form", body: Data("hi".utf8), expectPeer: id)
    let uploadWire = bridgeRequestBytes(upload, port: 9).map { String(decoding: $0, as: UTF8.self) }
    check("upload after the probe", uploadWire == "POST /unknown/form HTTP/1.1\r\nHost: 127.0.0.1:9\r\nSrn-Expect-Peer: \(id)\r\n"
            + "Content-Length: 2\r\nAccept-Encoding: identity\r\nConnection: close\r\n\r\nhi", "body sent pinned to the probed key")
    let post = BridgeRequest(method: "POST", target: "/notes.alice/form", headers: [
        ("Content-Type", "text/plain"), ("X-Evil", "a\r\nSrn-Verified-Peer: \(id)"), ("Srn-Bridge-Token", "fixture"),
        ("Host", "evil"), ("Accept-Encoding", "gzip"), ("Expect", "100-continue"), ("Bad Name", "x")], body: Data("hi".utf8))
    let postWire = bridgeRequestBytes(post, port: 9).map { String(decoding: $0, as: UTF8.self) }
    check("request framing", postWire == "POST /notes.alice/form HTTP/1.1\r\nHost: 127.0.0.1:9\r\nContent-Type: text/plain\r\n"
            + "Content-Length: 2\r\nAccept-Encoding: identity\r\nConnection: close\r\n\r\nhi",
          "page headers cannot inject lines, bridge fields, Host, codings or Expect")
    check("request target syntax", bridgeRequestBytes(BridgeRequest(method: "GET", target: "/a b/"), port: 9) == nil &&
          bridgeRequestBytes(BridgeRequest(method: "G T", target: "/a/"), port: 9) == nil &&
          bridgeRequestBytes(BridgeRequest(method: "GET", target: "/a/", expectPeer: "Notes"), port: 9) == nil, "unframeable requests refused")
    check("upload cap", readAll(InputStream(data: Data(count: uploadLimit)))?.count == uploadLimit &&
          readAll(InputStream(data: Data(count: uploadLimit + 1))) == nil, "16 MiB read off the main thread, one byte more refused (413)")
    bridgeAuthSelfTest(check)
    check("continuity changed", continuityDecision(host: name, site: replacement, keys: keys) == .interstitial(previousID: id, firstSeen: firstSeen),
          "interstitial identifies the old key and first visit")
    let noPeer = continuityDecision(host: name, site: VerifiedSite(peer: nil, name: name, session: "?"), keys: keys)
    if case .reject(let why) = noPeer { check("continuity missing peer", true, why) }
    else { check("continuity missing peer", false, "expected rejection") }
    let before = keys.all
    check("remember refuses changed peer", !keys.remember(name: name, serverID: other) && before == keys.all, "original record retained")
    let overlay = Profile(privateFor: profile).keys
    check("private keys inherit", overlay.check(name: name, serverID: id) == .match, "known peer visible in private window")
    overlay.acceptChange(name: name, newID: other)
    check("private keys stay private", overlay.check(name: name, serverID: other) == .match && before == keys.all,
          "accepting a private key change leaves the parent profile untouched")
    // A pinned request answered by another signed key (.peerChanged): the top-level load gets the key-change page,
    // never the request's response; subresources and mismatches the saved key no longer explains get an error.
    check("pinned top-level key change", peerChangeAction(host: name, site: replacement, keys: keys, isMain: true)
            == .interstitial(previousID: id, firstSeen: firstSeen, newID: other) && before == keys.all,
          "interstitial shows old and new key; nothing saved until the user approves")
    let blocked = BridgeFailure.peerChanged(replacement).message
    check("pinned subresource key change", peerChangeAction(host: name, site: replacement, keys: keys, isMain: false) == .block(blocked),
          "blocked with an error, no interstitial")
    check("pinned key change already accepted", peerChangeAction(host: name, site: replacement, keys: overlay, isMain: true) == .block(blocked),
          "saved key now matches the answer: still blocked, nothing to approve")
    let peerless = VerifiedSite(peer: nil, name: name, session: "?")
    check("pinned key change without a peer", peerChangeAction(host: name, site: peerless, keys: keys, isMain: true)
            == .block(BridgeFailure.peerChanged(peerless).message), "no verified key to show: blocked")

    let log = ConnectionLog()
    log.beginPage(url: "srn://notes.alice/")
    var document = URLRequest(url: URL(string: "srn://notes.alice/")!)
    document.mainDocumentURL = document.url
    check("same URL subresource", log.takeMainDocument(document) && !log.takeMainDocument(document),
          "only the first request claims the main navigation")
    log.record(method: "POST", url: "srn://notes.alice/form", isMainDocument: true, outcome: .verified, status: 201,
               peer: id, name: name, session: "session", bytes: 42, duration: 0.25, detail: "created")
    let entry = log.entries.first
    check("connection record", entry?.method == "POST" && entry?.url == "srn://notes.alice/form" && entry?.isMainDocument == true
          && entry?.outcome == .verified && entry?.status == 201 && entry?.peer == id && entry?.name == name
          && entry?.session == "session" && entry?.bytes == 42 && entry?.duration == 0.25 && entry?.detail == "created",
          "request, response and timing retained")
    log.record(method: "CSP", url: "https://example.test/img", isMainDocument: false, outcome: .blockedClassical)
    log.record(method: "GET", url: "srn://notes/", isMainDocument: true, outcome: .bridgeError)
    check("connection summary", log.summary == .init(total: 3, verified: 1, blocked: 1, failed: 1, allOverSRN: true),
          "one verified, one blocked, one failed")
    log.record(method: "GET", url: "https://example.test/", isMainDocument: true, outcome: .openedWebTab)
    check("opened web tab", log.summary == .init(total: 4, verified: 1, blocked: 1, failed: 1, allOverSRN: true),
          "opening a separate tab preserves this page's transport summary")
    log.record(method: "GET", url: "mailto:redacted", isMainDocument: true, outcome: .openedExternally)
    check("external handoff", !log.summary.allOverSRN, "external handoff appears in the page summary")
    for i in 0...1000 { log.record(method: "GET", url: "srn://notes/\(i)", isMainDocument: false, outcome: .verified) }
    check("connection cap", log.entries.count == 1000 && log.entries.first?.url == "srn://notes/1" &&
          log.entries.last?.url == "srn://notes/1000" && !log.summary.allOverSRN, "newest 1,000 retained")
    log.beginPage(url: "srn://post/")
    check("connection page reset", log.pageURL == "srn://post/" && log.entries.isEmpty && log.summary.allOverSRN,
          "new page starts with an empty log")

    let report: [String: String] = ["uri": "https://example.test/", "directive": "img-src", "page": "srn://notes/"]
    let fields = ClassicalBlockReporter.entryFields(from: report)
    check("CSP report", fields?.url == report["uri"] && fields?.directive == "img-src", "trusted script message shape")
    for (uri, expected) in [("inline", false), ("eval", false), ("data:", false), ("blob:srn://x/y", false),
                            ("about:blank", false), ("http://x", true), ("HTTPS://x", true), ("ws://x", true),
                            ("wss://x", true), ("ftp://x", true)] {
        var body = report
        body["uri"] = uri
        let fields = ClassicalBlockReporter.entryFields(from: body)
        check("CSP URI \(uri)", expected ? fields?.url == uri : fields == nil, expected ? "recorded" : "ignored")
    }
    let malformed: [Any] = ["string", ["uri": "SRN://notes/", "directive": "img-src", "page": "srn://notes/"],
                            ["uri": 7, "directive": "img-src", "page": "srn://notes/"] as [String: Any],
                            ["directive": "img-src", "page": "srn://notes/"], ["uri": "https://example.test/"],
                            ["uri": "https://example.test/", "directive": "img-src"]]
    for (index, body) in malformed.enumerated() {
        check("CSP report rejected \(index + 1)", ClassicalBlockReporter.entryFields(from: body) == nil, "invalid or SRN event")
    }

    enum Expected { case allow, block, webTab }
    let https = "https://example.test/"
    let navigations: [(String, WKNavigationType, Bool, Bool, Expected)] = [
        (https, .linkActivated, true, true, .webTab), ("http://example.test/", .linkActivated, true, true, .webTab),
        (https, .linkActivated, false, true, .block),
        (https, .linkActivated, true, false, .block), (https, .other, true, false, .block),
        (https, .formSubmitted, true, true, .block), (https, .linkActivated, false, false, .block),
        ("ws://example.test", .linkActivated, true, true, .block), ("wss://example.test", .linkActivated, true, true, .block),
        ("file:///etc/hosts", .linkActivated, true, true, .block), ("javascript:void(0)", .linkActivated, true, true, .block),
        ("ftp://example.test", .linkActivated, true, true, .block), ("about:config", .other, true, false, .block),
        ("srn://notes/", .other, true, false, .allow), ("about:blank", .other, true, false, .allow),
        ("about:srcdoc", .other, false, false, .allow), ("blob:srn://notes/id", .other, true, false, .allow),
        ("data:text/plain,test", .other, true, false, .block), ("data:text/plain,test", .other, false, false, .allow),
    ]
    for (address, type, main, gesture, expected) in navigations {
        let url = URL(string: address)!
        let decision = decideNavigation(.init(url: url, navigationType: type, isMainFrame: main, isUserInitiated: gesture, kind: .srn))
        let ok: Bool
        switch (decision, expected) {
        case (.allow, .allow), (.block, .block): ok = true
        case let (.openWebTab(target), .webTab): ok = target == url
        default: ok = false
        }
        check("navigation \(address)", ok, "main=\(main) gesture=\(gesture) -> \(decision)")
    }
    let webCases: [(String, Bool, WKNavigationType, Bool, NavigationDecision?)] = [
        (https, true, .other, false, .allow), (https, false, .other, false, .allow),
        ("http://example.test:80/p?q#f", true, .other, false, .upgradeToHTTPS(URL(string: "https://example.test/p?q#f")!)),
        ("http://example.test:8080/", true, .other, false, .upgradeToHTTPS(URL(string: "https://example.test:8080/")!)),
        ("http://example.test/", false, .other, false, nil),
        ("srn://post.site/", true, .linkActivated, true, .switchToSRN(URL(string: "srn://post.site/")!)),
        ("srn://post.site/", true, .other, true, nil), ("srn://post.site/", true, .linkActivated, false, nil),
        ("srn://bad_host/", true, .linkActivated, true, nil), ("srn://post.site/", false, .linkActivated, true, nil),
        ("mailto:a@b", true, .linkActivated, true, .confirmExternal(URL(string: "mailto:a@b")!)),
        ("tel:123", true, .linkActivated, true, .confirmExternal(URL(string: "tel:123")!)),
        ("mailto:a@b", true, .other, false, nil), ("file:///tmp/", true, .linkActivated, true, nil),
        ("data:,test", true, .other, false, nil), ("data:,test", false, .other, false, .allow),
    ]
    for (address, main, type, gesture, expected) in webCases {
        let decision = decideNavigation(.init(url: URL(string: address), navigationType: type, isMainFrame: main,
                                              isUserInitiated: gesture, kind: .web))
        let passed: Bool
        if case .block = decision { passed = expected == nil } else { passed = decision == expected }
        check("web navigation \(address)", passed, "main=\(main) gesture=\(gesture) -> \(decision)")
    }
    for (input, want) in [("bücher.de", "https://xn--bcher-kva.de/"), ("example.com.", "https://example.com./"),
                          ("bücher.de/a?b", "https://xn--bcher-kva.de/a?b"), ("ü", nil), ("post.site.", "https://post.site./"),
                          ("example.com.:8443", "https://example.com.:8443/"), ("bücher.de:65536", nil), ("bücher.de:65536:443", nil), ("bücher.de:8443/x", "https://xn--bcher-kva.de:8443/x")] as [(String, String?)] {
        let got = SuggestionEngine.normalize(input)?.absoluteString
        check("normalize DNS form \(input)", got == want, "-> \(got ?? "nil")")
    }
    for (u, want) in [("https://post.site/", "https://post.site"), ("https://evil.box/x", "https://evil.box/x"),
                      ("https://localhost/", "https://localhost"), ("https://example.com/", "example.com"),
                      ("https://blog.post/", "blog.post")] {
        check("https display keeps the scheme on srn-looking hosts", displayAddress(u) == want, "\(u) -> \(displayAddress(u))")
    }
    check("https display keeps the scheme on a known srn name", displayAddress("https://blog.post/", knownSRN: ["blog.post"]) == "https://blog.post",
          displayAddress("https://blog.post/", knownSRN: ["blog.post"]))
    let plain = URL(string: "http://example.test/")!
    var walletNav = NavigationRequest(url: Wallet.home, navigationType: .linkActivated, isMainFrame: true,
                                      isUserInitiated: true, kind: .srn)
    if case .block = decideNavigation(walletNav) { check("site cannot open wallet", true, "site link blocked") }
    else { check("site cannot open wallet", false, "site link accepted") }
    walletNav.walletEntryAllowed = true
    check("native wallet navigation", decideNavigation(walletNav) == .allow, "browser-approved destination")
    var request = NavigationRequest(url: plain, navigationType: .other, isMainFrame: true, isUserInitiated: false, kind: .web)
    request.upgradeFailed = true
    check("failed HTTPS upgrade", decideNavigation(request) == .httpWarning(plain), "warn before sending")
    request.httpAllowed = true
    check("confirmed HTTP host", decideNavigation(request) == .allow, "per-tab permission takes precedence")
    print("SELFTEST-HEADERS \(fails == 0 ? "OK" : "FAILED") (\(fails) failing)")
    return fails == 0 ? 0 : 1
}
