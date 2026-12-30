import XCTest
import Foundation
import CryptoKit
import Network
@testable import PigeonKit

@MainActor
final class NetworkResilienceTests: XCTestCase {
    private let baseURL = URL(string: "http://127.0.0.1:8787")!

    private func waitFor(
        _ timeout: TimeInterval = 4,
        _ condition: @escaping () -> Bool
    ) async -> Bool {
        let deadline = Date().addingTimeInterval(timeout)
        while Date() < deadline {
            if condition() { return true }
            try? await Task.sleep(nanoseconds: 20_000_000)
        }
        return condition()
    }

    private func makeHTTPClient(
        handler: @escaping StubHTTPHandler
    ) -> (client: PigeonHTTPClient, session: URLSession, host: String) {
        let host = "resilience-\(UUID().uuidString.lowercased()).invalid"
        StubURLProtocolRegistry.shared.register(host: host, handler: handler)
        let configuration = URLSessionConfiguration.ephemeral
        configuration.protocolClasses = [StubURLProtocol.self]
        let session = URLSession(configuration: configuration)
        let client = PigeonHTTPClient(
            baseURL: URL(string: "http://\(host)"),
            bearerToken: "test-token",
            session: session,
            retryDelaysNanoseconds: [1_000_000, 1_000_000]
        )
        return (client, session, host)
    }

    private func deviceFixture() -> DeviceView {
        Fixtures.decode(DeviceView.self, """
        {"id":"dev_resilience","name":"resilience device","platform":"macos","active":true}
        """)
    }

    private func configureLiveHandlers(_ http: RecordingHTTPTransport) {
        http.inner.snapshotHandler = { Fixtures.snapshot() }
        http.inner.messagesHandler = { missionID, limit in
            Fixtures.emptyMessageList(missionID: missionID)
        }
        http.inner.eventsHandler = { after, limit in
            Fixtures.emptyEvents(after: after)
        }
        http.inner.quotasHandler = { Fixtures.emptyQuotaList() }
    }

    private func makeLiveStream() -> (
        stream: AsyncThrowingStream<PigeonWSFrame, Error>,
        continuation: AsyncThrowingStream<PigeonWSFrame, Error>.Continuation
    ) {
        let (stream, continuation) = AsyncThrowingStream<PigeonWSFrame, Error>.makeStream()
        continuation.yield(.hello(WSHelloFrame(
            type: "hello", v: "0.1", streamID: "stream-alpha", after: 42, highWater: 42
        )))
        return (stream, continuation)
    }

    private func makeStore(
        http: RecordingHTTPTransport,
        ws: RecordingWSStreaming,
        monitor: FakeNetworkPathMonitor? = nil
    ) -> PigeonStore {
        PigeonStore(
            http: http,
            ws: ws,
            tokenStore: InMemoryTokenStore(initial: "token-resilience"),
            profileStore: InMemoryProfileStore(baseURL: baseURL, device: deviceFixture()),
            networkMonitor: monitor,
            networkDebounceNanoseconds: 30_000_000
        )
    }

    // MARK: HTTP retries

    func testHTTPGetRetriesTransientFailureAndSucceeds() async throws {
        let configured = makeHTTPClient { request, attempt in
            if attempt == 1 { throw URLError(.networkConnectionLost) }
            return (200, Data(Fixtures.snapshotJSON.utf8))
        }
        defer {
            configured.session.invalidateAndCancel()
            StubURLProtocolRegistry.shared.remove(host: configured.host)
        }

        let snapshot = try await configured.client.snapshot()
        XCTAssertEqual(snapshot.streamID, "stream-alpha")
        let requests = StubURLProtocolRegistry.shared.requests(host: configured.host)
        XCTAssertEqual(requests.count, 2)
        XCTAssertEqual(requests.map(\.method), ["GET", "GET"])
        XCTAssertEqual(requests.first?.path, "/v0/snapshot")
        XCTAssertEqual(requests.first?.authorization, "Bearer test-token")
    }

