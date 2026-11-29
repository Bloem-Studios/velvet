import Foundation
#if canImport(CryptoKit)
import CryptoKit
import Darwin
#endif

public struct OfflineRecord: Sendable {
    public let revision: Int64
    public let data: Data?
    public init(revision: Int64, data: Data?) { self.revision = revision; self.data = data }
}
/// Small revisioned documents and separate immutable payloads. Publication and
/// removal must share a transaction, including across foreground/background owners.
public protocol OfflineDocumentStorage: Sendable {
    func read(scope: String, collection: String) async throws -> OfflineRecord
    func replace(scope: String, collection: String, revision: Int64, data: Data, payloads: [String: Data], livePayloads: Set<String>) async throws -> Bool
    func payload(scope: String, collection: String, id: String, maximumBytes: Int64) async throws -> Data?
    /// Identifies the stored data, so one download manager owns it per scope in a process. By
    /// default each storage object is its own namespace; file storage uses its directory's real path.
    var offlineNamespace: String { get }
}
public extension OfflineDocumentStorage {
    var offlineNamespace: String { "instance:\(ObjectIdentifier(self as AnyObject))" }
}
public enum OfflineStorageError: Error, Sendable { case invalid, capacity, corrupt, denied }

#if canImport(CryptoKit)
/// Store inside the app's private container. Protected data must be available for
/// reads/writes; platform background workers defer import while the device is locked.
public actor FileOfflineStorage: OfflineDocumentStorage {
    private struct Record: Codable { let revision: Int64; let data: Data?; let livePayloads: Set<String> }
    private let root: URL
    private let maximumDocumentBytes: Int
    public init(root: URL, maximumDocumentBytes: Int = 16 * 1024 * 1024) { self.root = root; self.maximumDocumentBytes = maximumDocumentBytes }
    /// The directory's real path: symlinks, `/private` aliases and case spellings on a
    /// case-insensitive volume fold to one namespace.
    public nonisolated var offlineNamespace: String { "file:" + Self.realPath(root) }
    /// Creates the directory (as the first storage call would), then resolves the deepest
    /// existing ancestor through the file system and appends whatever is still missing.
    static func realPath(_ url: URL) -> String {
        try? FileManager.default.createDirectory(at: url, withIntermediateDirectories: true, attributes: [.posixPermissions: 0o700])
        var existing = url.standardizedFileURL, missing: [String] = []
        while !FileManager.default.fileExists(atPath: existing.path), existing.path != "/" {
            missing.insert(existing.lastPathComponent, at: 0); existing.deleteLastPathComponent()
        }
        var base = existing.path
        let descriptor = Darwin.open(existing.path, O_RDONLY)
        if descriptor >= 0 {
            var buffer = [CChar](repeating: 0, count: Int(MAXPATHLEN))
            // F_GETPATH reports the stored spelling, so case aliases fold too; realpath does not.
            if fcntl(descriptor, F_GETPATH, &buffer) != -1 { base = String(decoding: buffer.prefix { $0 != 0 }.map { UInt8(bitPattern: $0) }, as: UTF8.self) }
            else if let resolved = realpath(existing.path, nil) { base = String(cString: resolved); free(resolved) }
            _ = Darwin.close(descriptor)
        } else if let resolved = realpath(existing.path, nil) { base = String(cString: resolved); free(resolved) }
        return missing.reduce(URL(fileURLWithPath: base)) { $0.appendingPathComponent($1) }.path
    }
    private func locked<T>(_ scope: String, _ collection: String, _ action: (URL) throws -> T) throws -> T {
        guard scope.utf8.count <= 8192, collection.range(of: "^[a-z][a-z0-9-]{0,31}$", options: .regularExpression) != nil else { throw OfflineStorageError.invalid }
        try FileManager.default.createDirectory(at: root, withIntermediateDirectories: true, attributes: [.posixPermissions: 0o700])
        let input = try JSONEncoder().encode([scope, collection])
        let name = SHA256.hash(data: input).map { String(format: "%02x", $0) }.joined()
        let fd = Darwin.open(root.appendingPathComponent(name + ".lock").path, O_CREAT | O_RDWR, 0o600)
        guard fd >= 0 else { throw OfflineStorageError.denied }
        defer { Darwin.close(fd) }
        guard flock(fd, LOCK_EX) == 0 else { throw OfflineStorageError.denied }
        defer { _ = flock(fd, LOCK_UN) }
        return try action(root.appendingPathComponent(name + ".json"))
    }
    private func load(_ url: URL) throws -> Record {
        guard FileManager.default.fileExists(atPath: url.path) else { return Record(revision: 0, data: nil, livePayloads: []) }
        guard (try url.resourceValues(forKeys: [.fileSizeKey]).fileSize ?? Int.max) <= maximumDocumentBytes * 2 + 8 * 1024 * 1024 else { throw OfflineStorageError.capacity }
        let record: Record
        do { record = try JSONDecoder().decode(Record.self, from: Data(contentsOf: url)) } catch { throw OfflineStorageError.corrupt }
        guard record.revision >= 0, (record.data?.count ?? 0) <= maximumDocumentBytes, record.livePayloads.count <= 100_000 else { throw OfflineStorageError.corrupt }
        return record
    }
    /// Every write requests Complete Protection. Some macOS hosts refuse the
    /// class depending on keybag and sandbox state (EPERM, NSCocoaErrorDomain
    /// 513), which made writes fail intermittently. Only there, and only for
    /// that refusal, the write is retried without the class; the file still
    /// gets the 0600 permissions below.
    private func atomic(_ bytes: Data, to url: URL) throws {
        do {
            try bytes.write(to: url, options: [.atomic, .completeFileProtection])
        } catch {
            #if os(macOS)
            let refusal = error as NSError
            guard refusal.domain == NSCocoaErrorDomain, refusal.code == NSFileWriteNoPermissionError else { throw error }
            try bytes.write(to: url, options: [.atomic])
            #else
            throw error
            #endif
        }
        try FileManager.default.setAttributes([.posixPermissions: 0o600], ofItemAtPath: url.path)
    }
    public func read(scope: String, collection: String) throws -> OfflineRecord {
        try locked(scope, collection) { url in let record = try load(url); return OfflineRecord(revision: record.revision, data: record.data) }
    }
    public func replace(scope: String, collection: String, revision: Int64, data: Data, payloads: [String: Data], livePayloads: Set<String>) throws -> Bool {
        try locked(scope, collection) { url in
            let old = try load(url)
            guard old.revision == revision else { return false }
            guard revision < Int64.max, data.count <= maximumDocumentBytes, livePayloads.count <= 100_000,
                  livePayloads.union(payloads.keys).allSatisfy({ UUID(uuidString: $0) != nil }),
                  livePayloads.allSatisfy({ old.livePayloads.contains($0) || payloads[$0] != nil }),
                  payloads.keys.allSatisfy({ !old.livePayloads.contains($0) }) else { throw OfflineStorageError.invalid }
            let directory = url.deletingPathExtension().appendingPathExtension("payloads")
            try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true, attributes: [.posixPermissions: 0o700])
            for (id, bytes) in payloads where livePayloads.contains(id) {
                guard bytes.count <= 1_073_741_824 else { throw OfflineStorageError.capacity }
                try atomic(bytes, to: directory.appendingPathComponent(id))
            }
            try atomic(JSONEncoder().encode(Record(revision: revision + 1, data: data, livePayloads: livePayloads)), to: url)
            for blob in try FileManager.default.contentsOfDirectory(at: directory, includingPropertiesForKeys: nil) where !livePayloads.contains(blob.lastPathComponent) { try? FileManager.default.removeItem(at: blob) }
            return true
        }
    }
    public func payload(scope: String, collection: String, id: String, maximumBytes: Int64) throws -> Data? {
        guard UUID(uuidString: id) != nil, maximumBytes >= 0 else { throw OfflineStorageError.invalid }
        return try locked(scope, collection) { url in
            let blob = url.deletingPathExtension().appendingPathExtension("payloads").appendingPathComponent(id)
            guard FileManager.default.fileExists(atPath: blob.path) else { return nil }
            guard (try blob.resourceValues(forKeys: [.fileSizeKey]).fileSize ?? Int.max) <= maximumBytes else { throw OfflineStorageError.capacity }
            return try Data(contentsOf: blob)
        }
    }
}
#endif
