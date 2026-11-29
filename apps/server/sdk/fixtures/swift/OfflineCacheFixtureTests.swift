import Foundation
import XCTest
import VelvetServerSDK

private actor CacheFixtureStorage: OfflineCacheStorage {
    var values: [String: OfflineCacheSnapshot] = [:]
    var blobs: [String: [String: Data]] = [:]
    func read(scope: String) -> OfflineCacheSnapshot { values[scope] ?? OfflineCacheSnapshot(revision: 0, document: nil) }
    func replace(scope: String, revision: Int64, document: OfflineCacheDocument, payloads: [String: Data]) -> Bool {
        guard (values[scope]?.revision ?? 0) == revision else { return false }
        let live = Set(document.entries.map(\.payload))
        blobs[scope] = (blobs[scope] ?? [:]).filter { live.contains($0.key) }.merging(payloads) { _, new in new }
        values[scope] = OfflineCacheSnapshot(revision: revision + 1, document: document)
        return true
    }
    func payload(scope: String, id: String) -> Data? { blobs[scope]?[id] }
}

final class OfflineCacheFixtureTests: XCTestCase {
    private func policy() throws -> EffectiveClientPolicy {
        let url = try XCTUnwrap(Bundle.module.url(forResource: "offline-cache-policy", withExtension: "json"))
        let decoder = JSONDecoder(); decoder.dateDecodingStrategy = .iso8601
        return try decoder.decode(EffectiveClientPolicy.self, from: Data(contentsOf: url))
    }
    private let scope = OfflineScope(server: "https://velvet.example", environment: "production", account: "actor-a")
    private let key = OfflineCacheKey(library: "library-a", resource: "scene-a")

    func testFreshStaleIsolatedAndPolicyBoundSnapshots() async throws {
        let grant = try policy()
        let storage = CacheFixtureStorage()
        let cache = try OfflineCache(scope: scope, storage: storage)
        try await cache.put(key: key, kind: .metadata, bytes: Data([1, 2, 3]), policy: grant, now: 1000, freshForMs: 2000, retainForMs: 120000)
        let restarted = try OfflineCache(scope: scope, storage: storage)
        let fresh = try await restarted.get(key: key, kind: .metadata, policy: grant, now: 2000)
        XCTAssertEqual(fresh?.bytes, Data([1, 2, 3])); XCTAssertEqual(fresh?.stale, false)
        var shortTTL = grant; shortTTL.cacheTtlSeconds = 1
        let tightened = try await restarted.get(key: key, kind: .metadata, policy: shortTTL, now: 2000)
        XCTAssertNil(tightened)
        let tightenedStale = try await restarted.get(key: key, kind: .metadata, policy: shortTTL, now: 2000, allowStale: true)
        XCTAssertEqual(tightenedStale?.stale, true)
        let missing = try await restarted.get(key: key, kind: .metadata, policy: grant, now: 3001)
        XCTAssertNil(missing)
        let stale = try await restarted.get(key: key, kind: .metadata, policy: grant, now: 3001, allowStale: true)
        XCTAssertEqual(stale?.stale, true)
        for other in [OfflineScope(server: scope.server, environment: scope.environment, account: "actor-b"), OfflineScope(server: "https://other.example", environment: scope.environment, account: scope.account), OfflineScope(server: scope.server, environment: "demo", account: scope.account)] {
            let isolated = try OfflineCache(scope: other, storage: storage)
            var matching = grant; matching.environment = other.environment == "demo" ? .demo : .production
            let value = try await isolated.get(key: key, kind: .metadata, policy: matching, now: 2000)
            XCTAssertNil(value)
        }
        try await cache.put(key: key, kind: .artwork, bytes: Data([9]), policy: grant, now: 1100, freshForMs: 2000, retainForMs: 120000)
        var restricted = grant; restricted.revision = 2; restricted.rules.imagesAllowed = false
        let denied = try await cache.get(key: key, kind: .artwork, policy: restricted, now: 1200)
        XCTAssertNil(denied)
        let regranted = try await cache.get(key: key, kind: .artwork, policy: grant, now: 1300)
        XCTAssertNil(regranted)
        let metadata = try await cache.get(key: key, kind: .metadata, policy: restricted, now: 1300)
        XCTAssertEqual(metadata?.bytes, Data([1, 2, 3]))
        let expired = try await cache.get(key: key, kind: .metadata, policy: grant, now: 60001, allowStale: true)
        XCTAssertNil(expired)
        var renewed = grant; renewed.expiresAt = Date(timeIntervalSince1970: 120)
        let removed = try await cache.get(key: key, kind: .metadata, policy: renewed, now: 60002, allowStale: true)
        XCTAssertNil(removed)
    }

