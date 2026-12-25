import Foundation

/// Controllable subscription abstraction used by PigeonStore (fakeable in
/// tests). One `frames` call owns one URLSessionWebSocketTask.
public protocol PigeonWSStreaming: AnyObject {
    func frames(baseURL: URL, token: String, after: Int64) -> AsyncThrowingStream<PigeonWSFrame, Error>
    func cancel()
}

/// URLSessionWebSocketTask wrapper for GET /v0/events/ws?after=<cursor>.
/// It sets the bearer header on the upgrade request, never enables a proxy,
/// surfaces server frames as typed models and exposes an explicit cancel()
/// used on 401, foreground resume and stream_id resets.
public final class PigeonWSClient: PigeonWSStreaming {
    private let session: URLSession
    private let lock = NSLock()
    private var socket: URLSessionWebSocketTask?
    private var reader: Task<Void, Never>?

    public init(session: URLSession? = nil) {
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
            configuration.timeoutIntervalForRequest = 30
            self.session = URLSession(configuration: configuration)
        }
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
        let task = session.webSocketTask(with: request)

        return AsyncThrowingStream { [weak self] continuation in
            self?.setCurrent(socket: task)
            task.resume()
            let readTask = Task {
                do {
                    while !Task.isCancelled {
                        let message = try await task.receive()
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
                    continuation.finish(throwing: error)
                }
            }
            self?.setReader(readTask)
            continuation.onTermination = { [weak self] _ in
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
        socket = nil
        reader = nil
        lock.unlock()
        readerTask?.cancel()
        task?.cancel(with: .goingAway, reason: nil)
    }

    private func setCurrent(socket: URLSessionWebSocketTask) {
        lock.lock()
        self.socket = socket
        lock.unlock()
    }

    private func setReader(_ task: Task<Void, Never>) {
        lock.lock()
        reader = task
        lock.unlock()
    }

    private func clearCurrent(if task: URLSessionWebSocketTask) {
        lock.lock()
        if socket === task {
            socket = nil
            reader = nil
        }
        lock.unlock()
    }
}
