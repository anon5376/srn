// Shared constants, host syntax, the acceptance rule and small helpers (prototype/NAMES-CONTRACT.md).
import Foundation

let defaultSeed = "129.203.158.81:47100"
let defaultSeedID = "fce1fd0089c849b38ea5f51b6c3df5d84e37b77eb16bb35294928fe8d678cc7b"
let suite = "SRN/0.1 · ML-KEM-1024 · ML-DSA-65 (hybrid ML-DSA/SLH-DSA root) · AES-256-GCM"

extension Notification.Name {
    static let bridgeChanged = Notification.Name("SRNBridgeChanged")
    static let verifiedChanged = Notification.Name("SRNVerifiedChanged")
    static let settingsChanged = Notification.Name("SRNSettingsChanged")
    static let storeChanged = Notification.Name("SRNStoreChanged")
    static let connectionLogChanged = Notification.Name("SRNConnectionLogChanged")
    static let keyChangeDetected = Notification.Name("SRNKeyChangeDetected")
}

enum TabKind: Equatable { case srn, web }

func tabKind(for url: URL?) -> TabKind? {
    switch url?.scheme?.lowercased() {
    case "srn": return .srn
    case "https", "http": return .web
    default: return nil
    }
}

let srnTiers: Set<String> = ["agent", "site", "box", "svc"]

// TODO: Remove these aliases when the five .site names resolve on chain.
let siteAliases = [
    "main.site": "xgykkvgo7dmno745ivmiqyeehobku6umgosxrqlp3bgulpbm735a",
    "post.site": "xgykkvgo7dmno745ivmiqyeehobku6umgosxrqlp3bgulpbm735a",
    "notes.site": "fmmh6wc6om52rpk57nansdzed5w2ovsx62vg225kutmnpfs6a7oa",
    "app.site": "kejhafexq4q7dg6ll7swtbldwkegblpvaitj4kiz477ci3xjqfea",
    "blog.post.site": "blog.post",
]

func aliasTarget(_ host: String) -> String? { siteAliases[host.lowercased()] }
func bridgeHost(_ host: String) -> String { aliasTarget(host) ?? host }

/// Show the address without "srn://" or "https://" and without a lone root slash ("srn://blog.post/" -> "blog.post";
/// "https://example.com/" -> "example.com"); deeper paths keep their slashes. Plain http keeps its scheme. "https://"
/// also stays when the host would open as srn if typed bare (a raw id, a tier name such as post.site, an alias, a
/// one-label name, or a name in knownSRN): .site and .box are real DNS TLDs, so a web page never reads like an srn site.
func displayAddress(_ s: String, knownSRN: Set<String> = []) -> String {
    func dropRootSlash(_ t: Substring, _ delimiters: String) -> String {
        t.hasSuffix("/") && !t.dropLast().contains(where: { delimiters.contains($0) }) ? String(t.dropLast()) : String(t)
    }
    if s.hasPrefix("srn://") { return dropRootSlash(s.dropFirst(6), "/") }
    guard s.prefix(8).lowercased() == "https://" else { return s }
    if let h = URL(string: s)?.host?.lowercased(), h == "wallet.self" || isRawID(h) || aliasTarget(h) != nil || !h.contains(".") || knownSRN.contains(h)
        || srnTiers.contains(String(h.split(separator: ".").last ?? "")) {
        return "https://" + dropRootSlash(s.dropFirst(8), "/?#")
    }
    return dropRootSlash(s.dropFirst(8), "/?#")
}

// MARK: - Hosts, names and the acceptance rule (prototype/NAMES-CONTRACT.md)

enum SRNHost: Equatable { case id(String), name(String) }

/// A raw server id: 52 characters of the base32 alphabet (a-z, 2-7), no dot.
func isRawID(_ s: String) -> Bool {
    s.utf8.count == 52 && s.utf8.allSatisfy { (0x61...0x7a).contains($0) || (0x32...0x37).contains($0) }
}

