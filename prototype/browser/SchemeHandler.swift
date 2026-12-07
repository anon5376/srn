// The srn:// scheme handler and the trust state for one tab.
import WebKit

struct PendingKeyChange: Equatable {
    let name: String
    let previousID: String
    let newID: String
    let firstSeen: Date
    let url: URL
    let nonce: String
}

final class WebContext {
    private static let registry = NSMapTable<WKWebView, WebContext>.weakToWeakObjects()
    static func register(_ c: WebContext, for webView: WKWebView) { registry.setObject(c, forKey: webView) }
    static func context(for webView: WKWebView) -> WebContext? { registry.object(forKey: webView) }

    private(set) var walletGeneration: UInt64 = 0
    private var walletExchanges: [ObjectIdentifier: BridgeExchange] = [:]
    func trackWallet(_ exchange: BridgeExchange) { walletExchanges[ObjectIdentifier(exchange)] = exchange }
    func finishWallet(_ exchange: BridgeExchange) { walletExchanges.removeValue(forKey: ObjectIdentifier(exchange)) }
    func cancelWalletRequests() {
        walletGeneration &+= 1
        for exchange in walletExchanges.values { exchange.cancel() }
        walletExchanges.removeAll()
    }

    let profile: Profile
    let log = ConnectionLog()
    private(set) var verified: [String: VerifiedSite] = [:]
    var pendingKeyChange: PendingKeyChange?

    init(profile: Profile) { self.profile = profile }

    func verifiedSite(for url: URL?) -> VerifiedSite? {
        guard url?.scheme?.lowercased() == "srn", let host = url?.host?.lowercased() else { return nil }
        return verified[host]
    }

    fileprivate func setProof(_ site: VerifiedSite?, for host: String) {
        guard site != nil || verified[host] != nil else { return }
        verified[host] = site
        NotificationCenter.default.post(name: .verifiedChanged, object: self)
    }
}

enum ContinuityDecision: Equatable {
    case proceed, interstitial(previousID: String, firstSeen: Date), reject(String)
}

func continuityDecision(host: String, site: VerifiedSite, keys: KeyContinuityStore) -> ContinuityDecision {
    switch classifyHost(host) {
    case .id?: return .proceed
    case .name(let name)?:
        guard let peer = site.peer, isRawID(peer) else { return .reject("The bridge did not verify a server key for this name.") }
        if case let .changed(previousID, firstSeen) = keys.check(name: name, serverID: peer) {
            return .interstitial(previousID: previousID, firstSeen: firstSeen)
        }
        return .proceed
    case nil: return .reject("Invalid SRN host.")
    }
}

/// A pinned request answered by another authenticated key was never sent on. A main-frame load shows the key-change
/// page when the saved key still disagrees; the request itself stays blocked (approval opens the address with a plain
/// GET, so the user resubmits any form). Subresources, and anything the saved key no longer explains, get an error.
enum PeerChangeAction: Equatable {
    case interstitial(previousID: String, firstSeen: Date, newID: String), block(String)
}

func peerChangeAction(host: String, site: VerifiedSite, keys: KeyContinuityStore, isMain: Bool) -> PeerChangeAction {
    guard isMain, let peer = site.peer, case let .interstitial(previous, firstSeen) = continuityDecision(host: host, site: site, keys: keys)
    else { return .block(BridgeFailure.peerChanged(site).message) }
    return .interstitial(previousID: previous, firstSeen: firstSeen, newID: peer)
}

/// The identity check that must pass before a request carrying a body, an unsafe method or credentials leaves for a name.
enum ContinuityProbe: Equatable {
    case firstUse          // no saved key: learn it with a bodyless HEAD, save it, then send pinned to it
    case pinned(String)    // the saved key, sent as Srn-Expect-Peer

    var method: String { self == .firstUse ? "HEAD" : "GET" }
}

func continuityProbeNeeded(method: String, headers: [String: String], hasBody: Bool, host: String,
                           keys: KeyContinuityStore) -> ContinuityProbe? {
    guard case .name(let name)? = classifyHost(host),
          hasBody || !["GET", "HEAD"].contains(method) ||
              headers.keys.contains(where: { ["cookie", "authorization"].contains($0.lowercased()) }) else { return nil }
    return keys.lookup(name).map { .pinned($0.serverID.lowercased()) } ?? .firstUse
}

