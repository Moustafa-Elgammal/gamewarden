// Verify the gateway's signed calls. Copy this file into your backend.
//
// CryptoKit is Apple-only, so this uses swift-crypto (`import Crypto`), the same API on Linux.
//
//     let v = Verifier(secrets: ["dev-1": "dev-secret"])
//     let caller = try v.check(method: m, path: pathAndQuery, headers: h, body: body) // throws Rejected: answer 401
//     let (result, replayed) = try await v.once(keyId: caller.keyId, idempotencyKey: caller.idempotencyKey) { try await doTheAction() }

import Crypto
import Foundation

/// Seconds a timestamp may be off from the clock, in both directions.
public let maxSkew: Int64 = 300

private let required = ["x-ag-key-id", "x-ag-timestamp", "x-ag-player", "x-ag-idempotency-key", "x-ag-signature"]

/// The request is not from the gateway. Answer 401 and say nothing more.
public struct Rejected: Error, Equatable, Sendable {
    public let reason: String
}

/// Who sent the call. The player is authenticated once `check` returns it.
public struct Caller: Equatable, Sendable {
    public let player: String
    public let keyId: String
    public let idempotencyKey: String
}

func hex<B: Sequence>(_ bytes: B) -> String where B.Element == UInt8 {
    let digits = Array("0123456789abcdef".utf8)
    var out = [UInt8]()
    for b in bytes {
        out.append(digits[Int(b >> 4)])
        out.append(digits[Int(b & 15)])
    }
    return String(decoding: out, as: UTF8.self)
}

/// Decodes hex by hand. Returns nil for an odd length or a character that is not hex.
func unhex(_ s: String) -> [UInt8]? {
    func nibble(_ c: UInt8) -> UInt8? {
        switch c {
        case UInt8(ascii: "0")...UInt8(ascii: "9"): return c - UInt8(ascii: "0")
        case UInt8(ascii: "a")...UInt8(ascii: "f"): return c - UInt8(ascii: "a") + 10
        case UInt8(ascii: "A")...UInt8(ascii: "F"): return c - UInt8(ascii: "A") + 10
        default: return nil
        }
    }
    let chars = Array(s.utf8)
    guard chars.count % 2 == 0 else { return nil }
    var out = [UInt8]()
    out.reserveCapacity(chars.count / 2)
    for i in stride(from: 0, to: chars.count, by: 2) {
        guard let hi = nibble(chars[i]), let lo = nibble(chars[i + 1]) else { return nil }
        out.append(hi << 4 | lo)
    }
    return out
}

/// The eight lines the signature covers.
public func signedString(timestamp: Int64, keyId: String, method: String, path: String,
                         player: String, idempotencyKey: String, body: Data) -> String {
    let digest = hex(SHA256.hash(data: body))
    return ["v1", String(timestamp), keyId, method.uppercased(), path, player, idempotencyKey, digest]
        .joined(separator: "\n")
}

/// The hex signature the gateway sends in `X-AG-Signature`.
public func sign(secret: Data, timestamp: Int64, keyId: String, method: String, path: String,
                 player: String, idempotencyKey: String, body: Data) -> String {
    let signed = signedString(timestamp: timestamp, keyId: keyId, method: method, path: path,
                              player: player, idempotencyKey: idempotencyKey, body: body)
    let mac = HMAC<SHA256>.authenticationCode(for: Data(signed.utf8), using: SymmetricKey(data: secret))
    return hex(mac)
}

public final class Verifier: Sendable {
    let secrets: [String: SymmetricKey] // key id -> secret. Keep two during a rotation.
    let now: @Sendable () -> Int64 // unix seconds
    let store = IdempotencyStore()

    public init(secrets: [String: String],
                now: @escaping @Sendable () -> Int64 = { Int64(Date().timeIntervalSince1970) }) {
        self.secrets = secrets.mapValues { SymmetricKey(data: Data($0.utf8)) }
        self.now = now
    }