/// An SRN name: 1-4 labels of [a-z0-9-]{1,63} joined by ".", no leading/trailing "-", ≤ 200 chars, not a raw id.
func isValidName(_ s: String) -> Bool {
    guard !s.isEmpty, s.utf8.count <= 200, !isRawID(s) else { return false }
    let labels = s.split(separator: ".", omittingEmptySubsequences: false)
    // Same extra rules as the Go side and the SRN patches for Firefox: no punycode labels,
    // and no numeric last label (URL parsers would rewrite it as IPv4).
    if labels.contains(where: { $0.hasPrefix("xn--") }) { return false }
    if let last = labels.last {
        if last == "self" || last == "srn" { return false }
        let hex = last.hasPrefix("0x"), body = hex ? last.dropFirst(2) : Substring(last)
        if (hex || !body.isEmpty) && body.allSatisfy({ $0.isNumber || (hex && "abcdef".contains($0)) }) { return false }
    }
    return labels.count <= 4 && labels.allSatisfy { l in
        (1...63).contains(l.utf8.count) && l.first != "-" && l.last != "-" &&
            l.utf8.allSatisfy { (0x61...0x7a).contains($0) || (0x30...0x39).contains($0) || $0 == 0x2d }
    }
}

func classifyHost(_ h: String) -> SRNHost? { isRawID(h) ? .id(h) : isValidName(h) ? .name(h) : nil }

/// What the bridge proved for one host.
struct VerifiedSite: Equatable { let peer: String?; let name: String?; let session: String }

/// The contract's rule, applied only to identity fields whose bridge proof verified (BridgeClient.swift): a response
/// for bridge host H is accepted iff it names a lowercase raw peer and either H is that raw id and no name is
/// given, or H is a name and Srn-Verified-Name == H exactly. Anything else is unverified and gets the error page.
func acceptResponse(host: String, peer: String?, name: String?, session: String) -> VerifiedSite? {
    guard let peer, isRawID(peer) else { return nil }
    switch classifyHost(host) {
    case .id(let id)? where peer == id && name == nil: return VerifiedSite(peer: id, name: nil, session: session)
    case .name(let n)? where name == n: return VerifiedSite(peer: peer, name: n, session: session)
    default: return nil
    }
}

/// srn://<host>/<path?query> -> "/<host>/<path?query>", the request target on the loopback bridge.
func bridgeTarget(_ url: URL, host: String) -> String {
    let comps = URLComponents(url: url, resolvingAgainstBaseURL: false)!
    return "/\(host)" + (comps.percentEncodedPath.isEmpty ? "/" : comps.percentEncodedPath) +
        (comps.percentEncodedQuery.map { "?" + $0 } ?? "")
}

/// The same request as a URL: http://127.0.0.1:<port>/<host>/<path?query>.
func bridgeURL(_ url: URL, host: String, port: Int) -> URL {
    URLComponents(string: "http://127.0.0.1:\(port)" + bridgeTarget(url, host: host))!.url!
}

let uploadLimit = 16 << 20

/// Blocking: call off the main thread. Nil once the stream holds more than `limit` bytes.
func readAll(_ s: InputStream, limit: Int = uploadLimit) -> Data? {
    var d = Data()
    s.open(); defer { s.close() }
    var buf = [UInt8](repeating: 0, count: 65536)
    while s.hasBytesAvailable {
        let n = s.read(&buf, maxLength: buf.count)
        if n <= 0 { break }
        guard n <= limit - d.count else { return nil }
        d.append(buf, count: n)
    }
    return d
}

func htmlEscape(_ s: String) -> String {
    s.replacingOccurrences(of: "&", with: "&amp;").replacingOccurrences(of: "<", with: "&lt;")
        .replacingOccurrences(of: ">", with: "&gt;").replacingOccurrences(of: "\"", with: "&quot;")
}