    func testHTTPCommandRetriesWithIdenticalMessageID() async throws {
        let configured = makeHTTPClient { request, attempt in
            if attempt == 1 { throw URLError(.timedOut) }
            return (200, Data("{\"v\":\"0.1\",\"status\":\"ok\"}".utf8))
        }
        defer {
            configured.session.invalidateAndCancel()
            StubURLProtocolRegistry.shared.remove(host: configured.host)
        }

        let command = DeviceCommand(
            msgID: "cmd_resilience_same_id",
            action: CommandAction.post,
            expectedRev: 5,
            missionID: "mis_alpha",
            text: "retry safely"
        )
        let response = try await configured.client.command(command)
        XCTAssertEqual(response.status, "ok")

        let requests = StubURLProtocolRegistry.shared.requests(host: configured.host)
        XCTAssertEqual(requests.count, 2)
        XCTAssertEqual(requests.map(\.method), ["POST", "POST"])
        XCTAssertEqual(requests.first?.path, "/v0/commands")
        let bodies = requests.compactMap(\.body)
        XCTAssertEqual(bodies.count, 2)
        XCTAssertEqual(bodies.first, bodies.last)
        let firstObject = try JSONSerialization.jsonObject(with: bodies[0]) as? [String: Any]
        let secondObject = try JSONSerialization.jsonObject(with: bodies[1]) as? [String: Any]
        XCTAssertEqual(firstObject?["msg_id"] as? String, "cmd_resilience_same_id")
        XCTAssertEqual(secondObject?["msg_id"] as? String, "cmd_resilience_same_id")
    }

    func testHTTPPairCompleteDoesNotRetryConnectionLost() async throws {
        let configured = makeHTTPClient { request, attempt in
            throw URLError(.networkConnectionLost)
        }
        defer {
            configured.session.invalidateAndCancel()
            StubURLProtocolRegistry.shared.remove(host: configured.host)
        }

        do {
            _ = try await configured.client.pairComplete(
                code: "one-time", name: "resilience", platform: "macos"
            )
            XCTFail("pair completion should fail")
        } catch let error as PigeonClientError {
            guard case .transport = error else {
                XCTFail("expected transport error, got \(error)")
                return
            }
            XCTAssertTrue(error.isTransport)
        } catch {
            XCTFail("unexpected error \(error)")
        }
        let requests = StubURLProtocolRegistry.shared.requests(host: configured.host)
        XCTAssertEqual(requests.count, 1)
        XCTAssertEqual(requests.first?.path, "/v0/pair/complete")
    }

    func testHTTPProtocolErrorsAndUnauthorizedNeverRetry() async throws {
        let unauthorized = makeHTTPClient { request, attempt in
            (401, Data("{\"error\":{\"code\":\"UNAUTHENTICATED\",\"message\":\"revoked\"}}".utf8))
        }
        defer {
            unauthorized.session.invalidateAndCancel()
            StubURLProtocolRegistry.shared.remove(host: unauthorized.host)
        }
        do {
            _ = try await unauthorized.client.snapshot()
            XCTFail("401 should fail")
        } catch let error as PigeonClientError {
            XCTAssertTrue(error.isUnauthorized)
            XCTAssertFalse(error.isTransport)
        } catch {
            XCTFail("unexpected error \(error)")
        }
        XCTAssertEqual(
            StubURLProtocolRegistry.shared.requests(host: unauthorized.host).count,
            1
        )

        let badRequest = makeHTTPClient { request, attempt in
            (400, Data("{\"error\":{\"code\":\"BAD_REQUEST\",\"message\":\"bad\"}}".utf8))
        }
        defer {
            badRequest.session.invalidateAndCancel()
            StubURLProtocolRegistry.shared.remove(host: badRequest.host)
        }
        let command = DeviceCommand(
            msgID: "cmd_bad_request", action: CommandAction.post, expectedRev: 5
        )
        do {
            _ = try await badRequest.client.command(command)
            XCTFail("400 should fail")
        } catch let error as PigeonClientError {
            guard case .http(let status, _, _) = error else {
                XCTFail("expected HTTP error, got \(error)")
                return
            }
            XCTAssertEqual(status, 400)
            XCTAssertFalse(error.isTransport)
        } catch {
            XCTFail("unexpected error \(error)")
        }
        XCTAssertEqual(
            StubURLProtocolRegistry.shared.requests(host: badRequest.host).count,
            1
        )
    }

