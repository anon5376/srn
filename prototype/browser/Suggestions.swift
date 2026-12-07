import Foundation
import Darwin

enum SuggestionKind: String { case go, history, bookmark, name, invalid }
struct Suggestion: Equatable {
    let kind: SuggestionKind; let title: String; let url: String; let detail: String
    var isSRN: Bool { url.prefix(4).lowercased() == "srn:" }
}

enum SuggestionEngine {
    static let siteNames = ["main.site", "post.site", "notes.site", "app.site", "blog.post.site"]

    private static func webHost(_ host: String, withPort: Bool) -> Bool {
        if host == "localhost" { return true }
        if host.hasPrefix("["), host.hasSuffix("]") {
            var ipv6 = in6_addr()
            return inet_pton(AF_INET6, String(host.dropFirst().dropLast()), &ipv6) == 1
        }
        var ipv4 = in_addr()
        if inet_pton(AF_INET, host, &ipv4) == 1 { return true }
        let labels = host.split(separator: ".", omittingEmptySubsequences: false)
        guard host.utf8.count <= 253, (withPort || labels.count >= 2), let last = labels.last,
              labels.allSatisfy({ label in
                  (1...63).contains(label.count) && label.first != "-" && label.last != "-" &&
                      label.allSatisfy { $0.isLetter || $0.isNumber || $0 == "-" }
              }) else { return false }
        return last.allSatisfy(\.isLetter) || (last.hasPrefix("xn--") && last.count > 4) ||
            (withPort && !last.allSatisfy(\.isNumber))
    }

    static func normalize(_ input: String, knownSRN: Set<String> = []) -> URL? {
        let text = input.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !text.isEmpty, !text.contains("\\"), text.rangeOfCharacter(from: CharacterSet.controlCharacters.union(.whitespacesAndNewlines)) == nil else { return nil }
        let lower = text.lowercased()
        if lower.hasPrefix("http://") || lower.hasPrefix("https://") {
            guard var parts = URLComponents(string: text), let host = parts.host, !host.isEmpty else { return nil }
            parts.scheme = parts.scheme?.lowercased()
            if parts.scheme == "https" && parts.path.isEmpty { parts.path = "/" }
            return parts.url
        }
        let explicitSRN = lower.hasPrefix("srn://")
        let address = explicitSRN ? text.dropFirst(6) : text[...]
        let end = address.firstIndex(where: { "/?#".contains($0) }) ?? address.endIndex
        let authority = address[..<end]
        guard !authority.isEmpty else { return nil }
        if !explicitSRN, !authority.utf8.allSatisfy({ $0 < 128 }) || authority.hasSuffix(".") || authority.contains(".:") {
            // An internationalised ("bücher.de") or fully qualified ("example.com.") DNS host, with an optional port:
            // never an srn name. Foundation converts a Unicode host to its ASCII (punycode) form.
            var hostPart = authority[...], port: Int?
            if let colon = authority.lastIndex(of: ":") {
                let p = authority[authority.index(after: colon)...]
                guard !p.isEmpty, p.allSatisfy(\.isNumber), let n = Int(p), (0...65535).contains(n) else { return nil }
                hostPart = authority[..<colon]
                guard !hostPart.contains(":") else { return nil } // one port only ("host:1:2" is not an address)
                port = n
            }
            let tail = address[end...]
            guard var c = URLComponents(string: "https://\(hostPart)/") else { return nil }
            c.port = port
            guard let base = c.url, let h = base.host?.lowercased(),
                  webHost(h.hasSuffix(".") ? String(h.dropLast()) : h, withPort: false),
                  let u = URL(string: base.absoluteString.dropLast() + (tail.first == "/" ? "" : "/") + tail) else { return nil }
            return u
        }
        guard authority.utf8.allSatisfy({ $0 < 128 }) else { return nil }
        let host = authority.lowercased()
        let tierName = host.contains(".") && srnTiers.contains(String(host.split(separator: ".").last ?? ""))
        let scheme: String
        if explicitSRN {
            guard host == "wallet.self" || classifyHost(host) != nil else { return nil }
            scheme = "srn"
        } else if !host.hasSuffix("]"), let colon = host.lastIndex(of: ":") {
            let port = host[host.index(after: colon)...]
            let hostname = String(host[..<colon])
            guard !["srn", "http", "https", "mailto", "tel", "javascript", "file", "about", "data", "ftp", "blob"].contains(hostname),
                  !port.isEmpty, port.allSatisfy(\.isNumber), let number = Int(port), (0...65535).contains(number),
                  webHost(hostname, withPort: true) else { return nil }
            scheme = "https"
        } else if host == "wallet.self" || isRawID(host) || (isValidName(host) && (tierName || aliasTarget(host) != nil || knownSRN.contains(host))) {
            scheme = "srn"
        } else if webHost(host, withPort: false) {
            scheme = "https"
        } else if !host.contains("."), isValidName(host) {
            scheme = "srn"
        } else { return nil }
        let tail = address[end...]
        let root = tail.first == "/" ? "" : "/"
        return URL(string: "\(scheme)://\(host)\(root)\(tail)")
    }

