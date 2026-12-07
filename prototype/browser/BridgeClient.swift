// Loopback bridge client (spec/bridge-auth.md): SRNAUTH1/2/3 on a raw socket, then one HTTP/1.1 exchange whose
// response proof, identity and body digest are checked before anything is handed to WebKit. No legacy fallback.
import CryptoKit
import Foundation
import Security

let bridgeBodyLimit = 64 << 20
let bridgeResponseBudget = 128 << 20

/// Body bytes held by all in-flight responses of this process. Each response reserves its bytes as they arrive.
final class ResponseBudget {
    static let shared = ResponseBudget(limit: bridgeResponseBudget)
    let limit: Int
    private let lock = NSLock()
    private var used = 0

    init(limit: Int) { self.limit = limit }

    var inUse: Int { lock.lock(); defer { lock.unlock() }; return used }

    fileprivate func reserve(_ n: Int) -> Bool {
        lock.lock(); defer { lock.unlock() }
        guard n <= limit - used else { return false }
        used += n
        return true
    }

    fileprivate func release(_ n: Int) {
        lock.lock(); defer { lock.unlock() }
        used -= n
    }
}

/// One response's share of a budget. Released once: after WebKit has the body, or when the reply is dropped.
final class ResponseHold {
    private let budget: ResponseBudget
    private let lock = NSLock()
    private var bytes = 0

    init(_ budget: ResponseBudget) { self.budget = budget }

    fileprivate func add(_ n: Int) -> Bool {
        lock.lock(); defer { lock.unlock() }
        guard budget.reserve(n) else { return false }
        bytes += n
        return true
    }

    func release() {
        lock.lock()
        let n = bytes
        bytes = 0
        lock.unlock()
        if n > 0 { budget.release(n) }
    }

    deinit { release() }
}

/// The HMAC keys and messages of spec/bridge-auth.md. Every comparison is constant time.
struct BridgeAuth {
    private let serverKey: SymmetricKey
    private let clientKey: SymmetricKey
    static let helloLength = "SRNAUTH1 ".count + 32 + 2
    static let replyLength = "SRNAUTH2 ".count + 32 + 1 + 64 + 2
    static let confirmLength = "SRNAUTH3 ".count + 64 + 2

    init(token: String) {
        let key = SymmetricKey(data: Data(token.utf8))
        serverKey = SymmetricKey(data: Self.mac(key, "srn-bridge server v1"))
        clientKey = SymmetricKey(data: Self.mac(key, "srn-bridge client v1"))
    }

    static func mac(_ key: SymmetricKey, _ text: String) -> Data {
        Data(HMAC<SHA256>.authenticationCode(for: Data(text.utf8), using: key))
    }
    static func hex<S: Sequence>(_ bytes: S) -> String where S.Element == UInt8 {
        bytes.map { String(format: "%02x", $0) }.joined()
    }
    static func isHex<S: StringProtocol>(_ s: S, _ count: Int) -> Bool {
        s.utf8.count == count && s.utf8.allSatisfy { (0x30...0x39).contains($0) || (0x61...0x66).contains($0) }
    }
    static func unhex<S: StringProtocol>(_ s: S) -> Data? {
        guard s.utf8.count % 2 == 0, isHex(s, s.utf8.count) else { return nil }
        var out = Data(capacity: s.utf8.count / 2), high: UInt8 = 0
        for (i, c) in s.utf8.enumerated() {
            let v = c <= 0x39 ? c - 0x30 : c - 0x61 + 10
            if i % 2 == 0 { high = v } else { out.append(high << 4 | v) }
        }
        return out
    }
    static func equal(_ a: Data, _ b: Data) -> Bool {
        guard a.count == b.count else { return false }
        var diff: UInt8 = 0
        for (x, y) in zip(a, b) { diff |= x ^ y }
        return diff == 0
    }
    static func nonce() -> String? {
        var bytes = [UInt8](repeating: 0, count: 16)
        guard SecRandomCopyBytes(kSecRandomDefault, bytes.count, &bytes) == errSecSuccess else { return nil }
        return hex(bytes)
    }

