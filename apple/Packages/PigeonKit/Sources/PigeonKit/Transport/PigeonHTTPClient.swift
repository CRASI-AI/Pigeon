import Foundation

public enum PigeonClientError: Error, Equatable, Sendable, LocalizedError {
    case invalidConfiguration(String)
    case invalidURL
    case transport(String)
    case invalidResponse
    case decoding(String)
    case unauthorized(code: String?, message: String?)
    case http(status: Int, code: String?, message: String?)
    case commandFailed(code: String, message: String, retryable: Bool)
    case offline
    /// The pairing this request was issued for is no longer current. Callers
    /// must silently discard the result: it belongs to an old server or an old
    /// bearer token and must never touch the new pairing's state.
    case pairingEpochChanged

    public var isUnauthorized: Bool {
        if case .unauthorized = self { return true }
        return false
    }

    public var isPairingEpochChanged: Bool {
        if case .pairingEpochChanged = self { return true }
        return false
    }

    public var isTransport: Bool {
        switch self {
        case .transport, .offline: return true
        default: return false
        }
    }

    public var errorDescription: String? {
        switch self {
        case .invalidConfiguration(let message): return message
        case .invalidURL: return "服务端地址无效"
        case .transport(let message): return "网络不可达：\(message)"
        case .invalidResponse: return "服务端响应无效"
        case .decoding(let message): return "响应解析失败：\(message)"
        case .unauthorized(let code, let message):
            return "设备未授权（\(code ?? "UNAUTHENTICATED")）\(message.map { detail in "：\(detail)" } ?? "")"
        case .http(let status, let code, let message):
            return "服务端错误 \(status) \(code ?? "") \(message ?? "")".trimmingCharacters(in: .whitespaces)
        case .commandFailed(let code, let message, _):
            return "\(code)：\(message)"
        case .offline:
            return "当前离线"
        case .pairingEpochChanged:
            return "配对已变更，旧请求已丢弃"
        }
    }
}

/// The tiny HTTP surface PigeonStore needs. Production is PigeonHTTPClient;
/// tests inject fakes without real sockets.
public protocol PigeonHTTPTransport: AnyObject {
    var baseURL: URL? { get set }
    var bearerToken: String? { get set }

    /// Advance the client-side pairing identity. Transports that do not model
    /// pairing epochs inherit a no-op.
    func setPairingEpoch(_ epoch: UInt64)
    func resetConnections()
    func snapshot() async throws -> PigeonSnapshot
    func events(after: Int64, limit: Int) async throws -> EventsBatch
    func messages(missionID: String, limit: Int) async throws -> MessageList
    func artifactPreview(artifactID: String, maxBytes: Int?) async throws -> ArtifactPreview
    func fetchWorkspaceFile(
        missionID: String, path: String, startLine: Int?, endLine: Int?
    ) async throws -> WorkspaceFilePreview
    func quotas() async throws -> QuotaList
    func telemetry() async throws -> TelemetryList
    func telemetry(workspaceKey: String?) async throws -> TelemetryList
    func missionTelemetry(missionID: String) async throws -> MissionTelemetryList
    func workspaceSessions(workspaceKey: String) async throws -> WorkspaceSessionList
    func fetchSessionHistory(missionID: String, slot: String, limit: Int) async throws -> SessionHistoryList
    func fetchDiscoveredProjects() async throws -> DiscoveredProjectList
    func fetchEngineCatalog(refresh: Bool) async throws -> EngineCatalog
    func uploadMissionAttachment(missionID: String, mediaType: String, data: Data) async throws -> UploadedAttachment
    func fetchRawArtifactData(artifactID: String) async throws -> Data
    func command(_ command: DeviceCommand) async throws -> CommandResponse
    func stop(reason: String, msgID: String) async throws -> StopResponse
    func pairComplete(code: String, name: String, platform: String) async throws -> PairCompleteResponse
    func updateAPNSToken(_ token: String) async throws
    func syncMissionExternal(missionID: String) async throws -> Int
}

public extension PigeonHTTPTransport {
    func setPairingEpoch(_ epoch: UInt64) {}

    func resetConnections() {}

