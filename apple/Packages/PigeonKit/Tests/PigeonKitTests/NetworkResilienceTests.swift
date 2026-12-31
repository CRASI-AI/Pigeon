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

    // MARK: P0-06 read/control transport isolation and P0-05 HTTP epoch

    private let quotaJSON = """
    {"v":"0.1","generated_at":"2026-12-25T08:00:00Z","quotas":[]}
    """

    private let stopJSON = """
    {"v":"0.1","status":"ok","stream_id":"stream-alpha","epoch":3,"stopped":true,"rev":8}
    """

    private func makeIsolatedHTTPClient(
        handler: @escaping StubSuspendableHandler
    ) -> (
        client: PigeonHTTPClient, readSession: URLSession,
        controlSession: URLSession, host: String
    ) {
        let host = "isolation-\(UUID().uuidString.lowercased()).invalid"
        StubURLProtocolRegistry.shared.registerSuspendable(host: host, handler: handler)
        let readConfiguration = URLSessionConfiguration.ephemeral
        readConfiguration.protocolClasses = [StubURLProtocol.self]
        let controlConfiguration = URLSessionConfiguration.ephemeral
        controlConfiguration.protocolClasses = [StubURLProtocol.self]
        let readSession = URLSession(configuration: readConfiguration)
        let controlSession = URLSession(configuration: controlConfiguration)
        let client = PigeonHTTPClient(
            baseURL: URL(string: "http://\(host)"),
            bearerToken: "test-token",
            session: readSession,
            controlSession: controlSession,
            retryDelaysNanoseconds: [1_000_000, 1_000_000]
        )
        return (client, readSession, controlSession, host)
    }

    /// An idempotent GET retry must stay on the same read session: it must not
    /// reset/cancel an in-flight read (snapshot) or an in-flight control stop.
    func testHTTPGetRetryNeverResetsReadSessionOrCancelsInFlightControlStop() async throws {
        let lock = NSLock()
        var quotaAttempts = 0
        let configured = makeIsolatedHTTPClient { request, _ in
            switch request.path {
            case "/v0/stop", "/v0/snapshot":
                return .suspend
            case "/v0/quotas":
                lock.lock()
                quotaAttempts += 1
                let attempt = quotaAttempts
                lock.unlock()
                if attempt == 1 { throw URLError(.networkConnectionLost) }
                return .respond(status: 200, data: Data(self.quotaJSON.utf8))
            default:
                return .respond(status: 200, data: Data("{}".utf8))
            }
        }
        defer {
            configured.readSession.invalidateAndCancel()
            configured.controlSession.invalidateAndCancel()
            StubURLProtocolRegistry.shared.remove(host: configured.host)
        }

        let stopTask = Task { try await configured.client.stop(reason: "hold", msgID: "stop_hold") }
        let stopSuspended = await waitFor {
            StubURLProtocolRegistry.shared.pendingCount(host: configured.host, path: "/v0/stop") == 1
        }
        XCTAssertTrue(stopSuspended)

        let snapshotTask = Task { try await configured.client.snapshot() }
        let snapshotSuspended = await waitFor {
            StubURLProtocolRegistry.shared.pendingCount(host: configured.host, path: "/v0/snapshot") == 1
        }
        XCTAssertTrue(snapshotSuspended)

        let quotaTask = Task { try await configured.client.quotas() }
        let quotas = try await quotaTask.value
        XCTAssertTrue(quotas.quotas.isEmpty)
        let quotaRetried = await waitFor { quotaAttempts == 2 }
        XCTAssertTrue(quotaRetried)

        // The GET retry did not reset the read session (the in-flight
        // snapshot would have been cancelled) and never touched the control
        // session (the stop would have been cancelled).
        XCTAssertEqual(
            StubURLProtocolRegistry.shared.pendingCount(host: configured.host, path: "/v0/snapshot"), 1,
            "idempotent GET retry must not reset the read session"
        )
        XCTAssertEqual(
            StubURLProtocolRegistry.shared.pendingCount(host: configured.host, path: "/v0/stop"), 1,
            "idempotent GET retry must not touch the control session"
        )

        XCTAssertTrue(StubURLProtocolRegistry.shared.resume(
            host: configured.host, path: "/v0/stop",
            status: 200, data: Data(stopJSON.utf8)
        ))
        let stopResponse = try await stopTask.value
        XCTAssertEqual(stopResponse.status, "ok")
        XCTAssertTrue(stopResponse.stopped)
        XCTAssertTrue(StubURLProtocolRegistry.shared.resume(
            host: configured.host, path: "/v0/snapshot",
            status: 200, data: Data(Fixtures.snapshotJSON.utf8)
        ))
        let snapshot = try await snapshotTask.value
        XCTAssertEqual(snapshot.streamID, "stream-alpha")

        let recorded = StubURLProtocolRegistry.shared.requests(host: configured.host)
        XCTAssertEqual(recorded.filter { request in request.path == "/v0/quotas" }.count, 2)
        XCTAssertEqual(recorded.filter { request in request.path == "/v0/stop" }.count, 1)
        XCTAssertEqual(recorded.filter { request in request.path == "/v0/snapshot" }.count, 1)
    }

    /// `resetConnections()` rebuilds/cancels only the read session. A held
    /// snapshot fails with CancellationError while a held stop on the control
    /// session survives and completes normally.
    func testResetConnectionsCancelsReadRequestsWithoutTouchingControlStop() async throws {
        let configured = makeIsolatedHTTPClient { request, _ in
            switch request.path {
            case "/v0/stop", "/v0/snapshot":
                return .suspend
            case "/v0/quotas":
                return .respond(status: 200, data: Data(self.quotaJSON.utf8))
            default:
                return .respond(status: 200, data: Data("{}".utf8))
            }
        }
        defer {
            configured.readSession.invalidateAndCancel()
            configured.controlSession.invalidateAndCancel()
            StubURLProtocolRegistry.shared.remove(host: configured.host)
        }

        let stopTask = Task { try await configured.client.stop(reason: "hold", msgID: "stop_hold") }
        let stopSuspended = await waitFor {
            StubURLProtocolRegistry.shared.pendingCount(host: configured.host, path: "/v0/stop") == 1
        }
        XCTAssertTrue(stopSuspended)

        let snapshotTask = Task { try await configured.client.snapshot() }
        let snapshotSuspended = await waitFor {
            StubURLProtocolRegistry.shared.pendingCount(host: configured.host, path: "/v0/snapshot") == 1
        }
        XCTAssertTrue(snapshotSuspended)

        configured.client.resetConnections()

        do {
            _ = try await snapshotTask.value
            XCTFail("the read session must be cancelled by resetConnections")
        } catch is CancellationError {
            // Expected: only the read request was cancelled.
        } catch {
            XCTFail("expected CancellationError for read request, got \(error)")
        }
        await waitFor(1) {
            StubURLProtocolRegistry.shared.pendingCount(host: configured.host, path: "/v0/snapshot") == 0
        }
        XCTAssertEqual(
            StubURLProtocolRegistry.shared.pendingCount(host: configured.host, path: "/v0/stop"), 1,
            "resetConnections must never touch the control stop"
        )

        XCTAssertTrue(StubURLProtocolRegistry.shared.resume(
            host: configured.host, path: "/v0/stop",
            status: 200, data: Data(stopJSON.utf8)
        ))
        let stopResponse = try await stopTask.value
        XCTAssertEqual(stopResponse.status, "ok")

        // The rebuilt read session still uses the injected URLProtocol config.
        let quotas = try await configured.client.quotas()
        XCTAssertTrue(quotas.quotas.isEmpty)
        let snapshotRequests = StubURLProtocolRegistry.shared.requests(host: configured.host)
            .filter { request in request.path == "/v0/snapshot" }
        XCTAssertEqual(snapshotRequests.count, 1, "cancelled read must not retry")
    }

    /// `setPairingEpoch` is monotonic and fails every in-flight request from
    /// the old epoch fast with `.pairingEpochChanged` (never a stale 401 or a
    /// plain CancellationError). New-epoch requests work normally.
    func testSetPairingEpochIsMonotonicAndRejectsStaleInFlightRequests() async throws {
        let lock = NSLock()
        var snapshotAttempts = 0
        var commandAttempts = 0
        let configured = makeIsolatedHTTPClient { request, _ in
            switch request.path {
            case "/v0/snapshot":
                lock.lock()
                snapshotAttempts += 1
                let attempt = snapshotAttempts
                lock.unlock()
                if attempt == 1 { return .suspend }
                return .respond(status: 200, data: Data(Fixtures.snapshotJSON.utf8))
            case "/v0/commands":
                lock.lock()
                commandAttempts += 1
                let attempt = commandAttempts
                lock.unlock()
                if attempt == 1 { return .suspend }
                return .respond(
                    status: 200, data: Data("{\"v\":\"0.1\",\"status\":\"ok\"}".utf8)
                )
            case "/v0/quotas":
                return .respond(status: 200, data: Data(self.quotaJSON.utf8))
            default:
                return .respond(status: 200, data: Data("{}".utf8))
            }
        }
        defer {
            configured.readSession.invalidateAndCancel()
            configured.controlSession.invalidateAndCancel()
            StubURLProtocolRegistry.shared.remove(host: configured.host)
        }

        XCTAssertEqual(configured.client.pairingEpoch, 0)
        let snapshotTask = Task { try await configured.client.snapshot() }
        let stopTask = Task {
            try await configured.client.command(DeviceCommand(
                msgID: "cmd_epoch_hold", action: CommandAction.post, expectedRev: 5,
                missionID: "mis_alpha", text: "old epoch"
            ))
        }
        let bothSuspended = await waitFor {
            StubURLProtocolRegistry.shared.pendingCount(host: configured.host, path: "/v0/snapshot") == 1 &&
                StubURLProtocolRegistry.shared.pendingCount(host: configured.host, path: "/v0/commands") == 1
        }
        XCTAssertTrue(bothSuspended)

        configured.client.setPairingEpoch(5)
        XCTAssertEqual(configured.client.pairingEpoch, 5)

        do {
            _ = try await snapshotTask.value
            XCTFail("stale read request must fail")
        } catch let error as PigeonClientError {
            XCTAssertTrue(
                error.isPairingEpochChanged,
                "stale read must map to pairingEpochChanged, got \(error)"
            )
        } catch {
            XCTFail("expected pairingEpochChanged for read, got \(error)")
        }
        do {
            _ = try await stopTask.value
            XCTFail("stale command must fail")
        } catch let error as PigeonClientError {
            XCTAssertTrue(
                error.isPairingEpochChanged,
                "stale command must map to pairingEpochChanged, got \(error)"
            )
        } catch {
            XCTFail("expected pairingEpochChanged for command, got \(error)")
        }

        // Non-increasing epochs are ignored.
        configured.client.setPairingEpoch(3)
        XCTAssertEqual(configured.client.pairingEpoch, 5)
        configured.client.setPairingEpoch(5)
        XCTAssertEqual(configured.client.pairingEpoch, 5)

        // Requests for the new epoch use the rebuilt sessions normally.
        let quotas = try await configured.client.quotas()
        XCTAssertTrue(quotas.quotas.isEmpty)
        let snapshot = try await configured.client.snapshot()
        XCTAssertEqual(snapshot.streamID, "stream-alpha")
        let response = try await configured.client.command(DeviceCommand(
            msgID: "cmd_epoch_fresh", action: CommandAction.post, expectedRev: 5,
            missionID: "mis_alpha", text: "new epoch"
        ))
        XCTAssertEqual(response.status, "ok")

        configured.client.setPairingEpoch(6)
        XCTAssertEqual(configured.client.pairingEpoch, 6)
    }

    /// End-to-end P0-05: a real PigeonHTTPClient + PigeonStore request for
    /// pairing A that is suspended when the user repairs to server B must be
    /// invalidated; a late 401 from A can never clear B's credentials or state.
    func testStoreRepairingIsolatesSuspendedHTTPRequestFromNewServer() async throws {
        let hostA = "pairing-a-\(UUID().uuidString.lowercased()).invalid"
        let hostB = "pairing-b-\(UUID().uuidString.lowercased()).invalid"
        let bSnapshotJSON = Fixtures.snapshotJSON
            .replacingOccurrences(of: "stream-alpha", with: "stream-beta")
            .replacingOccurrences(of: "mis_alpha", with: "mis_beta")
            .replacingOccurrences(of: "\"high_water\": 42", with: "\"high_water\": 7")
            .replacingOccurrences(of: "Alpha mission", with: "B mission")
        let bMessagesJSON = """
        {"v":"0.1","stream_id":"stream-beta","mission_id":"mis_beta","limit":100,
         "high_water":7,"has_more":false,"messages":[]}
        """
        let bEventsJSON = """
        {"v":"0.1","stream_id":"stream-beta","after":7,"high_water":7,
         "has_more":false,"events":[]}
        """
        let pairJSON = """
        {"v":"0.1","device":{"id":"dev_b","name":"B mac","platform":"macos","active":true},
         "token":"pair-token-b"}
        """
        StubURLProtocolRegistry.shared.registerSuspendable(host: hostA) { request, _ in
            if request.path == "/v0/snapshot" { return .suspend }
            return .respond(status: 200, data: Data("{\"v\":\"0.1\"}".utf8))
        }
        StubURLProtocolRegistry.shared.registerSuspendable(host: hostB) { request, _ in
            switch (request.method, request.path) {
            case ("POST", "/v0/pair/complete"):
                return .respond(status: 200, data: Data(pairJSON.utf8))
            case ("GET", "/v0/snapshot"):
                return .respond(status: 200, data: Data(bSnapshotJSON.utf8))
            case ("GET", "/v0/missions/mis_beta/messages"):
                return .respond(status: 200, data: Data(bMessagesJSON.utf8))
            case ("GET", "/v0/events"):
                return .respond(status: 200, data: Data(bEventsJSON.utf8))
            case ("GET", "/v0/quotas"):
                return .respond(status: 200, data: Data(self.quotaJSON.utf8))
            case ("GET", "/v0/telemetry"):
                return .respond(
                    status: 200,
                    data: Data("{\"v\":\"0.1\",\"generated_at\":\"\",\"telemetry\":[]}".utf8)
                )
            case ("GET", "/v0/engines/catalog"):
                return .respond(
                    status: 200,
                    data: Data("{\"v\":\"0.1\",\"generated_at\":\"\",\"engines\":[]}".utf8)
                )
            default:
                return .respond(
                    status: 200,
                    data: Data("{\"v\":\"0.1\",\"generated_at\":\"\",\"projects\":[]}".utf8)
                )
            }
        }
        let configuration = URLSessionConfiguration.ephemeral
        configuration.protocolClasses = [StubURLProtocol.self]
        let readSession = URLSession(configuration: configuration)
        let controlConfiguration = URLSessionConfiguration.ephemeral
        controlConfiguration.protocolClasses = [StubURLProtocol.self]
        let controlSession = URLSession(configuration: controlConfiguration)
        let client = PigeonHTTPClient(
            session: readSession,
            controlSession: controlSession,
            retryDelaysNanoseconds: [1_000_000]
        )
        let ws = RecordingWSStreaming()
        let (stream, continuation) = AsyncThrowingStream<PigeonWSFrame, Error>.makeStream()
        continuation.yield(.hello(WSHelloFrame(
            type: "hello", v: "0.1", streamID: "stream-beta", after: 7, highWater: 7
        )))
        ws.queued = [stream]
        let tokens = InMemoryTokenStore(initial: "token-a")
        let profiles = InMemoryProfileStore(
            baseURL: URL(string: "http://\(hostA)")!, device: deviceFixture()
        )
        let store = PigeonStore(
            http: client, ws: ws, tokenStore: tokens, profileStore: profiles
        )
        defer {
            StubURLProtocolRegistry.shared.remove(host: hostA)
            StubURLProtocolRegistry.shared.remove(host: hostB)
            readSession.invalidateAndCancel()
            controlSession.invalidateAndCancel()
        }

        await store.restore()
        let aSuspended = await waitFor {
            StubURLProtocolRegistry.shared.pendingCount(host: hostA, path: "/v0/snapshot") == 1 &&
                store.pairingEpoch == 1 && client.pairingEpoch == 1
        }
        XCTAssertTrue(aSuspended)
        let epochA = store.pairingEpoch

        store.unpairLocal()
        XCTAssertEqual(store.pairingEpoch, 2)
        let paired = await store.pair(
            serverURL: "http://\(hostB)", code: "code-b", deviceName: "B mac", platform: "macos"
        )
        XCTAssertTrue(paired)
        let bOnline = await waitFor {
            store.connectionState == .online && tokens.load() == "pair-token-b"
        }
        XCTAssertTrue(
            bOnline,
            "pairing B did not hydrate: state=\(store.connectionState) " +
                "error=\(store.lastErrorMessage ?? "nil") " +
                "discovered=\(store.discoveredProjectsError ?? "nil")"
        )
        XCTAssertGreaterThan(store.pairingEpoch, epochA)
        XCTAssertEqual(store.pairingEpoch, 3)
        XCTAssertEqual(store.serverURL?.absoluteString, "http://\(hostB)")
        XCTAssertEqual(client.bearerToken, "pair-token-b")
        XCTAssertEqual(client.baseURL?.absoluteString, "http://\(hostB)")
        XCTAssertEqual(store.state.streamID, "stream-beta")
        XCTAssertEqual(store.missions.map(\.id), ["mis_beta"])
        XCTAssertEqual(store.missions.first?.title, "B mission")
        XCTAssertNil(store.lastErrorMessage)

        // The old pairing's HTTP session was invalidated when the epoch
        // advanced, so a late 401 for pairing A cannot even be delivered.
        let deliveredLate401 = StubURLProtocolRegistry.shared.resume(
            host: hostA, path: "/v0/snapshot", status: 401,
            data: Data("{\"error\":{\"code\":\"UNAUTHENTICATED\",\"message\":\"revoked\"}}".utf8)
        )
        XCTAssertFalse(
            deliveredLate401,
            "request from the old pairing should have been invalidated with its session"
        )
        try await Task.sleep(nanoseconds: 150_000_000)
        XCTAssertEqual(tokens.load(), "pair-token-b")
        XCTAssertEqual(client.bearerToken, "pair-token-b")
        XCTAssertNotNil(store.state.control)
        XCTAssertEqual(store.connectionState, .online)
        XCTAssertEqual(store.missions.map(\.id), ["mis_beta"])
        XCTAssertNil(store.lastErrorMessage)

        continuation.finish()
        store.unpairLocal()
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

private enum StubHTTPOutcome {
    case respond(status: Int, data: Data)
    case fail(Error)
    case suspend
}

private typealias StubSuspendableHandler = (CapturedHTTPRequest, Int) throws -> StubHTTPOutcome

private final class StubPendingResponse: @unchecked Sendable {
    private let lock = NSLock()
    private var responder: ((StubHTTPOutcome) -> Void)?

    init(responder: @escaping (StubHTTPOutcome) -> Void) {
        self.responder = responder
    }

    func resume(_ outcome: StubHTTPOutcome) {
        lock.lock()
        let current = responder
        responder = nil
        lock.unlock()
        current?(outcome)
    }
}

private final class StubURLProtocolRegistry: @unchecked Sendable {
    static let shared = StubURLProtocolRegistry()

    private let lock = NSLock()
    private var handlers: [String: StubHTTPHandler] = [:]
    private var suspendableHandlers: [String: StubSuspendableHandler] = [:]
    private var attempts: [String: Int] = [:]
    private var recorded: [String: [CapturedHTTPRequest]] = [:]
    private var pending: [String: [String: [UUID: StubPendingResponse]]] = [:]
    private var pendingOrder: [String: [String: [UUID]]] = [:]

    func register(host: String, handler: @escaping StubHTTPHandler) {
        lock.lock()
        handlers[host] = handler
        suspendableHandlers.removeValue(forKey: host)
        attempts[host] = 0
        recorded[host] = []
        pending.removeValue(forKey: host)
        pendingOrder.removeValue(forKey: host)
        lock.unlock()
    }

    func registerSuspendable(host: String, handler: @escaping StubSuspendableHandler) {
        lock.lock()
        suspendableHandlers[host] = handler
        handlers.removeValue(forKey: host)
        attempts[host] = 0
        recorded[host] = []
        pending.removeValue(forKey: host)
        pendingOrder.removeValue(forKey: host)
        lock.unlock()
    }

    func handle(_ request: CapturedHTTPRequest) throws -> StubHTTPOutcome {
        guard let host = request.url.host else { throw URLError(.badURL) }
        lock.lock()
        let nextAttempt = (attempts[host] ?? 0) + 1
        attempts[host] = nextAttempt
        recorded[host, default: []].append(request)
        let simple = handlers[host]
        let suspendable = suspendableHandlers[host]
        lock.unlock()
        if let suspendable {
            return try suspendable(request, nextAttempt)
        }
        guard let simple else { throw URLError(.badURL) }
        let (status, data) = try simple(request, nextAttempt)
        return .respond(status: status, data: data)
    }

    func activate(
        host: String, path: String, responder: @escaping (StubHTTPOutcome) -> Void
    ) -> UUID {
        let token = UUID()
        let pendingResponse = StubPendingResponse(responder: responder)
        lock.lock()
        var byPath = pending[host] ?? [:]
        var byToken = byPath[path] ?? [:]
        byToken[token] = pendingResponse
        byPath[path] = byToken
        pending[host] = byPath
        var orderByPath = pendingOrder[host] ?? [:]
        var order = orderByPath[path] ?? []
        order.append(token)
        orderByPath[path] = order
        pendingOrder[host] = orderByPath
        lock.unlock()
        return token
    }

    func cancelPending(host: String, path: String, token: UUID) {
        lock.lock()
        pending[host]?[path]?.removeValue(forKey: token)
        pendingOrder[host]?[path]?.removeAll { item in item == token }
        lock.unlock()
    }

    func pendingCount(host: String, path: String) -> Int {
        lock.lock()
        defer { lock.unlock() }
        return pending[host]?[path]?.count ?? 0
    }

    @discardableResult
    func resume(host: String, path: String, status: Int, data: Data) -> Bool {
        resume(host: host, path: path, outcome: .respond(status: status, data: data))
    }

    @discardableResult
    func resume(host: String, path: String, error: Error) -> Bool {
        resume(host: host, path: path, outcome: .fail(error))
    }

    private func resume(host: String, path: String, outcome: StubHTTPOutcome) -> Bool {
        lock.lock()
        var order = pendingOrder[host]?[path] ?? []
        var selected: StubPendingResponse?
        while !order.isEmpty, selected == nil {
            let token = order.removeFirst()
            selected = pending[host]?[path]?.removeValue(forKey: token)
        }
        pendingOrder[host]?[path] = order
        lock.unlock()
        guard let selected else { return false }
        selected.resume(outcome)
        return true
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
        suspendableHandlers.removeValue(forKey: host)
        attempts.removeValue(forKey: host)
        recorded.removeValue(forKey: host)
        pending.removeValue(forKey: host)
        pendingOrder.removeValue(forKey: host)
        lock.unlock()
    }
}

private final class StubURLProtocol: URLProtocol {
    override class func canInit(with request: URLRequest) -> Bool { true }

    override class func canonicalRequest(for request: URLRequest) -> URLRequest { request }

    private let stateLock = NSLock()
    private var cancelled = false
    private var pendingToken: UUID?
    private var pendingHost: String?
    private var pendingPath: String?

    override func startLoading() {
        guard let url = request.url else {
            deliver(.fail(URLError(.badURL)))
            return
        }
        guard let host = url.host else {
            deliver(.fail(URLError(.badURL)))
            return
        }
        let captured = CapturedHTTPRequest(
            method: request.httpMethod ?? "GET",
            url: url,
            body: Self.body(of: request),
            authorization: request.value(forHTTPHeaderField: "Authorization")
        )
        do {
            let outcome = try StubURLProtocolRegistry.shared.handle(captured)
            switch outcome {
            case .respond, .fail:
                deliver(outcome)
            case .suspend:
                let token = StubURLProtocolRegistry.shared.activate(
                    host: host, path: url.path
                ) { [weak self] resumed in
                    self?.deliver(resumed)
                }
                stateLock.lock()
                pendingToken = token
                pendingHost = host
                pendingPath = url.path
                stateLock.unlock()
            }
        } catch {
            deliver(.fail(error))
        }
    }

    override func stopLoading() {
        stateLock.lock()
        cancelled = true
        let token = pendingToken
        let host = pendingHost
        let path = pendingPath
        pendingToken = nil
        stateLock.unlock()
        if let token, let host, let path {
            StubURLProtocolRegistry.shared.cancelPending(
                host: host, path: path, token: token
            )
        }
    }

    private func deliver(_ outcome: StubHTTPOutcome) {
        stateLock.lock()
        let isCancelled = cancelled
        let url = request.url
        stateLock.unlock()
        guard !isCancelled else { return }
        switch outcome {
        case .respond(let status, let data):
            guard let url, let response = HTTPURLResponse(
                url: url,
                statusCode: status,
                httpVersion: "HTTP/1.1",
                headerFields: ["Content-Type": "application/json"]
            ) else {
                client?.urlProtocol(self, didFailWithError: URLError(.badServerResponse))
                return
            }
            client?.urlProtocol(self, didReceive: response, cacheStoragePolicy: .notAllowed)
            client?.urlProtocol(self, didLoad: data)
            client?.urlProtocolDidFinishLoading(self)
        case .fail(let error):
            client?.urlProtocol(self, didFailWithError: error)
        case .suspend:
            break
        }
    }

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
