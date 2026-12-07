import WebKit

enum Wallet {
    static let home = URL(string: "srn://wallet.self/")!
    static func page(_ url: URL?) -> Bool {
        guard let url else { return false }
        return url.absoluteString == "srn://wallet.self" || url.absoluteString.hasPrefix(home.absoluteString)
    }

    static func address(_ input: String) -> String? {
        guard input.utf8.count == 64, input.utf8.allSatisfy({
            (48...57).contains($0) || (65...70).contains($0) || (97...102).contains($0)
        }) else { return nil }
        return input.lowercased()
    }

    static func route(_ op: String, _ value: String) -> String? {
        if op == "tip", value.isEmpty { return "tip" }
        guard op == "lookup" else { return nil }
        if let address = address(value) { return "account/" + address }
        return isValidName(value) ? "name/" + value : nil
    }
}

// WebKit ties the reply promise to its sending frame even if the tab navigates away.
final class WalletMessages: NSObject, WKScriptMessageHandlerWithReply {
    private var confirming = false

    func userContentController(_ controller: WKUserContentController, didReceive message: WKScriptMessage,
                               replyHandler: @escaping (Any?, String?) -> Void) {
        let frame = message.frameInfo, origin = frame.securityOrigin
        guard frame.isMainFrame, origin.protocol == "srn", origin.host == "wallet.self", origin.port == 0,
              Wallet.page(frame.request.url), let web = message.webView, Wallet.page(web.url),
              let context = WebContext.context(for: web),
              let body = message.body as? [String: Any], let op = body["op"] as? String,
              let value = body["value"] as? String, value.utf8.count <= 200 else {
            replyHandler(nil, "Invalid wallet request."); return
        }
        let generation = context.walletGeneration
        switch op {
        case "settings":
            guard value.isEmpty, web.window?.isKeyWindow == true else { replyHandler(nil, "Open the wallet tab first."); return }
            SettingsWindowController.show()
            replyHandler("{}", nil)
        case "wallets", "send", "status":
            control(op, value, web, frame.request.url, replyHandler)

        case "list", "add", "remove":
            context.profile.wallet.apply(op, value) { entries in
                guard let entries,
                      let data = try? JSONEncoder().encode(entries) else {
                    replyHandler(nil, "Enter a 64-character hex address. You can save up to 100 addresses."); return
                }
                replyHandler(String(decoding: data, as: UTF8.self), nil)
            }
        default:
            guard let route = Wallet.route(op, value) else { replyHandler(nil, "Invalid address or SRN name."); return }
            Bridge.shared.whenReady { port in
                guard let port else { replyHandler(nil, "The SRN bridge is offline."); return }
                guard context.walletGeneration == generation else { replyHandler(nil, "Wallet closed."); return }
                let req = BridgeRequest(method: "GET", target: "/.srn/chain/" + route)
                context.trackWallet(BridgeExchange.start(port: port, token: Bridge.shared.token, target: ".srn", request: req) { exchange, result in
                    context.finishWallet(exchange)
                    switch result {
                    case .success(let reply) where reply.site == nil && reply.body.count <= 32768:
                        guard reply.headers.contains(where: { $0.0.lowercased() == "content-type" && $0.1.hasPrefix("application/json") })
                        else { replyHandler(nil, "The chain query is unavailable."); return }
                        replyHandler(String(decoding: reply.body, as: UTF8.self), nil)
                    default: replyHandler(nil, "Could not verify the chain response.")
                    }
                })
            }
        }
    }

    private func control(_ op: String, _ value: String, _ web: WKWebView, _ source: URL?,
                         _ reply: @escaping (Any?, String?) -> Void) {
        guard let context = WebContext.context(for: web) else { reply(nil, "Wallet closed."); return }
        let generation = context.walletGeneration
        let transfer = WalletTransfer(value)
        guard (op == "wallets" && value.isEmpty) || (op == "status" && WalletTransfer.hexID(value)) ||
                (op == "send" && transfer != nil) else { reply(nil, "Invalid wallet request."); return }
        Bridge.shared.whenReady { port in
            guard let port, context.walletGeneration == generation, web.url == source else { reply(nil, "The wallet is unavailable."); return }
            let token = Bridge.shared.token
            func post(_ route: String, _ fields: [String: String], uncertainID: String? = nil, _ done: @escaping (Data) -> Void) {
                guard context.walletGeneration == generation else { reply(nil, "Wallet closed."); return }
                guard let body = try? JSONEncoder().encode(fields) else { reply(nil, "Invalid wallet request."); return }
                let request = BridgeRequest(method: "POST", target: "/.srn/wallet/" + route, body: body)
                context.trackWallet(BridgeExchange.start(port: port, token: token, target: ".srn", request: request) { exchange, result in
                    context.finishWallet(exchange)
                    guard case .success(let response) = result, response.site == nil, response.body.count <= 32768 else {
                        if let uncertainID, let data = try? JSONEncoder().encode(["txid": uncertainID, "status": "submission unconfirmed"]) {
                            done(data)
                        } else { reply(nil, "Wallet service unavailable.") }
                        return
                    }
                    if response.status != 200 {
                        let obj = try? JSONDecoder().decode([String: String].self, from: response.body)
                        reply(nil, obj?["error"] ?? "Wallet request refused."); return
                    }
                    done(response.body)
                })
            }
            func finish(_ data: Data) { reply(String(decoding: data, as: UTF8.self), nil) }
            if op == "wallets" { post("list", [:], finish); return }
            if op == "status" { post("status", ["id": value], finish); return }
            guard let transfer else { reply(nil, "Invalid transfer."); return }
            post("quote", ["from": transfer.from, "to": transfer.to, "atoms": transfer.atoms, "request_id": transfer.requestID]) { data in
                if let receipt = try? JSONSerialization.jsonObject(with: data) as? [String: Any], receipt["status"] is String,
                   let txid = receipt["txid"] as? String, WalletTransfer.hexID(txid) {
                    finish(data); return
                }
                guard context.walletGeneration == generation, let q = transfer.checkedQuote(data), let window = web.window, window.isKeyWindow,
                      web.url == source, !web.isLoading, !self.confirming, window.attachedSheet == nil else {
                    reply(nil, "Reopen the wallet and review the transfer."); return
                }
                self.confirming = true
                let alert = NSAlert()
                alert.messageText = "Send LTX on "+q.network+"?"
                alert.informativeText = "From "+q.from+"\nTo "+q.to+"\n\nAmount "+q.amount+" LTX\nMaximum fee "+q.fee+" LTX\nMaximum total "+q.total+" LTX"
                alert.addButton(withTitle: "Cancel")
                alert.addButton(withTitle: "Send")
                alert.beginSheetModal(for: window) { choice in
                    self.confirming = false
                    guard choice == .alertSecondButtonReturn, web.window === window, web.url == source,
                          !web.isLoading, Bridge.shared.token == token else { reply(nil, "Transfer cancelled."); return }
                    post("send", ["id": q.id, "confirm": WalletTransfer.confirmation(token, q.id)], uncertainID: q.txid, finish)
                }
            }
        }
    }
}