    func testHTTPCancellationAndDecodingErrorsNeverRetry() async throws {
        let cancelled = makeHTTPClient { request, attempt in
            throw URLError(.cancelled)
        }
        defer {
            cancelled.session.invalidateAndCancel()
            StubURLProtocolRegistry.shared.remove(host: cancelled.host)
        }
        do {
            _ = try await cancelled.client.snapshot()
            XCTFail("cancelled request should fail")
        } catch is CancellationError {
            // Expected: cancellation is never converted into a retry.
        } catch {
            XCTFail("unexpected cancellation error \(error)")
        }
        XCTAssertEqual(
            StubURLProtocolRegistry.shared.requests(host: cancelled.host).count,
            1
        )

        let decoding = makeHTTPClient { request, attempt in
            (200, Data("not-json".utf8))
        }
        defer {
            decoding.session.invalidateAndCancel()
            StubURLProtocolRegistry.shared.remove(host: decoding.host)
        }
        do {
            _ = try await decoding.client.snapshot()
            XCTFail("invalid JSON should fail")
        } catch let error as PigeonClientError {
            guard case .decoding = error else {
                XCTFail("expected decoding error, got \(error)")
                return
            }
            XCTAssertFalse(error.isTransport)
        } catch {
            XCTFail("unexpected error \(error)")
        }
        XCTAssertEqual(
            StubURLProtocolRegistry.shared.requests(host: decoding.host).count,
            1
        )
    }

    func testClientErrorTransportClassification() {
        XCTAssertTrue(PigeonClientError.transport("lost").isTransport)
        XCTAssertTrue(PigeonClientError.offline.isTransport)
        XCTAssertFalse(PigeonClientError.http(status: 400, code: nil, message: nil).isTransport)
        XCTAssertFalse(PigeonClientError.unauthorized(code: nil, message: nil).isTransport)
        XCTAssertFalse(PigeonClientError.decoding("bad").isTransport)
    }

    // MARK: WebSocket watchdog

    func testWSHeartbeatWatchdogAbortsIdleConnection() async throws {
        let server = LocalWebSocketTestServer(mode: .silent)
        let port = try await server.start()
        defer { server.stop() }
        let client = PigeonWSClient(idleTimeout: 0.3)
        defer { client.cancel() }

        let stream = client.frames(
            baseURL: URL(string: "ws://127.0.0.1:\(port)")!,
            token: "test-token",
            after: 0
        )
        let startedAt = Date()
        var capturedError: Error?
        do {
            for try await frame in stream {
                _ = frame
            }
        } catch let error {
            capturedError = error
        }
        let elapsed = Date().timeIntervalSince(startedAt)
        if let clientError = capturedError as? PigeonClientError,
           case .transport(let message) = clientError {
            XCTAssertTrue(message.contains("连接心跳超时"))
            XCTAssertTrue(clientError.isTransport)
        } else {
            XCTFail("expected heartbeat transport error, got \(String(describing: capturedError))")
        }
        XCTAssertLessThan(elapsed, 1.5)
    }

    func testWSHeartbeatWatchdogStaysAliveWhileFramesArrive() async throws {
        let heartbeat = """
        {"type":"heartbeat","v":"0.1","stream_id":"stream-alpha","high_water":42,"at":"2026-12-30T00:00:00Z"}
        """
        let server = LocalWebSocketTestServer(
            mode: .periodic(interval: 0.08, frame: heartbeat)
        )
        let port = try await server.start()
        defer { server.stop() }
        let client = PigeonWSClient(idleTimeout: 0.35)
        defer { client.cancel() }

        let stream = client.frames(
            baseURL: URL(string: "ws://127.0.0.1:\(port)")!,
            token: "test-token",
            after: 0
        )
        let startedAt = Date()
        var received = 0
        var capturedError: Error?
        do {
            for try await frame in stream {
                if case .heartbeat = frame { received += 1 }
                if received >= 7 { break }
            }
        } catch let error {
            capturedError = error
        }
        let elapsed = Date().timeIntervalSince(startedAt)
        XCTAssertNil(capturedError)
        XCTAssertGreaterThanOrEqual(received, 7)
        XCTAssertGreaterThan(elapsed, 0.4)
    }

    // MARK: Store path monitoring and error lifecycle