    /// Test transports that do not model local telemetry inherit an empty
    /// list. Production `PigeonHTTPClient` overrides this with the real
    /// authenticated `GET /v0/telemetry` request.
    func telemetry() async throws -> TelemetryList {
        TelemetryList.empty
    }

    /// Test transports that only model the global endpoint inherit a scoped
    /// read by falling back to their global implementation. Production
    /// PigeonHTTPClient overrides this with `?workspace_key=...`.
    func telemetry(workspaceKey: String?) async throws -> TelemetryList {
        if let workspaceKey, !workspaceKey.isEmpty {
            let list = try await telemetry()
            return TelemetryList(
                v: list.v, generatedAt: list.generatedAt, telemetry: list.telemetry,
                scope: list.scope ?? "global", workspaceKey: workspaceKey,
                fallbackReason: list.fallbackReason ?? "transport_fallback"
            )
        }
        return try await telemetry()
    }

    /// Test transports that do not model per-mission session telemetry inherit
    /// an honest empty list instead of failing unrelated UI flows.
    func missionTelemetry(missionID: String) async throws -> MissionTelemetryList {
        MissionTelemetryList.empty(missionID: missionID)
    }

    /// Test transports without a discovery fixture inherit an empty session
    /// list instead of failing unrelated UI flows.
    func workspaceSessions(workspaceKey: String) async throws -> WorkspaceSessionList {
        WorkspaceSessionList(workspaceKey: workspaceKey)
    }

    /// Test transports that do not model native-session history inherit an
    /// honest empty list instead of failing unrelated UI flows.
    func fetchSessionHistory(
        missionID: String, slot: String, limit: Int
    ) async throws -> SessionHistoryList {
        SessionHistoryList.empty(missionID: missionID, slot: slot)
    }

    /// Test transports that do not model project discovery inherit an empty
    /// list instead of failing unrelated UI flows.
    func fetchDiscoveredProjects() async throws -> DiscoveredProjectList {
        DiscoveredProjectList()
    }

    /// Older test transports that do not model the catalog inherit an empty
    /// read-only catalog instead of breaking unrelated UI flows.
    func fetchEngineCatalog(refresh: Bool) async throws -> EngineCatalog {
        EngineCatalog.empty
    }

    func uploadMissionAttachment(
        missionID: String, mediaType: String, data: Data
    ) async throws -> UploadedAttachment {
        throw PigeonClientError.invalidConfiguration("image upload is not supported by this transport")
    }

    func fetchRawArtifactData(artifactID: String) async throws -> Data {
        throw PigeonClientError.invalidConfiguration("raw artifact read is not supported by this transport")
    }

    /// Test transports that do not model workspace file previews inherit an
    /// explicit error instead of silently returning empty content.
    func fetchWorkspaceFile(
        missionID: String, path: String, startLine: Int?, endLine: Int?
    ) async throws -> WorkspaceFilePreview {
        throw PigeonClientError.invalidConfiguration("workspace file preview is not supported by this transport")
    }

    /// Test transports that do not model APNs uploads inherit this default.
    /// Production `PigeonHTTPClient` overrides it with the real authenticated
    /// `POST /v0/devices/apns` request.
    func updateAPNSToken(_ token: String) async throws {
        throw PigeonClientError.invalidConfiguration("APNs token upload is not supported by this transport")
    }

    /// Test transports that do not model external-session sync inherit a
    /// no-op that reports zero newly synced turns. Production
    /// `PigeonHTTPClient` overrides it with the real authenticated
    /// `POST /v0/missions/{id}/sync-external` request.
    func syncMissionExternal(missionID: String) async throws -> Int {
        0
    }
}

/// Direct-connection HTTP client for the Pigeon sync API.
///
/// * Every request except one-time pairing carries `Authorization: Bearer ...`.
/// * URLSession is configured with an empty `connectionProxyDictionary`, no
///   cookies, no cache and no credential store (direct loopback/private
///   connection; a system HTTP proxy is never used).
/// * Non-2xx bodies are mapped to the frozen protocol Error shape; any 401 is
///   surfaced as `.unauthorized` so PigeonStore can clear the Keychain token.
public final class PigeonHTTPClient: PigeonHTTPTransport {
    private let stateLock = NSLock()
    private var _baseURL: URL?
    private var _bearerToken: String?
    private var _pairingEpoch: UInt64 = 0
    private var _readSession: URLSession
    private var _controlSession: URLSession
    private let managesReadSession: Bool
    private let managesControlSession: Bool
    private let retryDelaysNanoseconds: [UInt64]

