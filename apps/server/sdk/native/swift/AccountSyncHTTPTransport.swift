import Foundation
#if canImport(FoundationNetworking)
import FoundationNetworking
#endif
#if canImport(CryptoKit)
import CryptoKit
#endif

/// Account-bound generated routing/DTOs with bounded JSON. A denial is delivered
/// from headers before optional error-body parsing, except a 409: its bounded body
/// tells `.accountMismatch` and `.cleared` (user_data_erased, with the refused category and the
/// account's generations) from any other conflict (`.invalid`). Redirects are never followed.
public final class AccountSyncHTTPTransport: @unchecked Sendable {
    private let scope: OfflineScope
    private let apiConfiguration: VelvetServerSDKAPIConfiguration
    private let configuration: URLSessionConfiguration
    private let authorize: @Sendable (URLRequest) async throws -> URLRequest
    private let answerCheck: @Sendable (HTTPURLResponse) -> Bool
    /// `answerCheck` sees each answer's status and headers before any of its body is read. Returning
    /// false refuses the answer as `.accountMismatch` (an app names an answer made for another
    /// account than the one it signed in as; Core's `Velvet-Account`), and none of its body is read.
    public init(scope: OfflineScope, apiConfiguration: VelvetServerSDKAPIConfiguration,
        configuration: URLSessionConfiguration = .ephemeral,
        authorize: @escaping @Sendable (URLRequest) async throws -> URLRequest = { $0 },
        answerCheck: @escaping @Sendable (HTTPURLResponse) -> Bool = { _ in true }) {
        self.scope = scope; self.apiConfiguration = apiConfiguration
        let copy = configuration.copy() as! URLSessionConfiguration
        copy.urlCache = nil; copy.requestCachePolicy = .reloadIgnoringLocalCacheData
        self.configuration = copy; self.authorize = authorize; self.answerCheck = answerCheck
    }
    /// `expectedAccount` (see `expectedAccount(issuer:subject:)`) names the account the read is made
    /// for. Core refuses a read for another account than the token's with 409, thrown as
    /// `.accountMismatch`. Nil sends none, as before.
    public func read(_ target: AccountSyncTarget, expectedAccount: String? = nil) async throws -> AccountSyncResult {
        if let expectedAccount, !Self.validAccount(expectedAccount) { throw AccountSyncTransportError(.invalid) }
        let body = AccountSyncRead(target: target, expectedAccount: expectedAccount)
        let builder = DefaultAPI.readAccountSyncResourceWithRequestBuilder(accountSyncRead: body, velvetAPIVersion: .v1, apiConfiguration: apiConfiguration)
        return try await send(builder, body: JSONEncoder().encode(body))
    }
    /// `expectedAccount` is sent as the mutation's `expectedAccount` (the outbox builds its
    /// mutations without one). A mutation that already names another account is invalid.
    /// `input.clearGeneration` is the generation of the target's category (the outbox sets it).
    /// `gate` (by default the one `flush` binds for this call) is checked after `authorize`
    /// resolves: it reads the journal's sidecar from storage, then decides under the task lock,
    /// immediately before the request starts. A refusal throws `.withheld` and nothing is sent.
    public func apply(_ input: AccountSyncMutation, expectedAccount: String? = nil, gate: AccountSyncSendGate? = AccountSyncSendGate.current) async throws -> AccountSyncResult {
        var input = input
        if let expectedAccount {
            guard Self.validAccount(expectedAccount), input.expectedAccount == nil || input.expectedAccount == expectedAccount else { throw AccountSyncTransportError(.invalid) }
            input.expectedAccount = expectedAccount
        }
        let builder = DefaultAPI.applyAccountSyncMutationWithRequestBuilder(accountSyncMutation: input, velvetAPIVersion: .v1, apiConfiguration: apiConfiguration)
        return try await send(builder, body: JSONEncoder().encode(input), gate: gate)
    }
    private static func validAccount(_ value: String) -> Bool {
        value.utf8.count == 64 && value.utf8.allSatisfy { (48...57).contains($0) || (97...102).contains($0) }
    }
    #if canImport(CryptoKit)
    /// The `expectedAccount` of an OIDC user's account, as Core names it: the lowercase hex SHA-256 of
    /// "oidc" NUL issuer NUL subject, taken exactly as they are (no trimming). A user device names its
    /// owner's account. It is not `EffectiveClientPolicy.accountId`. As in Core, an empty issuer or a
    /// subject of only white space (Go's `strings.TrimSpace`) names no account (nil): send nothing
    /// for it. Core reads an unpaired surrogate escape in the claims as U+FFFD; Foundation's JSON
    /// decoders reject one, so decode the claims so that it becomes U+FFFD, or send nothing.
    public static func expectedAccount(issuer: String, subject: String) -> String? {
        if issuer.isEmpty || subject.unicodeScalars.allSatisfy(goSpace) { return nil }
        return SHA256.hash(data: Data("oidc\u{0}\(issuer)\u{0}\(subject)".utf8)).map { String(format: "%02x", $0) }.joined()
    }
    #endif
    /// Go's `unicode.IsSpace`, which `strings.TrimSpace` trims.
    private static func goSpace(_ scalar: Unicode.Scalar) -> Bool {
        switch scalar.value {
        case 0x09...0x0D, 0x20, 0x85, 0xA0, 0x1680, 0x2000...0x200A, 0x2028, 0x2029, 0x202F, 0x205F, 0x3000: true
        default: false
        }
    }
    private func send(_ builder: RequestBuilder<AccountSyncResult>, body: Data, gate: AccountSyncSendGate? = nil) async throws -> AccountSyncResult {
        guard body.count <= 512 * 1024, let server = canonical(scope.server), server == canonical(apiConfiguration.basePath),
            let url = URL(string: builder.URLString) else { throw AccountSyncTransportError(.invalid) }
        var request = URLRequest(url: url); request.httpMethod = builder.method; request.httpBody = body
        builder.headers.forEach { request.setValue($0.value, forHTTPHeaderField: $0.key) }
        request = try await authorize(request)
        guard request.url == url, request.httpMethod == "POST", request.httpBody == body else { throw AccountSyncTransportError(.invalid) }
        let data = try await AccountSyncJSONTask(configuration, gate: gate, answerCheck: answerCheck).start(request)
        do { return try JSONDecoder().decode(AccountSyncResult.self, from: data) }
        catch { throw AccountSyncTransportError(.invalid) }
    }
    private func canonical(_ value: String) -> String? {
        guard var parts = URLComponents(string: value), let scheme = parts.scheme?.lowercased(), ["http", "https"].contains(scheme),
            let host = parts.host, !host.isEmpty, parts.user == nil, parts.password == nil, parts.query == nil, parts.fragment == nil else { return nil }
        parts.scheme = scheme; parts.host = host.lowercased()
        if scheme == "https" && parts.port == 443 || scheme == "http" && parts.port == 80 { parts.port = nil }
        while parts.path.hasSuffix("/") { parts.path.removeLast() }
        return parts.string
    }
}

