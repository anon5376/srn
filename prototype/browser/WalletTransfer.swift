import CryptoKit
import Foundation

struct WalletTransfer {
    let from, to, atoms, requestID: String

    init?(_ value: String) {
        let fields = value.components(separatedBy: "/")
        guard fields.count == 4, Self.hex(fields[3], length: 32), fields.prefix(2).allSatisfy(Self.hexID),
              let n = UInt64(fields[2]), n > 0, String(n) == fields[2] else { return nil }
        (from, to, atoms, requestID) = (fields[0], fields[1], fields[2], fields[3])
    }

    static func hexID(_ s: String) -> Bool {
        hex(s, length: 64)
    }

    static func hex(_ s: String, length: Int) -> Bool {
        s.utf8.count == length && s.utf8.allSatisfy { (48...57).contains($0) || (97...102).contains($0) }
    }

    static func units(_ s: String) -> UInt64? {
        let parts = s.components(separatedBy: ".")
        guard s.utf8.count <= 21, (1...2).contains(parts.count),
              parts.allSatisfy({ !$0.isEmpty && $0.utf8.allSatisfy { (48...57).contains($0) } }),
              parts[0] == "0" || parts[0].first != "0" else { return nil }
        let fraction = parts.count == 2 ? parts[1] : ""
        guard fraction.count <= 8 else { return nil }
        return UInt64(parts[0] + fraction + String(repeating: "0", count: 8 - fraction.count))
    }

    struct Quote: Decodable {
        let id, txid, from, to, amount, fee, total, network: String
    }

    func checkedQuote(_ data: Data) -> Quote? {
        guard let q = try? JSONDecoder().decode(Quote.self, from: data), Self.hexID(q.id), Self.hexID(q.txid),
              q.network == "srn-localnet-1", q.from == from, q.to == to, let a = Self.units(q.amount), String(a) == atoms,
              let f = Self.units(q.fee), f > 0, f <= UInt64.max - a, Self.units(q.total) == a + f else { return nil }
        return q
    }

    static func confirmation(_ token: String, _ id: String) -> String {
        let key = SymmetricKey(data: Data(token.utf8))
        return HMAC<SHA256>.authenticationCode(for: Data(("srn-wallet-confirm-v1 " + id).utf8), using: key)
            .map { String(format: "%02x", $0) }.joined()
    }
}
