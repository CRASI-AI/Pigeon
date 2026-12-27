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

    public var isUnauthorized: Bool {
        if case .unauthorized = self { return true }
        return false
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
        }
    }
}

/// The tiny HTTP surface PigeonStore needs. Production is PigeonHTTPClient;
/// tests inject fakes without real sockets.
public protocol PigeonHTTPTransport: AnyObject {
    var baseURL: URL? { get set }
    var bearerToken: String? { get set }

    func snapshot() async throws -> PigeonSnapshot
    func events(after: Int64, limit: Int) async throws -> EventsBatch
    func messages(missionID: String, limit: Int) async throws -> MessageList
    func artifactPreview(artifactID: String, maxBytes: Int?) async throws -> ArtifactPreview
    func quotas() async throws -> QuotaList
    func telemetry() async throws -> TelemetryList
    func command(_ command: DeviceCommand) async throws -> CommandResponse
    func stop(reason: String, msgID: String) async throws -> StopResponse
    func pairComplete(code: String, name: String, platform: String) async throws -> PairCompleteResponse
    func updateAPNSToken(_ token: String) async throws
}

public extension PigeonHTTPTransport {
    /// Test transports that do not model local telemetry inherit an empty
    /// list. Production `PigeonHTTPClient` overrides this with the real
    /// authenticated `GET /v0/telemetry` request.
    func telemetry() async throws -> TelemetryList {
        TelemetryList.empty
    }

    /// Test transports that do not model APNs uploads inherit this default.
    /// Production `PigeonHTTPClient` overrides it with the real authenticated
    /// `POST /v0/devices/apns` request.
    func updateAPNSToken(_ token: String) async throws {
        throw PigeonClientError.invalidConfiguration("APNs token upload is not supported by this transport")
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
    public var baseURL: URL?
    public var bearerToken: String?

    private let session: URLSession

    public init(baseURL: URL? = nil, bearerToken: String? = nil, session: URLSession? = nil) {
        self.baseURL = baseURL
        self.bearerToken = bearerToken
        if let session {
            self.session = session
        } else {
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
            self.session = URLSession(configuration: configuration)
        }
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

    public func quotas() async throws -> QuotaList {
        try await get("/v0/quotas")
    }

    public func telemetry() async throws -> TelemetryList {
        try await get("/v0/telemetry")
    }

    public func command(_ command: DeviceCommand) async throws -> CommandResponse {
        let body = try JSONEncoder().encode(command)
        let response: CommandResponse = try await send(
            method: "POST", path: "/v0/commands", bodyData: body, authenticated: true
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
            method: "POST", path: "/v0/stop", bodyData: body, authenticated: true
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
            method: "POST", path: "/v0/pair/complete", bodyData: body, authenticated: false
        )
    }

    /// Store or clear this device's APNs token. The server derives the device
    /// from the bearer token; the request body never names another device.
    /// Passing an empty string asks the server to clear the token.
    public func updateAPNSToken(_ token: String) async throws {
        let body = try JSONEncoder().encode(UpdateAPNSRequest(apnsToken: token))
        let _: DeviceView = try await send(
            method: "POST", path: "/v0/devices/apns", bodyData: body, authenticated: true
        )
    }

    // MARK: Request plumbing

    private func escape(_ component: String) -> String {
        component.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed) ?? component
    }

    private func get<T: Decodable>(_ path: String, query: [URLQueryItem] = []) async throws -> T {
        try await send(method: "GET", path: path, query: query, bodyData: nil, authenticated: true)
    }

    private struct ErrorEnvelope: Decodable {
        let status: String?
        let error: PigeonError?
    }

    private func send<T: Decodable>(
        method: String, path: String, query: [URLQueryItem] = [],
        bodyData: Data?, authenticated: Bool
    ) async throws -> T {
        guard let baseURL else {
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
            request.setValue("application/json", forHTTPHeaderField: "Content-Type")
        }
        if authenticated {
            guard let token = bearerToken, !token.isEmpty else {
                throw PigeonClientError.unauthorized(code: "UNAUTHENTICATED", message: "缺少设备 Bearer Token")
            }
            request.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization")
        }

        let data: Data
        let response: URLResponse
        do {
            (data, response) = try await session.data(for: request)
        } catch is CancellationError {
            throw CancellationError()
        } catch let error as URLError where error.code == .cancelled {
            throw CancellationError()
        } catch let error as URLError {
            throw PigeonClientError.transport(error.localizedDescription)
        } catch {
            throw PigeonClientError.transport(error.localizedDescription)
        }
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
        do {
            return try JSONDecoder().decode(T.self, from: data)
        } catch {
            throw PigeonClientError.decoding(String(describing: error))
        }
    }
}

private struct UpdateAPNSRequest: Encodable {
    let apnsToken: String

    enum CodingKeys: String, CodingKey {
        case apnsToken = "apns_token"
    }
}