    func testStoreNetworkPathChangeResetsTransportsAndReconnects() async throws {
        let monitor = FakeNetworkPathMonitor()
        let http = RecordingHTTPTransport()
        configureLiveHandlers(http)
        let ws = RecordingWSStreaming()
        let first = makeLiveStream()
        let second = makeLiveStream()
        ws.queued = [first.stream, second.stream]
        let store = makeStore(http: http, ws: ws, monitor: monitor)

        await store.restore()
        let online = await waitFor {
            store.connectionState == .online && monitor.startCount == 1
        }
        XCTAssertTrue(online)

        let baseline = NetworkPathSnapshot(isSatisfied: true, signature: "wifi:en0")
        monitor.emit(baseline)
        try? await Task.sleep(nanoseconds: 100_000_000)
        XCTAssertEqual(http.resetCalls, 0)
        XCTAssertEqual(ws.resetCount, 0)
        XCTAssertEqual(ws.requestedAfter.count, 1)

        monitor.emit(baseline)
        try? await Task.sleep(nanoseconds: 60_000_000)
        XCTAssertEqual(http.resetCalls, 0)
        XCTAssertEqual(ws.resetCount, 0)

        let offline = NetworkPathSnapshot(isSatisfied: false, signature: "none")
        monitor.emit(offline)
        let wentOffline = await waitFor {
            store.connectionState == .offline && http.resetCalls == 1 && ws.resetCount == 1
        }
        XCTAssertTrue(wentOffline)
        XCTAssertEqual(ws.requestedAfter.count, 1)

        let recovered = NetworkPathSnapshot(isSatisfied: true, signature: "cellular:5g")
        monitor.emit(recovered)
        let reconnected = await waitFor {
            http.resetCalls >= 2
                && ws.resetCount >= 2
                && ws.requestedAfter.count >= 2
                && store.connectionState == .online
        }
        XCTAssertTrue(reconnected)

        store.unpairLocal()
        XCTAssertGreaterThanOrEqual(monitor.stopCount, 1)
        first.continuation.finish()
        second.continuation.finish()
    }

    func testStoreTransportCommandErrorReconnectsAndAutoClears() async throws {
        let http = RecordingHTTPTransport()
        configureLiveHandlers(http)
        let gate = AsyncTestGate()
        var eventsCalls = 0
        http.inner.eventsHandler = { after, limit in
            eventsCalls += 1
            if eventsCalls == 1 {
                await gate.wait()
            }
            return Fixtures.emptyEvents(after: after)
        }
        http.inner.commandHandler = { command in
            throw PigeonClientError.transport("socket dropped")
        }
        let ws = RecordingWSStreaming()
        let first = makeLiveStream()
        let second = makeLiveStream()
        ws.queued = [first.stream, second.stream]
        let store = makeStore(http: http, ws: ws)

        await store.restore()
        let online = await waitFor { store.connectionState == .online }
        XCTAssertTrue(online)

        let posted = await store.postMessage(missionID: "mis_alpha", text: "retry")
        XCTAssertFalse(posted)
        let reconnecting = await waitFor { eventsCalls == 1 }
        XCTAssertTrue(
            reconnecting,
            "eventsCalls=\(eventsCalls) state=\(store.connectionState) reset=\(http.resetCalls) error=\(store.lastCommandErrorMessage ?? "nil")"
        )
        let errorText = store.lastCommandErrorMessage ?? ""
        XCTAssertTrue(errorText.contains("网络不可达"))
        XCTAssertNotEqual(store.connectionState, .online)
        XCTAssertGreaterThanOrEqual(http.resetCalls, 1)

        gate.open()
        let recovered = await waitFor {
            store.lastCommandErrorMessage == nil
                && store.lastErrorMessage == nil
                && store.connectionState == .online
                && ws.requestedAfter.count >= 2
        }
        XCTAssertTrue(recovered)

        store.unpairLocal()
        first.continuation.finish()
        second.continuation.finish()
    }

    func testStoreBusinessCommandErrorSurvivesReconnectAndCanBeDismissed() async throws {
        let http = RecordingHTTPTransport()
        configureLiveHandlers(http)
        http.inner.commandHandler = { command in
            throw PigeonClientError.commandFailed(
                code: "DENIED", message: "forbidden", retryable: false
            )
        }
        let ws = RecordingWSStreaming()
        let first = makeLiveStream()
        let second = makeLiveStream()
        ws.queued = [first.stream, second.stream]
        let store = makeStore(http: http, ws: ws)

        await store.restore()
        let online = await waitFor { store.connectionState == .online }
        XCTAssertTrue(online)

        let posted = await store.postMessage(missionID: "mis_alpha", text: "denied")
        XCTAssertFalse(posted)
        XCTAssertEqual(store.lastCommandErrorMessage, "DENIED：forbidden")
        try? await Task.sleep(nanoseconds: 80_000_000)
        XCTAssertEqual(store.connectionState, .online)
        XCTAssertEqual(http.resetCalls, 0)
        XCTAssertEqual(ws.requestedAfter.count, 1)

        await store.reconnectNow(resetTransport: true)
        let reconnected = await waitFor {
            ws.requestedAfter.count >= 2 && store.connectionState == .online
        }
        XCTAssertTrue(reconnected)
        try? await Task.sleep(nanoseconds: 60_000_000)
        XCTAssertEqual(store.lastCommandErrorMessage, "DENIED：forbidden")

        store.clearCommandError()
        XCTAssertNil(store.lastCommandErrorMessage)

        store.unpairLocal()
        first.continuation.finish()
        second.continuation.finish()
    }
}

