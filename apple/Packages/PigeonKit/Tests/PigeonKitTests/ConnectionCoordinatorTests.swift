import XCTest
import Combine
import Foundation
@testable import PigeonKit

/// Pure tests for the WebSocket hot-path de-noise decision, plus a controlled
/// store-level publish-count check that an unchanged heartbeat really produces
/// zero `objectWillChange` emissions.
@MainActor
final class ConnectionCoordinatorTests: XCTestCase {
    private let baseURL = URL(string: "http://127.0.0.1:8787")!
    private let t0 = Date(timeIntervalSince1970: 1_000)

    // MARK: Hello

    func testHelloClearsLastErrorAndOnlyEmitsOnlineWhenNotAlreadyOnline() {
        var coordinator = ConnectionCoordinator()

        let fromConnecting = coordinator.noteHello(current: .connecting, now: t0)
        XCTAssertEqual(fromConnecting.connectionState, .online)
        XCTAssertNil(fromConnecting.lastSyncedAt)
        XCTAssertTrue(fromConnecting.clearsLastError)

        let fromOffline = coordinator.noteHello(current: .offline, now: t0)
        XCTAssertEqual(fromOffline.connectionState, .online)
        XCTAssertNil(fromOffline.lastSyncedAt)
        XCTAssertTrue(fromOffline.clearsLastError)

        let fromUnpaired = coordinator.noteHello(current: .unpaired, now: t0)
        XCTAssertEqual(fromUnpaired.connectionState, .online)
        XCTAssertTrue(fromUnpaired.clearsLastError)

        // Already online: the handshake still clears the error but must not
        // re-publish the connection light or move the sync timestamp.
        let fromOnline = coordinator.noteHello(current: .online, now: t0)
        XCTAssertNil(fromOnline.connectionState)
        XCTAssertNil(fromOnline.lastSyncedAt)
        XCTAssertTrue(fromOnline.clearsLastError)
    }

    // MARK: Online activity / heartbeats

    func testUnchangedHeartbeatEmitsNoConnectionStateAndNoTimestamp() {
        var coordinator = ConnectionCoordinator()
        _ = coordinator.noteHello(current: .connecting, now: t0)

        for second in 1...5 {
            let update = coordinator.noteOnlineActivity(
                current: .online,
                now: t0.addingTimeInterval(TimeInterval(second)),
                stateAdvanced: false
            )
            XCTAssertNil(update.connectionState, "unchanged heartbeat must not re-publish online")
            XCTAssertNil(update.lastSyncedAt, "unchanged heartbeat must not move lastSyncedAt")
            XCTAssertFalse(update.clearsLastError)
            XCTAssertTrue(update.isEmpty)
            XCTAssertEqual(update, .none)
        }
    }

    func testChangedHighWaterRefreshesTimestampEvenWithinThrottleWindow() {
        var coordinator = ConnectionCoordinator()
        _ = coordinator.noteHello(current: .connecting, now: t0)

        let first = coordinator.noteOnlineActivity(
            current: .online, now: t0.addingTimeInterval(1), stateAdvanced: true
        )
        XCTAssertNil(first.connectionState, "already online: only the timestamp changes")
        XCTAssertEqual(first.lastSyncedAt, t0.addingTimeInterval(1))
        XCTAssertFalse(first.isEmpty)

        // A changed high-water/state must refresh even inside the throttle window.
        let advanced = coordinator.noteOnlineActivity(
            current: .online, now: t0.addingTimeInterval(1.2), stateAdvanced: true
        )
        XCTAssertNil(advanced.connectionState)
        XCTAssertEqual(advanced.lastSyncedAt, t0.addingTimeInterval(1.2))

        // The next unchanged heartbeat is silent again.
        let unchanged = coordinator.noteOnlineActivity(
            current: .online, now: t0.addingTimeInterval(1.4), stateAdvanced: false
        )
        XCTAssertTrue(unchanged.isEmpty)
    }