    // Search is an address-bar action. History, bookmarks and navigation policy still validate URLs strictly.
    static func searchURL(_ input: String) -> URL? {
        let text = input.trimmingCharacters(in: .whitespacesAndNewlines)
        let scalars = text.unicodeScalars
        guard text.rangeOfCharacter(from: .controlCharacters) == nil,
              scalars.first != "~", scalars.first != ".", text.rangeOfCharacter(from: CharacterSet(charactersIn: "/\\:@。．｡")) == nil,
              let space = scalars.firstIndex(where: { $0.properties.isWhitespace }) else { return nil }
        let first = scalars[..<space]
        guard !first.contains("."), String(first).lowercased() != "localhost" else { return nil }
        let unreserved = CharacterSet(charactersIn: "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-._~")
        guard let query = text.addingPercentEncoding(withAllowedCharacters: unreserved) else { return nil }
        return URL(string: "srn://search/?q=" + query)
    }

    private struct Match {
        let prefix: Bool
        let source: Int
        let score: Double
        let order: Int
        func precedes(_ other: Match) -> Bool {
            if prefix != other.prefix { return prefix }
            if source != other.source { return source < other.source }
            if score != other.score { return score > other.score }
            return order < other.order
        }
    }
    private static func searchText(_ text: String) -> String {
        let lower = text.lowercased()
        return String(lower.dropFirst(schemePrefix(lower).count))
    }

    private static func schemePrefix(_ address: String) -> String {
        let head = address.prefix(8).lowercased()
        return ["srn://", "https://", "http://"].first(where: head.hasPrefix) ?? ""
    }

    private static func srnHosts(_ history: [HistoryEntry], _ bookmarks: [Bookmark], _ names: [String]) -> Set<String> {
        var hosts = Set((names + siteNames).map { $0.lowercased() })
        func add(_ url: String) {
            guard url.prefix(6).lowercased() == "srn://" else { return }
            hosts.insert(url.dropFirst(6).prefix { !"/?#".contains($0) }.lowercased())
        }
        for h in history { add(h.url) }
        for b in bookmarks { add(b.url) }
        return hosts
    }

