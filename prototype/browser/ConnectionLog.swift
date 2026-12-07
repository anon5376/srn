// One tab's bounded connection history and isolated WebKit CSP reporting.
import WebKit

enum ConnectionOutcome: String {
    case verified, nameNotFound, rejected, keyChanged, bridgeError, invalidAddress, blockedClassical, blockedNavigation, openedExternally, openedWebTab
}

struct ConnectionEntry: Identifiable, Equatable {
    let id: Int
    let time: Date
    let method: String
    let url: String
    let isMainDocument: Bool
    let outcome: ConnectionOutcome
    let status: Int?
    let peer: String?
    let name: String?
    let session: String?
    let bytes: Int
    let duration: TimeInterval?
    let detail: String?
}

final class ConnectionLog {
    private(set) var entries: [ConnectionEntry] = []
    private(set) var pageURL: String?
    private(set) var pageGeneration = 0
    private var expectingDocument = false
    private var nextID = 0
    private var notificationScheduled = false
    private var openedExternally = false

    func beginPage(url: String) {
        clear()
        pageURL = url
        pageGeneration += 1
        expectingDocument = true
    }

    // A page may request its own URL as a subresource. mainDocumentURL alone
    // cannot distinguish that request from the navigation that opened the page.
    func takeMainDocument(_ request: URLRequest) -> Bool {
        guard let url = request.url, request.mainDocumentURL == url else { return false }
        guard let pageURL else { return true }
        guard expectingDocument, var wanted = URLComponents(string: pageURL),
              var actual = URLComponents(url: url, resolvingAgainstBaseURL: false) else { return false }
        wanted.fragment = nil
        actual.fragment = nil
        if wanted.path.isEmpty { wanted.path = "/" }
        if actual.path.isEmpty { actual.path = "/" }
        guard wanted.url == actual.url else { return false }
        expectingDocument = false
        return true
    }

    func clear() {
        entries.removeAll(keepingCapacity: true)
        openedExternally = false
        changed()
    }

    func record(method: String, url: String, isMainDocument: Bool, outcome: ConnectionOutcome, status: Int? = nil,
                peer: String? = nil, name: String? = nil, session: String? = nil, bytes: Int = 0,
                duration: TimeInterval? = nil, detail: String? = nil) {
        if entries.count == 1_000 { entries.removeFirst() }
        entries.append(ConnectionEntry(id: nextID, time: Date(), method: method, url: url, isMainDocument: isMainDocument,
                                       outcome: outcome, status: status, peer: peer, name: name, session: session,
                                       bytes: bytes, duration: duration, detail: detail))
        nextID += 1
        if outcome == .openedExternally { openedExternally = true }
        changed()
    }

    struct Summary: Equatable { let total: Int; let verified: Int; let blocked: Int; let failed: Int; let allOverSRN: Bool }

    var summary: Summary {
        var verified = 0, blocked = 0, failed = 0
        for entry in entries {
            switch entry.outcome {
            case .verified: verified += 1
            case .blockedClassical, .blockedNavigation: blocked += 1
            case .nameNotFound, .keyChanged, .rejected, .bridgeError, .invalidAddress: failed += 1
            case .openedExternally, .openedWebTab: break
            }
        }
        return Summary(total: entries.count, verified: verified, blocked: blocked, failed: failed, allOverSRN: !openedExternally)
    }

    private func changed() {
        guard !notificationScheduled else { return }
        notificationScheduled = true
        DispatchQueue.main.async { [weak self] in
            guard let self else { return }
            self.notificationScheduled = false
            NotificationCenter.default.post(name: .connectionLogChanged, object: self)
        }
    }
}

enum ClassicalBlockReporter {
    private static let networkSchemes = ["http", "https", "ws", "wss", "ftp"]

    private final class Receiver: NSObject, WKScriptMessageHandler {
        func userContentController(_ controller: WKUserContentController, didReceive message: WKScriptMessage) {
            guard let view = message.webView, let context = WebContext.context(for: view),
                  let fields = entryFields(from: message.body) else { return }
            context.log.record(method: "CSP", url: fields.url, isMainDocument: false,
                               outcome: .blockedClassical, detail: fields.directive)
        }
    }

    static func install(on controller: WKUserContentController) {
        let world = WKContentWorld.world(name: "srn-chrome")
        let script = """
        document.addEventListener("securitypolicyviolation", event => {
          if (!event.isTrusted || !/^(\(networkSchemes.joined(separator: "|"))):/i.test(event.blockedURI)) return;
          window.webkit.messageHandlers.srnBlocked.postMessage({
            uri: event.blockedURI, directive: event.effectiveDirective, page: event.documentURI
          });
        }, true);
        """
        controller.add(Receiver(), contentWorld: world, name: "srnBlocked")
        controller.addUserScript(WKUserScript(source: script, injectionTime: .atDocumentStart, forMainFrameOnly: false, in: world))
    }

    static func entryFields(from body: Any) -> (url: String, directive: String)? {
        guard let fields = body as? [String: Any],
              let uri = fields["uri"] as? String, let scheme = URL(string: uri)?.scheme,
              networkSchemes.contains(scheme.lowercased()),
              let directive = fields["directive"] as? String, !directive.isEmpty,
              let page = fields["page"] as? String, !page.isEmpty else { return nil }
        return (uri, directive)
    }
}