/// `host` is the bridge host, `target` the original request's bridge path. Each probe uses its own authenticated
/// connection, and the real request follows on another one (spec/bridge-auth.md).
func continuityProbeRequest(host: String, target: String, probe: ContinuityProbe) -> BridgeRequest {
    switch probe {
    case .firstUse: return BridgeRequest(method: "HEAD", target: "/\(host)/")
    case .pinned(let peer): return BridgeRequest(method: "GET", target: target, expectPeer: peer)
    }
}

final class SRNSchemeHandler: NSObject, WKURLSchemeHandler {
    // Only active requests retain the WebKit task. Completed and cancelled tasks leave no tombstone.
    private final class Load {
        let task: WKURLSchemeTask
        let context: WebContext
        let isMain: Bool
        let pageGeneration: Int
        var url: URL
        var method: String
        var started = ProcessInfo.processInfo.systemUptime
        var transport: BridgeExchange?
        var credentialsAllowed = true
        var port = 0
        var token = ""
        var hops = 0
        var probe: ContinuityProbe?
        var body: Data?          // the upload, read once off the main thread before any probe
        var status: Int?
        var bytes = 0

        init(_ task: WKURLSchemeTask, url: URL, context: WebContext) {
            self.task = task
            self.context = context
            self.url = url
            self.method = task.request.httpMethod ?? "GET"
            isMain = context.log.takeMainDocument(task.request)
            pageGeneration = context.log.pageGeneration
        }

        func record(_ outcome: ConnectionOutcome, _ status: Int?, site: VerifiedSite? = nil, detail: String? = nil) {
            guard pageGeneration == context.log.pageGeneration else { return }
            context.log.record(method: probe?.method ?? method, url: url.absoluteString, isMainDocument: isMain, outcome: outcome,
                               status: status, peer: site?.peer, name: site?.name, session: site?.session, bytes: bytes,
                               duration: ProcessInfo.processInfo.systemUptime - started, detail: probe == nil ? detail : "key check before sending")
        }
    }

    private let bridge: Bridge
    init(bridge: Bridge = .shared) { self.bridge = bridge }

    private var active: [ObjectIdentifier: Load] = [:]
    private var waiting: [ObjectIdentifier: Load] = [:]
    private var waitingForBridge = false
    private static let csp = "default-src srn: data: blob: 'unsafe-inline' 'unsafe-eval' 'wasm-unsafe-eval'; form-action srn:"

    func webView(_ webView: WKWebView, start task: WKURLSchemeTask) {
        start(task, in: WebContext.context(for: webView))
    }