    func testOfflineOrConnectingActivityTransitionsOnlineAndEmitsOneTimestamp() {
        for current in [PigeonConnectionState.offline, .connecting] {
            var coordinator = ConnectionCoordinator()
            let now = t0.addingTimeInterval(7)
            let update = coordinator.noteOnlineActivity(
                current: current, now: now, stateAdvanced: false
            )
            XCTAssertEqual(update.connectionState, .online)
            XCTAssertEqual(update.lastSyncedAt, now)
            XCTAssertFalse(update.clearsLastError)
        }
    }

    func testOnlineActivityAfterResetIsStillSilentForUnchangedHeartbeat() {
        var coordinator = ConnectionCoordinator()
        _ = coordinator.noteHello(current: .connecting, now: t0)
        _ = coordinator.noteOnlineActivity(
            current: .online, now: t0.addingTimeInterval(1), stateAdvanced: true
        )
        coordinator.reset()
        let unchanged = coordinator.noteOnlineActivity(
            current: .online, now: t0.addingTimeInterval(2), stateAdvanced: false
        )
        XCTAssertTrue(unchanged.isEmpty)
    }

    // MARK: Connection transitions

    func testNoteConnectionOnlyEmitsWhenDifferent() {
        var coordinator = ConnectionCoordinator()

        let same = coordinator.noteConnection(current: .online, next: .online)
        XCTAssertNil(same.connectionState)
        XCTAssertNil(same.lastSyncedAt)
        XCTAssertFalse(same.clearsLastError)
        XCTAssertTrue(same.isEmpty)

        let different = coordinator.noteConnection(current: .online, next: .offline)
        XCTAssertEqual(different.connectionState, .offline)
        XCTAssertNil(different.lastSyncedAt)
        XCTAssertFalse(different.clearsLastError)

        let toRevoked = coordinator.noteConnection(current: .offline, next: .revoked)
        XCTAssertEqual(toRevoked.connectionState, .revoked)
    }

    // MARK: Synced timestamp

    func testNoteSyncedForceAlwaysRefreshesAndNonForcedIsThrottled() {
        var coordinator = ConnectionCoordinator(minimumTimestampInterval: 1.0)

        let forced = coordinator.noteSynced(current: .online, now: t0, force: true)
        XCTAssertNil(forced.connectionState)
        XCTAssertEqual(forced.lastSyncedAt, t0)
        XCTAssertFalse(forced.clearsLastError)

        let throttled = coordinator.noteSynced(
            current: .online, now: t0.addingTimeInterval(0.4), force: false
        )
        XCTAssertNil(throttled.lastSyncedAt)
        XCTAssertTrue(throttled.isEmpty)

        let afterInterval = coordinator.noteSynced(
            current: .online, now: t0.addingTimeInterval(1.0), force: false
        )
        XCTAssertEqual(afterInterval.lastSyncedAt, t0.addingTimeInterval(1.0))

        let forcedAgain = coordinator.noteSynced(
            current: .online, now: t0.addingTimeInterval(1.1), force: true
        )
        XCTAssertEqual(forcedAgain.lastSyncedAt, t0.addingTimeInterval(1.1))
    }

    func testNoteSyncedDoesNotTouchConnectionStateAndResetClearsThrottle() {
        var coordinator = ConnectionCoordinator(minimumTimestampInterval: 5.0)
        let update = coordinator.noteSynced(current: .connecting, now: t0, force: true)
        XCTAssertNil(update.connectionState)
        XCTAssertEqual(update.lastSyncedAt, t0)

        let throttled = coordinator.noteSynced(
            current: .connecting, now: t0.addingTimeInterval(1), force: false
        )
        XCTAssertNil(throttled.lastSyncedAt)

        coordinator.reset()
        let afterReset = coordinator.noteSynced(
            current: .connecting, now: t0.addingTimeInterval(1), force: false
        )
        XCTAssertEqual(afterReset.lastSyncedAt, t0.addingTimeInterval(1))
    }

