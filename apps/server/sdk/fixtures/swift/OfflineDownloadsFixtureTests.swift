import Foundation
import XCTest
@testable import VelvetServerSDK
#if canImport(CryptoKit)
import Darwin

private final class OfflineDownloadFixtureAuthority: @unchecked Sendable {
    private let lock = NSLock()
    private var policy: EffectiveClientPolicy?
    private var time: Int64 = 1000000
    private var stops = 0
    private var rolled = 0
    init(_ policy: EffectiveClientPolicy) { self.policy = policy }
    func current() -> EffectiveClientPolicy? { lock.lock(); defer { lock.unlock() }; return policy }
    func replace(_ policy: EffectiveClientPolicy?) { lock.lock(); defer { lock.unlock() }; self.policy = policy }
    /// Counts reads of a clock set behind its start (a rollback).
    func now() -> Int64 { lock.lock(); defer { lock.unlock() }; if time < 1000000 { rolled += 1 }; return time }
    func rolledReads() -> Int { lock.lock(); defer { lock.unlock() }; return rolled }
    func advance(_ value: Int64) { lock.lock(); defer { lock.unlock() }; time = value }
    func stopped() { lock.lock(); defer { lock.unlock() }; stops += 1 }
    func stopCount() -> Int { lock.lock(); defer { lock.unlock() }; return stops }
}
/// Fails every write while armed, as protected storage can (locked device, full disk).
actor OfflineFailingReplaceStorage: OfflineDocumentStorage {
    private let inner: OfflineFixtureDocumentStorage
    private var failing = false
    private var only: String?
    private var readFailures = 0, replaceFailures = 0
    private var pauseAt: Int?, reads = 0
    private var paused: CheckedContinuation<Void, Never>?
    private var pauseWaiters: [CheckedContinuation<Void, Never>] = []
    init(_ inner: OfflineFixtureDocumentStorage) { self.inner = inner }
    /// Fails writes while armed: every collection, or only `collection`.
    func failWrites(_ value: Bool, collection: String? = nil) { failing = value; only = collection }
    /// Fails exactly the next read, or the next write.
    func failNextRead() { readFailures = 1 }
    func failNextReplace() { replaceFailures = 1 }
    /// Holds the `number`th read from now until `release()`.
    func pauseRead(number: Int) { pauseAt = number; reads = 0 }
    func waitUntilPaused() async { if paused != nil { return }; await withCheckedContinuation { pauseWaiters.append($0) } }
    func release() { paused?.resume(); paused = nil }
    func read(scope: String, collection: String) async throws -> OfflineRecord {
        if readFailures > 0 { readFailures -= 1; throw OfflineStorageError.denied }
        if let pauseAt {
            reads += 1
            if reads == pauseAt {
                self.pauseAt = nil
                await withCheckedContinuation { continuation in
                    paused = continuation; pauseWaiters.forEach { $0.resume() }; pauseWaiters = []
                }
            }
        }
        return await inner.read(scope: scope, collection: collection)
    }
    func replace(scope: String, collection: String, revision: Int64, data: Data, payloads: [String: Data], livePayloads: Set<String>) async throws -> Bool {
        if replaceFailures > 0 { replaceFailures -= 1; throw OfflineStorageError.denied }
        if failing && (only == nil || only == collection) { throw OfflineStorageError.denied }
        return try await inner.replace(scope: scope, collection: collection, revision: revision, data: data, payloads: payloads, livePayloads: livePayloads)
    }
    func payload(scope: String, collection: String, id: String, maximumBytes: Int64) async throws -> Data? {
        try await inner.payload(scope: scope, collection: collection, id: id, maximumBytes: maximumBytes)
    }
}
/// Runs `call` and reports "ok", the error's name, or "timeout" after `seconds` (ten by default; a
/// failure bound only: a call that waits on something that never comes fails instead of hanging).
func boundedOutcome(seconds: UInt64 = 10, _ call: @escaping @Sendable () async throws -> Void) async -> String {
    let result = OfflineOnce()
    return await withCheckedContinuation { continuation in
        Task {
            var outcome = "ok"
            do { try await call() } catch { outcome = "\(error)" }
            if result.claim() { continuation.resume(returning: outcome) }
        }
        Task {
            try? await Task.sleep(nanoseconds: seconds * 1_000_000_000)
            if result.claim() { continuation.resume(returning: "timeout") }
        }
    }
}
/// Counts app callbacks: entered, left, running now and the most running at once.
final class OfflineCallbackCounts: @unchecked Sendable {
    struct Snapshot { var entered = 0, left = 0, running = 0, maximum = 0 }
    private let lock = NSLock()
    private var state = Snapshot()
    func enter() { lock.lock(); state.entered += 1; state.running += 1; state.maximum = max(state.maximum, state.running); lock.unlock() }
    func leave() { lock.lock(); state.running -= 1; state.left += 1; lock.unlock() }
    func snapshot() -> Snapshot { lock.lock(); defer { lock.unlock() }; return state }
    /// Polls until `condition` holds, for at most forty seconds; callers bound it more tightly.
    func waitUntil(_ condition: (Snapshot) -> Bool) async {
        for _ in 0..<8000 { if condition(snapshot()) { return }; try? await Task.sleep(nanoseconds: 5_000_000) }
    }
}
/// Holds callbacks until opened; only an explicit `open` (fixtures call it in cleanup too) releases them.
final class OfflineReleaseGate: @unchecked Sendable {
    private let condition = NSCondition()
    private var opened = false
    func wait() { condition.lock(); while !opened { condition.wait() }; condition.unlock() }
    func open() { condition.lock(); opened = true; condition.broadcast(); condition.unlock() }
}
final class OfflineOnce: @unchecked Sendable {
    private let lock = NSLock()
    private var claimed = false
    func claim() -> Bool { lock.lock(); defer { lock.unlock() }; if claimed { return false }; claimed = true; return true }
}
/// Holds a status callback until the test opens it.
actor OfflineGate {
    private var entered = false, opened = false
    private var enteredWaiters: [CheckedContinuation<Void, Never>] = [], openWaiters: [CheckedContinuation<Void, Never>] = []
    func enter() { entered = true; enteredWaiters.forEach { $0.resume() }; enteredWaiters = [] }
    func waitEntered() async { if entered { return }; await withCheckedContinuation { enteredWaiters.append($0) } }
    func wait() async { if opened { return }; await withCheckedContinuation { openWaiters.append($0) } }
    func open() { opened = true; openWaiters.forEach { $0.resume() }; openWaiters = [] }
}
/// The grant ids each status request asked about, in order.
final class OfflineStatusCalls: @unchecked Sendable {
    private let lock = NSLock()
    private var calls: [[String]] = []
    func record(_ ids: [String]) { lock.lock(); defer { lock.unlock() }; calls.append(ids) }
    func all() -> [[String]] { lock.lock(); defer { lock.unlock() }; return calls }
}
private final class OfflineGrantFixtureCalls: @unchecked Sendable {
    private let lock = NSLock()
    private var count = 0
    private var media: OfflineMediaIdentity?
    private var installation: String?
    func record(_ media: OfflineMediaIdentity, _ installation: String) { lock.lock(); defer { lock.unlock() }; count += 1; self.media = media; self.installation = installation }
    func calls() -> Int { lock.lock(); defer { lock.unlock() }; return count }
    func lastMedia() -> OfflineMediaIdentity? { lock.lock(); defer { lock.unlock() }; return media }
    func lastInstallation() -> String? { lock.lock(); defer { lock.unlock() }; return installation }
}
private final class OfflineRangeFixtureState: @unchecked Sendable {
    private let lock = NSLock()
    private var bytes = Data()
    private var digest = ""
    private var failurePending = true
    private var requestOffsets: [Int64] = []
    private var behavior = "resume"
    func configure(_ bytes: Data, _ digest: String) { lock.lock(); defer { lock.unlock() }; self.bytes = bytes; self.digest = digest; failurePending = true; requestOffsets = []; behavior = "resume" }
    func mode(_ value: String) { lock.lock(); defer { lock.unlock() }; behavior = value }
    func offsets() -> [Int64] { lock.lock(); defer { lock.unlock() }; return requestOffsets }
    func response(_ request: URLRequest) -> (Int, [String: String], Data?) {
        lock.lock(); defer { lock.unlock() }
        if request.url?.path.hasPrefix("/api/v1/account-sync/") == true {
            guard request.value(forHTTPHeaderField: "Authorization") == "Bearer synthetic-fixture",
                  let body = request.httpBody, let input = try? JSONSerialization.jsonObject(with: body) as? [String: Any],
                  let target = input["target"] as? [String: Any], target["id"] as? String == "visual" else { return (400, [:], Data()) }
            let read = request.url?.path.hasSuffix("/read") == true
            guard read || input["value"] is NSNull else { return (400, [:], Data()) }
            let value = read ? "\"value\":null," : ""
            let data = Data(("{" + value + "\"clearGenerations\":{},\"status\":\"" + (read ? "read" : "applied") + "\",\"revision\":\"v1:" + String(repeating: "a", count: 32) + ":" + String(repeating: "1", count: 64) + "\"}").utf8)
            return (200, ["Content-Type": "application/json"], data)
        }
        guard let range = request.value(forHTTPHeaderField: "Range"), range.hasPrefix("bytes="), request.value(forHTTPHeaderField: "Authorization") == "Bearer synthetic-fixture" else { return (400, [:], Data()) }
        let parts = range.dropFirst(6).split(separator: "-")
        guard parts.count == 2, let start = Int(parts[0]), let end = Int(parts[1]), start >= 0, end < bytes.count else { return (400, [:], Data()) }
        requestOffsets.append(Int64(start))
        if behavior == "resume", start > 0, failurePending { failurePending = false; return (503, [:], Data()) }
        if behavior == "denial" { return (401, ["Content-Length": "1000"], nil) }
        if behavior == "ignore" { return (200, ["Content-Length": String(bytes.count)], bytes) }
        var part = bytes.subdata(in: start..<(end + 1))
        if behavior == "corrupt" { part[0] ^= 1 }
        return (206, ["Content-Range": "bytes \(start)-\(end)/\(bytes.count)", "Content-Length": String(part.count), "ETag": "\"\(digest)\""], part)
    }
}
private final class OfflineRangeFixtureProtocol: URLProtocol, @unchecked Sendable {
    static let state = OfflineRangeFixtureState()
    override class func canInit(with request: URLRequest) -> Bool { request.url?.host == "offline.download.invalid" }
    override class func canonicalRequest(for request: URLRequest) -> URLRequest { request }
    override func startLoading() {
        var sent = request
        if sent.httpBody == nil, let stream = sent.httpBodyStream {
            stream.open(); defer { stream.close() }
            var bytes = Data(), buffer = [UInt8](repeating: 0, count: 4096)
            while stream.hasBytesAvailable, bytes.count <= 512 * 1024 {
                let count = stream.read(&buffer, maxLength: buffer.count)
                if count <= 0 { break }; bytes.append(buffer, count: count)
            }
            sent.httpBody = bytes
        }
        let (status, headers, data) = Self.state.response(sent)
        guard let url = request.url, let response = HTTPURLResponse(url: url, statusCode: status, httpVersion: "HTTP/1.1", headerFields: headers) else { return }
        client?.urlProtocol(self, didReceive: response, cacheStoragePolicy: .notAllowed)
        guard let data else { return } // Deliberately stalled/truncated denial body.
        if !data.isEmpty { client?.urlProtocol(self, didLoad: data) }
        client?.urlProtocolDidFinishLoading(self)
    }
    override func stopLoading() {}
}