    func serverMAC(server: String, client: String) -> Data { Self.mac(serverKey, "s" + client + server) }
    func clientMAC(server: String, client: String) -> Data { Self.mac(clientKey, "c" + server + client) }
    func responseMAC(server: String, client: String, status: Int, peer: String, name: String, digest: String) -> Data {
        Self.mac(serverKey, "r" + server + client + String(format: "%03d", status) + peer + name + digest)
    }

    /// The server nonce if `line` is exactly a well-formed SRNAUTH2 line for `client` with a valid MAC.
    func checkReply(_ line: Data, client: String) -> String? {
        guard line.count == Self.replyLength, line.suffix(2) == Data("\r\n".utf8),
              let text = String(data: line.dropLast(2), encoding: .ascii) else { return nil }
        let fields = text.split(separator: " ", omittingEmptySubsequences: false)
        guard fields.count == 3, fields[0] == "SRNAUTH2", Self.isHex(fields[1], 32), Self.isHex(fields[2], 64),
              let mac = Self.unhex(fields[2]) else { return nil }
        let server = String(fields[1])
        return Self.equal(mac, serverMAC(server: server, client: client)) ? server : nil
    }

    func verify(server: String, client: String, status: Int, peer: String, name: String, digest: String, proof: String) -> Bool {
        guard let given = Self.unhex(proof), given.count == 32 else { return false }
        return Self.equal(given, responseMAC(server: server, client: client, status: status, peer: peer, name: name, digest: digest))
    }
}

/// One request to the bridge. `target` is "/<bridge host><path?query>".
struct BridgeRequest {
    var method: String
    var target: String
    var headers: [(String, String)] = []
    var body: Data?
    var expectPeer: String?
}

struct BridgeReply {
    let status: Int
    let headers: [(String, String)]   // received headers without Srn-* and connection framing
    let body: Data
    let site: VerifiedSite?           // nil: a bridge-local reply that names no site
    var errorCode: String?         // only meaningful for bridge-local errors
    var hold: ResponseHold?           // the body's share of the response budget
}

enum BridgeFailure: Error, Equatable {
    case authentication, unverified(String), transport(String), cancelled
    case peerChanged(VerifiedSite)    // a pinned request was answered by another authenticated key
    case budget                       // the shared response budget is full

    var message: String {
        switch self {
        case .authentication: return "The local SRN bridge failed authentication."
        case .unverified(let why): return "The bridge response could not be verified: \(why)."
        case .transport(let why): return why
        case .cancelled: return "Cancelled."
        case .peerChanged: return "The site's server key changed before this request was sent."
        case .budget:
            return "SRN pages that are still loading already hold \(bridgeResponseBudget >> 20) MiB of responses in memory. "
                + "Wait for them to finish or close some tabs, then reload."
        }
    }
}

private func isToken(_ s: String) -> Bool {
    !s.isEmpty && s.utf8.allSatisfy { c in
        (0x30...0x39).contains(c) || (0x41...0x5a).contains(c) || (0x61...0x7a).contains(c) || "!#$%&'*+-.^_`|~".utf8.contains(c)
    }
}

private let droppedRequestHeaders: Set<String> = [
    "host", "connection", "content-length", "transfer-encoding", "expect", "accept-encoding", "keep-alive",
    "proxy-connection", "proxy-authorization", "te", "trailer", "upgrade",
]