    func start(_ task: WKURLSchemeTask, in registered: WebContext?) {
        let context = registered ?? WebContext(profile: .main)
        guard let url = task.request.url else {
            context.log.record(method: task.request.httpMethod ?? "GET", url: "", isMainDocument: false,
                               outcome: .invalidAddress, duration: 0, detail: "Missing request URL")
            task.didFailWithError(URLError(.badURL))
            return
        }
        let load = Load(task, url: url, context: context)
        active[ObjectIdentifier(task)] = load
        if load.isMain {
            context.pendingKeyChange = nil
            if let host = url.host?.lowercased() { context.setProof(nil, for: host) }
        }
        guard registered != nil else {
            reject(load, .rejected, 502, "The browser could not identify the profile for this tab.")
            return
        }
        if Wallet.page(url) {
            guard load.isMain, load.method == "GET", let resource = Bundle.main.url(forResource: "wallet", withExtension: "html"),
                  let page = try? String(contentsOf: resource, encoding: .utf8) else {
                reject(load, .rejected, 403, "The wallet is available as a top-level page."); return
            }
            html(load, 200, page, policy: "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
            return
        }
        guard Self.validHost(url) != nil else {
            reject(load, .invalidAddress, 400, "not a valid srn:// address (the host must be a 52-character server id or an SRN name such as notes.alice)", code: "invalid_address")
            return
        }
        waiting[ObjectIdentifier(task)] = load
        guard !waitingForBridge else { return }
        waitingForBridge = true
        bridge.whenReady { [weak self] port in
            guard let self else { return }
            let requests = self.waiting.values
            self.waiting.removeAll()
            self.waitingForBridge = false
            for load in requests where self.belongsToCurrentPage(load) {
                if let port {
                    load.port = port
                    load.token = self.bridge.token
                    self.send(load)
                } else {
                    let reason = self.bridge.state == .starting ? "The SRN bridge is still starting. Try again." : "The bridge is not ready."
                    self.reject(load, .bridgeError, 502, self.bridge.failure ?? reason, offline: true)
                }
            }
        }
    }

    func webView(_ webView: WKWebView, stop task: WKURLSchemeTask) {
        guard let load = active.removeValue(forKey: ObjectIdentifier(task)) else { return }
        waiting.removeValue(forKey: ObjectIdentifier(task))
        detach(load)?.cancel()
    }

    private func isActive(_ load: Load) -> Bool { active[ObjectIdentifier(load.task)] === load }

    private static func validHost(_ url: URL) -> String? {
        guard url.scheme?.lowercased() == "srn", let host = url.host?.lowercased(), classifyHost(host) != nil else { return nil }
        return host
    }

    private func belongsToCurrentPage(_ load: Load) -> Bool {
        guard isActive(load) else { return false }
        guard load.pageGeneration == load.context.log.pageGeneration else {
            active.removeValue(forKey: ObjectIdentifier(load.task))
            detach(load)?.cancel()
            load.task.didFailWithError(URLError(.cancelled))
            return false
        }
        return true
    }

    @discardableResult
    private func detach(_ load: Load) -> BridgeExchange? {
        let exchange = load.transport
        load.transport = nil
        return exchange
    }

    private func ensureCurrentBridge(_ load: Load) -> Bool {
        guard bridge.serves(port: load.port, token: load.token) else {
            reject(load, .bridgeError, 502, "The bridge restarted during this request.", offline: true)
            return false
        }
        return true
    }

    private func send(_ load: Load, afterProbe: Bool = false) {
        guard belongsToCurrentPage(load) else { return }
        guard let host = Self.validHost(load.url) else {
            reject(load, .invalidAddress, 400, "not a valid srn:// address", code: "invalid_address")
            return
        }
        guard ensureCurrentBridge(load) else { return }

        let original = load.task.request
        let headers = (original.allHTTPHeaderFields ?? [:]).filter {
            let k = $0.key.lowercased()
            return k != "host" && (load.credentialsAllowed || !["cookie", "authorization"].contains(k))
                && (load.hops == 0 || !["content-length", "transfer-encoding"].contains(k))
        }
        let hasBody = load.hops == 0 && (original.httpBody != nil || original.httpBodyStream != nil)
        if hasBody && load.body == nil {
            if let data = original.httpBody {
                guard data.count <= uploadLimit else { return rejectUpload(load) }
                load.body = data
            } else if let stream = original.httpBodyStream {
                // A stream read blocks, so it never runs on the main thread.
                DispatchQueue.global(qos: .userInitiated).async { [weak self, weak load] in
                    let data = readAll(stream)
                    DispatchQueue.main.async {
                        guard let self, let load, self.isActive(load) else { return }
                        guard let data else { return self.rejectUpload(load) }
                        load.body = data
                        self.send(load, afterProbe: afterProbe)
                    }
                }
                return
            }
        }
        let target = bridgeHost(host)
        let path = bridgeTarget(load.url, host: target)
        load.probe = afterProbe ? nil : continuityProbeNeeded(method: load.method, headers: headers, hasBody: hasBody,
                                                              host: target, keys: load.context.profile.keys)
        var request: BridgeRequest
        if let probe = load.probe {
            request = continuityProbeRequest(host: target, target: path, probe: probe)
        } else {
            request = BridgeRequest(method: load.method, target: path, headers: headers.sorted { $0.key < $1.key }.map { ($0.key, $0.value) })
            // After a passed key check the bridge itself refuses to send this request to any other server key.
            if afterProbe {
                guard let pin = load.context.profile.keys.lookup(target)?.serverID.lowercased() else {
                    reject(load, .rejected, 502, "The server key was not saved, so this request was not sent.")
                    return
                }
                request.expectPeer = pin
            }
            if hasBody { request.body = load.body }
        }
        load.started = ProcessInfo.processInfo.systemUptime
        load.bytes = 0
        load.status = nil
        load.transport = BridgeExchange.start(port: load.port, token: load.token, target: target, request: request) {
            [weak self, weak load] exchange, result in
            guard let self, let load, load.transport === exchange else { return }
            load.transport = nil
            self.finished(load, result)
        }
    }

    private func finished(_ load: Load, _ result: Result<BridgeReply, BridgeFailure>) {
        guard belongsToCurrentPage(load) else { return }
        guard ensureCurrentBridge(load) else { return }
        guard let host = Self.validHost(load.url) else {
            reject(load, .invalidAddress, 400, "not a valid srn:// address", code: "invalid_address")
            return
        }
        let reply: BridgeReply
        switch result {
        case .success(let r): reply = r
        case .failure(.cancelled): return
        case .failure(.peerChanged(let site)):
            switch peerChangeAction(host: bridgeHost(host), site: site, keys: load.context.profile.keys, isMain: load.isMain) {
            case let .interstitial(previous, firstSeen, peer):
                showKeyChange(load, host: host, target: bridgeHost(host), site: site, previous: previous, peer: peer, firstSeen: firstSeen)
            case .block(let why):
                reject(load, .keyChanged, 502, why, site: site)
            }
            return
        case .failure(.budget):
            reject(load, .bridgeError, 503, BridgeFailure.budget.message)
            return
        case .failure(let f):
            if case .unverified = f { reject(load, .rejected, 502, f.message) } else { reject(load, .bridgeError, 502, f.message) }
            return
        }
        load.status = reply.status
        load.bytes = reply.body.count
        let target = bridgeHost(host)
        guard let site = reply.site else {
            // A signed bridge-local reply names no site. Only the local error page shows its bounded text.
            let why = String(decoding: reply.body.prefix(4096), as: UTF8.self)
                .trimmingCharacters(in: .whitespacesAndNewlines).replacingOccurrences(of: load.token, with: "[redacted]")
            let missing = ["name_not_found_chain", "name_no_record", "name_lookup_disabled"].contains(reply.errorCode ?? "")
            reject(load, missing ? .nameNotFound : .rejected, reply.status,
                   why.isEmpty ? "The bridge could not complete this request." : why, code: reply.errorCode)
            return
        }
        // A 412 is a key change only when BridgeExchange saw another signed key than the Srn-Expect-Peer it sent
        // (.peerChanged above). Any other 412, such as a failed If-Match, is the site's own response.
        guard checkContinuity(load, host: host, target: target, site: site) else { return }
        func field(_ name: String) -> String? { reply.headers.first { $0.0.caseInsensitiveCompare(name) == .orderedSame }?.1 }
        if let probe = load.probe {
            // First use: checkContinuity just saved this key. Pinned: it must still be the saved key.
            let expected: String?
            if case .pinned(let peer) = probe { expected = peer } else { expected = site.peer }
            guard let expected, site.peer == expected, load.context.profile.keys.check(name: target, serverID: expected) == .match else {
                reject(load, .rejected, 502, "The remembered key changed while checking this request.")
                return
            }
            load.record(.verified, reply.status, site: site)
            send(load, afterProbe: true)
            return
        }
        if (300..<400).contains(reply.status), let location = field("Location") {
            guard let next = URL(string: location, relativeTo: load.url)?.absoluteURL, let nextHost = Self.validHost(next) else {
                reject(load, .blockedNavigation, 200, "This site redirects to an invalid or non-SRN address.", code: "redirect_blocked", site: site)
                return
            }
            guard load.isMain || load.hops < 5 else {
                reject(load, .rejected, 508, "too many redirects", site: site)
                return
            }
            load.record(.verified, reply.status, site: site, detail: "Redirect to \(next.absoluteString)")
            if load.isMain {
                load.context.setProof(site, for: host)
                html(load, 200, "<!doctype html><meta http-equiv=\"refresh\" content=\"0;url=\(htmlEscape(next.absoluteString))\">",
                     policy: field("Content-Security-Policy"))
            } else {
                if nextHost != host { load.credentialsAllowed = false }
                load.url = next
                load.method = "GET"
                load.hops += 1
                send(load)
            }
            return
        }

        var headers: [String: String] = [:]
        for (name, value) in reply.headers where !["content-encoding", "content-security-policy"].contains(name.lowercased()) {
            headers[name] = headers[name].map { $0 + ", " + value } ?? value
        }
        if load.isMain { load.context.setProof(site, for: host) }
        guard belongsToCurrentPage(load) else { return }
        deliverHeaders(load, reply.status, headers, policy: field("Content-Security-Policy"))
        guard isActive(load) else { return }
        if !reply.body.isEmpty { load.task.didReceive(reply.body) }
        reply.hold?.release() // WebKit has the body; other responses may use the budget now
        guard isActive(load) else { return }
        load.record(.verified, reply.status, site: site)
        active.removeValue(forKey: ObjectIdentifier(load.task))
        load.task.didFinish()
    }

    private func rejectUpload(_ load: Load) {
        reject(load, .rejected, 413, "This upload is larger than \(uploadLimit >> 20) MiB, so it was not sent.")
    }

    private func checkContinuity(_ load: Load, host: String, target: String, site: VerifiedSite) -> Bool {
        let context = load.context
        switch continuityDecision(host: target, site: site, keys: context.profile.keys) {
        case .proceed:
            let pinnedProbe: Bool
            if case .pinned? = load.probe { pinnedProbe = true } else { pinnedProbe = false }
            if !pinnedProbe, let name = site.name, let peer = site.peer, !context.profile.keys.remember(name: name, serverID: peer) {
                reject(load, .rejected, 502, "Could not retain the verified key.", site: site)
                return false
            }
            return true
        case .reject(let reason):
            reject(load, .rejected, 502, reason, site: site)
        case let .interstitial(previous, firstSeen):
            guard load.isMain, let peer = site.peer else {
                reject(load, .keyChanged, 502, "The site's server key changed.", site: site)
                return false
            }
            showKeyChange(load, host: host, target: target, site: site, previous: previous, peer: peer, firstSeen: firstSeen)
        }
        return false
    }

    /// Ends a main-frame load with the key-change page. Nothing is sent: approving it loads the address again.
    private func showKeyChange(_ load: Load, host: String, target: String, site: VerifiedSite, previous: String, peer: String,
                               firstSeen: Date) {
        let context = load.context
        let change = PendingKeyChange(name: target, previousID: previous, newID: peer, firstSeen: firstSeen,
                                      url: load.url, nonce: UUID().uuidString)
        context.pendingKeyChange = change
        context.setProof(nil, for: host)
        load.record(.keyChanged, 200, site: site, detail: "The site's server key changed.")
        html(load, 200, keyChangePage(url: change.url, name: change.name, previousID: previous, newID: peer,
                                      firstSeen: firstSeen, nonce: change.nonce))
        NotificationCenter.default.post(name: .keyChangeDetected, object: context, userInfo: ["change": change])
    }

    private func reject(_ load: Load, _ outcome: ConnectionOutcome, _ status: Int, _ reason: String,
                        code: String? = nil, offline: Bool = false, site: VerifiedSite? = nil) {
        if load.isMain, load.context.log.pageGeneration == load.pageGeneration, let host = load.url.host?.lowercased() {
            load.context.setProof(nil, for: host)
        }
        load.record(outcome, status, site: site, detail: reason)
        html(load, load.probe != nil && load.isMain ? 200 : status, errorPage(load.url, reason, code: code, offline: offline))
    }

    private func html(_ load: Load, _ status: Int, _ text: String, policy: String? = nil) {
        guard isActive(load) else { return }
        detach(load)?.cancel()
        deliverHeaders(load, status, ["Content-Type": "text/html; charset=utf-8"], policy: policy)
        guard isActive(load) else { return }
        load.task.didReceive(Data(text.utf8))
        guard active.removeValue(forKey: ObjectIdentifier(load.task)) != nil else { return }
        load.task.didFinish()
    }

    private func deliverHeaders(_ load: Load, _ status: Int, _ headers: [String: String], policy: String?) {
        var fields = headers
        // CSP policy lists are conjunctive; the site can tighten the browser's policy.
        fields["Content-Security-Policy"] = [policy, Self.csp].compactMap { $0 }.joined(separator: ", ")
        let response = HTTPURLResponse(url: load.url, statusCode: status, httpVersion: "HTTP/1.1", headerFields: fields)!
        load.task.didReceive(response)
    }
}