// Use actual TCP for HTTP response/body ordering. One body byte makes the
// response observable through URLSession; the remaining 999 bytes never arrive.
private final class OfflineDenialSocket: @unchecked Sendable {
    private let listener: Int32
    private let status: Int
    private let lock = NSLock()
    private var connections: Set<Int32> = []
    private var closed = false
    private var answered = false
    private var peerClosed = false
    let port: UInt16
    /// The fixture has read the request and sent its headers and first body byte.
    var hasAnswered: Bool { lock.lock(); defer { lock.unlock() }; return answered }
    /// The client closed the connection (EOF), as cancelling its request does.
    var clientClosed: Bool { lock.lock(); defer { lock.unlock() }; return peerClosed }
    init(status: Int) throws {
        self.status = status
        let fd = Darwin.socket(AF_INET, SOCK_STREAM, 0)
        guard fd >= 0 else { throw POSIXError(.EIO) }
        var reuse: Int32 = 1
        _ = setsockopt(fd, SOL_SOCKET, SO_REUSEADDR, &reuse, socklen_t(MemoryLayout<Int32>.size))
        var address = sockaddr_in(); address.sin_len = UInt8(MemoryLayout<sockaddr_in>.size)
        address.sin_family = sa_family_t(AF_INET); address.sin_addr.s_addr = inet_addr("127.0.0.1")
        let bound = withUnsafePointer(to: &address) { $0.withMemoryRebound(to: sockaddr.self, capacity: 1) { Darwin.bind(fd, $0, socklen_t(MemoryLayout<sockaddr_in>.size)) } }
        guard bound == 0, Darwin.listen(fd, 1) == 0 else { Darwin.close(fd); throw POSIXError(.EIO) }
        var length = socklen_t(MemoryLayout<sockaddr_in>.size)
        let named = withUnsafeMutablePointer(to: &address) { $0.withMemoryRebound(to: sockaddr.self, capacity: 1) { getsockname(fd, $0, &length) } }
        guard named == 0 else { Darwin.close(fd); throw POSIXError(.EIO) }
        listener = fd; port = UInt16(bigEndian: address.sin_port)
        DispatchQueue.global().async { self.acceptOne() }
    }
    private func acceptOne() {
        lock.lock(); let closed = closed; lock.unlock(); if closed { return }
        let connection = Darwin.accept(listener, nil, nil)
        guard connection >= 0 else { return }
        lock.lock()
        guard !self.closed else { lock.unlock(); Darwin.close(connection); return }
        connections.insert(connection); lock.unlock()
        var noPipe: Int32 = 1
        _ = setsockopt(connection, SOL_SOCKET, SO_NOSIGPIPE, &noPipe, socklen_t(MemoryLayout<Int32>.size))
        var request = Data(), buffer = [UInt8](repeating: 0, count: 1024)
        while request.count < 8192 {
            let count = Darwin.read(connection, &buffer, buffer.count)
            guard count > 0 else { return }
            request.append(contentsOf: buffer.prefix(count))
            if request.range(of: Data("\r\n\r\n".utf8)) != nil { break }
        }
        var headers = Data("HTTP/1.1 \(status) Denied\r\nWWW-Authenticate: Bearer realm=\"velvet\"\r\nContent-Type: application/json\r\nX-Content-Type-Options: nosniff\r\nContent-Length: 1000\r\nConnection: keep-alive\r\n\r\n".utf8)
        headers.append(123)
        headers.withUnsafeBytes { bytes in
            var written = 0
            while written < bytes.count {
                let count = Darwin.write(connection, bytes.baseAddress!.advanced(by: written), bytes.count - written)
                if count <= 0 { break }; written += count
            }
        }
        lock.lock(); answered = true; lock.unlock()
        // Keep the advertised body incomplete until the SDK cancels or the test
        // closes the fixture. No delay or response logic models SDK behavior.
        // Drain any request body; end of stream means the client closed the connection.
        while true {
            let count = Darwin.read(connection, &buffer, buffer.count)
            if count == 0 { lock.lock(); peerClosed = true; lock.unlock() }
            if count <= 0 { return }
        }
    }
    func stop() {
        lock.lock(); guard !closed else { lock.unlock(); return }; closed = true
        let connections = connections; self.connections.removeAll(); lock.unlock()
        for fd in connections { Darwin.shutdown(fd, SHUT_RDWR); Darwin.close(fd) }
        Darwin.shutdown(listener, SHUT_RDWR); Darwin.close(listener)
    }
}