    /// Checks one request. `path` is the path and query exactly as sent. Header names are
    /// matched without case.
    public func check(method: String, path: String, headers: [String: String], body: Data) throws -> Caller {
        var h = [String: String]()
        for (name, value) in headers { h[name.lowercased()] = value }
        let get = { (name: String) in h[name] ?? "" }
        if required.contains(where: { get($0).isEmpty }) {
            throw Rejected(reason: "missing header")
        }
        let rawTs = get("x-ag-timestamp")
        guard rawTs.utf8.count <= 18, rawTs.utf8.allSatisfy({ (48...57).contains($0) }),
              let ts = Int64(rawTs) else {
            throw Rejected(reason: "bad timestamp")
        }
        if abs(now() - ts) > maxSkew {
            throw Rejected(reason: "timestamp outside the allowed skew")
        }
        guard let key = secrets[get("x-ag-key-id")] else {
            throw Rejected(reason: "unknown key")
        }
        let signed = signedString(timestamp: ts, keyId: get("x-ag-key-id"), method: method, path: path,
                                  player: get("x-ag-player"), idempotencyKey: get("x-ag-idempotency-key"), body: body)
        // Refuse a signature that is not hex or not exactly one SHA-256 long.
        guard let got = unhex(get("x-ag-signature")), got.count == SHA256.byteCount else {
            throw Rejected(reason: "signature mismatch")
        }
        // Constant time: isValidAuthenticationCode does not stop at the first differing byte.
        guard HMAC<SHA256>.isValidAuthenticationCode(got, authenticating: Data(signed.utf8), using: key) else {
            throw Rejected(reason: "signature mismatch")
        }
        return Caller(player: get("x-ag-player"), keyId: get("x-ag-key-id"),
                      idempotencyKey: get("x-ag-idempotency-key"))
    }

    /// Runs `action` once per idempotency key and returns `(value, replayed)`. A repeat, even
    /// one that arrives while the first is still running, gets the stored answer. A failed
    /// action stores nothing, so a retry runs it again. Call it only after `check` succeeded:
    /// the key is trusted only once it is signed.
    public func once<R: Sendable>(keyId: String, idempotencyKey: String,
                                  _ action: @escaping @Sendable () async throws -> R) async throws -> (R, Bool) {
        try await store.once(key: "\(keyId)/\(idempotencyKey)", now: now(), action)
    }
}

/// Stored answers per idempotency key. An actor, so concurrent calls see one dictionary.
/// One process only: bring a shared store (Redis, a database row) when you run replicas.
public actor IdempotencyStore {
    private enum Slot {
        case running(Task<any Sendable, Error>)
        case done(any Sendable, expires: Int64)
    }

    private var slots = [String: Slot]()

    public init() {}

    public func once<R: Sendable>(key: String, now: Int64,
                                  _ action: @escaping @Sendable () async throws -> R) async throws -> (R, Bool) {
        slots = slots.filter { _, slot in
            if case .done(_, let expires) = slot { return now <= expires }
            return true
        }
        while true {
            switch slots[key] {
            case .done(let value, _)?:
                return (cast(value, key), true)
            case .running(let first)?:
                // A concurrent first call is still running: wait for its answer.
                if let value = try? await first.value {
                    return (cast(value, key), true)
                }
                // It failed and stored nothing: claim the key again.
                if case .running(let current)? = slots[key], current == first { slots[key] = nil }
            case nil:
                let task = Task<any Sendable, Error> { try await action() }
                slots[key] = .running(task)
                do {
                    let value = try await task.value
                    slots[key] = .done(value, expires: now + 2 * maxSkew)
                    return (cast(value, key), false)
                } catch {
                    // It did not finish: let a retry run.
                    if case .running(let current)? = slots[key], current == task { slots[key] = nil }
                    throw error
                }
            }
        }
    }

    private func cast<R>(_ value: any Sendable, _ key: String) -> R {
        guard let v = value as? R else {
            fatalError("idempotency key \(key) was used with a different result type")
        }
        return v
    }
}