private final class AccountSyncJSONTask: NSObject, URLSessionDataDelegate, @unchecked Sendable {
    private let lock = NSLock()
    private let configuration: URLSessionConfiguration
    private var continuation: CheckedContinuation<Data, Error>?
    private var session: URLSession?
    private var task: URLSessionDataTask?
    private var receivedHeaders = false
    /// The response is a 409 whose body names its cause.
    private var conflict = false
    private var bytes = Data()
    private var cancelled = false
    private let gate: AccountSyncSendGate?
    private let answerCheck: @Sendable (HTTPURLResponse) -> Bool
    init(_ configuration: URLSessionConfiguration, gate: AccountSyncSendGate?, answerCheck: @escaping @Sendable (HTTPURLResponse) -> Bool) {
        self.configuration = configuration; self.gate = gate; self.answerCheck = answerCheck
    }
    func start(_ request: URLRequest) async throws -> Data {
        try await withTaskCancellationHandler(operation: {
            // The send gate, after authorization: read the shared sidecar, then decide under the lock
            // immediately before the request starts.
            await gate?.prepare()
            return try await withCheckedThrowingContinuation { continuation in
                lock.lock()
                if cancelled { lock.unlock(); continuation.resume(throwing: CancellationError()); return }
                // A refusal after an earlier attempt already passed the gate is an uncertain send
                // (that request may have reached Core), never `withheld`.
                if let gate, !gate.admitsSend() { lock.unlock(); continuation.resume(throwing: AccountSyncTransportError(gate.sent ? .network : .withheld)); return }
                self.continuation = continuation
                let session = URLSession(configuration: configuration, delegate: self, delegateQueue: nil)
                self.session = session; let task = session.dataTask(with: request); self.task = task
                task.resume(); lock.unlock()
            }
        }, onCancel: { self.lock.lock(); self.cancelled = true; self.lock.unlock(); self.finish(.failure(CancellationError())) })
    }
    private func finish(_ result: Result<Data, Error>) {
        lock.lock()
        guard let continuation else { lock.unlock(); return }
        self.continuation = nil; let session = self.session; self.session = nil; task = nil
        lock.unlock(); session?.invalidateAndCancel(); continuation.resume(with: result)
    }
    func urlSession(_ session: URLSession, dataTask: URLSessionDataTask, didReceive response: URLResponse,
        completionHandler: @escaping @Sendable (URLSession.ResponseDisposition) -> Void) {
        guard let response = response as? HTTPURLResponse else { completionHandler(.cancel); finish(.failure(AccountSyncTransportError(.invalid))); return }
        // An answer the app refuses (made for another account) is refused before any of its body.
        guard answerCheck(response) else { completionHandler(.cancel); finish(.failure(AccountSyncTransportError(.accountMismatch))); return }
        if response.statusCode == 409 {
            // Its cause is in the bounded error body, read to the end (didCompleteWithError).
            guard response.expectedContentLength <= Int64(Self.conflictLimit) else { completionHandler(.cancel); finish(.failure(AccountSyncTransportError(.invalid))); return }
            lock.lock(); receivedHeaders = true; conflict = true; lock.unlock(); completionHandler(.allow); return
        }
        guard (200...299).contains(response.statusCode) else {
            let code: AccountSyncFailure = response.statusCode == 401 ? .authentication : response.statusCode == 403 ? .permission : response.statusCode == 426 ? .upgrade : response.statusCode == 429 || response.statusCode >= 500 ? .server : .invalid
            let retry = Int64(response.value(forHTTPHeaderField: "Retry-After") ?? "").map { min(max(0, $0), 86400) * 1000 } ?? 0
            completionHandler(.cancel); finish(.failure(AccountSyncTransportError(code, retryAfterMs: retry))); return
        }
        if response.expectedContentLength > 1024 * 1024 { completionHandler(.cancel); finish(.failure(AccountSyncTransportError(.invalid))); return }
        lock.lock(); receivedHeaders = true; lock.unlock(); completionHandler(.allow)
    }
    func urlSession(_ session: URLSession, dataTask: URLSessionDataTask, didReceive data: Data) {
        lock.lock()
        guard continuation != nil else { lock.unlock(); return }
        guard data.count <= (conflict ? Self.conflictLimit : 1024 * 1024) - bytes.count else { lock.unlock(); finish(.failure(AccountSyncTransportError(.invalid))); return }
        bytes.append(data); lock.unlock()
    }
    func urlSession(_ session: URLSession, task: URLSessionTask, didCompleteWithError error: Error?) {
        lock.lock(); let bytes = bytes, received = receivedHeaders, conflict = conflict; lock.unlock()
        // A 409 body that fails to arrive is a network failure: the operation is sent again rather
        // than marked invalid.
        if let error { finish(.failure(error)); return }
        guard received else { finish(.failure(AccountSyncTransportError(.network))); return }
        if conflict { finish(.failure(Self.conflictCause(bytes))); return }
        finish(.success(bytes))
    }
    private static let conflictLimit = 64 * 1024
    private struct ErrorBody: Decodable {
        struct Detail: Decodable { let code: String; let details: Details? }
        struct Details: Decodable { let category: String?; let clearGenerations: [String: Int64]? }
        let error: Detail
    }
    /// account_mismatch is Core's expectedAccount guard (nothing was read or written);
    /// user_data_erased refused a write made against another clear generation and names its
    /// category and the account's generations (malformed details are invalid); any other 409 is
    /// invalid.
    private static func conflictCause(_ body: Data) -> AccountSyncTransportError {
        guard let error = try? JSONDecoder().decode(ErrorBody.self, from: body).error else { return AccountSyncTransportError(.invalid) }
        switch error.code {
        case "account_mismatch": return AccountSyncTransportError(.accountMismatch)
        case "user_data_erased":
            guard let category = error.details?.category.flatMap(AccountSyncCategory.init(rawValue:)), let map = error.details?.clearGenerations,
                  let generations = AccountSyncClearGenerations.categories(map) else { return AccountSyncTransportError(.invalid) }
            return AccountSyncTransportError(cleared: AccountSyncCleared(category: category, generations: generations))
        default: return AccountSyncTransportError(.invalid)
        }
    }
    func urlSession(_ session: URLSession, task: URLSessionTask, willPerformHTTPRedirection response: HTTPURLResponse, newRequest request: URLRequest,
        completionHandler: @escaping @Sendable (URLRequest?) -> Void) { completionHandler(nil) }
}