    static func suggest(_ input: String, history: [HistoryEntry], bookmarks: [Bookmark], knownNames: [String],
                        limit: Int = 8, now: Date = Date()) -> [Suggestion] {
        guard limit > 0 else { return [] }
        let text = input.trimmingCharacters(in: .whitespacesAndNewlines)
        let needle = searchText(text)
        var rows: [Suggestion] = []
        if let url = normalize(text, knownSRN: srnHosts(history, bookmarks, knownNames)) {
            let detail = url.scheme == "srn" ? "Open over SRN" : url.scheme == "https" ? "Open over https" : "Open over http (not encrypted)"
            rows.append(Suggestion(kind: .go, title: text, url: url.absoluteString,
                                   detail: detail))
        } else if let url = searchURL(text) {
            rows.append(Suggestion(kind: .go, title: text, url: url.absoluteString, detail: "Search SRN"))
        } else if !text.isEmpty {
            rows.append(Suggestion(kind: .invalid, title: "Not an address", url: "",
                                   detail: "Type a site name like post.site, a server key, or a web address like example.com."))
        }
        let capacity = limit - rows.count
        guard capacity > 0 else { return rows }
        let firstURL = rows.first?.url
        var top: [(match: Match, row: Suggestion)] = []
        func consider(_ raw: String, title: String, kind: SuggestionKind, source: Int, score: Double, order: Int) {
            // Only parse URLs which could actually enter the short ranked list.
            let scheme = schemePrefix(raw)
            guard !scheme.isEmpty else { return }
            let address = raw.dropFirst(scheme.count).lowercased()
            let prefix = needle.isEmpty || address.hasPrefix(needle)
            guard prefix || address.contains(needle) || title.lowercased().contains(needle) else { return }
            let match = Match(prefix: prefix, source: source, score: score, order: order)
            if top.count == capacity, let last = top.last, !match.precedes(last.match) { return }
            guard let url = normalize(raw)?.absoluteString, url != firstURL else { return }
            if let i = top.firstIndex(where: { $0.row.url == url }) {
                guard match.precedes(top[i].match) else { return }
                top.remove(at: i)
            }
            let detail = displayAddress(url)
            let row = Suggestion(kind: kind, title: title.isEmpty ? detail : title, url: url, detail: detail)
            let i = top.firstIndex { match.precedes($0.match) } ?? top.endIndex
            top.insert((match, row), at: i)
            if top.count > capacity { top.removeLast() }
        }
        for (i, b) in bookmarks.enumerated() { consider(b.url, title: b.title, kind: .bookmark, source: 0, score: 0, order: i) }
        for (i, h) in history.enumerated() {
            let days = max(0, now.timeIntervalSince(h.lastVisit)) / 86400
            let score = Double(max(1, h.visitCount)) / (1 + days / 7)
            consider(h.url, title: h.title, kind: .history, source: 1, score: score, order: i)
        }
        for (i, name) in (knownNames + siteNames).enumerated() where classifyHost(name.lowercased()) != nil {
            consider("srn://\(name)/", title: name, kind: .name, source: 2, score: 0, order: i)
        }
        return rows + top.map(\.row)
    }

    static func autofill(_ input: String, history: [HistoryEntry], bookmarks: [Bookmark], knownNames: [String]) -> String? {
        let needle = searchText(input)
        guard !needle.isEmpty else { return nil }
        let typedScheme = schemePrefix(input)
        let hosts = srnHosts(history, bookmarks, knownNames)
        let withPath = needle.contains(where: { "/?#".contains($0) })
        var shortest: String?
        func consider(_ raw: String) {
            let scheme = schemePrefix(raw)
            guard ["srn://", "https://"].contains(scheme), typedScheme.isEmpty || typedScheme == scheme else { return }
            let address = raw.dropFirst(scheme.count)
            let candidate = withPath ? address : address.prefix { !"/?#".contains($0) }
            guard candidate.count >= needle.count, candidate.lowercased().hasPrefix(needle) else { return }
            if let shortest, candidate.count > shortest.count || (candidate.count == shortest.count && candidate >= shortest) { return }
            guard let source = normalize(raw), source.user == nil, source.password == nil,
                  normalize(typedScheme + candidate, knownSRN: hosts)?.scheme == source.scheme else { return }
            shortest = String(candidate)
        }
        for name in knownNames + siteNames where classifyHost(name.lowercased()) != nil { consider("srn://\(name)/") }
        for b in bookmarks { consider(b.url) }
        for h in history { consider(h.url) }
        guard let shortest, shortest.count > needle.count else { return nil }
        return String(input.prefix(typedScheme.count)) + shortest
    }
}