// MARK: - HTTP URLProtocol test doubles

private struct CapturedHTTPRequest {
    let method: String
    let url: URL
    let body: Data?
    let authorization: String?

    var path: String { url.path }
}

private typealias StubHTTPHandler = (CapturedHTTPRequest, Int) throws -> (Int, Data)

private final class StubURLProtocolRegistry: @unchecked Sendable {
    static let shared = StubURLProtocolRegistry()

    private let lock = NSLock()
    private var handlers: [String: StubHTTPHandler] = [:]
    private var attempts: [String: Int] = [:]
    private var recorded: [String: [CapturedHTTPRequest]] = [:]

    func register(host: String, handler: @escaping StubHTTPHandler) {
        lock.lock()
        handlers[host] = handler
        attempts[host] = 0
        recorded[host] = []
        lock.unlock()
    }

    func handle(_ request: CapturedHTTPRequest) throws -> (Int, Data) {
        guard let host = request.url.host else { throw URLError(.badURL) }
        lock.lock()
        let nextAttempt = (attempts[host] ?? 0) + 1
        attempts[host] = nextAttempt
        recorded[host, default: []].append(request)
        let handler = handlers[host]
        lock.unlock()
        guard let handler else { throw URLError(.badURL) }
        return try handler(request, nextAttempt)
    }

    func requests(host: String) -> [CapturedHTTPRequest] {
        lock.lock()
        let value = recorded[host] ?? []
        lock.unlock()
        return value
    }

    func remove(host: String) {
        lock.lock()
        handlers.removeValue(forKey: host)
        attempts.removeValue(forKey: host)
        recorded.removeValue(forKey: host)
        lock.unlock()
    }
}

private final class StubURLProtocol: URLProtocol {
    override class func canInit(with request: URLRequest) -> Bool { true }

    override class func canonicalRequest(for request: URLRequest) -> URLRequest { request }

    override func startLoading() {
        guard let url = request.url else {
            client?.urlProtocol(self, didFailWithError: URLError(.badURL))
            return
        }
        let captured = CapturedHTTPRequest(
            method: request.httpMethod ?? "GET",
            url: url,
            body: Self.body(of: request),
            authorization: request.value(forHTTPHeaderField: "Authorization")
        )
        do {
            let (status, data) = try StubURLProtocolRegistry.shared.handle(captured)
            guard let response = HTTPURLResponse(
                url: url,
                statusCode: status,
                httpVersion: "HTTP/1.1",
                headerFields: ["Content-Type": "application/json"]
            ) else {
                throw URLError(.badServerResponse)
            }
            client?.urlProtocol(self, didReceive: response, cacheStoragePolicy: .notAllowed)
            client?.urlProtocol(self, didLoad: data)
            client?.urlProtocolDidFinishLoading(self)
        } catch {
            client?.urlProtocol(self, didFailWithError: error)
        }
    }

    override func stopLoading() {}

    private static func body(of request: URLRequest) -> Data? {
        if let body = request.httpBody { return body }
        guard let stream = request.httpBodyStream else { return nil }
        stream.open()
        defer { stream.close() }
        var data = Data()
        let bufferSize = 4096
        var buffer = [UInt8](repeating: 0, count: bufferSize)
        while stream.hasBytesAvailable {
            let count = stream.read(&buffer, maxLength: bufferSize)
            if count > 0 {
                data.append(buffer, count: count)
            } else {
                break
            }
        }
        return data
    }
}

// MARK: - Local WebSocket test server

private final class LocalWebSocketTestServer: @unchecked Sendable {
    enum Mode {
        case silent
        case periodic(interval: TimeInterval, frame: String)
    }

