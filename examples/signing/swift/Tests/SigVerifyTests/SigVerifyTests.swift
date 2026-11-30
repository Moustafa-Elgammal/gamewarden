// swift test. Checks the shared vector, then every way a request must be refused.
import Foundation
import XCTest

@testable import SigVerify

struct Vector: Decodable {
    let key_id, secret, method, path, player, idempotency_key, body, signed_string, signature: String
    let timestamp: Int64

    static func load() throws -> Vector {
        let url = URL(fileURLWithPath: #filePath) // swift/Tests/SigVerifyTests/this file
            .deletingLastPathComponent().deletingLastPathComponent().deletingLastPathComponent()
            .deletingLastPathComponent().appendingPathComponent("vector.json")
        return try JSONDecoder().decode(Vector.self, from: Data(contentsOf: url))
    }

    var headers: [String: String] {
        [
            "X-AG-Key-Id": key_id,
            "X-AG-Timestamp": String(timestamp),
            "X-AG-Player": player,
            "X-AG-Idempotency-Key": idempotency_key,
            "X-AG-Signature": signature,
        ]
    }

    func headers(with name: String, _ value: String) -> [String: String] {
        var h = headers
        h[name] = value
        return h
    }

    func verifier(now: Int64) -> Verifier {
        Verifier(secrets: [key_id: secret], now: { now })
    }
}

/// Counts how often an action ran, safely across tasks.
actor Counter {
    private(set) var value = 0
    func next() -> Int {
        value += 1
        return value
    }
}

struct BackendDown: Error {}

final class SigVerifyTests: XCTestCase {
    func testMatchesThePublishedVector() throws {
        let v = try Vector.load()
        let body = Data(v.body.utf8)
        let s = signedString(timestamp: v.timestamp, keyId: v.key_id, method: v.method, path: v.path,
                             player: v.player, idempotencyKey: v.idempotency_key, body: body)
        XCTAssertEqual(s, v.signed_string)
        let sig = sign(secret: Data(v.secret.utf8), timestamp: v.timestamp, keyId: v.key_id, method: v.method,
                       path: v.path, player: v.player, idempotencyKey: v.idempotency_key, body: body)
        XCTAssertEqual(sig, v.signature)
    }

    func testAcceptsTheVector() throws {
        let v = try Vector.load()
        let c = try v.verifier(now: v.timestamp).check(method: v.method, path: v.path, headers: v.headers,
                                                       body: Data(v.body.utf8))
        XCTAssertEqual(c, Caller(player: "player-7", keyId: "dev-1", idempotencyKey: "idem-0001"))
    }

    func testMatchesHeaderNamesWithoutCase() throws {
        let v = try Vector.load()
        let verifier = v.verifier(now: v.timestamp)
        let lower = Dictionary(uniqueKeysWithValues: v.headers.map { ($0.key.lowercased(), $0.value) })
        let upper = Dictionary(uniqueKeysWithValues: v.headers.map { ($0.key.uppercased(), $0.value) })
        XCTAssertNoThrow(try verifier.check(method: v.method, path: v.path, headers: lower, body: Data(v.body.utf8)))
        XCTAssertNoThrow(try verifier.check(method: v.method, path: v.path, headers: upper, body: Data(v.body.utf8)))
    }

    func testRejectsTamperedRequests() throws {
        let v = try Vector.load()
        let body = Data(v.body.utf8)
        var tampered = v.body
        tampered.replaceSubrange(tampered.range(of: "2")!, with: "9")
        let cases: [(String, [String: String], Data, String, Int64)] = [
            ("tampered signature", v.headers(with: "X-AG-Signature", String(repeating: "0", count: 64)), body, v.path, v.timestamp),
            ("short signature", v.headers(with: "X-AG-Signature", "abcd"), body, v.path, v.timestamp),
            ("odd length signature", v.headers(with: "X-AG-Signature", "abc"), body, v.path, v.timestamp),
            ("long signature", v.headers(with: "X-AG-Signature", v.signature + "00"), body, v.path, v.timestamp),
            ("not hex", v.headers(with: "X-AG-Signature", String(repeating: "zz", count: 32)), body, v.path, v.timestamp),
            ("tampered player", v.headers(with: "X-AG-Player", "mallory"), body, v.path, v.timestamp),
            ("tampered body", v.headers, Data(tampered.utf8), v.path, v.timestamp),
            ("tampered path", v.headers, body, "/api/v1/pets/feed?src=other", v.timestamp),
            ("unknown key", v.headers(with: "X-AG-Key-Id", "nope"), body, v.path, v.timestamp),
            ("missing header", v.headers(with: "X-AG-Idempotency-Key", ""), body, v.path, v.timestamp),
            ("bad timestamp", v.headers(with: "X-AG-Timestamp", "soon"), body, v.path, v.timestamp),
            ("six minutes late", v.headers, body, v.path, v.timestamp + 360),
            ("six minutes early", v.headers, body, v.path, v.timestamp - 360),
        ]
        for (name, headers, body, path, now) in cases {
            XCTAssertThrowsError(try v.verifier(now: now).check(method: v.method, path: path, headers: headers, body: body),
                                 "\(name): was accepted") { error in
                XCTAssertTrue(error is Rejected, "\(name): \(error)")
            }
        }
    }

    func testAReplayedIdempotencyKeyReturnsTheStoredResult() async throws {
        let v = try Vector.load()
        let verifier = v.verifier(now: v.timestamp)
        let calls = Counter()
        let first = try await verifier.once(keyId: "dev-1", idempotencyKey: "idem-0001") { await calls.next() }
        let second = try await verifier.once(keyId: "dev-1", idempotencyKey: "idem-0001") { await calls.next() }
        XCTAssertEqual(first.0, 1)
        XCTAssertFalse(first.1, "the first call runs")
        XCTAssertEqual(second.0, 1)
        XCTAssertTrue(second.1, "the repeat is the stored answer")
        let ran = await calls.value
        XCTAssertEqual(ran, 1, "the action ran once")
    }

    func testAConcurrentRepeatWaitsForTheFirstAnswer() async throws {
        let v = try Vector.load()
        let verifier = v.verifier(now: v.timestamp)
        let calls = Counter()
        let (started, signal) = AsyncStream<Void>.makeStream()
        let action: @Sendable () async throws -> Int = {
            let n = await calls.next()
            signal.yield()
            try await Task.sleep(nanoseconds: 200_000_000) // still running when the repeat arrives
            return n
        }
        let first = Task { try await verifier.once(keyId: "k", idempotencyKey: "slow", action) }
        for await _ in started { break } // the first call is now inside its action
        let second = try await verifier.once(keyId: "k", idempotencyKey: "slow", action)
        let firstResult = try await first.value
        XCTAssertEqual(firstResult.0, 1)
        XCTAssertFalse(firstResult.1)
        XCTAssertEqual(second.0, 1)
        XCTAssertTrue(second.1, "the repeat waited and got the stored answer")
        let ran = await calls.value
        XCTAssertEqual(ran, 1, "the action ran once")
    }

    func testAFailedActionCanBeRetried() async throws {
        let v = try Vector.load()
        let verifier = v.verifier(now: v.timestamp)
        do {
            _ = try await verifier.once(keyId: "k", idempotencyKey: "i1") { () async throws -> String in throw BackendDown() }
            XCTFail("the failed action did not throw")
        } catch is BackendDown {}
        let retry = try await verifier.once(keyId: "k", idempotencyKey: "i1") { "ok" }
        XCTAssertEqual(retry.0, "ok")
        XCTAssertFalse(retry.1, "the retry runs")
    }
}