    public var baseURL: URL? {
        get {
            stateLock.lock()
            defer { stateLock.unlock() }
            return _baseURL
        }
        set {
            stateLock.lock()
            _baseURL = newValue
            stateLock.unlock()
        }
    }

    public var bearerToken: String? {
        get {
            stateLock.lock()
            defer { stateLock.unlock() }
            return _bearerToken
        }
        set {
            stateLock.lock()
            _bearerToken = newValue
            stateLock.unlock()
        }
    }

    /// Current pairing identity. Strictly monotonic; non-increasing updates are
    /// ignored so a late caller can never rewind the transport's epoch.
    public var pairingEpoch: UInt64 {
        stateLock.lock()
        defer { stateLock.unlock() }
        return _pairingEpoch
    }

    /// Internal alias for the transport's active pairing identity.
    var activeEpoch: UInt64 { pairingEpoch }

    public init(
        baseURL: URL? = nil,
        bearerToken: String? = nil,
        session: URLSession? = nil,
        controlSession: URLSession? = nil,
        retryDelaysNanoseconds: [UInt64] = [400_000_000, 1_200_000_000]
    ) {
        self._baseURL = baseURL
        self._bearerToken = bearerToken
        self.retryDelaysNanoseconds = retryDelaysNanoseconds
        if let session {
            self._readSession = session
            self.managesReadSession = false
        } else {
            self._readSession = Self.makeSession()
            self.managesReadSession = true
        }
        if let controlSession {
            self._controlSession = controlSession
            self.managesControlSession = false
        } else if let session {
            // Callers that inject one test session source-compatibly get a
            // separate control session built from the same configuration
            // (same URLProtocol stubs) so control and read stay isolated.
            self._controlSession = URLSession(configuration: session.configuration)
            self.managesControlSession = false
        } else {
            self._controlSession = Self.makeSession()
            self.managesControlSession = true
        }
    }

    /// Rebuilds and cancels only the read session. An in-flight control
    /// command (`command`, `stop`) shares nothing with it and keeps running.
    public func resetConnections() {
        stateLock.lock()
        let previous = _readSession
        _readSession = managesReadSession
            ? Self.makeSession()
            : URLSession(configuration: previous.configuration)
        stateLock.unlock()
        previous.invalidateAndCancel()
    }

    /// A larger epoch is a new pairing. Both transport sessions are rebuilt
    /// and the old ones invalidated so every request from the previous pairing
    /// fails fast instead of leaking its budget/state into the new pairing.
    public func setPairingEpoch(_ epoch: UInt64) {
        stateLock.lock()
        guard epoch > _pairingEpoch else {
            stateLock.unlock()
            return
        }
        _pairingEpoch = epoch
        let previousRead = _readSession
        let previousControl = _controlSession
        _readSession = managesReadSession
            ? Self.makeSession()
            : URLSession(configuration: previousRead.configuration)
        _controlSession = managesControlSession
            ? Self.makeSession()
            : URLSession(configuration: previousControl.configuration)
        stateLock.unlock()
        previousRead.invalidateAndCancel()
        previousControl.invalidateAndCancel()
    }

    private static func makeSession() -> URLSession {
        let configuration = URLSessionConfiguration.ephemeral
        configuration.connectionProxyDictionary = [:]
        configuration.urlCache = nil
        configuration.requestCachePolicy = .reloadIgnoringLocalAndRemoteCacheData
        configuration.httpShouldSetCookies = false
        configuration.httpCookieStorage = nil
        configuration.urlCredentialStorage = nil
        configuration.timeoutIntervalForRequest = 15
        configuration.timeoutIntervalForResource = 30
        configuration.waitsForConnectivity = false
        return URLSession(configuration: configuration)
    }

    public func snapshot() async throws -> PigeonSnapshot {
        try await get("/v0/snapshot")
    }

    public func events(after: Int64, limit: Int = 200) async throws -> EventsBatch {
        try await get("/v0/events", query: [
            URLQueryItem(name: "after", value: String(after)),
            URLQueryItem(name: "limit", value: String(limit)),
        ])
    }

