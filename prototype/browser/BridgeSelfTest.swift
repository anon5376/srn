// Bridge authentication checks (part of --selftest-headers): the spec/bridge-auth.md interoperability vector, then
// the real BridgeExchange client against a fake bridge on 127.0.0.1 that misbehaves in one way per case.
import CryptoKit
import Foundation

/// Accepts one connection on 127.0.0.1 and runs `serve` on its own thread. `received` holds every byte the client
/// sent, including whatever it sends after `serve` returns, until the client closes.
private final class FakeBridge {
    let port: Int
    private let listener: Int32
    private let done = DispatchSemaphore(value: 0)
    private var fd: Int32 = -1
    private(set) var received = Data()

    init?(_ serve: @escaping (FakeBridge) -> Void) {
        let l = socket(AF_INET, SOCK_STREAM, 0)
        var addr = sockaddr_in()
        addr.sin_len = UInt8(MemoryLayout<sockaddr_in>.size)
        addr.sin_family = sa_family_t(AF_INET)
        addr.sin_addr.s_addr = in_addr_t(INADDR_LOOPBACK).bigEndian
        var len = socklen_t(MemoryLayout<sockaddr_in>.size)
        let ok = withUnsafeMutablePointer(to: &addr) {
            $0.withMemoryRebound(to: sockaddr.self, capacity: 1) {
                bind(l, $0, len) == 0 && listen(l, 1) == 0 && getsockname(l, $0, &len) == 0
            }
        }
        guard l >= 0, ok else { close(l); return nil }
        listener = l
        port = Int(UInt16(bigEndian: addr.sin_port))
        Thread.detachNewThread { [self] in
            fd = accept(listener, nil, nil)
            var tv = timeval(tv_sec: 5, tv_usec: 0)
            setsockopt(fd, SOL_SOCKET, SO_RCVTIMEO, &tv, socklen_t(MemoryLayout<timeval>.size))
            var one: Int32 = 1
            setsockopt(fd, SOL_SOCKET, SO_NOSIGPIPE, &one, socklen_t(MemoryLayout<Int32>.size))
            serve(self)
            shutdown(fd, SHUT_WR)
            while read(1) != nil {}
            close(fd); close(listener)
            done.signal()
        }
    }

    func read(_ count: Int) -> Data? {
        var out = Data(), byte: UInt8 = 0
        while out.count < count {
            guard Darwin.read(fd, &byte, 1) == 1 else { return nil }
            out.append(byte)
        }
        received.append(out)
        return out
    }

    func readHead() -> Data? {
        var out = Data()
        while !out.hasSuffix(Data("\r\n\r\n".utf8)) {
            guard let b = read(1) else { return nil }
            out.append(b)
        }
        return out
    }

    func write(_ data: Data) { data.withUnsafeBytes { _ = Darwin.write(fd, $0.baseAddress!, $0.count) } }

    func finish() -> Data {
        done.wait()
        return received
    }
}

private extension Data {
    func hasSuffix(_ s: Data) -> Bool { count >= s.count && self.suffix(s.count) == s }
}

