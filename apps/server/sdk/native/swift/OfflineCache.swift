import Foundation

/// Supplied by the authenticated session. The account key must never contain a credential.
public struct OfflineScope: Codable, Sendable, Equatable {
    public var server: String
    public var environment: String
    public var account: String
    public init(server: String, environment: String, account: String) { self.server = server; self.environment = environment; self.account = account }
}
/// The server account one offline session belongs to: `EffectiveClientPolicy.accountId`,
/// the same value as the offline authorization context's `subject` and a playback grant's
/// `sub` (64 lowercase hex). Only an authenticated source binds it: the account id the app
/// passes to `OfflineAccountSession`, or the offline context pinned through the authenticated
/// connection. A policy never binds it; a policy only matches it. The session keeps the binding
/// in its own storage document and restores it before any store is used.
///
/// A session's pin is strict: while unbound it refuses every policy, so nothing account-scoped
/// runs until an authenticated identity is supplied. A pin made with `init()` (a store used on
/// its own) is lenient: unbound, it accepts policies as before.
public final class OfflineAccountPin: @unchecked Sendable {
    private let lock = NSLock()
    private var bound: String?
    private var durable = false
    let strict: Bool
    /// Keeps a new binding durable; set by the session.
    var persist: (@Sendable (String) async throws -> Void)?
    public init() { strict = false }
    init(strict: Bool) { self.strict = strict }
    public var accountId: String? { lock.lock(); defer { lock.unlock() }; return bound }
    static func valid(_ value: String) -> Bool { value.utf8.count == 64 && value.utf8.allSatisfy { (48...57).contains($0) || (97...102).contains($0) } }
    /// Binds `id` (from an authenticated source) when nothing is bound. True when `id` is the bound account.
    func bind(_ id: String) -> Bool {
        guard Self.valid(id) else { return false }
        lock.lock(); defer { lock.unlock() }
        if bound == nil { bound = id }
        return bound == id
    }
    /// Binds like `bind` and makes the binding durable before returning; a binding whose
    /// earlier write failed is written again.
    func bindDurably(_ id: String) async throws -> Bool {
        guard bind(id) else { return false }
        try await ensureDurable()
        return true
    }
    /// Writes the binding if it is bound but not yet durably stored. Retried by every
    /// `bindDurably` and `enforcePolicy` until a write succeeds.
    func ensureDurable() async throws {
        let pending: (String, @Sendable (String) async throws -> Void)? = {
            lock.lock(); defer { lock.unlock() }
            guard let bound, !durable, let persist else { return nil }
            return (bound, persist)
        }()
        guard let (id, persist) = pending else { return }
        try await persist(id)
        markDurable()
    }
    func markDurable() { lock.lock(); defer { lock.unlock() }; durable = true }
    /// Whether `policy` may speak for this account. Never binds.
    func admits(_ policy: EffectiveClientPolicy) -> Bool {
        lock.lock(); defer { lock.unlock() }
        guard let bound else { return !strict && (policy.accountId.map(Self.valid) ?? true) }
        return policy.accountId == bound
    }
}
/// The session's durable account binding: one small document in the session's storage scope,
/// independent of downloads, so a storage denial that drops the pinned context keeps it.
struct OfflineAccountBinding: Sendable {
    private struct Record: Codable { var version = 1; let accountId: String }
    let storage: any OfflineDocumentStorage
    let name: String
    init(scope: OfflineScope, storage: any OfflineDocumentStorage) throws {
        guard var parts = URLComponents(string: scope.server), let scheme = parts.scheme?.lowercased(), ["http", "https"].contains(scheme),
              let host = parts.host, !host.isEmpty, parts.user == nil, parts.password == nil, parts.query == nil, parts.fragment == nil,
              !scope.account.isEmpty, scope.account.utf16.count <= 2048, ["production", "demo"].contains(scope.environment) else { throw OfflineStorageError.invalid }
        parts.scheme = scheme; parts.host = host.lowercased()
        if scheme == "https" && parts.port == 443 || scheme == "http" && parts.port == 80 { parts.port = nil }
        while parts.path.hasSuffix("/") { parts.path.removeLast() }
        guard let server = parts.string else { throw OfflineStorageError.invalid }
        name = String(decoding: try JSONEncoder().encode([server, scope.environment, scope.account]), as: UTF8.self)
        self.storage = storage
    }
    func read() async throws -> String? {
        guard let data = try await storage.read(scope: name, collection: "account").data else { return nil }
        guard let record = try? JSONDecoder().decode(Record.self, from: data), record.version == 1, OfflineAccountPin.valid(record.accountId) else { throw OfflineStorageError.corrupt }
        return record.accountId
    }
    /// Writes the binding; a different stored account is an error, never overwritten.
    func write(_ accountId: String) async throws {
        for _ in 0..<8 {
            let current = try await storage.read(scope: name, collection: "account")
            if let data = current.data {
                guard let record = try? JSONDecoder().decode(Record.self, from: data), OfflineAccountPin.valid(record.accountId) else { throw OfflineStorageError.corrupt }
                guard record.accountId == accountId else { throw OfflineStorageError.denied }
                return
            }
            if try await storage.replace(scope: name, collection: "account", revision: current.revision, data: JSONEncoder().encode(Record(accountId: accountId)), payloads: [:], livePayloads: []) { return }
        }
        throw OfflineStorageError.corrupt
    }
}
public struct OfflineCacheKey: Sendable {
    public var library: String
    public var resource: String
    public var variant: String
    public init(library: String, resource: String, variant: String = "") { self.library = library; self.resource = resource; self.variant = variant }
}
public enum OfflineCacheKind: String, Codable, Sendable { case metadata, artwork; case galleryMetadata = "gallery_metadata", galleryArtwork = "gallery_artwork" }
public struct OfflineCacheEntry: Codable, Sendable {
    public var key: String
    public var kind: OfflineCacheKind
    public var payload: String
    public var size: Int64
    public var storedAt: Int64
    public var freshUntil: Int64
    public var retainUntil: Int64
    public var accessedAt: Int64
}
public struct OfflineCacheDocument: Codable, Sendable {
    public var version: Int
    public var scope: OfflineScope
    public var entries: [OfflineCacheEntry]
    public var retired: Bool?
    public init(version: Int, scope: OfflineScope, entries: [OfflineCacheEntry], retired: Bool = false) { self.version = version; self.scope = scope; self.entries = entries; self.retired = retired }
}
public struct OfflineCacheSnapshot: Codable, Sendable {
    public var revision: Int64
    public var document: OfflineCacheDocument?
    public init(revision: Int64, document: OfflineCacheDocument?) { self.revision = revision; self.document = document }
}
public protocol OfflineCacheStorage: Sendable {
    func read(scope: String) async throws -> OfflineCacheSnapshot
    func replace(scope: String, revision: Int64, document: OfflineCacheDocument, payloads: [String: Data]) async throws -> Bool
    func payload(scope: String, id: String) async throws -> Data?
}
public enum OfflineCacheError: Error, Sendable { case invalid, denied, closed, capacity, contention, corrupt }
public struct OfflineCacheRead: Sendable { public let bytes: Data; public let stale: Bool; public let storedAt: Int64 }
public struct OfflineCacheUsage: Sendable { public let bytes: Int64; public let entries: Int }