    public func messages(missionID: String, limit: Int = 100) async throws -> MessageList {
        try await get("/v0/missions/\(escape(missionID))/messages", query: [
            URLQueryItem(name: "limit", value: String(limit)),
        ])
    }

    public func artifactPreview(artifactID: String, maxBytes: Int? = nil) async throws -> ArtifactPreview {
        var query: [URLQueryItem] = []
        if let maxBytes { query.append(URLQueryItem(name: "max_bytes", value: String(maxBytes))) }
        return try await get("/v0/artifacts/\(escape(artifactID))", query: query)
    }

    public func fetchWorkspaceFile(
        missionID: String, path: String, startLine: Int? = nil, endLine: Int? = nil
    ) async throws -> WorkspaceFilePreview {
        let id = missionID.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !id.isEmpty else {
            throw PigeonClientError.invalidConfiguration("议题标识不能为空")
        }
        let trimmedPath = path.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmedPath.isEmpty else {
            throw PigeonClientError.invalidConfiguration("文件路径不能为空")
        }
        var query: [URLQueryItem] = [URLQueryItem(name: "path", value: trimmedPath)]
        if let startLine, startLine > 0 {
            query.append(URLQueryItem(name: "start_line", value: String(startLine)))
        }
        if let endLine, endLine > 0 {
            query.append(URLQueryItem(name: "end_line", value: String(endLine)))
        }
        return try await get("/v0/missions/\(escape(id))/files", query: query)
    }

    public func quotas() async throws -> QuotaList {
        try await get("/v0/quotas")
    }

    public func telemetry() async throws -> TelemetryList {
        try await get("/v0/telemetry")
    }

    public func telemetry(workspaceKey: String?) async throws -> TelemetryList {
        guard let workspaceKey, !workspaceKey.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else {
            return try await telemetry()
        }
        return try await get("/v0/telemetry", query: [
            URLQueryItem(name: "workspace_key", value: workspaceKey),
        ])
    }

    public func missionTelemetry(missionID: String) async throws -> MissionTelemetryList {
        try await get("/v0/missions/\(escape(missionID))/telemetry")
    }

    public func workspaceSessions(workspaceKey: String) async throws -> WorkspaceSessionList {
        try await get("/v0/workspaces/\(escape(workspaceKey))/sessions")
    }

    public func fetchSessionHistory(
        missionID: String, slot: String, limit: Int
    ) async throws -> SessionHistoryList {
        try await get(
            "/v0/missions/\(escape(missionID))/sessions/\(escape(slot))/history",
            query: [URLQueryItem(name: "limit", value: String(limit))]
        )
    }

    public func fetchDiscoveredProjects() async throws -> DiscoveredProjectList {
        try await get("/v0/discovery/projects")
    }

    public func fetchEngineCatalog(refresh: Bool = false) async throws -> EngineCatalog {
        try await get(
            "/v0/engines/catalog",
            query: refresh ? [URLQueryItem(name: "refresh", value: "1")] : []
        )
    }

    public func uploadMissionAttachment(
        missionID: String, mediaType: String, data: Data
    ) async throws -> UploadedAttachment {
        let id = missionID.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !id.isEmpty else {
            throw PigeonClientError.invalidConfiguration("议题标识不能为空")
        }
        return try await send(
            method: "POST", path: "/v0/missions/\(escape(id))/attachments",
            bodyData: data, contentType: mediaType, authenticated: true, idempotent: true
        )
    }

    public func fetchRawArtifactData(artifactID: String) async throws -> Data {
        try await perform(
            method: "GET", path: "/v0/artifacts/\(escape(artifactID))/raw",
            query: [], bodyData: nil, contentType: nil, authenticated: true, idempotent: true
        )
    }

    public func command(_ command: DeviceCommand) async throws -> CommandResponse {
        let body = try JSONEncoder().encode(command)
        let response: CommandResponse = try await send(
            method: "POST", path: "/v0/commands", bodyData: body,
            authenticated: true, idempotent: true, control: true
        )
        if response.status == "ok" || response.status == "pending" || response.status == "queued" {
            return response
        }
        if let error = response.error {
            throw PigeonClientError.commandFailed(
                code: error.code, message: error.message, retryable: error.retryable
            )
        }
        throw PigeonClientError.commandFailed(
            code: response.status, message: "命令未被服务端接受", retryable: false
        )
    }