/// The HTTP/1.1 bytes sent after SRNAUTH3, or nil for a request that cannot be framed safely.
func bridgeRequestBytes(_ r: BridgeRequest, port: Int) -> Data? {
    guard isToken(r.method), r.target.hasPrefix("/"), r.target.utf8.allSatisfy({ (0x21...0x7e).contains($0) }),
          r.expectPeer.map(isRawID) ?? true else { return nil }
    var head = "\(r.method) \(r.target) HTTP/1.1\r\nHost: 127.0.0.1:\(port)\r\n"
    for (name, value) in r.headers {
        let lower = name.lowercased()
        guard isToken(name), !droppedRequestHeaders.contains(lower), !lower.hasPrefix("srn-"),
              !value.unicodeScalars.contains(where: { $0.value < 0x20 && $0 != "\t" || $0.value == 0x7f }) else { continue }
        head += "\(name): \(value)\r\n"
    }
    if let peer = r.expectPeer { head += "Srn-Expect-Peer: \(peer)\r\n" }
    if r.body != nil || ["POST", "PUT", "PATCH"].contains(r.method) { head += "Content-Length: \(r.body?.count ?? 0)\r\n" }
    // Bodies are verified byte for byte and WebKit gets them unchanged, so ask for no content coding.
    head += "Accept-Encoding: identity\r\nConnection: close\r\n\r\n"
    return Data(head.utf8) + (r.body ?? Data())
}

/// One authenticated connection. `cancel()` may be called from any thread.
final class BridgeExchange {
    private let lock = NSLock()
    private var fd: Int32 = -1
    private var cancelled = false

    /// Runs on a background queue and completes on the main queue.
    static func start(port: Int, token: String, target: String, request: BridgeRequest,
                      completion: @escaping (BridgeExchange, Result<BridgeReply, BridgeFailure>) -> Void) -> BridgeExchange {
        let exchange = BridgeExchange()
        DispatchQueue.global(qos: .userInitiated).async {
            let result = exchange.run(port: port, token: token, target: target, request: request)
            DispatchQueue.main.async { completion(exchange, result) }
        }
        return exchange
    }

    func cancel() {
        lock.lock(); defer { lock.unlock() }
        cancelled = true
        if fd >= 0 { shutdown(fd, SHUT_RDWR) }
    }

    /// Blocking. `clientNonce` is only for the interoperability self-test.
    func run(port: Int, token: String, target: String, request: BridgeRequest, clientNonce: String? = nil,
             idleTimeout: Int = 60, budget: ResponseBudget = .shared) -> Result<BridgeReply, BridgeFailure> {
        guard let http = bridgeRequestBytes(request, port: port) else { return .failure(.transport("Invalid bridge request.")) }
        guard let client = clientNonce ?? BridgeAuth.nonce() else { return .failure(.transport("Could not generate a nonce.")) }
        let s = socket(AF_INET, SOCK_STREAM, 0)
        guard s >= 0 else { return .failure(.transport("Could not open a socket to the bridge.")) }
        lock.lock()
        if cancelled { lock.unlock(); close(s); return .failure(.cancelled) }
        fd = s
        lock.unlock()
        defer {
            lock.lock(); fd = -1; lock.unlock()
            close(s)
        }
        var one: Int32 = 1
        setsockopt(s, SOL_SOCKET, SO_NOSIGPIPE, &one, socklen_t(MemoryLayout<Int32>.size))
        setTimeout(s, seconds: 10)
        var addr = sockaddr_in()
        addr.sin_len = UInt8(MemoryLayout<sockaddr_in>.size)
        addr.sin_family = sa_family_t(AF_INET)
        addr.sin_port = in_port_t(UInt16(truncatingIfNeeded: port).bigEndian)
        addr.sin_addr.s_addr = in_addr_t(INADDR_LOOPBACK).bigEndian
        let connected = withUnsafePointer(to: &addr) {
            $0.withMemoryRebound(to: sockaddr.self, capacity: 1) { connect(s, $0, socklen_t(MemoryLayout<sockaddr_in>.size)) }
        }
        guard connected == 0 else { return .failure(failure("Could not connect to the bridge.")) }

        let auth = BridgeAuth(token: token)
        var buffer = Data()
        guard writeAll(s, Data("SRNAUTH1 \(client)\r\n".utf8)),
              let line = readExactly(s, BridgeAuth.replyLength, &buffer) else { return .failure(failure("The bridge closed during authentication.")) }
        // Nothing beyond SRNAUTH1 leaves this process until the server has proved it knows the token.
        guard let server = auth.checkReply(line, client: client) else { return .failure(.authentication) }
        let confirm = Data("SRNAUTH3 \(BridgeAuth.hex(auth.clientMAC(server: server, client: client)))\r\n".utf8)
        setTimeout(s, seconds: idleTimeout)
        guard writeAll(s, confirm + http) else { return .failure(failure("The bridge closed the connection.")) }
        return readResponse(s, &buffer, auth: auth, server: server, client: client, method: request.method, target: target,
                            expectPeer: request.expectPeer, budget: budget)
    }