    func testGalleryCacheScopeAndDurableRetirement() async throws {
        let policy = try policy(), storage = CacheFixtureStorage()
        let cache = try OfflineCache(scope: scope, storage: storage)
        let other = OfflineCacheKey(library: "library-b", resource: key.resource)
        for target in [key, other] { try await cache.put(key: target, kind: .galleryArtwork, bytes: Data([1]), policy: policy, now: 1000, freshForMs: 2000, retainForMs: 10000) }
        var restricted = policy; restricted.rules.galleriesAllowed = false
        let denied = try await cache.get(key: key, kind: .galleryArtwork, policy: restricted, now: 1001); XCTAssertNil(denied)
        let kept = try await cache.get(key: other, kind: .galleryArtwork, policy: policy, now: 1002); XCTAssertEqual(kept?.bytes, Data([1]))
        do {
            try await cache.put(key: key, kind: .metadata, bytes: Data([2]), policy: policy, now: 1003, freshForMs: 2000, retainForMs: 10000, isCurrent: { false })
            XCTFail("Obsolete policy published bytes")
        } catch { XCTAssertEqual(error as? OfflineCacheError, .denied) }
        let otherOwner = try OfflineCache(scope: scope, storage: storage)
        try await cache.close()
        do { _ = try await otherOwner.usage(); XCTFail("Another owner reopened a retired cache") }
        catch { XCTAssertEqual(error as? OfflineCacheError, .closed) }
    }

    #if canImport(CryptoKit)
    func testProtectedFileRestartEvictionAndRetirement() async throws {
        let directory = FileManager.default.temporaryDirectory.appendingPathComponent("velvet-sdk-cache-\(UUID())")
        defer { try? FileManager.default.removeItem(at: directory) }
        let grant = try policy()
        let cache = try OfflineCache(scope: scope, storage: FileOfflineCacheStorage(root: directory), maximumBytes: 5, maximumEntries: 2)
        for (id, bytes, now) in [("a", Data([1, 2]), Int64(1000)), ("b", Data([3, 4]), Int64(1001))] {
            try await cache.put(key: OfflineCacheKey(library: key.library, resource: id), kind: .metadata, bytes: bytes, policy: grant, now: now, freshForMs: 2000, retainForMs: 10000)
        }
        _ = try await cache.get(key: OfflineCacheKey(library: key.library, resource: "a"), kind: .metadata, policy: grant, now: 1002)
        try await cache.put(key: OfflineCacheKey(library: key.library, resource: "c"), kind: .metadata, bytes: Data([5, 6]), policy: grant, now: 1003, freshForMs: 2000, retainForMs: 10000)
        let restarted = try OfflineCache(scope: scope, storage: FileOfflineCacheStorage(root: directory))
        let evicted = try await restarted.get(key: OfflineCacheKey(library: key.library, resource: "b"), kind: .metadata, policy: grant, now: 1004)
        XCTAssertNil(evicted)
        let usage = try await restarted.usage(); XCTAssertEqual(usage.bytes, 4); XCTAssertEqual(usage.entries, 2)
        try await cache.close()
        do { _ = try await restarted.usage(); XCTFail("Another owner reopened a retired cache") }
        catch { XCTAssertEqual(error as? OfflineCacheError, .closed) }
        do { _ = try await cache.get(key: key, kind: .metadata, policy: grant, now: 1005); XCTFail("Retired cache admitted a read") }
        catch { XCTAssertEqual(error as? OfflineCacheError, .closed) }
    }
    #endif
}

// Independent in-memory implementation of the public document CAS contract.
// Shared native algorithm fixtures still encode/decode through production SDKs;
// protected-file persistence has its separate owning adapter tests above.
actor OfflineFixtureDocumentStorage: OfflineDocumentStorage {
    var records: [String: OfflineRecord] = [:]
    var blobs: [String: [String: Data]] = [:]
    private func key(_ scope: String, _ collection: String) -> String { scope + "\u{0}" + collection }
    func read(scope: String, collection: String) -> OfflineRecord { records[key(scope, collection)] ?? OfflineRecord(revision: 0, data: nil) }
    func replace(scope: String, collection: String, revision: Int64, data: Data, payloads: [String: Data], livePayloads: Set<String>) throws -> Bool {
        let key = key(scope, collection)
        guard (records[key]?.revision ?? 0) == revision else { return false }
        let old = blobs[key] ?? [:]
        guard payloads.keys.allSatisfy({ old[$0] == nil }), livePayloads.allSatisfy({ old[$0] != nil || payloads[$0] != nil }) else { throw OfflineStorageError.invalid }
        blobs[key] = old.filter { livePayloads.contains($0.key) }.merging(payloads.filter { livePayloads.contains($0.key) }) { _, new in new }
        records[key] = OfflineRecord(revision: revision + 1, data: data); return true
    }
    func payload(scope: String, collection: String, id: String, maximumBytes: Int64) throws -> Data? {
        let value = blobs[key(scope, collection)]?[id]
        guard Int64(value?.count ?? 0) <= maximumBytes else { throw OfflineStorageError.capacity }; return value
    }
}