    private let mode: Mode
    private let queue = DispatchQueue(label: "pigeon.tests.local-ws")
    private let lock = NSLock()
    private var listener: NWListener?
    private var connections: [NWConnection] = []
    private var running = false
    private(set) var port: UInt16 = 0

    init(mode: Mode) {
        self.mode = mode
    }

    func start() async throws -> UInt16 {
        let newListener = try NWListener(using: .tcp, on: .any)
        lock.lock()
        listener = newListener
        running = true
        lock.unlock()
        newListener.newConnectionHandler = { [weak self] connection in
            self?.accept(connection)
        }
        let readyPort: UInt16 = try await withCheckedThrowingContinuation { continuation in
            let resumeGate = ResumeOnce()
            newListener.stateUpdateHandler = { state in
                switch state {
                case .ready:
                    guard let value = newListener.port?.rawValue, resumeGate.tryResume() else {
                        return
                    }
                    continuation.resume(returning: value)
                case .failed(let error):
                    guard resumeGate.tryResume() else { return }
                    continuation.resume(throwing: error)
                default:
                    break
                }
            }
            newListener.start(queue: queue)
        }
        port = readyPort
        return readyPort
    }

    func stop() {
        lock.lock()
        running = false
        let activeListener = listener
        listener = nil
        let activeConnections = connections
        connections.removeAll()
        lock.unlock()
        activeListener?.cancel()
        for connection in activeConnections {
            connection.cancel()
        }
    }

    private func accept(_ connection: NWConnection) {
        lock.lock()
        let active = running
        if active {
            connections.append(connection)
        }
        lock.unlock()
        guard active else {
            connection.cancel()
            return
        }
        connection.start(queue: queue)
        receiveHandshake(on: connection, buffer: Data())
    }

    private func receiveHandshake(on connection: NWConnection, buffer: Data) {
        connection.receive(
            minimumIncompleteLength: 1,
            maximumLength: 8192
        ) { [weak self] data, context, isComplete, error in
            _ = context
            guard let self else { return }
            var accumulated = buffer
            if let data { accumulated.append(data) }
            if accumulated.range(of: Data("\r\n\r\n".utf8)) != nil {
                self.handleHandshake(on: connection, requestData: accumulated)
                return
            }
            if isComplete || error != nil {
                connection.cancel()
                return
            }
            self.receiveHandshake(on: connection, buffer: accumulated)
        }
    }

    private func handleHandshake(on connection: NWConnection, requestData: Data) {
        let text = String(decoding: requestData, as: UTF8.self)
        var key = ""
        for line in text.components(separatedBy: "\r\n") {
            let pieces = line.split(
                separator: ":", maxSplits: 1, omittingEmptySubsequences: false
            )
            guard pieces.count == 2 else { continue }
            let name = pieces[0].trimmingCharacters(in: .whitespaces).lowercased()
            if name == "sec-websocket-key" {
                key = pieces[1].trimmingCharacters(in: .whitespaces)
            }
        }
        guard !key.isEmpty else {
            connection.cancel()
            return
        }
        let response = [
            "HTTP/1.1 101 Switching Protocols",
            "Upgrade: websocket",
            "Connection: Upgrade",
            "Sec-WebSocket-Accept: \(Self.webSocketAccept(for: key))",
            "",
            "",
        ].joined(separator: "\r\n")
        connection.send(
            content: Data(response.utf8),
            completion: .contentProcessed { result in
                _ = result
            }
        )
        switch mode {
        case .silent:
            break
        case .periodic(let interval, let frame):
            schedulePeriodicFrames(
                on: connection, interval: interval, frame: frame
            )
        }
    }

    private func schedulePeriodicFrames(
        on connection: NWConnection,
        interval: TimeInterval,
        frame: String
    ) {
        queue.asyncAfter(deadline: .now() + interval) { [weak self, weak connection] in
            guard let self, let connection, self.isRunning else { return }
            connection.send(
                content: Self.textFrame(frame),
                completion: .contentProcessed { result in
                    _ = result
                }
            )
            self.schedulePeriodicFrames(
                on: connection, interval: interval, frame: frame
            )
        }
    }

    private var isRunning: Bool {
        lock.lock()
        let value = running
        lock.unlock()
        return value
    }

    private static func webSocketAccept(for key: String) -> String {
        let magic = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
        let digest = Insecure.SHA1.hash(data: Data((key + magic).utf8))
        return Data(digest).base64EncodedString()
    }