    private func failure(_ why: String) -> BridgeFailure {
        lock.lock(); defer { lock.unlock() }
        return cancelled ? .cancelled : .transport(why)
    }

    private func setTimeout(_ s: Int32, seconds: Int) {
        var tv = timeval(tv_sec: seconds, tv_usec: 0)
        setsockopt(s, SOL_SOCKET, SO_RCVTIMEO, &tv, socklen_t(MemoryLayout<timeval>.size))
        setsockopt(s, SOL_SOCKET, SO_SNDTIMEO, &tv, socklen_t(MemoryLayout<timeval>.size))
    }

    private func writeAll(_ s: Int32, _ data: Data) -> Bool {
        data.withUnsafeBytes { raw in
            var sent = 0
            while sent < raw.count {
                let n = write(s, raw.baseAddress! + sent, raw.count - sent)
                if n <= 0 { if n < 0 && errno == EINTR { continue }; return false }
                sent += n
            }
            return true
        }
    }

    /// Appends at most `limit` bytes; false on EOF, error or timeout.
    private func readMore(_ s: Int32, _ buffer: inout Data, limit: Int = 65536) -> Bool {
        var chunk = [UInt8](repeating: 0, count: min(65536, max(1, limit)))
        while true {
            let n = read(s, &chunk, chunk.count)
            if n < 0 && errno == EINTR { continue }
            guard n > 0 else { return false }
            buffer.append(contentsOf: chunk[0..<n])
            return true
        }
    }

    private func readExactly(_ s: Int32, _ count: Int, _ buffer: inout Data) -> Data? {
        // Never read past the handshake line: the bridge sends nothing else before SRNAUTH3.
        while buffer.count < count { guard readMore(s, &buffer, limit: count - buffer.count) else { return nil } }
        let out = buffer.prefix(count)
        buffer.removeFirst(count)
        return Data(out)
    }