    func testHelloDoesNotMoveTimestampAndDoesNotResetThrottleBookkeeping() {
        var coordinator = ConnectionCoordinator(minimumTimestampInterval: 2.0)
        _ = coordinator.noteSynced(current: .connecting, now: t0, force: true)
        let hello = coordinator.noteHello(current: .online, now: t0.addingTimeInterval(0.2))
        XCTAssertNil(hello.lastSyncedAt)
        XCTAssertNil(hello.connectionState)
        // The previous sync timestamp still governs the throttle.
        let throttled = coordinator.noteSynced(
            current: .online, now: t0.addingTimeInterval(0.5), force: false
        )
        XCTAssertNil(throttled.lastSyncedAt)
    }

    // MARK: Store-level publish count

    func testUnchangedHeartbeatsProduceZeroObjectWillChangePublishes() async throws {
        let http = HeartbeatProbeTransport()
        http.snapshotHandler = { Fixtures.snapshot() }
        http.messagesHandler = { _, _ in Fixtures.emptyMessageList() }
        http.eventsHandler = { after, _ in Fixtures.emptyEvents(after: after) }
        http.quotasHandler = { Fixtures.emptyQuotaList() }
        let ws = FakeWSStreaming()
        let (stream, continuation) = AsyncThrowingStream<PigeonWSFrame, Error>.makeStream()
        ws.queued = [stream]
        let store = PigeonStore(
            http: http, ws: ws,
            tokenStore: InMemoryTokenStore(initial: "token-heartbeat"),
            profileStore: InMemoryProfileStore(baseURL: baseURL, device: device())
        )
        var publishes = 0
        let cancellable = store.objectWillChange.sink { _ in publishes += 1 }
        defer { cancellable.cancel() }

        continuation.yield(helloFrame())
        await store.restore()
        let online = await waitFor { store.connectionState == .online }
        XCTAssertTrue(online, "store did not reach online: \(store.lastErrorMessage ?? "nil")")

        // Wait for every bootstrap/hello side read to settle so later publishes
        // can only come from the frames under test.
        let settled = await waitFor {
            http.quotasCalls >= 1 && http.telemetryCalls >= 1 &&
                http.catalogCalls >= 1 && http.discoveryCalls >= 1
        }
        XCTAssertTrue(settled)
        try await Task.sleep(nanoseconds: 120_000_000)
        let baseline = publishes
        let syncedBefore = store.lastSyncedAt
        XCTAssertNotNil(syncedBefore)
        XCTAssertEqual(store.state.highWater, 42)

        for index in 0..<6 {
            continuation.yield(.heartbeat(WSHeartbeatFrame(
                type: "heartbeat", v: "0.1", streamID: "stream-alpha",
                highWater: 42, at: "2026-12-30T00:00:0\(index + 1)Z"
            )))
        }
        try await Task.sleep(nanoseconds: 200_000_000)
        XCTAssertEqual(
            publishes, baseline,
            "unchanged heartbeats must not publish state/connection/timestamp"
        )
        XCTAssertEqual(store.connectionState, .online)
        XCTAssertEqual(store.lastSyncedAt, syncedBefore)
        XCTAssertEqual(store.state.highWater, 42)

        // A heartbeat that advances the high-water mark must refresh the light.
        continuation.yield(.heartbeat(WSHeartbeatFrame(
            type: "heartbeat", v: "0.1", streamID: "stream-alpha",
            highWater: 43, at: "2026-12-30T00:00:09Z"
        )))
        let advanced = await waitFor {
            store.state.highWater == 43 && store.lastSyncedAt != syncedBefore
        }
        XCTAssertTrue(advanced, "an advancing heartbeat must publish")
        XCTAssertGreaterThan(publishes, baseline)

        continuation.finish()
        store.unpairLocal()
    }