    private static func textFrame(_ text: String) -> Data {
        let payload = Data(text.utf8)
        var frame = Data([0x81])
        let count = payload.count
        if count < 126 {
            frame.append(UInt8(count))
        } else if count <= 65535 {
            frame.append(126)
            frame.append(UInt8((count >> 8) & 0xff))
            frame.append(UInt8(count & 0xff))
        } else {
            frame.append(127)
            for shift in stride(from: 56, through: 0, by: -8) {
                frame.append(UInt8((UInt64(count) >> UInt64(shift)) & 0xff))
            }
        }
        frame.append(payload)
        return frame
    }
}

private final class ResumeOnce: @unchecked Sendable {
    private let lock = NSLock()
    private var resumed = false

    func tryResume() -> Bool {
        lock.lock()
        let available = !resumed
        resumed = true
        lock.unlock()
        return available
    }
}

// MARK: - Store test doubles

private final class FakeNetworkPathMonitor: NetworkPathMonitoring, @unchecked Sendable {
    private let lock = NSLock()
    private var callback: (@Sendable (NetworkPathSnapshot) -> Void)?
    private(set) var startCount = 0
    private(set) var stopCount = 0

    func start(onChange: @escaping @Sendable (NetworkPathSnapshot) -> Void) {
        lock.lock()
        startCount += 1
        callback = onChange
        lock.unlock()
    }

    func stop() {
        lock.lock()
        stopCount += 1
        callback = nil
        lock.unlock()
    }

    func emit(_ snapshot: NetworkPathSnapshot) {
        lock.lock()
        let current = callback
        lock.unlock()
        current?(snapshot)
    }
}

private final class RecordingHTTPTransport: PigeonHTTPTransport {
    let inner = FakeHTTPTransport()
    private(set) var resetCalls = 0

    var baseURL: URL? {
        get { inner.baseURL }
        set { inner.baseURL = newValue }
    }

    var bearerToken: String? {
        get { inner.bearerToken }
        set { inner.bearerToken = newValue }
    }

    func resetConnections() {
        resetCalls += 1
    }

    func snapshot() async throws -> PigeonSnapshot {
        try await inner.snapshot()
    }

    func events(after: Int64, limit: Int) async throws -> EventsBatch {
        try await inner.events(after: after, limit: limit)
    }

    func messages(missionID: String, limit: Int) async throws -> MessageList {
        try await inner.messages(missionID: missionID, limit: limit)
    }

    func artifactPreview(artifactID: String, maxBytes: Int?) async throws -> ArtifactPreview {
        try await inner.artifactPreview(artifactID: artifactID, maxBytes: maxBytes)
    }

    func quotas() async throws -> QuotaList {
        try await inner.quotas()
    }

    func command(_ command: DeviceCommand) async throws -> CommandResponse {
        try await inner.command(command)
    }

    func stop(reason: String, msgID: String) async throws -> StopResponse {
        try await inner.stop(reason: reason, msgID: msgID)
    }

    func pairComplete(code: String, name: String, platform: String) async throws -> PairCompleteResponse {
        try await inner.pairComplete(code: code, name: name, platform: platform)
    }
}

private final class RecordingWSStreaming: PigeonWSStreaming {
    var queued: [AsyncThrowingStream<PigeonWSFrame, Error>] = []
    var requestedAfter: [Int64] = []
    private(set) var cancelCount = 0
    private(set) var resetCount = 0

    func frames(
        baseURL: URL,
        token: String,
        after: Int64
    ) -> AsyncThrowingStream<PigeonWSFrame, Error> {
        requestedAfter.append(after)
        if queued.isEmpty {
            return AsyncThrowingStream { continuation in
                continuation.finish(throwing: PigeonClientError.transport("no fake stream"))
            }
        }
        return queued.removeFirst()
    }

    func cancel() {
        cancelCount += 1
    }

    func resetConnections() {
        resetCount += 1
        cancelCount += 1
    }
}

private final class AsyncTestGate: @unchecked Sendable {
    private let lock = NSLock()
    private var opened = false

    func open() {
        lock.lock()
        opened = true
        lock.unlock()
    }

    func wait() async {
        while true {
            lock.lock()
            let current = opened
            lock.unlock()
            if current { return }
            try? await Task.sleep(nanoseconds: 5_000_000)
        }
    }
}