func bridgeAuthSelfTest(_ check: (String, Bool, String) -> Void) {
    let peer = "xgykkvgo7dmno745ivmiqyeehobku6umgosxrqlp3bgulpbm735a"
    let other = "fmmh6wc6om52rpk57nansdzed5w2ovsx62vg225kutmnpfs6a7oa"

    // The published vector, byte for byte.
    let zeros = String(repeating: "0", count: 64)
    let vc = "000102030405060708090a0b0c0d0e0f", vs = "101112131415161718191a1b1c1d1e1f"
    let v2 = "SRNAUTH2 \(vs) 67f5106201dde9093a7c4fe73c15634073da4945e4a7500355429e8938b8f6f2\r\n"
    let v3 = "SRNAUTH3 6b6c3864df499744858428ba371dc2a318ddaa9df6984f330c59392d613f7b9b\r\n"
    let vd = "2689367b205c16ce32ed4200942b8b8b1e262dfc70d9bc9fbc77c49699a4f1df"
    let vp = "7a74c9a7c554738eb0b0718b7aef9fb7af7861fd35424c407eee5519914f6401"
    let va = BridgeAuth(token: zeros)
    check("vector SRNAUTH2", "SRNAUTH2 \(vs) \(BridgeAuth.hex(va.serverMAC(server: vs, client: vc)))\r\n" == v2 &&
          va.checkReply(Data(v2.utf8), client: vc) == vs, "server MAC matches the spec")
    check("vector SRNAUTH3", "SRNAUTH3 \(BridgeAuth.hex(va.clientMAC(server: vs, client: vc)))\r\n" == v3, "client MAC matches the spec")
    check("vector digest and proof", BridgeAuth.hex(SHA256.hash(data: Data("ok".utf8))) == vd &&
          BridgeAuth.hex(va.responseMAC(server: vs, client: vc, status: 200, peer: peer, name: "post", digest: vd)) == vp &&
          va.verify(server: vs, client: vc, status: 200, peer: peer, name: "post", digest: vd, proof: vp) &&
          !va.verify(server: vs, client: vc, status: 201, peer: peer, name: "post", digest: vd, proof: vp), "proof matches the spec")

    typealias Outcome = Result<BridgeReply, BridgeFailure>
    func run(token: String = String(repeating: "ab", count: 32), clientNonce: String? = nil, method: String = "GET",
             target: String = "post", expectPeer: String? = nil, budget: ResponseBudget = .shared, exchange: BridgeExchange = BridgeExchange(),
             reply: @escaping (FakeBridge, BridgeAuth, String, String) -> Void) -> (Outcome, Data) {
        let auth = BridgeAuth(token: token)
        guard let fake = FakeBridge({ fake in
            guard let hello = fake.read(BridgeAuth.helloLength), let text = String(data: hello, encoding: .ascii),
                  text.hasPrefix("SRNAUTH1 "), text.hasSuffix("\r\n") else { return }
            reply(fake, auth, vs, String(text.dropFirst(9).prefix(32))) // CRLF is one Character
        }) else { return (.failure(.transport("no listener")), Data()) }
        let request = BridgeRequest(method: method, target: "/\(target)/", headers: [("Accept", "text/html")], expectPeer: expectPeer)
        let result = exchange.run(port: fake.port, token: token, target: target, request: request,
                                  clientNonce: clientNonce, idleTimeout: 5, budget: budget)
        return (result, fake.finish())
    }
    /// An honest handshake; returns false if the client's SRNAUTH3 is wrong or no HTTP head follows.
    func handshake(_ f: FakeBridge, _ a: BridgeAuth, _ s: String, _ c: String) -> Bool {
        f.write(Data("SRNAUTH2 \(s) \(BridgeAuth.hex(a.serverMAC(server: s, client: c)))\r\n".utf8))
        let want = Data("SRNAUTH3 \(BridgeAuth.hex(a.clientMAC(server: s, client: c)))\r\n".utf8)
        return f.read(BridgeAuth.confirmLength) == want && f.readHead() != nil
    }
    func respond(_ f: FakeBridge, _ a: BridgeAuth, _ s: String, _ c: String, status: Int = 200, peer: String? = peer,
                 name: String? = "post", body: Data = Data("ok".utf8), signedBody: Data? = nil, signedStatus: Int? = nil,
                 signedPeer: String? = nil, signedName: String? = nil, length: Int? = nil, extra: String = "", sent: Int? = nil) {
        guard handshake(f, a, s, c) else { return }
        let digest = BridgeAuth.hex(SHA256.hash(data: signedBody ?? body))
        let proof = BridgeAuth.hex(a.responseMAC(server: s, client: c, status: signedStatus ?? status,
                                                 peer: signedPeer ?? peer ?? "", name: signedName ?? name ?? "", digest: digest))
        var head = "HTTP/1.1 \(status) X\r\n"
        if let peer { head += "Srn-Verified-Peer: \(peer)\r\nSrn-Bridge-Session: 0011223344556677\r\n" }
        if let name { head += "Srn-Verified-Name: \(name)\r\n" }
        head += "Srn-Bridge-Digest: \(digest)\r\nSrn-Bridge-Proof: \(proof)\r\n\(extra)Content-Type: text/plain\r\n"
        head += "Content-Length: \(length ?? body.count)\r\nConnection: close\r\n\r\n"
        f.write(Data(head.utf8) + body.prefix(sent ?? body.count))
    }
    func failed(_ o: Outcome) -> String {
        switch o {
        case .success(let r): return "ACCEPTED status \(r.status)"
        case .failure(let f): return f.message
        }
    }
    func failureOf(_ o: Outcome) -> BridgeFailure? { if case .failure(let f) = o { return f }; return nil }
    func unverified(_ o: Outcome) -> Bool { if case .failure(.unverified) = o { return true }; return false }
    func refused(_ o: Outcome) -> Bool { if case .failure(.authentication) = o { return true }; return false }

    // The whole exchange on the wire with the vector's nonces.
    var wireOK = false
    let (vector, vectorWire) = run(token: zeros, clientNonce: vc) { f, _, _, c in
        guard c == vc else { return }
        f.write(Data(v2.utf8))
        guard f.read(BridgeAuth.confirmLength) == Data(v3.utf8), f.readHead() != nil else { return }
        wireOK = true
        f.write(Data(("HTTP/1.1 200 OK\r\nSrn-Verified-Peer: \(peer)\r\nSrn-Verified-Name: post\r\nSrn-Bridge-Session: 0011223344556677\r\n"
                      + "Srn-Bridge-Digest: \(vd)\r\nSrn-Bridge-Proof: \(vp)\r\nContent-Length: 2\r\nConnection: close\r\n\r\nok").utf8))
    }
    let http = String(decoding: vectorWire.dropFirst(BridgeAuth.helloLength + BridgeAuth.confirmLength), as: UTF8.self)
    if case .success(let r) = vector {
        check("vector exchange", wireOK && r.status == 200 && r.body == Data("ok".utf8) && r.site?.peer == peer && r.site?.name == "post"
              && r.site?.session == "0011223344556677", "spec lines on the wire, verified body handed over")
    } else { check("vector exchange", false, failed(vector)) }
    check("vector HTTP bytes", vectorWire.prefix(BridgeAuth.helloLength) == Data("SRNAUTH1 \(vc)\r\n".utf8) &&
          http.hasPrefix("GET /post/ HTTP/1.1\r\n") && !http.contains(zeros) && !http.lowercased().contains("srn-bridge-token"),
          "one request after SRNAUTH3, no token on the wire")

    // A server that does not know the token gets SRNAUTH1 and nothing else.
    let (badMAC, badWire) = run { f, _, s, c in
        f.write(Data("SRNAUTH2 \(s) \(BridgeAuth.hex(BridgeAuth(token: zeros).serverMAC(server: s, client: c)))\r\n".utf8))
    }
    check("bad server MAC", refused(badMAC) && badWire.count == BridgeAuth.helloLength,
          "\(failed(badMAC)); bytes after SRNAUTH1: \(badWire.count - BridgeAuth.helloLength)")
    let (upper, upperWire) = run { f, a, s, c in
        f.write(Data("SRNAUTH2 \(s) \(BridgeAuth.hex(a.serverMAC(server: s, client: c)).uppercased())\r\n".utf8))
    }
    check("malformed SRNAUTH2", refused(upper) && upperWire.count == BridgeAuth.helloLength,
          "upper-case hex refused; bytes after SRNAUTH1: \(upperWire.count - BridgeAuth.helloLength)")
    let (short, shortWire) = run { f, _, _, _ in f.write(Data("HTTP/1.1 200 OK\r\n\r\n".utf8)) }
    check("legacy reply to SRNAUTH1", (try? short.get()) == nil && shortWire.count == BridgeAuth.helloLength,
          "\(failed(short)); bytes after SRNAUTH1: \(shortWire.count - BridgeAuth.helloLength)")

    let cases: [(String, String, String, (FakeBridge, BridgeAuth, String, String) -> Void, (Outcome) -> Bool)] = [
        ("tampered body", "GET", "post", { respond($0, $1, $2, $3, body: Data("OK".utf8), signedBody: Data("ok".utf8)) }, unverified),
        ("proof for another status", "GET", "post", { respond($0, $1, $2, $3, status: 201, signedStatus: 200) }, unverified),
        ("unsigned identity on a local 502", "GET", "post",
         { respond($0, $1, $2, $3, status: 502, body: Data("SRN: name not found\n".utf8), signedPeer: "", signedName: "") }, unverified),
        ("signed bridge-local 502", "GET", "post", { respond($0, $1, $2, $3, status: 502, peer: nil, name: nil, body: Data("SRN: name not found\n".utf8), extra: "Srn-Error: name_no_record\r\n") },
         { if case .success(let r) = $0 { return r.status == 502 && r.errorCode == "name_no_record" && r.site == nil && r.body == Data("SRN: name not found\n".utf8) }; return false }),
        ("signed 412 with the actual key", "GET", "post", { respond($0, $1, $2, $3, status: 412, peer: other, body: Data()) },
         { if case .success(let r) = $0 { return r.status == 412 && r.site?.peer == other && r.site?.name == "post" && r.body.isEmpty }; return false }),
        ("412 with a forged key", "GET", "post", { respond($0, $1, $2, $3, status: 412, peer: other, body: Data(), signedPeer: peer) }, unverified),
        ("duplicate proof", "GET", "post", { respond($0, $1, $2, $3, extra: "Srn-Bridge-Proof: \(String(repeating: "0", count: 64))\r\n") }, unverified),
        ("duplicate name", "GET", "post", { respond($0, $1, $2, $3, extra: "Srn-Verified-Name: post\r\n") }, unverified),
        ("name for another host", "GET", "post", { respond($0, $1, $2, $3, name: "notes") }, unverified),
        ("raw id answered with a name", "GET", peer, { respond($0, $1, $2, $3) }, unverified),
        ("raw id", "GET", peer, { respond($0, $1, $2, $3, name: nil) },
         { if case .success(let r) = $0 { return r.site?.peer == peer && r.site?.name == nil }; return false }),
        ("HEAD keeps its length header", "HEAD", "post", { respond($0, $1, $2, $3, body: Data(), length: 5) },
         { if case .success(let r) = $0 { return r.body.isEmpty && r.headers.contains { $0 == ("Content-Length", "5") } }; return false }),
        ("oversized body", "GET", "post", { respond($0, $1, $2, $3, body: Data(), length: bridgeBodyLimit + 1) }, unverified),
        ("content coding", "GET", "post", { respond($0, $1, $2, $3, extra: "Content-Encoding: gzip\r\n") }, unverified),
    ]
    for (label, method, target, reply, ok) in cases {
        let (outcome, _) = run(method: method, target: target, reply: reply)
        check("bridge \(label)", ok(outcome), failed(outcome))
    }

    // Pinned requests (Srn-Expect-Peer). The site's own 412 passes through. A signed head naming another key ends the
    // exchange before the body: the 1000-byte body announced here never arrives, so reading it would fail mid-body.
    let (ownPrecondition, ownWire) = run(expectPeer: peer) { respond($0, $1, $2, $3, status: 412, body: Data()) }
    check("bridge pinned 412 from the pinned key", { if case .success(let r) = ownPrecondition { return r.status == 412 && r.site?.peer == peer }
                                                     return false }() && String(decoding: ownWire, as: UTF8.self).contains("Srn-Expect-Peer: \(peer)\r\n"),
          "\(failed(ownPrecondition)): the site's conditional-request answer, shown as is")
    let (moved, _) = run(expectPeer: peer) { respond($0, $1, $2, $3, status: 412, peer: other, body: Data(), length: 1000) }
    check("bridge pinned 412 from another key", failureOf(moved) == (.peerChanged(VerifiedSite(peer: other, name: "post", session: "0011223344556677"))),
          "\(failed(moved)), decided from the signed head")
    let (movedOK, _) = run(expectPeer: peer) { respond($0, $1, $2, $3, peer: other, body: Data("ok".utf8), sent: 0) }
    check("bridge pinned 200 from another key", { if case .failure(.peerChanged(let s)) = movedOK { return s.peer == other }; return false }(),
          "\(failed(movedOK)), body never read")
    let (forged, _) = run(expectPeer: peer) { respond($0, $1, $2, $3, status: 412, peer: other, body: Data(), signedPeer: peer) }
    check("bridge pinned 412 with a forged key", unverified(forged), failed(forged))

    // The shared response budget: reserved as body bytes arrive, held while the reply is, released once.
    let small = ResponseBudget(limit: 4)
    let (first, _) = run(budget: small) { respond($0, $1, $2, $3) }
    let held = small.inUse
    let (second, _) = run(budget: small) { respond($0, $1, $2, $3, body: Data("abc".utf8)) }
    check("budget holds a delivered body", held == 2 && small.inUse == 2, "\(failed(first)); \(held) of 4 bytes held until WebKit has it")
    check("budget full", failureOf(second) == (.budget) && small.inUse == 2, "\(failed(second))")
    if case .success(let r) = first { r.hold?.release(); r.hold?.release() }
    var third: Outcome? = run(budget: small) { respond($0, $1, $2, $3, body: Data("abc".utf8)) }.0
    check("budget released after hand-off", { if case .success? = third { return small.inUse == 3 }; return false }(),
          "\(third.map(failed) ?? "-"); in use \(small.inUse) after one release, second release ignored")
    third = nil // a reply dropped without hand-off, e.g. its tab was closed
    check("budget released on a dropped reply", small.inUse == 0, "in use \(small.inUse)")

    let streaming = ResponseBudget(limit: bridgeResponseBudget), exchange = BridgeExchange()
    let gate = DispatchSemaphore(value: 0), ended = DispatchSemaphore(value: 0)
    var cancelled: Outcome = .failure(.transport("not run"))
    DispatchQueue.global().async {
        cancelled = run(budget: streaming, exchange: exchange) { f, a, s, c in
            respond(f, a, s, c, body: Data(repeating: 0x61, count: 10), sent: 4)
            _ = gate.wait(timeout: .now() + 5)
        }.0
        ended.signal()
    }
    var polls = 0
    while streaming.inUse < 4 && polls < 300 { usleep(10_000); polls += 1 }
    let midway = streaming.inUse
    exchange.cancel()
    gate.signal()
    ended.wait()
    check("budget reserved as bytes arrive", midway == 4, "\(midway) of 10 bytes reserved after 4 arrived")
    check("budget released on cancel", failureOf(cancelled) == (.cancelled) && streaming.inUse == 0,
          "\(failed(cancelled)); in use \(streaming.inUse)")
}