/// Cache projection over shared account-scoped document/blob storage.
public actor OfflineDocumentCacheStorage: OfflineCacheStorage {
    private let storage: any OfflineDocumentStorage
    public init(storage: any OfflineDocumentStorage) { self.storage = storage }
    public func read(scope: String) async throws -> OfflineCacheSnapshot {
        let value = try await storage.read(scope: scope, collection: "cache")
        let document: OfflineCacheDocument?
        do { document = try value.data.map { try JSONDecoder().decode(OfflineCacheDocument.self, from: $0) } }
        catch { throw OfflineCacheError.corrupt }
        return OfflineCacheSnapshot(revision: value.revision, document: document)
    }
    public func replace(scope: String, revision: Int64, document: OfflineCacheDocument, payloads: [String: Data]) async throws -> Bool {
        try await storage.replace(scope: scope, collection: "cache", revision: revision, data: JSONEncoder().encode(document), payloads: payloads, livePayloads: Set(document.entries.map(\.payload)))
    }
    public func payload(scope: String, id: String) async throws -> Data? { try await storage.payload(scope: scope, collection: "cache", id: id, maximumBytes: 1_073_741_824) }
}
#if canImport(CryptoKit)
public actor FileOfflineCacheStorage: OfflineCacheStorage {
    private let storage: OfflineDocumentCacheStorage
    public init(root: URL, maximumDocumentBytes: Int = 32 * 1024 * 1024) { storage = OfflineDocumentCacheStorage(storage: FileOfflineStorage(root: root, maximumDocumentBytes: maximumDocumentBytes)) }
    public func read(scope: String) async throws -> OfflineCacheSnapshot { try await storage.read(scope: scope) }
    public func replace(scope: String, revision: Int64, document: OfflineCacheDocument, payloads: [String: Data]) async throws -> Bool {
        try await storage.replace(scope: scope, revision: revision, document: document, payloads: payloads)
    }
    public func payload(scope: String, id: String) async throws -> Data? { try await storage.payload(scope: scope, id: id) }
}
#endif