    public func stop(reason: String, msgID: String) async throws -> StopResponse {
        struct StopRequest: Encodable {
            let reason: String
            let msgID: String
            enum CodingKeys: String, CodingKey {
                case reason
                case msgID = "msg_id"
            }
        }
        let body = try JSONEncoder().encode(StopRequest(reason: reason, msgID: msgID))
        let response: StopResponse = try await send(
            method: "POST", path: "/v0/stop", bodyData: body,
            authenticated: true, idempotent: true, control: true
        )
        guard response.status == "ok" else {
            throw PigeonClientError.http(status: 200, code: response.status, message: "stop rejected")
        }
        return response
    }

    public func pairComplete(code: String, name: String, platform: String) async throws -> PairCompleteResponse {
        let body = try JSONEncoder().encode(
            PairCompleteRequest(code: code, name: name, platform: platform)
        )
        return try await send(
            method: "POST", path: "/v0/pair/complete", bodyData: body,
            authenticated: false, idempotent: false
        )
    }

    /// Store or clear this device's APNs token. The server derives the device
    /// from the bearer token; the request body never names another device.
    /// Passing an empty string asks the server to clear the token.
    public func updateAPNSToken(_ token: String) async throws {
        let body = try JSONEncoder().encode(UpdateAPNSRequest(apnsToken: token))
        let _: DeviceView = try await send(
            method: "POST", path: "/v0/devices/apns", bodyData: body,
            authenticated: true, idempotent: true
        )
    }

    /// Ask the server to immediately sync the latest completed external reply
    /// of every bound role in this mission. Returns the number of newly
    /// published replies; repeated calls for the same turn return 0.
    public func syncMissionExternal(missionID: String) async throws -> Int {
        let id = missionID.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !id.isEmpty else {
            throw PigeonClientError.invalidConfiguration("议题标识不能为空")
        }
        let response: SyncExternalResponse = try await send(
            method: "POST", path: "/v0/missions/\(escape(id))/sync-external",
            bodyData: nil, authenticated: true, idempotent: true
        )
        guard response.ok else {
            throw PigeonClientError.http(
                status: 200, code: "SYNC_REJECTED", message: "同步请求未被服务端接受"
            )
        }
        return response.synced
    }

    // MARK: Request plumbing

    private func escape(_ component: String) -> String {
        var allowed = CharacterSet.alphanumerics
        allowed.insert(charactersIn: "-._~")
        return component.addingPercentEncoding(withAllowedCharacters: allowed) ?? component
    }

    private func get<T: Decodable>(_ path: String, query: [URLQueryItem] = []) async throws -> T {
        try await send(
            method: "GET", path: path, query: query, bodyData: nil,
            authenticated: true, idempotent: true
        )
    }

    private struct ErrorEnvelope: Decodable {
        let status: String?
        let error: PigeonError?
    }

    private func send<T: Decodable>(
        method: String, path: String, query: [URLQueryItem] = [],
        bodyData: Data?, contentType: String? = nil, authenticated: Bool,
        idempotent: Bool, control: Bool = false
    ) async throws -> T {
        let data = try await perform(
            method: method, path: path, query: query, bodyData: bodyData,
            contentType: contentType, authenticated: authenticated,
            idempotent: idempotent, control: control
        )
        do {
            return try JSONDecoder().decode(T.self, from: data)
        } catch {
            throw PigeonClientError.decoding(String(describing: error))
        }
    }

    /// Snapshot of everything a single request belongs to. The epoch, base URL,
    /// bearer token and URLSession are captured together at entry so a pairing
    /// change mid-flight can only ever invalidate this request, never redirect
    /// it to the new server.
    private struct RequestContext {
        let epoch: UInt64
        let baseURL: URL?
        let bearerToken: String?
        let session: URLSession
    }

    private func makeRequestContext(control: Bool) -> RequestContext {
        stateLock.lock()
        defer { stateLock.unlock() }
        return RequestContext(
            epoch: _pairingEpoch,
            baseURL: _baseURL,
            bearerToken: _bearerToken,
            session: control ? _controlSession : _readSession
        )
    }