    private func readResponse(_ s: Int32, _ buffer: inout Data, auth: BridgeAuth, server: String, client: String,
                              method: String, target: String, expectPeer: String?,
                              budget: ResponseBudget) -> Result<BridgeReply, BridgeFailure> {
        let separator = Data("\r\n\r\n".utf8)
        var end: Range<Data.Index>?
        while true {
            end = buffer.range(of: separator)
            if end != nil { break }
            guard buffer.count < 65536 else { return .failure(.unverified("response head too large")) }
            guard readMore(s, &buffer) else { return .failure(failure("The bridge closed the connection before responding.")) }
        }
        let head = buffer[buffer.startIndex..<end!.lowerBound]
        var rest = Data(buffer[end!.upperBound...])
        buffer.removeAll()
        let parsed: ParsedHead
        switch parseHead(Data(head)) {
        case .success(let p): parsed = p
        case .failure(let f): return .failure(f)
        }
        let status = parsed.status
        func one(_ name: String) -> (String?, Bool) {
            let values = parsed.fields.filter { $0.0.caseInsensitiveCompare(name) == .orderedSame }.map(\.1)
            return (values.first, values.count <= 1)
        }
        let (digest, digestOnce) = one("Srn-Bridge-Digest"), (proof, proofOnce) = one("Srn-Bridge-Proof")
        let (peer, peerOnce) = one("Srn-Verified-Peer"), (name, nameOnce) = one("Srn-Verified-Name")
        guard digestOnce, proofOnce, peerOnce, nameOnce else { return .failure(.unverified("duplicate SRN field")) }
        guard let digest, let proof, BridgeAuth.isHex(digest, 64), BridgeAuth.isHex(proof, 64),
              peer.map(isRawID) ?? true, name.map(isValidName) ?? true else { return .failure(.unverified("missing or malformed proof")) }
        guard auth.verify(server: server, client: client, status: status, peer: peer ?? "", name: name ?? "", digest: digest, proof: proof) else {
            return .failure(.unverified("wrong proof"))
        }
        var site: VerifiedSite?
        if peer != nil || name != nil {
            guard let accepted = acceptResponse(host: target, peer: peer, name: name, session: one("Srn-Bridge-Session").0 ?? "?") else {
                return .failure(.unverified("identity does not match \(target)"))
            }
            site = accepted
        }
        // A pinned request may only be answered by its pinned key. Decide from the signed head, before any body.
        if let expectPeer, let site, site.peer != expectPeer { return .failure(.peerChanged(site)) }
        let length: Int
        if method == "HEAD" || status == 204 || status == 304 {
            length = 0
        } else {
            let values = parsed.fields.filter { $0.0.caseInsensitiveCompare("Content-Length") == .orderedSame }.map(\.1)
            guard !parsed.fields.contains(where: { $0.0.caseInsensitiveCompare("Transfer-Encoding") == .orderedSame }),
                  values.count == 1, let n = Int(values[0]), values[0].utf8.allSatisfy({ (0x30...0x39).contains($0) }),
                  n <= bridgeBodyLimit else { return .failure(.unverified("invalid or oversized body length")) }
            length = n
        }
        guard rest.count <= length else { return .failure(.unverified("extra bytes after the body")) }
        let hold = ResponseHold(budget) // released on every early return when it goes out of scope
        guard hold.add(rest.count) else { return .failure(.budget) }
        var chunk = Data()
        while rest.count < length {
            chunk.removeAll(keepingCapacity: true)
            guard readMore(s, &chunk, limit: length - rest.count) else { return .failure(failure("The bridge closed the connection mid-body.")) }
            guard hold.add(chunk.count) else { return .failure(.budget) }
            rest.append(chunk)
        }
        guard BridgeAuth.equal(Data(SHA256.hash(data: rest)), BridgeAuth.unhex(digest)!) else {
            return .failure(.unverified("body digest mismatch"))
        }
        if let coding = parsed.fields.first(where: { $0.0.caseInsensitiveCompare("Content-Encoding") == .orderedSame })?.1,
           coding.lowercased() != "identity", length > 0 {
            return .failure(.unverified("unsupported content coding \(coding)"))
        }
        let headers = parsed.fields.filter {
            let k = $0.0.lowercased()
            return !k.hasPrefix("srn-") && !["transfer-encoding", "connection", "keep-alive"].contains(k)
        }
        let (errorCode, uniqueCode) = one("Srn-Error")
        return .success(BridgeReply(status: status, headers: headers, body: rest, site: site,
                                    errorCode: site == nil && status >= 400 && uniqueCode ? errorCode : nil, hold: hold))
    }
}

private struct ParsedHead { let status: Int; let fields: [(String, String)] }

private func parseHead(_ head: Data) -> Result<ParsedHead, BridgeFailure> {
    guard let text = String(data: head, encoding: .isoLatin1) else { return .failure(.unverified("bad response head")) }
    let lines = text.components(separatedBy: "\r\n")
    let statusLine = lines[0]
    let code = statusLine.dropFirst("HTTP/1.1 ".count).prefix(3)
    guard statusLine.hasPrefix("HTTP/1.1 "), code.count == 3, code.utf8.allSatisfy({ (0x30...0x39).contains($0) }),
          statusLine.count == 12 || statusLine.dropFirst(12).first == " ", let status = Int(code), (200...599).contains(status) else {
        return .failure(.unverified("bad status line"))
    }
    var fields: [(String, String)] = []
    for line in lines.dropFirst() {
        guard let colon = line.firstIndex(of: ":"), !line.contains("\r"), !line.contains("\n") else {
            return .failure(.unverified("bad header line"))
        }
        let name = String(line[..<colon])
        guard isToken(name) else { return .failure(.unverified("bad header name")) }
        fields.append((name, line[line.index(after: colon)...].trimmingCharacters(in: CharacterSet(charactersIn: " \t"))))
    }
    return .success(ParsedHead(status: status, fields: fields))
}