final class OfflineDownloadsFixtureTests: XCTestCase {
    private struct Fixture: Decodable {
        let context: OfflineAuthorizationContext
        let token: String
        let media: OfflineMediaIdentity
        let installationId: String
        let offlineGrants: [String: String]
        let offlineGrantIds: [String: String]
        struct Recipe: Decodable { let sizeBytes: Int; let modulus: Int }
        let recipe: Recipe
    }
    private func loadFixture() throws -> Fixture {
        let fixtureURL = try XCTUnwrap(Bundle.module.url(forResource: "offline-download", withExtension: "json"))
        return try JSONDecoder().decode(Fixture.self, from: Data(contentsOf: fixtureURL))
    }
    /// The shared fixture policy with offline originals allowed, expiring at 1800 s.
    private func downloadPolicy(_ fixture: Fixture) throws -> EffectiveClientPolicy {
        let policyURL = try XCTUnwrap(Bundle.module.url(forResource: "offline-cache-policy", withExtension: "json"))
        let decoder = JSONDecoder(); decoder.dateDecodingStrategy = .iso8601
        var policy = try decoder.decode(EffectiveClientPolicy.self, from: Data(contentsOf: policyURL))
        policy.expiresAt = Date(timeIntervalSince1970: 1800); policy.rules.downloadsAllowed = true; policy.rules.originalMediaAllowed = true
        policy.rules.maxDownloadBytes = fixture.media.sizeBytes * 3; policy.rules.allowedRenditionClasses = [.original, .offline]
        policy.accountId = fixture.context.subject
        return policy
    }
    // A completed download plays only under a valid offline playback grant for this
    // installation and account. A fresh policy is not enough, and a missing or stale
    // policy no longer stops a granted download; the grant's own expiry does.
    func testCompletedDownloadPlaysOnlyUnderAValidPlaybackGrant() async throws {
        let fixture = try loadFixture()
        var policy = try downloadPolicy(fixture)
        let current = OfflineDownloadFixtureAuthority(policy)
        let authority: OfflineDownloadAuthority = { _ in current.current() }
        let bytes = Data((0..<fixture.recipe.sizeBytes).map { UInt8($0 % fixture.recipe.modulus) })
        let transport: OfflineDownloadTransport = { request in
            let start = Int(request.offset), end = start + request.length
            return OfflineDownloadResponse(status: 206, contentRange: "bytes \(start)-\(end - 1)/\(bytes.count)", contentLength: Int64(request.length), etag: nil, data: bytes.subdata(in: start..<end))
        }
        let storage = OfflineFixtureDocumentStorage()
        let scope = OfflineScope(server: "https://offline.download.invalid", environment: "production", account: "fail-closed")
        let account = try await OfflineAccountSession(scope: scope, storage: storage, clock: { current.now() }, downloadBytes: fixture.media.sizeBytes * 3, installationId: fixture.installationId)
        let manager = account.downloads
        try await manager.pinContext(fixture.context, authority: authority)
        XCTAssertEqual(account.account.accountId, fixture.context.subject, "The pinned context binds the session's account")
        let installation = try await manager.installationId(); XCTAssertEqual(installation, fixture.installationId)
        let id = try await manager.add(media: fixture.media, token: fixture.token, authority: authority, scene: try selectedScene(fixture))
        try await manager.run(id: id, transport: transport, authority: authority)
        var rows = try await manager.list(authority: authority); XCTAssertEqual(rows.first?.state, .complete)
        XCTAssertEqual(rows.first?.scene?.title, "Canonical Fixture Scene"); XCTAssertNil(rows.first?.playbackGrantExpiresAt)
        // A fresh policy alone admits no bytes.
        do { _ = try await manager.open(id: id, mode: .theater, onInvalidated: {}, authority: authority); XCTFail("Opened without a playback grant") }
        catch { XCTAssertEqual(error as? OfflineDownloadError, .authorization) }
        // Grants for another installation, account or media, the download authorization in
        // place of a grant, and a tampered grant are all refused and nothing is kept.
        let valid = try XCTUnwrap(fixture.offlineGrants["valid"]), parts = valid.split(separator: ".").map(String.init)
        var payload = Array(parts[1]); payload[10] = payload[10] == "A" ? "B" : "A"
        for (token, expected) in [(fixture.offlineGrants["otherInstallation"]!, OfflineAuthorizationError.identity), (fixture.offlineGrants["otherAccount"]!, .identity),
                                  (fixture.offlineGrants["otherMedia"]!, .identity), (fixture.token, .invalid), (parts[0] + "." + String(payload) + "." + parts[2], .signature)] {
            do { try await manager.attachPlaybackGrant(id: id, token: token); XCTFail("Attached a foreign grant") }
            catch { XCTAssertEqual(error as? OfflineAuthorizationError, expected) }
        }
        rows = try await manager.list(authority: authority); XCTAssertNil(rows.first?.playbackGrantExpiresAt)
        try await manager.attachPlaybackGrant(id: id, token: valid)
        rows = try await manager.list(); XCTAssertEqual(rows.first?.playbackGrantExpiresAt, 4_000_000)
        let local = try await manager.open(id: id, mode: .theater, onInvalidated: { current.stopped() }, authority: authority)
        let head = try await local.read(offset: 0, length: 16); XCTAssertEqual(head, bytes.subdata(in: 0..<16))
        // The grant carries no XR permission.
        do { _ = try await manager.open(id: id, mode: .immersive, onInvalidated: {}, authority: authority); XCTFail("Immersive playback admitted") }
        catch { XCTAssertNotNil(error as? OfflineDownloadError) }

        // No policy: the grant alone keeps playing, and the catalog snapshot stays with it.
        current.replace(nil)
        try await account.enforcePolicy(nil, now: current.now())
        let lapsed = try await downloadsDocument(storage)
        XCTAssertTrue(lapsed.raw.contains("Canonical Fixture Scene"), "A granted download lost its catalog snapshot")
        XCTAssertEqual((lapsed.json["jobs"] as? [[String: Any]])?.first?["chunks"].flatMap { $0 as? [Any] }?.count, 2)
        let lapsedRead = try await local.read(offset: 4 * 1024 * 1024 - 5, length: 20)
        XCTAssertEqual(lapsedRead, bytes.subdata(in: (4 * 1024 * 1024 - 5)..<(4 * 1024 * 1024 + 15)))
        // The five-minute rule is gone: a stale policy is no obstacle either.
        current.replace(policy); current.advance(1_800_001)
        let staleRead = try await local.read(offset: 0, length: 4); XCTAssertEqual(staleRead, bytes.subdata(in: 0..<4))
        rows = try await manager.list(authority: authority); XCTAssertEqual(rows.first?.scene?.title, "Canonical Fixture Scene")
        XCTAssertEqual(current.stopCount(), 0)

        // The grant's expiry stops the player; the bytes stay for a new grant.
        current.advance(4_000_000)
        do { _ = try await local.read(offset: 0, length: 1); XCTFail("An expired grant admitted bytes") }
        catch { XCTAssertEqual(error as? OfflineDownloadError, .authorization) }
        XCTAssertEqual(current.stopCount(), 1)
        do { _ = try await manager.open(id: id, mode: .theater, onInvalidated: {}, authority: authority); XCTFail("Opened under an expired grant") }
        catch { XCTAssertEqual(error as? OfflineDownloadError, .authorization) }
        let ungranted = try await downloadsDocument(storage)
        XCTAssertFalse(ungranted.raw.contains("Canonical Fixture Scene"), "The catalog snapshot outlived both policy and grant")
        XCTAssertFalse(ungranted.raw.contains(valid), "The expired grant stayed")
        rows = try await manager.list(); XCTAssertEqual(rows.first?.state, .complete); XCTAssertEqual(rows.first?.downloadedBytes, fixture.media.sizeBytes)

        // Online again: a fresh policy, the scene passed again, and a newer grant.
        policy.expiresAt = Date(timeIntervalSince1970: 4500); current.replace(policy)
        _ = try await manager.add(media: fixture.media, token: fixture.token, authority: authority, scene: try selectedScene(fixture))
        let renewed = try XCTUnwrap(fixture.offlineGrants["renewed"])
        let issued = OfflineGrantFixtureCalls()
        // The server no longer knows a grant: it is dropped and a new one is asked for.
        try await manager.attachPlaybackGrant(id: id, token: renewed)
        try await manager.refreshPlaybackGrants(status: { installation, ids in
            XCTAssertEqual(installation, fixture.installationId); XCTAssertEqual(ids, [fixture.offlineGrantIds["renewed"]!])
            return [fixture.offlineGrantIds["renewed"]!: .unknown]
        }, issue: { media, installation in
            issued.record(media, installation); return renewed
        }, authority: authority)
        XCTAssertEqual(issued.calls(), 1); XCTAssertEqual(issued.lastInstallation(), fixture.installationId); XCTAssertEqual(issued.lastMedia(), fixture.media)
        let reopened = try await manager.open(id: id, mode: .theater, onInvalidated: { current.stopped() }, authority: authority)
        let middle = try await reopened.read(offset: 4 * 1024 * 1024 - 5, length: 20)
        XCTAssertEqual(middle, bytes.subdata(in: (4 * 1024 * 1024 - 5)..<(4 * 1024 * 1024 + 15)))

        // A fresh policy that disallows offline downloads still deletes them.
        var disallowed = policy; disallowed.rules.downloadsAllowed = false; current.replace(disallowed)
        try await account.enforcePolicy(disallowed, now: current.now())
        XCTAssertEqual(current.stopCount(), 2)
        rows = try await manager.list(authority: authority); XCTAssertEqual(rows.first?.state, .denied); XCTAssertEqual(rows.first?.downloadedBytes, 0); XCTAssertNil(rows.first?.playbackGrantExpiresAt)
        let kept = await storage.blobs.values.reduce(0) { $0 + $1.count }; XCTAssertEqual(kept, 0)
        do { _ = try await reopened.read(offset: 0, length: 1); XCTFail("A purged reader returned bytes") }
        catch { XCTAssertEqual(error as? OfflineDownloadError, .unavailable) }
        rows = try await manager.list(authority: authority); XCTAssertEqual(rows.first?.scene?.title, "Canonical Fixture Scene", "A download denial keeps the row")

        // A policy that disallows offline storage removes everything, grants included.
        var noStorage = policy; noStorage.rules.offlineStorageAllowed = false; current.replace(noStorage)
        try await account.enforcePolicy(noStorage, now: current.now())
        rows = try await manager.list(authority: authority); XCTAssertTrue(rows.isEmpty)
        let denied = try await downloadsDocument(storage)
        XCTAssertTrue(denied.json["context"] == nil || denied.json["context"] is NSNull, "The pinned context stayed on disk")
        XCTAssertEqual((denied.json["jobs"] as? [Any])?.count, 0)
        for leftover in ["Canonical Fixture Scene", fixture.context.serverId, fixture.context.subject, fixture.context.publicKey, fixture.media.renditionId, renewed] {
            XCTAssertFalse(denied.raw.contains(leftover), "\(leftover) stayed on disk")
        }
    }
    // A revoked grant deletes the download when the device is next online; a failed
    // status call changes nothing.
    func testRevokedPlaybackGrantDeletesTheDownload() async throws {
        let fixture = try loadFixture()
        let current = OfflineDownloadFixtureAuthority(try downloadPolicy(fixture))
        let authority: OfflineDownloadAuthority = { _ in current.current() }
        let bytes = Data((0..<fixture.recipe.sizeBytes).map { UInt8($0 % fixture.recipe.modulus) })
        let transport: OfflineDownloadTransport = { request in
            let start = Int(request.offset), end = start + request.length
            return OfflineDownloadResponse(status: 206, contentRange: "bytes \(start)-\(end - 1)/\(bytes.count)", contentLength: Int64(request.length), etag: nil, data: bytes.subdata(in: start..<end))
        }
        let storage = OfflineFixtureDocumentStorage()
        let scope = OfflineScope(server: "https://offline.download.invalid", environment: "production", account: "revocation")
        let account = try await OfflineAccountSession(scope: scope, storage: storage, clock: { current.now() }, downloadBytes: fixture.media.sizeBytes * 3, installationId: fixture.installationId)
        let manager = account.downloads
        try await manager.pinContext(fixture.context, authority: authority)
        let id = try await manager.add(media: fixture.media, token: fixture.token, authority: authority, scene: try selectedScene(fixture))
        try await manager.run(id: id, transport: transport, authority: authority)
        try await manager.attachPlaybackGrant(id: id, token: fixture.offlineGrants["valid"]!)
        let local = try await manager.open(id: id, mode: .theater, onInvalidated: { current.stopped() }, authority: authority)
        struct Offline: Error {}
        let issued = OfflineGrantFixtureCalls()
        do {
            try await manager.refreshPlaybackGrants(status: { _, _ in throw Offline() }, issue: { media, installation in issued.record(media, installation); return "" }, authority: authority)
            XCTFail("A failed status call was swallowed")
        } catch { XCTAssertTrue(error is Offline) }
        let still = try await local.read(offset: 0, length: 8); XCTAssertEqual(still, bytes.subdata(in: 0..<8))
        XCTAssertEqual(issued.calls(), 0)
        try await manager.refreshPlaybackGrants(status: { _, ids in Dictionary(uniqueKeysWithValues: ids.map { ($0, OfflinePlaybackGrantState.revoked) }) },
            issue: { media, installation in issued.record(media, installation); return "" }, authority: authority)
        XCTAssertEqual(issued.calls(), 0, "A revoked download asked for a new grant")
        XCTAssertEqual(current.stopCount(), 1)
        let rows = try await manager.list()
        XCTAssertEqual(rows.first?.state, .denied); XCTAssertEqual(rows.first?.failure, .authorization); XCTAssertEqual(rows.first?.downloadedBytes, 0)
        let kept = await storage.blobs.values.reduce(0) { $0 + $1.count }; XCTAssertEqual(kept, 0)
        do { _ = try await local.read(offset: 0, length: 1); XCTFail("A revoked reader returned bytes") }
        catch { XCTAssertEqual(error as? OfflineDownloadError, .unavailable) }
        let stored = try await downloadsDocument(storage)
        XCTAssertFalse(stored.raw.contains(fixture.offlineGrants["valid"]!)); XCTAssertFalse(stored.raw.contains("Canonical Fixture Scene"))
    }
    // The client policy names its account; a session refuses another account's policy
    // and never deletes on its say-so.
    func testAPolicyForAnotherAccountIsRefused() async throws {
        let fixture = try loadFixture()
        let mine = try downloadPolicy(fixture)
        var theirs = mine; theirs.accountId = String(repeating: "b", count: 64)
        var unnamed = mine; unnamed.accountId = nil
        let current = OfflineDownloadFixtureAuthority(mine)
        let authority: OfflineDownloadAuthority = { _ in current.current() }
        let bytes = Data((0..<fixture.recipe.sizeBytes).map { UInt8($0 % fixture.recipe.modulus) })
        let transport: OfflineDownloadTransport = { request in
            let start = Int(request.offset), end = start + request.length
            return OfflineDownloadResponse(status: 206, contentRange: "bytes \(start)-\(end - 1)/\(bytes.count)", contentLength: Int64(request.length), etag: nil, data: bytes.subdata(in: start..<end))
        }
        let scope = OfflineScope(server: "https://offline.download.invalid", environment: "production", account: "pinned")
        // A session bound to this account admits only its policies.
        let bound = try await OfflineAccountSession(scope: scope, storage: OfflineFixtureDocumentStorage(), clock: { current.now() }, accountId: fixture.context.subject)
        _ = try bound.admit(mine, now: current.now())
        let cases: [(EffectiveClientPolicy?, OfflineAccountError)] = [(theirs, .accountMismatch), (unnamed, .accountMismatch), (nil, .denied)]
        for (policy, expected) in cases {
            do { _ = try bound.admit(policy, now: current.now()); XCTFail("Admitted a policy that is not this account's") }
            catch { XCTAssertEqual(error as? OfflineAccountError, expected) }
        }
        do { _ = try await OfflineAccountSession(scope: scope, storage: OfflineFixtureDocumentStorage(), accountId: "not-an-account"); XCTFail("Accepted an invalid account id") }
        catch { XCTAssertEqual(error as? OfflineAccountError, .invalid) }

        let storage = OfflineFixtureDocumentStorage()
        let account = try await OfflineAccountSession(scope: scope, storage: storage, clock: { current.now() }, downloadBytes: fixture.media.sizeBytes * 3,
            accountId: fixture.context.subject, installationId: fixture.installationId)
        var otherContext = fixture.context; otherContext.subject = String(repeating: "b", count: 64)
        do { try await account.downloads.pinContext(otherContext, authority: authority); XCTFail("Pinned another account's context") }
        catch { XCTAssertEqual(error as? OfflineDownloadError, .identity) }
        try await account.downloads.pinContext(fixture.context, authority: authority)
        let id = try await account.downloads.add(media: fixture.media, token: fixture.token, authority: authority, scene: try selectedScene(fixture))
        try await account.downloads.run(id: id, transport: transport, authority: authority)
        try await account.downloads.attachPlaybackGrant(id: id, token: fixture.offlineGrants["valid"]!)
        // Another account's policy, even one disallowing offline storage, deletes nothing.
        var theirsDenying = theirs; theirsDenying.rules.offlineStorageAllowed = false; current.replace(theirsDenying)
        do { try await account.enforcePolicy(theirsDenying, now: current.now()); XCTFail("Enforced another account's policy") }
        catch { XCTAssertEqual(error as? OfflineAccountError, .accountMismatch) }
        var rows = try await account.downloads.list()
        XCTAssertEqual(rows.count, 1); XCTAssertEqual(rows.first?.downloadedBytes, fixture.media.sizeBytes)
        // It is no fresh policy for downloads either: no network work under it.
        current.replace(theirs)
        do { try await account.downloads.retry(id: id, authority: authority); XCTFail("Another account's policy admitted network work") }
        catch { XCTAssertEqual(error as? OfflineDownloadError, .denied) }
        // The sync journal refuses it as well.
        do {
            _ = try await account.sync.enqueue(target: AccountSyncTarget(kind: .setting, id: "visual"), value: nil,
                observedRevision: "v1:" + String(repeating: "a", count: 32) + ":" + String(repeating: "1", count: 64),
                clearGeneration: 0, authority: AccountSyncAuthority(policy: theirs, serverStorage: true), now: current.now())
            XCTFail("The journal accepted another account's policy")
        } catch { XCTAssertEqual(error as? AccountSyncError, .denied) }
        // The granted download still plays under its own grant.
        let local = try await account.downloads.open(id: id, mode: .theater, onInvalidated: {}, authority: authority)
        let head = try await local.read(offset: 0, length: 4); XCTAssertEqual(head, bytes.subdata(in: 0..<4))
        current.replace(mine)
        rows = try await account.downloads.list(authority: authority); XCTAssertEqual(rows.first?.state, .complete)
    }
    /// A completed, granted download in a fresh session, with an open reader.
    private func grantedDownload(_ fixture: Fixture, _ current: OfflineDownloadFixtureAuthority, storage: any OfflineDocumentStorage,
        account scopeAccount: String) async throws -> (OfflineAccountSession, String, OfflineLocalMedia, Data) {
        let authority: OfflineDownloadAuthority = { _ in current.current() }
        let bytes = Data((0..<fixture.recipe.sizeBytes).map { UInt8($0 % fixture.recipe.modulus) })
        let transport: OfflineDownloadTransport = { request in
            let start = Int(request.offset), end = start + request.length
            return OfflineDownloadResponse(status: 206, contentRange: "bytes \(start)-\(end - 1)/\(bytes.count)", contentLength: Int64(request.length), etag: nil, data: bytes.subdata(in: start..<end))
        }
        let scope = OfflineScope(server: "https://offline.download.invalid", environment: "production", account: scopeAccount)
        let account = try await OfflineAccountSession(scope: scope, storage: storage, clock: { current.now() }, downloadBytes: fixture.media.sizeBytes * 3, installationId: fixture.installationId)
        try await account.downloads.pinContext(fixture.context, authority: authority)
        let id = try await account.downloads.add(media: fixture.media, token: fixture.token, authority: authority, scene: try selectedScene(fixture))
        try await account.downloads.run(id: id, transport: transport, authority: authority)
        try await account.downloads.attachPlaybackGrant(id: id, token: fixture.offlineGrants["valid"]!)
        let local = try await account.downloads.open(id: id, mode: .theater, onInvalidated: { current.stopped() }, authority: authority)
        return (account, id, local, bytes)
    }
    // A policy the session does not admit (another environment, a negative
    // revision, a cache lifetime out of range) is no policy: it deletes nothing, even one
    // that disallows offline storage.
    func testARejectedPolicyDeletesNothing() async throws {
        let fixture = try loadFixture()
        let mine = try downloadPolicy(fixture)
        let current = OfflineDownloadFixtureAuthority(mine)
        let storage = OfflineFixtureDocumentStorage()
        let (account, id, local, bytes) = try await grantedDownload(fixture, current, storage: storage, account: "rejected-policy")
        var demo = mine; demo.environment = .demo
        var negative = mine; negative.revision = -1
        var noCache = mine; noCache.cacheTtlSeconds = 0
        var longCache = mine; longCache.cacheTtlSeconds = 301
        for var rejected in [demo, negative, noCache, longCache] {
            rejected.rules.offlineStorageAllowed = false
            try? await account.enforcePolicy(rejected, now: current.now())
            let rows = try await account.downloads.list()
            XCTAssertEqual(rows.count, 1, "A rejected policy removed the job"); XCTAssertEqual(rows.first?.downloadedBytes, fixture.media.sizeBytes)
            let stored = try await downloadsDocument(storage)
            XCTAssertNotNil(stored.json["context"] as? [String: Any], "A rejected policy removed the pinned context")
        }
        let kept = await storage.blobs.values.reduce(0) { $0 + $1.count }; XCTAssertEqual(kept, 2)
        let head = try await local.read(offset: 0, length: 4); XCTAssertEqual(head, bytes.subdata(in: 0..<4))
        _ = id
    }
    // The account comes only from an authenticated source (the constructor or
    // the pinned offline context), is restored from storage before any store is used, and
    // a brand-new session without one refuses everything account-scoped.
    func testAccountBindingComesOnlyFromAnAuthenticatedSourceAndSurvivesRestart() async throws {
        let fixture = try loadFixture()
        let mine = try downloadPolicy(fixture)
        var theirs = mine; theirs.accountId = String(repeating: "b", count: 64)
        let current = OfflineDownloadFixtureAuthority(mine)
        let authority: OfflineDownloadAuthority = { _ in current.current() }
        let storage = OfflineFixtureDocumentStorage()
        let scope = OfflineScope(server: "https://offline.download.invalid", environment: "production", account: "binding")
        let visual = AccountSyncTarget(kind: .setting, id: "visual"), observed = "v1:" + String(repeating: "a", count: 32) + ":" + String(repeating: "1", count: 64)
        let fresh = try await OfflineAccountSession(scope: scope, storage: storage, clock: { current.now() })
        XCTAssertNil(fresh.account.accountId)
        for policy in [mine, theirs] {
            do { _ = try fresh.admit(policy, now: current.now()); XCTFail("An unbound session admitted a policy") }
            catch { XCTAssertNotNil(error as? OfflineAccountError) }
            XCTAssertNil(fresh.account.accountId, "A policy bound the session")
            do {
                _ = try await fresh.sync.enqueue(target: visual, value: nil, observedRevision: observed, clearGeneration: 0, authority: AccountSyncAuthority(policy: policy, serverStorage: true), now: current.now())
                XCTFail("An unbound session queued a sync write")
            } catch { XCTAssertEqual(error as? AccountSyncError, .denied) }
        }
        // The pinned offline context, fetched over the authenticated connection, binds it.
        try await fresh.downloads.pinContext(fixture.context, authority: authority)
        XCTAssertEqual(fresh.account.accountId, fixture.context.subject)
        // A restart restores the binding before the journal is used; a misrouted policy for
        // another account is refused and cannot read this account's journal.
        await fresh.retire() // One download manager owns a storage namespace at a time.
        let restarted = try await OfflineAccountSession(scope: scope, storage: storage, clock: { current.now() })
        XCTAssertEqual(restarted.account.accountId, fixture.context.subject)
        do { _ = try restarted.admit(theirs, now: current.now()); XCTFail("Admitted another account's policy after restart") }
        catch { XCTAssertEqual(error as? OfflineAccountError, .accountMismatch) }
        do {
            _ = try await restarted.sync.pending(authority: AccountSyncAuthority(policy: theirs, serverStorage: true), now: current.now())
            XCTFail("Another account's policy read this account's journal")
        } catch { XCTAssertEqual(error as? AccountSyncError, .denied) }
        _ = try await restarted.sync.enqueue(target: visual, value: nil, observedRevision: observed, clearGeneration: 0, authority: AccountSyncAuthority(policy: mine, serverStorage: true), now: current.now())
        // The binding outlives the pinned context: a storage denial removes the context only.
        var noStorage = mine; noStorage.rules.offlineStorageAllowed = false
        try await restarted.enforcePolicy(noStorage, now: current.now())
        let denied = try await downloadsDocument(storage)
        XCTAssertTrue(denied.json["context"] == nil || denied.json["context"] is NSNull)
        await restarted.retire()
        // The storage scope belongs to that account; constructing it for another is refused.
        do { _ = try await OfflineAccountSession(scope: scope, storage: storage, accountId: String(repeating: "b", count: 64)); XCTFail("Opened the scope for another account") }
        catch { XCTAssertEqual(error as? OfflineAccountError, .accountMismatch) }
        let again = try await OfflineAccountSession(scope: scope, storage: storage, clock: { current.now() })
        XCTAssertEqual(again.account.accountId, fixture.context.subject)
    }
    // A revocation stops playback in memory before any storage write, and
    // keeps it stopped while the deletion fails and across a later failed check.
    func testARevocationStopsPlaybackEvenWhenTheDeletionCannotBeWritten() async throws {
        let fixture = try loadFixture()
        let current = OfflineDownloadFixtureAuthority(try downloadPolicy(fixture))
        let authority: OfflineDownloadAuthority = { _ in current.current() }
        let storage = OfflineFailingReplaceStorage(OfflineFixtureDocumentStorage())
        let (account, id, local, bytes) = try await grantedDownload(fixture, current, storage: storage, account: "revocation-write")
        let head = try await local.read(offset: 0, length: 8); XCTAssertEqual(head, bytes.subdata(in: 0..<8))
        struct Offline: Error {}
        do {
            try await account.downloads.refreshPlaybackGrants(status: { _, ids in
                await storage.failWrites(true); return Dictionary(uniqueKeysWithValues: ids.map { ($0, OfflinePlaybackGrantState.revoked) })
            }, issue: { _, _ in throw Offline() }, authority: authority)
            XCTFail("A failed deletion was reported as done")
        } catch { XCTAssertFalse(error is Offline) }
        XCTAssertEqual(current.stopCount(), 1, "The player kept playing a revoked download")
        do { _ = try await local.read(offset: 0, length: 1); XCTFail("A revoked reader returned bytes") } catch {}
        // A retry while the store still fails (and the server is unreachable) keeps it stopped.
        do {
            try await account.downloads.refreshPlaybackGrants(status: { _, _ in throw Offline() }, issue: { _, _ in throw Offline() }, authority: authority)
            XCTFail("A failed retry was reported as done")
        } catch {}
        await storage.failWrites(false)
        do { _ = try await account.downloads.open(id: id, mode: .theater, onInvalidated: {}, authority: authority); XCTFail("A failed retry lifted the revocation") } catch {}
        do { try await account.downloads.attachPlaybackGrant(id: id, token: fixture.offlineGrants["renewed"]!); XCTFail("A new grant lifted the revocation") } catch {}
        // The next retry writes the pending deletion even though the server is still unreachable.
        try? await account.downloads.refreshPlaybackGrants(status: { _, _ in throw Offline() }, issue: { _, _ in throw Offline() }, authority: authority)
        let rows = try await account.downloads.list()
        XCTAssertEqual(rows.first?.state, .denied); XCTAssertEqual(rows.first?.downloadedBytes, 0)
        do { _ = try await account.downloads.open(id: id, mode: .theater, onInvalidated: {}, authority: authority); XCTFail("Opened a deleted download") } catch {}
    }
    // A held grant the server leaves out of a successful answer is unknown: the
    // grant goes (the bytes stay) and a new one is asked for.
    func testAGrantMissingFromTheStatusAnswerIsDropped() async throws {
        let fixture = try loadFixture()
        let current = OfflineDownloadFixtureAuthority(try downloadPolicy(fixture))
        let authority: OfflineDownloadAuthority = { _ in current.current() }
        let (account, id, local, _) = try await grantedDownload(fixture, current, storage: OfflineFixtureDocumentStorage(), account: "omitted-status")
        struct Refused: Error {}
        do {
            try await account.downloads.refreshPlaybackGrants(status: { _, _ in [:] }, issue: { _, _ in throw Refused() }, authority: authority)
            XCTFail("No new grant was asked for")
        } catch { XCTAssertTrue(error is Refused) }
        let rows = try await account.downloads.list()
        XCTAssertNil(rows.first?.playbackGrantExpiresAt); XCTAssertEqual(rows.first?.downloadedBytes, fixture.media.sizeBytes)
        do { _ = try await local.read(offset: 0, length: 1); XCTFail("A dropped grant still played") } catch {}
        do { _ = try await account.downloads.open(id: id, mode: .theater, onInvalidated: {}, authority: authority); XCTFail("Opened without a grant") }
        catch { XCTAssertEqual(error as? OfflineDownloadError, .authorization) }
    }
    // Listing without an authority is no fresh policy: once the grant has
    // expired, the catalog snapshot goes.
    func testListingWithoutAnAuthorityDropsASnapshotNoGrantCovers() async throws {
        let fixture = try loadFixture()
        let current = OfflineDownloadFixtureAuthority(try downloadPolicy(fixture))
        let storage = OfflineFixtureDocumentStorage()
        let (account, _, _, _) = try await grantedDownload(fixture, current, storage: storage, account: "snapshot")
        var stored = try await downloadsDocument(storage); XCTAssertTrue(stored.raw.contains("Canonical Fixture Scene"))
        current.advance(4_000_000)
        _ = try await account.downloads.list()
        stored = try await downloadsDocument(storage)
        XCTAssertFalse(stored.raw.contains("Canonical Fixture Scene"), "The snapshot outlived its grant")
    }
    // A binding whose write failed is written again, so a restart
    // after the pinned context is gone still knows the account.
    func testAFailedBindingWriteIsRetried() async throws {
        let fixture = try loadFixture()
        let mine = try downloadPolicy(fixture)
        let current = OfflineDownloadFixtureAuthority(mine)
        let authority: OfflineDownloadAuthority = { _ in current.current() }
        let storage = OfflineFailingReplaceStorage(OfflineFixtureDocumentStorage())
        let scope = OfflineScope(server: "https://offline.download.invalid", environment: "production", account: "binding-retry")
        let fresh = try await OfflineAccountSession(scope: scope, storage: storage, clock: { current.now() })
        await storage.failWrites(true, collection: "account")
        do { try await fresh.downloads.pinContext(fixture.context, authority: authority); XCTFail("A failed binding write was reported as done") } catch {}
        await storage.failWrites(false)
        try await fresh.downloads.pinContext(fixture.context, authority: authority)
        var noStorage = mine; noStorage.rules.offlineStorageAllowed = false
        try await fresh.enforcePolicy(noStorage, now: current.now())
        await fresh.retire()
        let restarted = try await OfflineAccountSession(scope: scope, storage: storage, clock: { current.now() })
        XCTAssertEqual(restarted.account.accountId, fixture.context.subject, "The binding was never written")
    }
    // A revoked answer stops playback at once, even when the very next
    // storage read fails.
    func testARevokedAnswerStopsPlaybackEvenWhenTheNextReadFails() async throws {
        let fixture = try loadFixture()
        let current = OfflineDownloadFixtureAuthority(try downloadPolicy(fixture))
        let authority: OfflineDownloadAuthority = { _ in current.current() }
        let storage = OfflineFailingReplaceStorage(OfflineFixtureDocumentStorage())
        let (account, id, local, _) = try await grantedDownload(fixture, current, storage: storage, account: "failed-read")
        struct Refused: Error {}
        do {
            try await account.downloads.refreshPlaybackGrants(status: { _, ids in
                await storage.failNextRead(); return Dictionary(uniqueKeysWithValues: ids.map { ($0, OfflinePlaybackGrantState.revoked) })
            }, issue: { _, _ in throw Refused() }, authority: authority)
            XCTFail("A failed read was reported as done")
        } catch {}
        XCTAssertEqual(current.stopCount(), 1, "The player kept playing a revoked download")
        do { _ = try await local.read(offset: 0, length: 1); XCTFail("A revoked reader returned bytes") } catch {}
        do { _ = try await account.downloads.open(id: id, mode: .theater, onInvalidated: {}, authority: authority); XCTFail("Opened a revoked download") } catch {}
    }
    // One download manager owns a storage namespace in the process; a second
    // one for the same storage and scope is refused until the first is retired.
    func testASecondManagerForTheSameStorageIsRefused() async throws {
        let fixture = try loadFixture()
        let current = OfflineDownloadFixtureAuthority(try downloadPolicy(fixture))
        let storage = OfflineFixtureDocumentStorage()
        let scope = OfflineScope(server: "https://offline.download.invalid", environment: "production", account: "single-owner")
        let account = try await OfflineAccountSession(scope: scope, storage: storage, clock: { current.now() }, installationId: fixture.installationId)
        do { _ = try OfflineDownloadManager(scope: scope, storage: storage, clock: { current.now() }); XCTFail("A second owner opened the storage") }
        catch { XCTAssertEqual("\(error)", "alreadyOpen") }
        do { _ = try await OfflineAccountSession(scope: scope, storage: storage, clock: { current.now() }); XCTFail("A second session opened the storage") }
        catch { XCTAssertEqual("\(error)", "alreadyOpen") }
        // Another scope on the same storage is another namespace.
        _ = try OfflineDownloadManager(scope: OfflineScope(server: scope.server, environment: scope.environment, account: "someone-else"), storage: storage, clock: { current.now() })
        await account.retire()
        _ = try OfflineDownloadManager(scope: scope, storage: storage, clock: { current.now() })
    }
    // A callback cannot call back into its manager or session; such a call
    // throws `reentrantOperation` at once instead of waiting for the refresh it is part of.
    func testACallbackCannotCallBackIntoTheManager() async throws {
        let fixture = try loadFixture()
        let current = OfflineDownloadFixtureAuthority(try downloadPolicy(fixture))
        let authority: OfflineDownloadAuthority = { _ in current.current() }
        let (account, id, _, _) = try await grantedDownload(fixture, current, storage: OfflineFixtureDocumentStorage(), account: "reentry")
        let manager = account.downloads, renewed = try XCTUnwrap(fixture.offlineGrants["renewed"])
        current.advance(1_500_000) // The renewed grant was issued at 1500 s.
        let errors = OfflineStatusCalls()
        try await manager.refreshPlaybackGrants(status: { _, ids in
            // Each call is bounded so a deadlock fails the test instead of hanging it.
            let calls: [(String, @Sendable () async throws -> Void)] = [
                ("attach", { try await manager.attachPlaybackGrant(id: id, token: renewed) }),
                ("enforcePolicy", { try await account.enforcePolicy(current.current(), now: current.now()) }),
                ("refresh", { try await manager.refreshPlaybackGrants(status: { _, _ in [:] }, issue: { _, _ in "" }, authority: authority) })]
            for (label, call) in calls {
                let outcome = await boundedOutcome(call)
                errors.record([label, outcome])
            }
            return Dictionary(uniqueKeysWithValues: ids.map { ($0, OfflinePlaybackGrantState.active) })
        }, issue: { _, _ in throw OfflineDownloadError.unavailable }, authority: authority)
        XCTAssertEqual(errors.all(), [["attach", "reentrantOperation"], ["enforcePolicy", "reentrantOperation"], ["refresh", "reentrantOperation"]])
        let rows = try await manager.list(authority: authority); XCTAssertEqual(rows.first?.playbackGrantExpiresAt, 4_000_000) // Nothing was replaced.
    }
    // A revoked answer stops the reader at once, even while an attach holds
    // the state gate and waits on storage.
    func testARevokedAnswerStopsAReaderWhileAnAttachWaitsOnStorage() async throws {
        let fixture = try loadFixture()
        let current = OfflineDownloadFixtureAuthority(try downloadPolicy(fixture))
        let authority: OfflineDownloadAuthority = { _ in current.current() }
        let storage = OfflineFailingReplaceStorage(OfflineFixtureDocumentStorage())
        let (account, id, local, _) = try await grantedDownload(fixture, current, storage: storage, account: "revoked-during-attach")
        await local.close()
        let manager = account.downloads, renewed = try XCTUnwrap(fixture.offlineGrants["renewed"]), stopped = OfflineGate()
        current.advance(1_500_000) // The renewed grant was issued at 1500 s.
        _ = try await manager.open(id: id, mode: .theater, onInvalidated: { Task { await stopped.enter() } }, authority: authority)
        let gate = OfflineGate()
        let refresh = Task {
            try await manager.refreshPlaybackGrants(status: { _, ids in
                await gate.enter(); await gate.wait(); return Dictionary(uniqueKeysWithValues: ids.map { ($0, OfflinePlaybackGrantState.revoked) })
            }, issue: { _, _ in throw OfflineDownloadError.unavailable }, authority: authority)
        }
        await gate.waitEntered()
        await storage.pauseRead(number: 1)
        let attach = Task { try await manager.attachPlaybackGrant(id: id, token: renewed) }
        await storage.waitUntilPaused() // The attach holds the state gate, suspended in storage.
        await gate.open()
        let invalidated = await boundedOutcome { await stopped.waitEntered() }
        XCTAssertEqual(invalidated, "ok", "The revoked answer waited for an attach suspended in storage")
        await storage.release()
        do { try await attach.value; XCTFail("A grant was attached to a revoked download") }
        catch { XCTAssertEqual(error as? OfflineDownloadError, .denied) }
        try await refresh.value
        let rows = try await manager.list(authority: authority)
        XCTAssertEqual(rows.first?.state, .denied); XCTAssertEqual(rows.first?.downloadedBytes, 0); XCTAssertNil(rows.first?.playbackGrantExpiresAt)
    }
    // Revocation is terminal for the job, and the revoked grant is refused
    // for any job (a renewal, a retry, a new download of the same media) until it expires,
    // also after a restart.
    func testARevokedGrantStaysRefusedForEveryJobAndAfterRestart() async throws {
        let fixture = try loadFixture()
        let current = OfflineDownloadFixtureAuthority(try downloadPolicy(fixture))
        let authority: OfflineDownloadAuthority = { _ in current.current() }
        let storage = OfflineFixtureDocumentStorage()
        let (account, id, _, bytes) = try await grantedDownload(fixture, current, storage: storage, account: "tombstone")
        let manager = account.downloads, valid = try XCTUnwrap(fixture.offlineGrants["valid"]), renewed = try XCTUnwrap(fixture.offlineGrants["renewed"])
        try await manager.refreshPlaybackGrants(status: { _, ids in Dictionary(uniqueKeysWithValues: ids.map { ($0, OfflinePlaybackGrantState.revoked) }) },
            issue: { _, _ in throw OfflineDownloadError.unavailable }, authority: authority)
        let outcomes = [
            ("renew", await boundedOutcome { try await manager.renew(id: id, token: fixture.token, authority: authority) }),
            ("retry", await boundedOutcome { try await manager.retry(id: id, authority: authority) }),
            ("attach", await boundedOutcome { try await manager.attachPlaybackGrant(id: id, token: valid) })]
        XCTAssertEqual(outcomes.map { [$0.0, $0.1] }, [["renew", "denied"], ["retry", "denied"], ["attach", "denied"]])
        // Downloading the media again is a new job; the revoked grant is refused for it too.
        let transport: OfflineDownloadTransport = { request in
            let start = Int(request.offset), end = start + request.length
            return OfflineDownloadResponse(status: 206, contentRange: "bytes \(start)-\(end - 1)/\(bytes.count)", contentLength: Int64(request.length), etag: nil, data: bytes.subdata(in: start..<end))
        }
        let again = try await manager.add(media: fixture.media, token: fixture.token, authority: authority, scene: try selectedScene(fixture))
        XCTAssertNotEqual(again, id, "A revoked job was resumed")
        try await manager.run(id: again, transport: transport, authority: authority)
        do { try await manager.attachPlaybackGrant(id: again, token: valid); XCTFail("A revoked grant was attached to a new job") }
        catch { XCTAssertEqual(error as? OfflineDownloadError, .denied) }
        current.advance(1_500_000) // The renewed grant was issued at 1500 s.
        try await manager.attachPlaybackGrant(id: again, token: renewed)
        let played = try await manager.open(id: again, mode: .theater, onInvalidated: {}, authority: authority)
        let head = try await played.read(offset: 0, length: 4); XCTAssertEqual(head, bytes.subdata(in: 0..<4))
        await played.close()
        // After a restart the tombstone still refuses it.
        await account.retire()
        let scope = OfflineScope(server: "https://offline.download.invalid", environment: "production", account: "tombstone")
        let restarted = try await OfflineAccountSession(scope: scope, storage: storage, clock: { current.now() }, downloadBytes: fixture.media.sizeBytes * 3, installationId: fixture.installationId)
        do { try await restarted.downloads.attachPlaybackGrant(id: again, token: valid); XCTFail("A revoked grant was attached after a restart") }
        catch { XCTAssertEqual(error as? OfflineDownloadError, .denied) }
        let stored = try await downloadsDocument(storage)
        XCTAssertFalse(stored.raw.contains(valid), "The revoked grant itself was stored")
    }
    // The file storage namespace is the directory's real path, so a symlink,
    // a `/private` alias or another case spelling of the same directory is the same owner.
    func testAnAliasOfTheStorageDirectoryIsTheSameNamespace() async throws {
        let base = FileManager.default.temporaryDirectory.appendingPathComponent("offline-alias-\(UUID().uuidString)")
        defer { try? FileManager.default.removeItem(at: base) }
        let directory = base.appendingPathComponent("Store"), link = base.appendingPathComponent("link")
        try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true)
        try FileManager.default.createSymbolicLink(at: link, withDestinationURL: directory)
        let scope = OfflineScope(server: "https://offline.download.invalid", environment: "production", account: "alias")
        let owner = try OfflineDownloadManager(scope: scope, storage: FileOfflineStorage(root: directory))
        var aliases = [link]
        // The same directory through `/private` (or without it), whichever form the temp path has.
        let path = directory.path, alternate = path.hasPrefix("/private/") ? String(path.dropFirst("/private".count)) : "/private" + path
        XCTAssertTrue(FileManager.default.fileExists(atPath: alternate), "No /private alias for \(path)")
        aliases.append(URL(fileURLWithPath: alternate))
        let lower = base.appendingPathComponent("store")
        if FileManager.default.fileExists(atPath: lower.path) { aliases.append(lower) } // A case-insensitive volume.
        for alias in aliases {
            do { _ = try OfflineDownloadManager(scope: scope, storage: FileOfflineStorage(root: alias)); XCTFail("\(alias.path) opened a second owner") }
            catch { XCTAssertEqual("\(error)", "alreadyOpen", alias.path) }
        }
        await owner.retire()
        _ = try OfflineDownloadManager(scope: scope, storage: FileOfflineStorage(root: link))
    }
    // A refresh started from another task while a callback runs (a hop
    // the task-local marker cannot see) fails fast instead of waiting on the refresh gate.
    func testARefreshHoppedOutOfACallbackFailsFast() async throws {
        let fixture = try loadFixture()
        let current = OfflineDownloadFixtureAuthority(try downloadPolicy(fixture))
        let authority: OfflineDownloadAuthority = { _ in current.current() }
        let (account, _, _, _) = try await grantedDownload(fixture, current, storage: OfflineFixtureDocumentStorage(), account: "hopped")
        let manager = account.downloads, renewed = try XCTUnwrap(fixture.offlineGrants["renewed"])
        current.advance(1_500_000) // The renewed grant was issued at 1500 s.
        let outcomes = OfflineStatusCalls()
        let hop: @Sendable (String) async -> Void = { label in
            let outcome = await boundedOutcome {
                try await Task.detached { try await manager.refreshPlaybackGrants(status: { _, _ in [:] }, issue: { _, _ in "" }, authority: authority) }.value
            }
            outcomes.record([label, outcome])
        }
        // `unknown` drops the grant, so the same refresh asks for a new one.
        try await manager.refreshPlaybackGrants(status: { _, _ in await hop("status"); return [:] },
            issue: { _, _ in await hop("issue"); return renewed }, authority: authority)
        XCTAssertEqual(outcomes.all(), [["status", "reentrantOperation"], ["issue", "reentrantOperation"]])
        let rows = try await manager.list(authority: authority); XCTAssertEqual(rows.first?.playbackGrantExpiresAt, 4_400_000)
    }
    // The reader's timer stops playback when the clock goes back behind the
    // highest time seen, as it does at expiry.
    func testAClockRollbackStopsAPlayingReader() async throws {
        let fixture = try loadFixture()
        let current = OfflineDownloadFixtureAuthority(try downloadPolicy(fixture))
        let authority: OfflineDownloadAuthority = { _ in current.current() }
        let (account, id, local, _) = try await grantedDownload(fixture, current, storage: OfflineFixtureDocumentStorage(), account: "rollback")
        await local.close()
        let stopped = OfflineGate()
        _ = try await account.downloads.open(id: id, mode: .theater, onInvalidated: { Task { await stopped.enter() } }, authority: authority)
        current.advance(999_000) // One second behind the last observed time.
        let invalidated = await boundedOutcome { await stopped.waitEntered() }
        XCTAssertEqual(invalidated, "ok", "A clock rollback left the reader playing")
    }
    // A revocation that lands while `open` loads the job refuses the open,
    // even when its deletion could not be written yet.
    func testAnOpenRacingARevocationIsRefused() async throws {
        let fixture = try loadFixture()
        let current = OfflineDownloadFixtureAuthority(try downloadPolicy(fixture))
        let authority: OfflineDownloadAuthority = { _ in current.current() }
        let storage = OfflineFailingReplaceStorage(OfflineFixtureDocumentStorage())
        let (account, id, local, _) = try await grantedDownload(fixture, current, storage: storage, account: "open-race")
        await local.close()
        let manager = account.downloads
        await storage.pauseRead(number: 3) // open: reconcile, the job, then admission's second load.
        let open = Task { try await manager.open(id: id, mode: .theater, onInvalidated: {}, authority: authority) }
        await storage.waitUntilPaused()
        do {
            try await manager.refreshPlaybackGrants(status: { _, ids in
                await storage.failWrites(true); return Dictionary(uniqueKeysWithValues: ids.map { ($0, OfflinePlaybackGrantState.revoked) })
            }, issue: { _, _ in throw OfflineDownloadError.unavailable }, authority: authority)
            XCTFail("A failed deletion was reported as done")
        } catch {}
        await storage.failWrites(false)
        await storage.release()
        do { _ = try await open.value; XCTFail("An open racing a revocation admitted the download") }
        catch { XCTAssertEqual(error as? OfflineDownloadError, .denied) }
    }
    // Revocation follows the grant. While the request about G for job A
    // is out, A is cancelled, the media added again as job B, G attached to B and B opened; the
    // `revoked` answer stops B's reader at once, whether the write is paused or fails.
    func testARevokedGrantStopsAReAddedJobHoldingItWhileTheWriteIsPaused() async throws {
        try await reAddedJobUnderARevokedGrant(failWrite: false)
    }
    func testARevokedGrantStopsAReAddedJobHoldingItWhenTheWriteFails() async throws {
        try await reAddedJobUnderARevokedGrant(failWrite: true)
    }
    private func reAddedJobUnderARevokedGrant(failWrite: Bool) async throws {
        let fixture = try loadFixture()
        let current = OfflineDownloadFixtureAuthority(try downloadPolicy(fixture))
        let authority: OfflineDownloadAuthority = { _ in current.current() }
        let storage = OfflineFailingReplaceStorage(OfflineFixtureDocumentStorage())
        let (account, first, local, bytes) = try await grantedDownload(fixture, current, storage: storage, account: failWrite ? "re-added-failing" : "re-added-paused")
        await local.close()
        let manager = account.downloads, valid = try XCTUnwrap(fixture.offlineGrants["valid"]), gate = OfflineGate(), stopped = OfflineGate()
        let refresh = Task {
            try await manager.refreshPlaybackGrants(status: { _, ids in
                await gate.enter(); await gate.wait()
                if failWrite { await storage.failWrites(true) } else { await storage.pauseRead(number: 1) }
                return Dictionary(uniqueKeysWithValues: ids.map { ($0, OfflinePlaybackGrantState.revoked) })
            }, issue: { _, _ in throw OfflineDownloadError.unavailable }, authority: authority)
        }
        await gate.waitEntered()
        try await manager.cancel(id: first)
        let transport: OfflineDownloadTransport = { request in
            let start = Int(request.offset), end = start + request.length
            return OfflineDownloadResponse(status: 206, contentRange: "bytes \(start)-\(end - 1)/\(bytes.count)", contentLength: Int64(request.length), etag: nil, data: bytes.subdata(in: start..<end))
        }
        let second = try await manager.add(media: fixture.media, token: fixture.token, authority: authority, scene: try selectedScene(fixture))
        try await manager.run(id: second, transport: transport, authority: authority)
        try await manager.attachPlaybackGrant(id: second, token: valid)
        let reader = try await manager.open(id: second, mode: .theater, onInvalidated: { Task { await stopped.enter() } }, authority: authority)
        let head = try await reader.read(offset: 0, length: 4); XCTAssertEqual(head, bytes.subdata(in: 0..<4))
        await gate.open()
        let invalidated = await boundedOutcome { await stopped.waitEntered() }
        XCTAssertEqual(invalidated, "ok", "A job holding the revoked grant kept playing")
        do { _ = try await reader.read(offset: 0, length: 1); XCTFail("A reader of the revoked grant returned bytes") } catch {}
        if failWrite {
            do { try await refresh.value; XCTFail("A failed write was reported as done") } catch {}
            await storage.failWrites(false)
        } else {
            await storage.waitUntilPaused(); await storage.release()
            try await refresh.value
        }
        do { _ = try await manager.open(id: second, mode: .theater, onInvalidated: {}, authority: authority); XCTFail("Opened a job holding a revoked grant") } catch {}
        let rows = try await manager.list(authority: authority)
        XCTAssertEqual(rows.first?.state, .denied); XCTAssertEqual(rows.first?.downloadedBytes, 0)
    }
    // A validation fence is written before a status request. A revoked
    // answer whose write fails leaves the grant fenced, so after a restart offline it stays
    // unplayable until an answer about it is written. A normal refresh leaves no fence.
    func testAFencedGrantStaysUnplayableAfterARestartUntilItsAnswerIsWritten() async throws {
        let fixture = try loadFixture()
        let current = OfflineDownloadFixtureAuthority(try downloadPolicy(fixture))
        let authority: OfflineDownloadAuthority = { _ in current.current() }
        let inner = OfflineFixtureDocumentStorage(), storage = OfflineFailingReplaceStorage(inner)
        let (account, id, local, _) = try await grantedDownload(fixture, current, storage: storage, account: "fence")
        await local.close()
        let refused: OfflinePlaybackGrantIssuer = { _, _ in throw OfflineDownloadError.unavailable }
        try await account.downloads.refreshPlaybackGrants(status: { _, ids in Dictionary(uniqueKeysWithValues: ids.map { ($0, OfflinePlaybackGrantState.active) }) },
            issue: refused, authority: authority)
        var stored = try await downloadsDocument(inner)
        XCTAssertNil(stored.json["validating"], "A normal refresh left a fence")
        do {
            try await account.downloads.refreshPlaybackGrants(status: { _, ids in
                await storage.failWrites(true); return Dictionary(uniqueKeysWithValues: ids.map { ($0, OfflinePlaybackGrantState.revoked) })
            }, issue: refused, authority: authority)
            XCTFail("A failed write was reported as done")
        } catch {}
        // The process ends before the write succeeds; it restarts offline.
        await account.retire(); await storage.failWrites(false)
        let scope = OfflineScope(server: "https://offline.download.invalid", environment: "production", account: "fence")
        let restarted = try await OfflineAccountSession(scope: scope, storage: storage, clock: { current.now() }, downloadBytes: fixture.media.sizeBytes * 3, installationId: fixture.installationId)
        do { _ = try await restarted.downloads.open(id: id, mode: .theater, onInvalidated: {}, authority: authority); XCTFail("A grant reported revoked played after a restart") }
        catch { XCTAssertEqual(error as? OfflineDownloadError, .denied) }
        // Online again, the answer is written and the fence lifted with it.
        try await restarted.downloads.refreshPlaybackGrants(status: { _, ids in Dictionary(uniqueKeysWithValues: ids.map { ($0, OfflinePlaybackGrantState.revoked) }) },
            issue: refused, authority: authority)
        let rows = try await restarted.downloads.list()
        XCTAssertEqual(rows.first?.state, .denied); XCTAssertEqual(rows.first?.downloadedBytes, 0)
        stored = try await downloadsDocument(inner)
        XCTAssertNil(stored.json["validating"], "The fence outlived the written answer")
    }
    // An app callback that blocks when the timer stops its reader delays
    // neither another reader's stop nor the manager.
    func testABlockingInvalidationCallbackDelaysNoOtherReader() async throws {
        let fixture = try loadFixture()
        let current = OfflineDownloadFixtureAuthority(try downloadPolicy(fixture))
        let authority: OfflineDownloadAuthority = { _ in current.current() }
        let (account, id, local, _) = try await grantedDownload(fixture, current, storage: OfflineFixtureDocumentStorage(), account: "blocking-callback")
        await local.close()
        let manager = account.downloads, blocking = DispatchSemaphore(value: 0), entered = OfflineGate(), other = OfflineGate()
        _ = try await manager.open(id: id, mode: .theater, onInvalidated: { Task { await entered.enter() }; _ = blocking.wait(timeout: .now() + 20) }, authority: authority)
        _ = try await manager.open(id: id, mode: .theater, onInvalidated: { Task { await other.enter() } }, authority: authority)
        current.advance(999_000) // A rollback: both timers stop their readers.
        let blocked = await boundedOutcome { await entered.waitEntered() }
        XCTAssertEqual(blocked, "ok")
        let stopped = await boundedOutcome { await other.waitEntered() }
        XCTAssertEqual(stopped, "ok", "A blocking callback delayed another reader's stop")
        let listed = await boundedOutcome { _ = try? await manager.list() }
        XCTAssertEqual(listed, "ok", "A blocking callback held the manager")
        blocking.signal()
    }
    // Every write of the downloads document prunes expired tombstones.
    func testExpiredTombstonesArePrunedByAnyWrite() async throws {
        let fixture = try loadFixture()
        let current = OfflineDownloadFixtureAuthority(try downloadPolicy(fixture))
        let authority: OfflineDownloadAuthority = { _ in current.current() }
        let inner = OfflineFixtureDocumentStorage()
        let (account, _, _, _) = try await grantedDownload(fixture, current, storage: inner, account: "prune")
        try await account.downloads.refreshPlaybackGrants(status: { _, ids in Dictionary(uniqueKeysWithValues: ids.map { ($0, OfflinePlaybackGrantState.revoked) }) },
            issue: { _, _ in throw OfflineDownloadError.unavailable }, authority: authority)
        var stored = try await downloadsDocument(inner)
        XCTAssertNotNil((stored.json["revokedGrants"] as? [String: Any])?[fixture.offlineGrantIds["valid"]!])
        current.advance(4_000_001) // Past the revoked grant's expiry.
        _ = try await account.downloads.list()
        stored = try await downloadsDocument(inner)
        XCTAssertFalse(stored.raw.contains(fixture.offlineGrantIds["valid"]!), "An expired tombstone was kept")
    }
    // A fence entry stays until its grant's answer is written. A revoked answer
    // whose write failed leaves G fenced; after a restart a replacement H is attached; the next
    // refresh asks about H and the orphaned G, and G stays refused afterwards.
    func testAGrantLeftOnTheFenceStaysRefusedAfterAReplacement() async throws {
        let fixture = try loadFixture()
        let current = OfflineDownloadFixtureAuthority(try downloadPolicy(fixture))
        let authority: OfflineDownloadAuthority = { _ in current.current() }
        let storage = OfflineFailingReplaceStorage(OfflineFixtureDocumentStorage())
        let (account, id, local, bytes) = try await grantedDownload(fixture, current, storage: storage, account: "orphaned-fence")
        await local.close()
        current.advance(1_500_000) // The renewed grant was issued at 1500 s.
        let valid = try XCTUnwrap(fixture.offlineGrants["valid"]), renewed = try XCTUnwrap(fixture.offlineGrants["renewed"])
        let first = try XCTUnwrap(fixture.offlineGrantIds["valid"]), second = try XCTUnwrap(fixture.offlineGrantIds["renewed"])
        let refused: OfflinePlaybackGrantIssuer = { _, _ in throw OfflineDownloadError.unavailable }
        do {
            try await account.downloads.refreshPlaybackGrants(status: { _, ids in
                await storage.failWrites(true); return Dictionary(uniqueKeysWithValues: ids.map { ($0, OfflinePlaybackGrantState.revoked) })
            }, issue: refused, authority: authority)
            XCTFail("A failed write was reported as done")
        } catch {}
        await account.retire(); await storage.failWrites(false)
        let scope = OfflineScope(server: "https://offline.download.invalid", environment: "production", account: "orphaned-fence")
        let restarted = try await OfflineAccountSession(scope: scope, storage: storage, clock: { current.now() }, downloadBytes: fixture.media.sizeBytes * 3, installationId: fixture.installationId)
        let manager = restarted.downloads
        try await manager.attachPlaybackGrant(id: id, token: renewed) // G is now on no job.
        let calls = OfflineStatusCalls()
        try await manager.refreshPlaybackGrants(status: { _, ids in calls.record(ids); return [first: .revoked, second: .active] }, issue: refused, authority: authority)
        XCTAssertEqual(calls.all(), [[second, first]], "The orphaned fenced grant was not asked about")
        do { try await manager.attachPlaybackGrant(id: id, token: valid); XCTFail("A grant reported revoked was attached again") }
        catch { XCTAssertEqual(error as? OfflineDownloadError, .denied) }
        let reader = try await manager.open(id: id, mode: .theater, onInvalidated: {}, authority: authority)
        let head = try await reader.read(offset: 0, length: 4); XCTAssertEqual(head, bytes.subdata(in: 0..<4))
    }
    // A fence entry another owner wrote survives this manager's failed
    // request (which lifts only its own entries) and is lifted by the answer written later.
    func testAnOrphanedFenceOutlivesAFailedRequestAndIsLiftedByItsAnswer() async throws {
        let fixture = try loadFixture()
        let current = OfflineDownloadFixtureAuthority(try downloadPolicy(fixture))
        let authority: OfflineDownloadAuthority = { _ in current.current() }
        let inner = OfflineFixtureDocumentStorage(), storage = OfflineFailingReplaceStorage(inner)
        let (account, id, local, _) = try await grantedDownload(fixture, current, storage: storage, account: "orphan-lifted")
        await local.close()
        current.advance(1_500_000) // The renewed grant was issued at 1500 s.
        let first = try XCTUnwrap(fixture.offlineGrantIds["valid"])
        let refused: OfflinePlaybackGrantIssuer = { _, _ in throw OfflineDownloadError.unavailable }
        let active: OfflinePlaybackGrantStatusCheck = { _, ids in Dictionary(uniqueKeysWithValues: ids.map { ($0, OfflinePlaybackGrantState.active) }) }
        do {
            try await account.downloads.refreshPlaybackGrants(status: { installation, ids in await storage.failWrites(true); return try await active(installation, ids) },
                issue: refused, authority: authority)
            XCTFail("A failed write was reported as done")
        } catch {}
        await account.retire(); await storage.failWrites(false)
        let scope = OfflineScope(server: "https://offline.download.invalid", environment: "production", account: "orphan-lifted")
        let restarted = try await OfflineAccountSession(scope: scope, storage: storage, clock: { current.now() }, downloadBytes: fixture.media.sizeBytes * 3, installationId: fixture.installationId)
        let manager = restarted.downloads
        try await manager.attachPlaybackGrant(id: id, token: try XCTUnwrap(fixture.offlineGrants["renewed"]))
        struct Offline: Error {}
        do { try await manager.refreshPlaybackGrants(status: { _, _ in throw Offline() }, issue: refused, authority: authority); XCTFail("A failed request was reported as done") }
        catch { XCTAssertTrue(error is Offline) }
        var stored = try await downloadsDocument(inner)
        XCTAssertEqual(Set(((stored.json["validating"] as? [String: Any]) ?? [:]).keys), [first], "A failed request lifted another owner's entry, or kept its own")
        try await manager.refreshPlaybackGrants(status: active, issue: refused, authority: authority)
        stored = try await downloadsDocument(inner)
        XCTAssertNil(stored.json["validating"], "An answered orphan stayed fenced")
    }
    // Timer callbacks run at most four
    // at a time; the rest wait in order and are all delivered. Callbacks hold until released, and
    // the check is on peak concurrency, so a slow fixture thread cannot fail correct code.
    func testTimerCallbacksAreBoundedAndAllDelivered() async throws {
        let fixture = try loadFixture()
        let current = OfflineDownloadFixtureAuthority(try downloadPolicy(fixture))
        let authority: OfflineDownloadAuthority = { _ in current.current() }
        let (account, id, local, _) = try await grantedDownload(fixture, current, storage: OfflineFixtureDocumentStorage(), account: "bounded-callbacks")
        await local.close()
        let gate = OfflineReleaseGate(), counts = OfflineCallbackCounts()
        defer { gate.open() }
        for _ in 0..<12 {
            _ = try await account.downloads.open(id: id, mode: .theater, onInvalidated: { counts.enter(); gate.wait(); counts.leave() }, authority: authority)
        }
        current.advance(999_000) // A rollback: every timer stops its reader.
        let four = await boundedOutcome { await counts.waitUntil { $0.entered >= 4 } }
        XCTAssertEqual(four, "ok")
        await timersFired(current, account.downloads, readers: 12)
        // Gives an unbounded pool time to show itself; not asserted.
        _ = await boundedOutcome(seconds: 1) { await counts.waitUntil { $0.entered > 4 } }
        XCTAssertLessThanOrEqual(counts.snapshot().maximum, 4, "More than four timer callbacks ran at once")
        gate.open()
        let all = await boundedOutcome(seconds: 30) { await counts.waitUntil { $0.left == 12 } }
        XCTAssertEqual(all, "ok", "A queued timer callback was dropped")
        XCTAssertLessThanOrEqual(counts.snapshot().maximum, 4)
    }
    // A timer callback still queued
    // when its manager is retired is not delivered. Another manager's four blocked callbacks fill
    // the shared pool first, so the target's callbacks are queued; a witness callback queued after
    // them shows the queue has reached them.
    func testQueuedTimerCallbacksAreDroppedAfterRetire() async throws {
        let fixture = try loadFixture()
        let clocks = (0..<3).map { _ in OfflineDownloadFixtureAuthority((try? downloadPolicy(fixture))!) }
        let (blocker, blockerId, blockerLocal, _) = try await grantedDownload(fixture, clocks[0], storage: OfflineFixtureDocumentStorage(), account: "retire-blocker")
        let (target, targetId, targetLocal, _) = try await grantedDownload(fixture, clocks[1], storage: OfflineFixtureDocumentStorage(), account: "retire-target")
        let (witness, witnessId, witnessLocal, _) = try await grantedDownload(fixture, clocks[2], storage: OfflineFixtureDocumentStorage(), account: "retire-witness")
        await blockerLocal.close(); await targetLocal.close(); await witnessLocal.close()
        let gate = OfflineReleaseGate(), blocked = OfflineCallbackCounts(), delivered = OfflineCallbackCounts(), witnessed = OfflineGate()
        defer { gate.open() }
        for _ in 0..<4 {
            _ = try await blocker.downloads.open(id: blockerId, mode: .theater, onInvalidated: { blocked.enter(); gate.wait(); blocked.leave() },
                authority: { _ in clocks[0].current() })
        }
        clocks[0].advance(999_000)
        let full = await boundedOutcome { await blocked.waitUntil { $0.entered >= 4 } }
        XCTAssertEqual(full, "ok")
        for _ in 0..<2 {
            _ = try await target.downloads.open(id: targetId, mode: .theater, onInvalidated: { delivered.enter() }, authority: { _ in clocks[1].current() })
        }
        clocks[1].advance(999_000)
        await timersFired(clocks[1], target.downloads, readers: 2) // Both callbacks are queued now.
        await target.retire()
        _ = try await witness.downloads.open(id: witnessId, mode: .theater, onInvalidated: { Task { await witnessed.enter() } }, authority: { _ in clocks[2].current() })
        clocks[2].advance(999_000)
        await timersFired(clocks[2], witness.downloads, readers: 1)
        gate.open()
        let reached = await boundedOutcome(seconds: 30) { await witnessed.waitEntered() }
        XCTAssertEqual(reached, "ok")
        XCTAssertEqual(delivered.snapshot().entered, 0, "A queued timer callback ran after the manager was retired")
    }
    // A status request carries at most 1000 ids; more are sent in batches, each
    // answered and lifted.
    func testStatusRequestsAreBatchedAndEveryBatchIsLifted() async throws {
        let fixture = try loadFixture()
        let current = OfflineDownloadFixtureAuthority(try downloadPolicy(fixture))
        let authority: OfflineDownloadAuthority = { _ in current.current() }
        let inner = OfflineFixtureDocumentStorage()
        let (account, _, local, _) = try await grantedDownload(fixture, current, storage: inner, account: "batched")
        await local.close()
        _ = try await injectFence(inner, count: 1500)
        let calls = OfflineStatusCalls()
        try await account.downloads.refreshPlaybackGrants(status: { _, ids in calls.record(ids); return Dictionary(uniqueKeysWithValues: ids.map { ($0, OfflinePlaybackGrantState.active) }) },
            issue: { _, _ in throw OfflineDownloadError.unavailable }, authority: authority)
        XCTAssertEqual(calls.all().map(\.count), [1000, 501])
        XCTAssertEqual(Set(calls.all().joined()).count, 1501, "A grant was asked about twice or not at all")
        let stored = try await downloadsDocument(inner)
        XCTAssertNil(stored.json["validating"], "An answered batch stayed fenced")
    }
    // A failed batch keeps its unanswered entries; the batches before and after it
    // are written.
    func testAFailedStatusBatchKeepsOnlyItsEntries() async throws {
        let fixture = try loadFixture()
        let current = OfflineDownloadFixtureAuthority(try downloadPolicy(fixture))
        let authority: OfflineDownloadAuthority = { _ in current.current() }
        let inner = OfflineFixtureDocumentStorage()
        let (account, _, local, _) = try await grantedDownload(fixture, current, storage: inner, account: "batch-failure")
        await local.close()
        _ = try await injectFence(inner, count: 2500)
        let calls = OfflineStatusCalls()
        struct Offline: Error {}
        do {
            try await account.downloads.refreshPlaybackGrants(status: { _, ids in
                calls.record(ids)
                if calls.all().count == 2 { throw Offline() }
                return Dictionary(uniqueKeysWithValues: ids.map { ($0, OfflinePlaybackGrantState.active) })
            }, issue: { _, _ in throw OfflineDownloadError.unavailable }, authority: authority)
            XCTFail("A failed batch was reported as done")
        } catch { XCTAssertTrue(error is Offline) }
        XCTAssertEqual(calls.all().map(\.count), [1000, 1000, 501])
        guard calls.all().count == 3 else { return }
        let stored = try await downloadsDocument(inner)
        XCTAssertEqual(Set(((stored.json["validating"] as? [String: Any]) ?? [:]).keys), Set(calls.all()[1]), "The fence after a failed batch is not exactly its entries")
    }
    // A manager retired while a status batch is out sends no further batch, and
    // the refresh throws `closed`.
    func testARefreshStopsBatchingOnceRetired() async throws {
        let fixture = try loadFixture()
        let current = OfflineDownloadFixtureAuthority(try downloadPolicy(fixture))
        let authority: OfflineDownloadAuthority = { _ in current.current() }
        let inner = OfflineFixtureDocumentStorage()
        let (account, _, local, _) = try await grantedDownload(fixture, current, storage: inner, account: "retired-batches")
        await local.close()
        _ = try await injectFence(inner, count: 1001)
        let calls = OfflineStatusCalls()
        do {
            try await account.downloads.refreshPlaybackGrants(status: { _, ids in
                calls.record(ids); await account.retire()
                return Dictionary(uniqueKeysWithValues: ids.map { ($0, OfflinePlaybackGrantState.active) })
            }, issue: { _, _ in throw OfflineDownloadError.unavailable }, authority: authority)
            XCTFail("A refresh of a retired manager was reported as done")
        } catch { XCTAssertEqual(error as? OfflineDownloadError, .closed) }
        XCTAssertEqual(calls.all().map(\.count), [1000], "A batch was sent after the manager was retired")
    }
    // Closing the session from inside one of the manager's callbacks throws
    // `reentrantOperation` and changes nothing.
    func testACallbackCannotCloseTheSession() async throws {
        let fixture = try loadFixture()
        let current = OfflineDownloadFixtureAuthority(try downloadPolicy(fixture))
        let authority: OfflineDownloadAuthority = { _ in current.current() }
        let (account, _, _, _) = try await grantedDownload(fixture, current, storage: OfflineFixtureDocumentStorage(), account: "lifecycle")
        let outcomes = OfflineStatusCalls()
        try await account.downloads.refreshPlaybackGrants(status: { _, ids in
            let closed = await boundedOutcome { try await account.close() }
            let closedManager = await boundedOutcome { try await account.downloads.close() }
            outcomes.record([closed, closedManager])
            return Dictionary(uniqueKeysWithValues: ids.map { ($0, OfflinePlaybackGrantState.active) })
        }, issue: { _, _ in throw OfflineDownloadError.unavailable }, authority: authority)
        XCTAssertEqual(outcomes.all(), [["reentrantOperation", "reentrantOperation"]])
        let rows = try await account.downloads.list(authority: authority)
        XCTAssertEqual(rows.first?.state, .complete, "A callback closed the manager")
    }
    /// Waits until each of `readers` timers has read the rolled-back clock, then makes one more
    /// manager call so their actor turns (each stops its reader and queues its callback) are done.
    private func timersFired(_ clock: OfflineDownloadFixtureAuthority, _ manager: OfflineDownloadManager, readers: Int) async {
        let fired = await boundedOutcome { while clock.rolledReads() < readers { try await Task.sleep(nanoseconds: 5_000_000) } }
        XCTAssertEqual(fired, "ok")
        _ = try? await manager.installationId()
    }
    /// Adds `count` fence entries another owner wrote (for grants no job holds) to the stored
    /// downloads document.
    private func injectFence(_ storage: OfflineFixtureDocumentStorage, count: Int) async throws -> [String] {
        let records = await storage.records, suffix = "\u{0}downloads"
        let key = try XCTUnwrap(records.keys.first { $0.hasSuffix(suffix) }), scope = String(key.dropLast(suffix.count))
        let record = try XCTUnwrap(records[key]), data = try XCTUnwrap(record.data)
        var json = try XCTUnwrap(try JSONSerialization.jsonObject(with: data) as? [String: Any])
        var fence = json["validating"] as? [String: Any] ?? [:]
        let owner = UUID().uuidString.lowercased(), ids = (0..<count).map { _ in UUID().uuidString.lowercased() }
        for id in ids { fence[id] = ["job": UUID().uuidString.lowercased(), "expiresAt": 4_000_000, "owner": owner] }
        json["validating"] = fence
        let live = Set(((await storage.blobs)[key] ?? [:]).keys)
        let replaced = try await storage.replace(scope: scope, collection: "downloads", revision: record.revision, data: try JSONSerialization.data(withJSONObject: json),
            payloads: [:], livePayloads: live)
        XCTAssertTrue(replaced); return ids
    }

    // A reader's expiry is enforced while a status request is out; the timer
    // takes no lock and waits for no network call.
    func testExpiryStopsAReaderWhileAStatusCallIsOut() async throws {
        let fixture = try loadFixture()
        let current = OfflineDownloadFixtureAuthority(try downloadPolicy(fixture))
        let authority: OfflineDownloadAuthority = { _ in current.current() }
        let (account, id, local, _) = try await grantedDownload(fixture, current, storage: OfflineFixtureDocumentStorage(), account: "expiry")
        await local.close()
        let manager = account.downloads, stopped = OfflineGate()
        current.advance(3_999_999) // One millisecond before the grant expires.
        _ = try await manager.open(id: id, mode: .theater, onInvalidated: { Task { await stopped.enter() } }, authority: authority)
        let gate = OfflineGate()
        let refresh = Task {
            try await manager.refreshPlaybackGrants(status: { _, ids in
                await gate.enter(); await gate.wait(); return Dictionary(uniqueKeysWithValues: ids.map { ($0, OfflinePlaybackGrantState.active) })
            }, issue: { _, _ in throw OfflineDownloadError.unavailable }, authority: authority)
        }
        await gate.waitEntered()
        current.advance(4_000_000)
        let invalidated = await boundedOutcome { await stopped.waitEntered() }
        XCTAssertEqual(invalidated, "ok", "Expiry waited for a status request in flight")
        await gate.open()
        _ = try? await refresh.value
    }
    // Opening a download does not wait for a status request in flight.
    func testOpenIsNotBlockedByAnOutstandingStatusCall() async throws {
        let fixture = try loadFixture()
        let current = OfflineDownloadFixtureAuthority(try downloadPolicy(fixture))
        let authority: OfflineDownloadAuthority = { _ in current.current() }
        let (account, id, _, _) = try await grantedDownload(fixture, current, storage: OfflineFixtureDocumentStorage(), account: "open-while-asking")
        let manager = account.downloads, gate = OfflineGate()
        let refresh = Task {
            try await manager.refreshPlaybackGrants(status: { _, ids in
                await gate.enter(); await gate.wait(); return Dictionary(uniqueKeysWithValues: ids.map { ($0, OfflinePlaybackGrantState.active) })
            }, issue: { _, _ in throw OfflineDownloadError.unavailable }, authority: authority)
        }
        await gate.waitEntered()
        let opened = await boundedOutcome { _ = try await manager.open(id: id, mode: .theater, onInvalidated: {}, authority: authority) }
        XCTAssertEqual(opened, "ok", "Opening waited for a status request in flight")
        let listed = await boundedOutcome { _ = try await manager.list(authority: authority) }
        XCTAssertEqual(listed, "ok", "Listing waited for a status request in flight")
        await gate.open()
        try await refresh.value
    }
    /// The persisted downloads document, raw and parsed.
    private func downloadsDocument(_ storage: OfflineFixtureDocumentStorage) async throws -> (raw: String, json: [String: Any]) {
        let records = await storage.records
        let data = try XCTUnwrap(records.first { $0.key.hasSuffix("\u{0}downloads") }?.value.data)
        return (String(decoding: data, as: UTF8.self), try XCTUnwrap(try JSONSerialization.jsonObject(with: data) as? [String: Any]))
    }
    private func selectedScene(_ fixture: Fixture) throws -> CanonicalScene {
        let decoder = JSONDecoder(); decoder.dateDecodingStrategy = .iso8601
        let sceneURL = try XCTUnwrap(Bundle.module.url(forResource: "canonical-scene", withExtension: "json"))
        var scene = try decoder.decode(CanonicalScene.self, from: Data(contentsOf: sceneURL))
        scene.id = try XCTUnwrap(UUID(uuidString: fixture.media.sceneId)); scene.library.id = try XCTUnwrap(UUID(uuidString: fixture.media.libraryId))
        scene.editions[0].id = try XCTUnwrap(UUID(uuidString: fixture.media.editionId))
        scene.editions[0].presentations[0].id = try XCTUnwrap(UUID(uuidString: fixture.media.presentationId))
        scene.editions[0].presentations[0].renditions[0].id = try XCTUnwrap(UUID(uuidString: fixture.media.renditionId))
        scene.editions[0].presentations[0].renditions[0].blob.sha256 = fixture.media.sha256
        scene.editions[0].presentations[0].renditions[0].blob.sizeBytes = fixture.media.sizeBytes
        return scene
    }
    // Cancelling the task cancels the URLSession task itself, not
    // only the await, so the request stops on the wire.
    func testSyncTransportCancellationCancelsTheURLSessionTask() async throws {
        let server = try OfflineDenialSocket(status: 200); defer { server.stop() }
        let scope = OfflineScope(server: "http://127.0.0.1:\(server.port)", environment: "production", account: "actor")
        let configuration = URLSessionConfiguration.ephemeral
        configuration.timeoutIntervalForRequest = 30; configuration.timeoutIntervalForResource = 60
        let sync = AccountSyncHTTPTransport(scope: scope, apiConfiguration: VelvetServerSDKAPIConfiguration(basePath: scope.server), configuration: configuration)
        let input = AccountSyncMutation(target: AccountSyncTarget(kind: .setting, id: "visual"), clearGeneration: 0, operationId: UUID().uuidString.lowercased(),
            expectedRevision: "v1:" + String(repeating: "a", count: 32) + ":" + String(repeating: "1", count: 64), value: nil)
        let request = Task { try await sync.apply(input) }
        for _ in 0..<300 { if server.hasAnswered { break }; try await Task.sleep(for: .milliseconds(10)) }
        XCTAssertTrue(server.hasAnswered)
        let cancelledAt = Date()
        request.cancel()
        do { _ = try await request.value; XCTFail("A cancelled request completed") } catch { XCTAssertTrue(error is CancellationError, "\(error)") }
        XCTAssertLessThan(Date().timeIntervalSince(cancelledAt), 2)
        for _ in 0..<200 { if server.clientClosed { break }; try await Task.sleep(for: .milliseconds(10)) }
        XCTAssertTrue(server.clientClosed, "The URLSession task kept the connection open")
    }
    func testSyncTransportUsesGeneratedWireAndKeepsNullDeletion() async throws {
        let scope = OfflineScope(server: "https://offline.download.invalid", environment: "production", account: "actor")
        let config = URLSessionConfiguration.ephemeral; config.protocolClasses = [OfflineRangeFixtureProtocol.self]
        let transport = AccountSyncHTTPTransport(scope: scope, apiConfiguration: VelvetServerSDKAPIConfiguration(basePath: scope.server), configuration: config, authorize: { request in
            var request = request; request.setValue("Bearer synthetic-fixture", forHTTPHeaderField: "Authorization"); return request
        })
        let target = AccountSyncTarget(kind: .setting, id: "visual")
        let result = try await transport.read(target)
        XCTAssertEqual(result.status, .read)
        let applied = try await transport.apply(AccountSyncMutation(target: target, clearGeneration: 0, operationId: UUID().uuidString, expectedRevision: result.revision, value: nil))
        XCTAssertEqual(applied.status, .applied)
    }
    func testDenialHeadersDoNotWaitForOptionalBody() async throws {
        let fixtureURL = try XCTUnwrap(Bundle.module.url(forResource: "offline-download", withExtension: "json"))
        let fixture = try JSONDecoder().decode(Fixture.self, from: Data(contentsOf: fixtureURL))
        for status in [401, 403] {
            let server = try OfflineDenialSocket(status: status); defer { server.stop() }
            let scope = OfflineScope(server: "http://127.0.0.1:\(server.port)", environment: "production", account: "denial-fixture")
            let configuration = URLSessionConfiguration.ephemeral
            configuration.timeoutIntervalForRequest = 1; configuration.timeoutIntervalForResource = 2
            let http = OfflineDownloadHTTPTransport(scope: scope, apiConfiguration: VelvetServerSDKAPIConfiguration(basePath: scope.server), configuration: configuration, authorize: { input in
                var request = input; request.setValue("Bearer synthetic-fixture", forHTTPHeaderField: "Authorization"); return request
            })
            let response = try await http.fetch(OfflineDownloadRequest(media: fixture.media, offset: 0, length: 1, etag: nil))
            XCTAssertEqual(response.status, status)
            let syncServer = try OfflineDenialSocket(status: status); defer { syncServer.stop() }
            let syncScope = OfflineScope(server: "http://127.0.0.1:\(syncServer.port)", environment: "production", account: "actor")
            let sync = AccountSyncHTTPTransport(scope: syncScope, apiConfiguration: VelvetServerSDKAPIConfiguration(basePath: syncScope.server), configuration: configuration)
            do { _ = try await sync.read(AccountSyncTarget(kind: .setting, id: "visual")); XCTFail("Denial was accepted") }
            catch let error as AccountSyncTransportError { XCTAssertEqual(error.code, status == 401 ? .authentication : .permission) }

        }
    }
    func testManagedRangesAndSignedLocalAdmissionThroughBoundedURLSessionTransport() async throws {
        let fixtureURL = try XCTUnwrap(Bundle.module.url(forResource: "offline-download", withExtension: "json"))
        let fixture = try JSONDecoder().decode(Fixture.self, from: Data(contentsOf: fixtureURL))
        let policyURL = try XCTUnwrap(Bundle.module.url(forResource: "offline-cache-policy", withExtension: "json"))
        let decoder = JSONDecoder(); decoder.dateDecodingStrategy = .iso8601
        var policy = try decoder.decode(EffectiveClientPolicy.self, from: Data(contentsOf: policyURL))
        policy.expiresAt = Date(timeIntervalSince1970: 1800); policy.rules.downloadsAllowed = true; policy.rules.originalMediaAllowed = true
        policy.rules.maxDownloadBytes = fixture.media.sizeBytes * 3; policy.rules.allowedRenditionClasses = [.original, .offline]
        policy.accountId = fixture.context.subject
        let sceneURL = try XCTUnwrap(Bundle.module.url(forResource: "canonical-scene", withExtension: "json"))
        var scene = try decoder.decode(CanonicalScene.self, from: Data(contentsOf: sceneURL))
        scene.id = try XCTUnwrap(UUID(uuidString: fixture.media.sceneId)); scene.library.id = try XCTUnwrap(UUID(uuidString: fixture.media.libraryId))
        scene.editions[0].id = try XCTUnwrap(UUID(uuidString: fixture.media.editionId))
        scene.editions[0].presentations[0].id = try XCTUnwrap(UUID(uuidString: fixture.media.presentationId))
        scene.editions[0].presentations[0].renditions[0].id = try XCTUnwrap(UUID(uuidString: fixture.media.renditionId))
        scene.editions[0].presentations[0].renditions[0].blob.sha256 = fixture.media.sha256
        scene.editions[0].presentations[0].renditions[0].blob.sizeBytes = fixture.media.sizeBytes
        let current = OfflineDownloadFixtureAuthority(policy)
        let authority: OfflineDownloadAuthority = { _ in current.current() }
        let bytes = Data((0..<fixture.recipe.sizeBytes).map { UInt8($0 % fixture.recipe.modulus) })
        OfflineRangeFixtureProtocol.state.configure(bytes, fixture.media.sha256)
        let scope = OfflineScope(server: "https://offline.download.invalid", environment: "production", account: "session-a")
        let storage = OfflineFixtureDocumentStorage()
        let configuration = URLSessionConfiguration.ephemeral; configuration.protocolClasses = [OfflineRangeFixtureProtocol.self]
        let api = VelvetServerSDKAPIConfiguration(basePath: scope.server)
        let http = OfflineDownloadHTTPTransport(scope: scope, apiConfiguration: api, configuration: configuration, authorize: { input in
            var request = input; request.setValue("Bearer synthetic-fixture", forHTTPHeaderField: "Authorization"); return request
        })
        let transport: OfflineDownloadTransport = { try await http.fetch($0) }
        var account = try await OfflineAccountSession(scope: scope, storage: storage, clock: { current.now() }, downloadBytes: fixture.media.sizeBytes * 3, installationId: fixture.installationId)
        var manager = account.downloads
        try await manager.pinContext(fixture.context, authority: authority)
        var invalid = scene; invalid.library.id = UUID()
        do { _ = try await manager.add(media: fixture.media, token: fixture.token, authority: authority, scene: invalid); XCTFail("Mismatched catalog selection accepted") }
        catch { XCTAssertEqual(error as? OfflineDownloadError, .identity) }
        let id = try await manager.add(media: fixture.media, token: fixture.token, authority: authority, scene: scene)
        try await manager.run(id: id, transport: transport, authority: authority)
        var rows = try await manager.list(authority: authority)
        XCTAssertEqual(rows.first?.state, .failed); XCTAssertEqual(rows.first?.downloadedBytes, 4 * 1024 * 1024)
        await account.retire() // A restart: the earlier owner is gone before the next opens.
        account = try await OfflineAccountSession(scope: scope, storage: storage, clock: { current.now() }, downloadBytes: fixture.media.sizeBytes * 3, installationId: fixture.installationId)
        manager = account.downloads
        try await manager.retry(id: id, authority: authority); try await manager.run(id: id, transport: transport, authority: authority)
        rows = try await manager.list(authority: authority); XCTAssertEqual(rows.first?.state, .complete)
        XCTAssertEqual(rows.first?.scene?.title, "Canonical Fixture Scene")
        XCTAssertEqual(rows.first?.scene?.editions.count, 1)
        XCTAssertEqual(rows.first?.scene?.editions.first?.presentations.first?.stereoLayout, "side_by_side")
        XCTAssertEqual(OfflineRangeFixtureProtocol.state.offsets(), [0, 4 * 1024 * 1024, 4 * 1024 * 1024])
        current.advance(1800001)
        // Without a playback grant there is no local playback.
        do { _ = try await manager.open(id: id, mode: .theater, onInvalidated: {}, authority: authority); XCTFail("Playback admitted without a grant") }
        catch { XCTAssertEqual(error as? OfflineDownloadError, .authorization) }
        var renewed = policy; renewed.expiresAt = Date(timeIntervalSince1970: 3600); current.replace(renewed)
        // The stale reconcile dropped the catalog snapshot; the app passes it again.
        _ = try await manager.add(media: fixture.media, token: fixture.token, authority: authority, scene: scene)
        try await manager.attachPlaybackGrant(id: id, token: fixture.offlineGrants["valid"]!)
        let local = try await manager.open(id: id, mode: .theater, onInvalidated: { current.stopped() }, authority: authority)
        XCTAssertEqual(local.scene?.editions.first?.presentations.first?.projection, "equirectangular_180")
        let range = try await local.read(offset: 4 * 1024 * 1024 - 5, length: 20)
        XCTAssertEqual(range, bytes.subdata(in: (4 * 1024 * 1024 - 5)..<(4 * 1024 * 1024 + 15)))
        XCTAssertEqual(OfflineRangeFixtureProtocol.state.offsets().count, 3, "Offline admission probed the server")
        var denied = policy; denied.expiresAt = Date(timeIntervalSince1970: 3600); denied.rules.offlineStorageAllowed = false; current.replace(denied)
        try await manager.reconcile(authority: authority)
        XCTAssertEqual(current.stopCount(), 1)
        // Offline storage disallowed: the job and its catalog snapshot are gone.
        rows = try await manager.list(); XCTAssertTrue(rows.isEmpty)
        do { _ = try await local.read(offset: 0, length: 1); XCTFail("Denied reader remained admitted") } catch { XCTAssertEqual(error as? OfflineDownloadError, .unavailable) }
        try await manager.cancel(id: id)
        policy.expiresAt = Date(timeIntervalSince1970: 3600); current.replace(policy)
        OfflineRangeFixtureProtocol.state.mode("ignore")
        let ignored = try await manager.add(media: fixture.media, token: fixture.token, authority: authority)
        try await manager.run(id: ignored, transport: transport, authority: authority)
        rows = try await manager.list(); XCTAssertEqual(rows.first?.failure, .range)
        try await manager.cancel(id: ignored)
        OfflineRangeFixtureProtocol.state.mode("corrupt")
        let corrupt = try await manager.add(media: fixture.media, token: fixture.token, authority: authority)
        try await manager.run(id: corrupt, transport: transport, authority: authority)
        rows = try await manager.list(); XCTAssertEqual(rows.first?.failure, .integrity); XCTAssertEqual(rows.first?.downloadedBytes, 0)
        try await manager.cancel(id: corrupt)
        // An answer the app refuses (made for another account) fails as accountMismatch with no bytes kept.
        let refusing = OfflineDownloadHTTPTransport(scope: scope, apiConfiguration: api, configuration: configuration, authorize: { input in
            var request = input; request.setValue("Bearer synthetic-fixture", forHTTPHeaderField: "Authorization"); return request
        }, answerCheck: { _ in false })
        OfflineRangeFixtureProtocol.state.mode("resume")
        let foreign = try await manager.add(media: fixture.media, token: fixture.token, authority: authority)
        try await manager.run(id: foreign, transport: { try await refusing.fetch($0) }, authority: authority)
        rows = try await manager.list(); XCTAssertEqual(rows.first?.failure, .accountMismatch); XCTAssertEqual(rows.first?.downloadedBytes, 0)
        try await manager.cancel(id: foreign)
        OfflineRangeFixtureProtocol.state.mode("resume")
        let good = try await manager.add(media: fixture.media, token: fixture.token, authority: authority)
        try await manager.run(id: good, transport: transport, authority: authority)
        current.advance(1800000)
        do { _ = try await manager.open(id: good, mode: .theater, onInvalidated: {}, authority: authority); XCTFail("Clock rollback admitted playback") }
        catch { XCTAssertEqual(error as? OfflineDownloadError, .clock) }
        current.advance(4600000); try await manager.reconcile(authority: authority)
        rows = try await manager.list(); XCTAssertEqual(rows.first?.state, .expired); XCTAssertEqual(rows.first?.downloadedBytes, 0)
        try await account.close()
        let retired = try OfflineDownloadManager(scope: scope, storage: storage, clock: { current.now() })
        do { _ = try await retired.list(); XCTFail("Retired download scope reopened") } catch { XCTAssertEqual(error as? OfflineDownloadError, .closed) }
    }
}
#endif