/// Cached policies never become authorization. Each operation requires the current policy.
public actor OfflineCache {
    private let scope: OfflineScope
    private let name: String
    private let storage: any OfflineCacheStorage
    private let maximumBytes: Int64
    private let maximumEntries: Int
    private let account: OfflineAccountPin?
    private var retired = false
    /// `account` is the session's account pin; a policy for another account allows nothing.
    public init(scope: OfflineScope, storage: any OfflineCacheStorage, maximumBytes: Int64 = 64 * 1024 * 1024, maximumEntries: Int = 2000,
        account: OfflineAccountPin? = nil) throws {
        guard var parts = URLComponents(string: scope.server), let scheme = parts.scheme?.lowercased(), ["https", "http"].contains(scheme),
              let host = parts.host, !host.isEmpty, parts.user == nil, parts.password == nil, parts.query == nil, parts.fragment == nil,
              ["production", "demo"].contains(scope.environment), !scope.account.isEmpty, scope.account.utf16.count <= 2048,
              maximumBytes > 0, maximumBytes <= 1_073_741_824, maximumEntries > 0, maximumEntries <= 100_000 else { throw OfflineCacheError.invalid }
        parts.scheme = scheme; parts.host = host.lowercased()
        if (scheme == "https" && parts.port == 443) || (scheme == "http" && parts.port == 80) { parts.port = nil }
        while parts.path.hasSuffix("/") { parts.path.removeLast() }
        guard let server = parts.string else { throw OfflineCacheError.invalid }
        self.scope = OfflineScope(server: server, environment: scope.environment, account: scope.account)
        name = String(decoding: try JSONEncoder().encode([server, scope.environment, scope.account]), as: UTF8.self)
        self.storage = storage; self.maximumBytes = maximumBytes; self.maximumEntries = maximumEntries; self.account = account
    }
    private func open() throws { if retired { throw OfflineCacheError.closed } }
    private func key(_ key: OfflineCacheKey, _ kind: OfflineCacheKind) throws -> String {
        guard !key.library.isEmpty, !key.resource.isEmpty, [key.library, key.resource, key.variant].allSatisfy({ $0.utf16.count <= 2048 }) else { throw OfflineCacheError.invalid }
        return String(decoding: try JSONEncoder().encode([key.library, key.resource, key.variant, kind.rawValue]), as: UTF8.self)
    }
    private func allowed(_ policy: EffectiveClientPolicy, _ kind: OfflineCacheKind, _ now: Int64) -> Bool {
        (account?.admits(policy) ?? true) && policy.environment.rawValue == scope.environment && policy.revision >= 0 && (1...300).contains(policy.cacheTtlSeconds) &&
        policy.expiresAt.timeIntervalSince1970 * 1000 > Double(now) && policy.rules.offlineStorageAllowed && (![.artwork, .galleryArtwork].contains(kind) || policy.rules.imagesAllowed) &&
        (![.galleryMetadata, .galleryArtwork].contains(kind) || policy.rules.galleriesAllowed)
    }
    private func library(_ entry: OfflineCacheEntry) -> String? {
        guard let parts = try? JSONDecoder().decode([String].self, from: Data(entry.key.utf8)), parts.count == 4,
              parts.allSatisfy({ $0.utf16.count <= 2048 }), !parts[0].isEmpty, !parts[1].isEmpty, parts[3] == entry.kind.rawValue else { return nil }
        return parts[0]
    }
    private func prune(_ entries: inout [OfflineCacheEntry], _ policy: EffectiveClientPolicy, _ now: Int64, _ library: String) {
        entries.removeAll { $0.retainUntil <= now || self.library($0) == library && !allowed(policy, $0.kind, now) }
    }
    private func mutate<T: Sendable>(clearing: Bool = false, payloads: [String: Data] = [:], isCurrent: @Sendable () -> Bool = {true}, retiring: Bool = false, _ operation: (inout [OfflineCacheEntry]) throws -> T) async throws -> T {
        for _ in 0..<16 {
            if !clearing { try open() }
            guard isCurrent() else { throw OfflineCacheError.denied }
            let snapshot = try await storage.read(scope: name)
            if !clearing { try open() }
            guard isCurrent() else { throw OfflineCacheError.denied }
            let document = (clearing ? nil : snapshot.document) ?? OfflineCacheDocument(version: 1, scope: scope, entries: [])
            guard snapshot.revision >= 0, document.version == 1, document.scope == scope, document.entries.count <= 100_000,
                  document.entries.allSatisfy({ library($0) != nil && $0.size > 0 && $0.size <= 1_073_741_824 && UUID(uuidString: $0.payload) != nil && $0.storedAt >= 0 && $0.freshUntil >= $0.storedAt && $0.retainUntil >= $0.freshUntil && $0.accessedAt >= 0 }) else { throw OfflineCacheError.corrupt }
            if document.retired == true && !clearing { throw OfflineCacheError.closed }
            var entries = document.entries
            let result = try operation(&entries)
            if try await storage.replace(scope: name, revision: snapshot.revision, document: OfflineCacheDocument(version: 1, scope: scope, entries: entries, retired: retiring), payloads: payloads) {
                if !clearing { try open() }
                guard isCurrent() else { throw OfflineCacheError.denied }
                return result
            }
        }
        throw OfflineCacheError.contention
    }
    public func put(key: OfflineCacheKey, kind: OfflineCacheKind, bytes: Data, policy: EffectiveClientPolicy, now: Int64, freshForMs: Int64, retainForMs: Int64, isCurrent: @Sendable () -> Bool = {true}) async throws {
        try open()
        let id = try self.key(key, kind)
        guard !bytes.isEmpty, bytes.count <= maximumBytes else { throw OfflineCacheError.capacity }
        guard now >= 0, freshForMs >= 0, retainForMs >= freshForMs, retainForMs <= 30 * 86_400_000, now <= Int64.max - retainForMs else { throw OfflineCacheError.invalid }
        guard allowed(policy, kind, now) else {
            try await mutate { prune(&$0, policy, now, key.library) }
            throw OfflineCacheError.denied
        }
        let payload = UUID().uuidString.lowercased()
        try await mutate(payloads: [payload: bytes], isCurrent: isCurrent) { entries in
            prune(&entries, policy, now, key.library)
            entries.removeAll { $0.key == id }
            entries.append(OfflineCacheEntry(key: id, kind: kind, payload: payload, size: Int64(bytes.count), storedAt: now, freshUntil: now + min(freshForMs, policy.cacheTtlSeconds * 1000), retainUntil: now + retainForMs, accessedAt: now))
            while entries.count > maximumEntries || entries.reduce(Int64(0), { $0 + $1.size }) > maximumBytes {
                guard let victim = entries.indices.filter({ entries[$0].key != id }).min(by: {
                    entries[$0].accessedAt == entries[$1].accessedAt ? entries[$0].key < entries[$1].key : entries[$0].accessedAt < entries[$1].accessedAt
                }) else { throw OfflineCacheError.capacity }
                entries.remove(at: victim)
            }
        }
    }
    public func get(key: OfflineCacheKey, kind: OfflineCacheKind, policy: EffectiveClientPolicy, now: Int64, allowStale: Bool = false, isCurrent: @Sendable () -> Bool = {true}) async throws -> OfflineCacheRead? {
        try open(); guard now >= 0 else { throw OfflineCacheError.invalid }
        let id = try self.key(key, kind)
        let selected: OfflineCacheEntry? = try await mutate(isCurrent: isCurrent) { entries in
            prune(&entries, policy, now, key.library)
            guard let index = entries.firstIndex(where: { $0.key == id }) else { return nil }
            let stale = now >= entries[index].freshUntil || now - entries[index].storedAt >= policy.cacheTtlSeconds * 1000
            guard !stale || allowStale else { return nil }
            entries[index].accessedAt = max(entries[index].accessedAt, now)
            return entries[index]
        }
        guard let selected else { return nil }
        let bytes = try await storage.payload(scope: name, id: selected.payload)
        try open()
        guard let bytes, bytes.count == selected.size else { return nil }
        let live = try await mutate(isCurrent: isCurrent) { entries in
            prune(&entries, policy, now, key.library)
            return entries.contains { $0.key == id && $0.payload == selected.payload }
        }
        guard live else { return nil }
        return OfflineCacheRead(bytes: bytes, stale: now >= selected.freshUntil || now - selected.storedAt >= policy.cacheTtlSeconds * 1000, storedAt: selected.storedAt)
    }
    /// Removes every entry the current policy no longer allows: entries past retention,
    /// and entries whose library has no policy, an expired one, or one that disallows
    /// offline storage or the entry's kind. `policy` is called with each entry's library.
    public func purge(policy: @Sendable (String) -> EffectiveClientPolicy?, now: Int64) async throws {
        try open(); guard now >= 0 else { throw OfflineCacheError.invalid }
        try await mutate { entries in
            entries.removeAll { entry in
                guard entry.retainUntil > now, let library = library(entry), let current = policy(library) else { return true }
                return !allowed(current, entry.kind, now)
            }
        }
    }
    /// Drops one entry, for example a list projection a sync acknowledgement made stale.
    public func remove(key: OfflineCacheKey, kind: OfflineCacheKind) async throws {
        try open(); let id = try self.key(key, kind)
        try await mutate { $0.removeAll { $0.key == id } }
    }
    public func usage() async throws -> OfflineCacheUsage { try await mutate { OfflineCacheUsage(bytes: $0.reduce(0) { $0 + $1.size }, entries: $0.count) } }
    public func clear() async throws { try await mutate { $0.removeAll() } }
    func retire() { retired = true }
    public func close() async throws { retire(); try await mutate(clearing: true, retiring: true) { $0.removeAll() } }
}