    private func currentEpoch() -> UInt64 {
        stateLock.lock()
        defer { stateLock.unlock() }
        return _pairingEpoch
    }

    private func ensureEpochCurrent(_ epoch: UInt64) throws {
        guard epoch == currentEpoch() else {
            throw PigeonClientError.pairingEpochChanged
        }
    }

    private func perform(
        method: String, path: String, query: [URLQueryItem] = [],
        bodyData: Data?, contentType: String?, authenticated: Bool,
        idempotent: Bool, control: Bool = false
    ) async throws -> Data {
        let context = makeRequestContext(control: control)
        guard let baseURL = context.baseURL else {
            throw PigeonClientError.invalidConfiguration("服务端地址尚未设置")
        }
        guard var components = URLComponents(url: baseURL, resolvingAgainstBaseURL: false) else {
            throw PigeonClientError.invalidURL
        }
        var basePath = components.path
        if basePath.hasSuffix("/") { basePath.removeLast() }
        components.path = basePath + path
        components.queryItems = query.isEmpty ? nil : query
        guard let url = components.url else { throw PigeonClientError.invalidURL }

        var request = URLRequest(url: url)
        request.httpMethod = method
        request.setValue("application/json", forHTTPHeaderField: "Accept")
        if let bodyData {
            request.httpBody = bodyData
            request.setValue(
                contentType ?? "application/json", forHTTPHeaderField: "Content-Type"
            )
        }
        if authenticated {
            guard let token = context.bearerToken, !token.isEmpty else {
                throw PigeonClientError.unauthorized(code: "UNAUTHENTICATED", message: "缺少设备 Bearer Token")
            }
            request.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization")
        }

        let retryDelays = Array(retryDelaysNanoseconds.prefix(2))
        var attempt = 0
        while true {
            try ensureEpochCurrent(context.epoch)
            do {
                let (data, response) = try await context.session.data(for: request)
                try ensureEpochCurrent(context.epoch)
                return try Self.validated(data: data, response: response)
            } catch is CancellationError {
                try ensureEpochCurrent(context.epoch)
                throw CancellationError()
            } catch let error as URLError where error.code == .cancelled {
                try ensureEpochCurrent(context.epoch)
                throw CancellationError()
            } catch let error as URLError {
                try ensureEpochCurrent(context.epoch)
                guard idempotent,
                      Self.isTransientURLError(error.code),
                      attempt < retryDelays.count else {
                    throw PigeonClientError.transport(error.localizedDescription)
                }
                let delay = retryDelays[attempt]
                attempt += 1
                do {
                    try await Task.sleep(nanoseconds: delay)
                } catch {
                    throw CancellationError()
                }
                try ensureEpochCurrent(context.epoch)
            } catch let error as PigeonClientError {
                if error.isPairingEpochChanged { throw error }
                try ensureEpochCurrent(context.epoch)
                throw error
            } catch {
                try ensureEpochCurrent(context.epoch)
                throw PigeonClientError.transport(error.localizedDescription)
            }
        }
    }

    private static func validated(data: Data, response: URLResponse) throws -> Data {
        guard let http = response as? HTTPURLResponse else { throw PigeonClientError.invalidResponse }
        let envelope = try? JSONDecoder().decode(ErrorEnvelope.self, from: data)

        if http.statusCode == 401 {
            throw PigeonClientError.unauthorized(code: envelope?.error?.code, message: envelope?.error?.message)
        }
        guard (200..<300).contains(http.statusCode) else {
            throw PigeonClientError.http(
                status: http.statusCode, code: envelope?.error?.code, message: envelope?.error?.message
            )
        }
        return data
    }

    private static func isTransientURLError(_ code: URLError.Code) -> Bool {
        switch code {
        case .networkConnectionLost,
             .timedOut,
             .cannotConnectToHost,
             .cannotFindHost,
             .dnsLookupFailed,
             .notConnectedToInternet,
             .secureConnectionFailed:
            return true
        default:
            return false
        }
    }
}

private struct UpdateAPNSRequest: Encodable {
    let apnsToken: String

    enum CodingKeys: String, CodingKey {
        case apnsToken = "apns_token"
    }
}

private struct SyncExternalResponse: Decodable {
    let ok: Bool
    let synced: Int
}
