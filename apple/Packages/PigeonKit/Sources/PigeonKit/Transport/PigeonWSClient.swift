import Foundation

/// Controllable subscription abstraction used by PigeonStore (fakeable in
/// tests). One `frames` call owns one URLSessionWebSocketTask.
public protocol PigeonWSStreaming: AnyObject {
    func frames(baseURL: URL, token: String, after: Int64) -> AsyncThrowingStream<PigeonWSFrame, Error>
    func cancel()
    func resetConnections()
}

public extension PigeonWSStreaming {
    func resetConnections() {
        cancel()
    }
}

/// URLSessionWebSocketTask wrapper for GET /v0/events/ws?after=<cursor>.
/// It sets the bearer header on the upgrade request, never enables a proxy,
/// surfaces server frames as typed models and exposes an explicit cancel()
/// used on 401, foreground resume and stream_id resets.
public final class PigeonWSClient: PigeonWSStreaming {
    private let lock = NSLock()
    private var session: URLSession
    private let managesSession: Bool
    private let idleTimeout: TimeInterval
    private var socket: URLSessionWebSocketTask?
    private var reader: Task<Void, Never>?
    private var watchdog: Task<Void, Never>?

    public init(session: URLSession? = nil, idleTimeout: TimeInterval = 35) {
        self.idleTimeout = idleTimeout
        if let session {
            self.session = session
            self.managesSession = false
        } else {
            self.session = Self.makeSession()
            self.managesSession = true
        }
    }

    private static func makeSession() -> URLSession {
        let configuration = URLSessionConfiguration.ephemeral
        configuration.connectionProxyDictionary = [:]
        configuration.urlCache = nil
        configuration.requestCachePolicy = .reloadIgnoringLocalAndRemoteCacheData
        configuration.httpShouldSetCookies = false
        configuration.httpCookieStorage = nil
        configuration.urlCredentialStorage = nil
        configuration.timeoutIntervalForRequest = 30
        configuration.waitsForConnectivity = false
        return URLSession(configuration: configuration)
    }

    public func frames(baseURL: URL, token: String, after: Int64) -> AsyncThrowingStream<PigeonWSFrame, Error> {
        cancel()
        guard var components = URLComponents(url: baseURL, resolvingAgainstBaseURL: false) else {
            return AsyncThrowingStream { continuation in continuation.finish(throwing: PigeonClientError.invalidURL) }
        }
        switch components.scheme?.lowercased() {
        case "https": components.scheme = "wss"
        case "http": components.scheme = "ws"
        case "wss", "ws": break
        default:
            return AsyncThrowingStream { continuation in continuation.finish(throwing: PigeonClientError.invalidURL) }
        }
        var basePath = components.path
        if basePath.hasSuffix("/") { basePath.removeLast() }
        components.path = basePath + "/v0/events/ws"
        components.queryItems = [URLQueryItem(name: "after", value: String(after))]
        guard let url = components.url else {
            return AsyncThrowingStream { continuation in continuation.finish(throwing: PigeonClientError.invalidURL) }
        }

        var request = URLRequest(url: url)
        request.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization")
        request.setValue("application/json", forHTTPHeaderField: "Accept")
        lock.lock()
        let currentSession = session
        lock.unlock()
        let task = currentSession.webSocketTask(with: request)
        let timeout = idleTimeout

        return AsyncThrowingStream { [weak self] continuation in
            self?.setCurrent(socket: task)
            task.resume()
            let liveness = WSLivenessState()
            let watchdogTask: Task<Void, Never>?
            if timeout > 0 {
                watchdogTask = Task {
                    while !Task.isCancelled {
                        let elapsed = liveness.secondsSinceLastActivity()
                        let remaining = timeout - elapsed
                        if remaining <= 0 {
                            if liveness.markTimedOut() {
                                task.cancel(with: .goingAway, reason: nil)
                                continuation.finish(throwing: PigeonClientError.transport(
                                    "连接心跳超时，正在重连"
                                ))
                            }
                            return
                        }
                        let capped = min(remaining, 60)
                        let nanoseconds = max(1_000_000, UInt64(capped * 1_000_000_000))
                        do {
                            try await Task.sleep(nanoseconds: nanoseconds)
                        } catch {
                            return
                        }
                    }
                }
            } else {
                watchdogTask = nil
            }
            let readTask = Task {
                defer { watchdogTask?.cancel() }
                do {
                    while !Task.isCancelled {
                        let message = try await task.receive()
                        liveness.touch()
                        let data: Data
                        switch message {
                        case .string(let string): data = Data(string.utf8)
                        case .data(let value): data = value
                        @unknown default: continue
                        }
                        if let frame = try? JSONDecoder().decode(PigeonWSFrame.self, from: data) {
                            continuation.yield(frame)
                        }
                    }
                    continuation.finish()
                } catch {
                    if liveness.isTimedOut() {
                        continuation.finish(throwing: PigeonClientError.transport(
                            "连接心跳超时，正在重连"
                        ))
                    } else {
                        continuation.finish(throwing: error)
                    }
                }
            }
            self?.setReader(readTask, watchdog: watchdogTask)
            continuation.onTermination = { [weak self] _ in
                watchdogTask?.cancel()
                readTask.cancel()
                task.cancel(with: .goingAway, reason: nil)
                self?.clearCurrent(if: task)
            }
        }
    }

    public func cancel() {
        lock.lock()
        let task = socket
        let readerTask = reader
        let watchdogTask = watchdog
        socket = nil
        reader = nil
        watchdog = nil
        lock.unlock()
        watchdogTask?.cancel()
        readerTask?.cancel()
        task?.cancel(with: .goingAway, reason: nil)
    }

    public func resetConnections() {
        cancel()
        guard managesSession else { return }
        lock.lock()
        let previous = session
        session = Self.makeSession()
        lock.unlock()
        previous.invalidateAndCancel()
    }

    private func setCurrent(socket: URLSessionWebSocketTask) {
        lock.lock()
        self.socket = socket
        lock.unlock()
    }

    private func setReader(_ task: Task<Void, Never>, watchdog watchdogTask: Task<Void, Never>?) {
        lock.lock()
        reader = task
        watchdog = watchdogTask
        lock.unlock()
    }

    private func clearCurrent(if task: URLSessionWebSocketTask) {
        lock.lock()
        if socket === task {
            socket = nil
            reader = nil
            watchdog = nil
        }
        lock.unlock()
    }
}

private final class WSLivenessState: @unchecked Sendable {
    private let lock = NSLock()
    private var lastActivity = Date()
    private var timedOut = false

    func touch() {
        lock.lock()
        lastActivity = Date()
        lock.unlock()
    }

    func secondsSinceLastActivity() -> TimeInterval {
        lock.lock()
        let value = Date().timeIntervalSince(lastActivity)
        lock.unlock()
        return value
    }

    func markTimedOut() -> Bool {
        lock.lock()
        let shouldMark = !timedOut
        timedOut = true
        lock.unlock()
        return shouldMark
    }

    func isTimedOut() -> Bool {
        lock.lock()
        let value = timedOut
        lock.unlock()
        return value
    }
}