    func testHelloClearsErrorWithoutRepublishingConnectionState() async throws {
        let http = HeartbeatProbeTransport()
        http.snapshotHandler = { Fixtures.snapshot() }
        http.messagesHandler = { _, _ in Fixtures.emptyMessageList() }
        http.eventsHandler = { after, _ in Fixtures.emptyEvents(after: after) }
        http.quotasHandler = { Fixtures.emptyQuotaList() }
        let ws = FakeWSStreaming()
        let (stream, continuation) = AsyncThrowingStream<PigeonWSFrame, Error>.makeStream()
        ws.queued = [stream]
        let store = PigeonStore(
            http: http, ws: ws,
            tokenStore: InMemoryTokenStore(initial: "token-hello"),
            profileStore: InMemoryProfileStore(baseURL: baseURL, device: device())
        )
        continuation.yield(helloFrame())
        await store.restore()
        let online = await waitFor { store.connectionState == .online }
        XCTAssertTrue(online)
        // A second hello on an already-online socket is a pure de-noise frame.
        let syncedBefore = store.lastSyncedAt
        continuation.yield(helloFrame())
        try await Task.sleep(nanoseconds: 100_000_000)
        XCTAssertEqual(store.connectionState, .online)
        XCTAssertEqual(store.lastSyncedAt, syncedBefore)

        continuation.finish()
        store.unpairLocal()
    }

    // MARK: Helpers

    private func waitFor(_ timeout: TimeInterval = 4, _ condition: @escaping () -> Bool) async -> Bool {
        let deadline = Date().addingTimeInterval(timeout)
        while Date() < deadline {
            if condition() { return true }
            try? await Task.sleep(nanoseconds: 20_000_000)
        }
        return condition()
    }

    private func helloFrame() -> PigeonWSFrame {
        .hello(WSHelloFrame(
            type: "hello", v: "0.1", streamID: "stream-alpha", after: 42, highWater: 42
        ))
    }

    private func device() -> DeviceView {
        Fixtures.decode(DeviceView.self, """
        {"id":"dev_1","name":"test mac","platform":"macos","active":true}
        """)
    }
}

/// Minimal transport that records the bootstrap/hello side reads so the
/// publish-count test can wait for them to settle. Only the protocol members
/// without defaults need real implementations.
private final class HeartbeatProbeTransport: PigeonHTTPTransport {
    enum Failure: Error { case unimplemented(String) }

    var baseURL: URL?
    var bearerToken: String?

    var snapshotCalls = 0
    var messageCalls = 0
    var eventsCalls = 0
    var quotasCalls = 0
    var telemetryCalls = 0
    var catalogCalls = 0
    var discoveryCalls = 0

    var snapshotHandler: (() async throws -> PigeonSnapshot)?
    var messagesHandler: ((String, Int) async throws -> MessageList)?
    var eventsHandler: ((Int64, Int) async throws -> EventsBatch)?
    var quotasHandler: (() async throws -> QuotaList)?

    func snapshot() async throws -> PigeonSnapshot {
        snapshotCalls += 1
        guard let snapshotHandler else { throw Failure.unimplemented("snapshot") }
        return try await snapshotHandler()
    }

    func events(after: Int64, limit: Int) async throws -> EventsBatch {
        eventsCalls += 1
        guard let eventsHandler else { throw Failure.unimplemented("events") }
        return try await eventsHandler(after, limit)
    }

    func messages(missionID: String, limit: Int) async throws -> MessageList {
        messageCalls += 1
        guard let messagesHandler else { throw Failure.unimplemented("messages") }
        return try await messagesHandler(missionID, limit)
    }

    func artifactPreview(artifactID: String, maxBytes: Int?) async throws -> ArtifactPreview {
        throw Failure.unimplemented("artifactPreview")
    }

    func quotas() async throws -> QuotaList {
        quotasCalls += 1
        guard let quotasHandler else { throw Failure.unimplemented("quotas") }
        return try await quotasHandler()
    }

    func telemetry() async throws -> TelemetryList {
        telemetryCalls += 1
        return .empty
    }

    func fetchEngineCatalog(refresh: Bool) async throws -> EngineCatalog {
        catalogCalls += 1
        return .empty
    }

    func fetchDiscoveredProjects() async throws -> DiscoveredProjectList {
        discoveryCalls += 1
        return DiscoveredProjectList()
    }

    func command(_ command: DeviceCommand) async throws -> CommandResponse {
        throw Failure.unimplemented("command")
    }

    func stop(reason: String, msgID: String) async throws -> StopResponse {
        throw Failure.unimplemented("stop")
    }

    func pairComplete(code: String, name: String, platform: String) async throws -> PairCompleteResponse {
        throw Failure.unimplemented("pairComplete")
    }
}
