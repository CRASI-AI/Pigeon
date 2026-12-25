import XCTest
import Security
@testable import PigeonKit

@MainActor
final class PigeonStoreTests: XCTestCase {
    private let baseURL = URL(string: "http://127.0.0.1:8787")!

    private func waitFor(_ timeout: TimeInterval = 5, _ condition: @escaping () -> Bool) async -> Bool {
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
        let json = """
        {"id":"dev_1","name":"test mac","platform":"macos","active":true}
        """
        return Fixtures.decode(DeviceView.self, json)
    }

    private func stoppedSnapshot() -> PigeonSnapshot {
        let json = Fixtures.snapshotJSON
            .replacingOccurrences(of: "\"epoch\": 3", with: "\"epoch\": 4")
            .replacingOccurrences(of: "\"stopped\": false", with: "\"stopped\": true")
            .replacingOccurrences(of: "\"rev\": 7", with: "\"rev\": 8")
        return Fixtures.decode(PigeonSnapshot.self, json)
    }

    func testOfflineShowsLastSyncAndHardBlocksEveryWrite() async {
        let http = FakeHTTPTransport()
        http.snapshotHandler = { Fixtures.snapshot() }
        http.messagesHandler = { _, _ in Fixtures.emptyMessageList() }
        http.eventsHandler = { after, _ in Fixtures.emptyEvents(after: after) }
        http.quotasHandler = { Fixtures.emptyQuotaList() }
        let ws = FakeWSStreaming()
        ws.queued = [FakeWSStreaming.stream(frames: [helloFrame()])]
        let tokens = InMemoryTokenStore(initial: "token-offline")
        let profiles = InMemoryProfileStore(baseURL: baseURL, device: device())
        let store = PigeonStore(http: http, ws: ws, tokenStore: tokens, profileStore: profiles)

        await store.restore()
        let reachedOffline = await waitFor { store.connectionState == .offline }
        XCTAssertTrue(reachedOffline)

        let summary = store.offlineSummary ?? ""
        XCTAssertTrue(summary.hasPrefix("离线 · 最后同步 "))
        XCTAssertNotNil(store.lastSyncedAt)
        XCTAssertFalse(store.canWrite)
        XCTAssertEqual(store.state.control?.streamID, "stream-alpha")

        let commandsBefore = http.commandCalls.count
        let posted = await store.postMessage(missionID: "mis_alpha", text: "must not be queued")
        XCTAssertFalse(posted)
        XCTAssertEqual(http.commandCalls.count, commandsBefore)
        XCTAssertEqual(store.lastCommandErrorMessage, "当前离线")
        let created = await store.createMission(title: "offline", workspaceKey: "repo:offline")
        XCTAssertFalse(created)
        XCTAssertEqual(http.commandCalls.count, commandsBefore)
        let stopped = await store.stop(reason: "offline")
        XCTAssertFalse(stopped)
        XCTAssertEqual(http.stopCalls, 0)

        store.unpairLocal()
        XCTAssertEqual(store.connectionState, .unpaired)
        XCTAssertFalse(store.canWrite)
        XCTAssertNil(tokens.load())
    }

    func testUnauthorizedClearsTokenStateDisconnectsAndEntersRevoked() async {
        let http = FakeHTTPTransport()
        http.snapshotHandler = { throw PigeonClientError.unauthorized(code: "UNAUTHENTICATED", message: "device revoked") }
        let ws = FakeWSStreaming()
        let tokens = InMemoryTokenStore(initial: "token-that-was-revoked")
        let profiles = InMemoryProfileStore(baseURL: baseURL, device: device())
        let store = PigeonStore(http: http, ws: ws, tokenStore: tokens, profileStore: profiles)

        await store.restore()
        let reachedRevoked = await waitFor { store.connectionState == .revoked }
        XCTAssertTrue(reachedRevoked)
        XCTAssertNil(tokens.load())
        XCTAssertNil(http.bearerToken)
        XCTAssertNil(store.state.control)
        XCTAssertTrue(store.state.messagesByMission.isEmpty)
        XCTAssertNil(store.pairedDevice)
        XCTAssertNil(profiles.loadDevice())
        XCTAssertTrue(store.connectionState.needsPairing)
        XCTAssertGreaterThan(ws.cancelCount, 0)
        XCTAssertFalse(store.canWrite)
        XCTAssertTrue(store.lastErrorMessage?.contains("401") ?? false)

        // The write gate must remain closed and must not call the server.
        let before = http.commandCalls.count
        let posted = await store.postMessage(missionID: "mis_alpha", text: "no")
        XCTAssertFalse(posted)
        XCTAssertEqual(http.commandCalls.count, before)
    }

    func testPairStoresTokenOnlyInTokenStoreAndHydratesInOrder() async {
        let http = FakeHTTPTransport()
        http.pairHandler = { _, _, _ in
            Fixtures.decode(PairCompleteResponse.self, """
            {"v":"0.1","device":{"id":"dev_9","name":"paired mac","platform":"macos","active":true},
             "token":"one-time-pair-token"}
            """)
        }
        http.snapshotHandler = { Fixtures.snapshot() }
        http.messagesHandler = { _, _ in Fixtures.emptyMessageList() }
        http.eventsHandler = { after, _ in Fixtures.emptyEvents(after: after) }
        http.quotasHandler = { Fixtures.emptyQuotaList() }
        let ws = FakeWSStreaming()
        ws.queued = [FakeWSStreaming.stream(frames: [helloFrame()])]
        let tokens = InMemoryTokenStore()
        let profiles = InMemoryProfileStore()
        let store = PigeonStore(http: http, ws: ws, tokenStore: tokens, profileStore: profiles)

        let paired = await store.pair(
            serverURL: "http://127.0.0.1:8787/", code: "one-time-code",
            deviceName: "paired mac", platform: "macos"
        )
        XCTAssertTrue(paired)
        let hydrated = await waitFor { store.state.control != nil }
        XCTAssertTrue(hydrated)
        XCTAssertEqual(tokens.load(), "one-time-pair-token")
        XCTAssertEqual(http.bearerToken, "one-time-pair-token")
        XCTAssertEqual(profiles.loadBaseURL()?.absoluteString, "http://127.0.0.1:8787")
        XCTAssertEqual(store.pairedDevice?.name, "paired mac")
        XCTAssertEqual(store.serverURL?.absoluteString, "http://127.0.0.1:8787")
        XCTAssertGreaterThan(http.snapshotCalls, 0)
        XCTAssertGreaterThanOrEqual(http.messageCalls, 1)
        // Snapshot -> messages happened before the WS subscription opened at cursor.
        XCTAssertEqual(ws.requestedAfter.first, 42)

        store.unpairLocal()
        XCTAssertNil(tokens.load())
        XCTAssertNil(profiles.loadDevice())
        XCTAssertNil(store.pairedDevice)
        XCTAssertEqual(store.connectionState, .unpaired)
    }

    func testRearmWhileStoppedOnlineClearsStopAndReenablesWrites() async {
        let snapshot = stoppedSnapshot()
        let http = FakeHTTPTransport()
        http.snapshotHandler = { snapshot }
        http.messagesHandler = { _, _ in Fixtures.emptyMessageList() }
        http.eventsHandler = { after, _ in Fixtures.emptyEvents(after: after) }
        http.quotasHandler = { Fixtures.emptyQuotaList() }
        http.commandHandler = { command in
            XCTAssertEqual(command.action, "rearm")
            XCTAssertEqual(command.expectedRev, 8)
            XCTAssertEqual(command.expectedEpoch, 4)
            XCTAssertFalse(command.msgID.isEmpty)
            return Fixtures.decode(CommandResponse.self, """
            {"v":"0.1","status":"ok",
             "result":{"stream_id":"stream-alpha","epoch":4,"stopped":false,"rev":9,"event_seq":43},
             "event_seq":43}
            """)
        }
        let ws = FakeWSStreaming()
        let (stream, continuation) = AsyncThrowingStream<PigeonWSFrame, Error>.makeStream()
        continuation.yield(helloFrame())
        ws.queued = [stream]
        let tokens = InMemoryTokenStore(initial: "token-stopped")
        let profiles = InMemoryProfileStore(baseURL: baseURL, device: device())
        let store = PigeonStore(http: http, ws: ws, tokenStore: tokens, profileStore: profiles)

        await store.restore()
        let reachedOnline = await waitFor { store.connectionState == .online }
        XCTAssertTrue(reachedOnline)
        XCTAssertTrue(store.state.control?.stopped ?? false)
        XCTAssertFalse(store.canWrite)

        let rearmed = await store.rearm()
        let rearmError = store.lastCommandErrorMessage ?? ""
        XCTAssertTrue(rearmed, "rearm while stopped failed: \(rearmError)")
        XCTAssertEqual(http.commandCalls.count, 1)
        XCTAssertEqual(http.commandCalls.first?.action, "rearm")
        XCTAssertEqual(http.commandCalls.first?.expectedRev, 8)
        XCTAssertEqual(http.commandCalls.first?.expectedEpoch, 4)
        XCTAssertFalse(store.state.control?.stopped ?? true)
        XCTAssertEqual(store.state.control?.rev, 9)
        XCTAssertEqual(store.state.control?.epoch, 4)
        XCTAssertTrue(store.canWrite)

        continuation.finish()
        store.unpairLocal()
    }

    func testRearmWhileStoppedOfflineFailsWithoutSending() async {
        let snapshot = stoppedSnapshot()
        let http = FakeHTTPTransport()
        http.snapshotHandler = { snapshot }
        http.messagesHandler = { _, _ in Fixtures.emptyMessageList() }
        http.eventsHandler = { after, _ in Fixtures.emptyEvents(after: after) }
        http.quotasHandler = { Fixtures.emptyQuotaList() }
        let ws = FakeWSStreaming()
        ws.queued = [FakeWSStreaming.stream(frames: [helloFrame()])]
        let tokens = InMemoryTokenStore(initial: "token-stopped-offline")
        let profiles = InMemoryProfileStore(baseURL: baseURL, device: device())
        let store = PigeonStore(http: http, ws: ws, tokenStore: tokens, profileStore: profiles)

        await store.restore()
        let reachedOffline = await waitFor { store.connectionState == .offline }
        XCTAssertTrue(reachedOffline)
        XCTAssertTrue(store.state.control?.stopped ?? false)
        let callsBefore = http.commandCalls.count

        let rearmed = await store.rearm()
        XCTAssertFalse(rearmed)
        XCTAssertEqual(http.commandCalls.count, callsBefore)
        XCTAssertTrue(store.lastCommandErrorMessage?.contains("离线") ?? false)
        XCTAssertTrue(store.state.control?.stopped ?? false)

        store.unpairLocal()
    }

    func testUnconfiguredQuotaPresentationIsHonest() {
        let json = """
        {"slot":"executor","provider":"dsf","status":"unconfigured","windows":[],
         "source":"unconfigured","note":"native quota is not integrated"}
        """
        let quota = Fixtures.decode(QuotaSnapshot.self, json)
        XCTAssertTrue(quota.isUnconfigured)
        XCTAssertEqual(quota.statusLabel, "暂未接入")
        XCTAssertEqual(QuotaPresentation.statusLabel(for: quota), "暂未接入")
        XCTAssertTrue(quota.windows.isEmpty)
        XCTAssertEqual(quota.sourceLabel, "unconfigured")
    }

    func testKeychainStorePinsThisDeviceOnlyAccessibilityAndDisablesSync() {
        let query = KeychainTokenStore.addQuery(
            token: "dummy-token", service: "svc", account: "acct"
        )
        XCTAssertEqual(
            query[kSecAttrAccessible as String] as? String,
            kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly as String
        )
        let synchronizable = query[kSecAttrSynchronizable as String] as? NSNumber
        XCTAssertEqual(synchronizable?.boolValue, false)
        XCTAssertEqual(query[kSecAttrAccount as String] as? String, "acct")
        XCTAssertEqual(query[kSecAttrService as String] as? String, "svc")
        XCTAssertNotNil(query[kSecValueData as String] as? Data)

        let identity = KeychainTokenStore.identityQuery(service: "svc", account: "acct")
        let identitySync = identity[kSecAttrSynchronizable as String] as? NSNumber
        XCTAssertEqual(identitySync?.boolValue, false)
        XCTAssertNil(identity[kSecValueData as String])

        let memory = InMemoryTokenStore()
        XCTAssertTrue(memory.save("abc"))
        XCTAssertEqual(memory.load(), "abc")
        memory.clear()
        XCTAssertNil(memory.load())
    }

    func testNormalizeBaseURLRejectsUnsupportedSchemes() {
        XCTAssertEqual(
            PigeonStore.normalizeBaseURL(" https://hub.example.ts.net/ ")?.absoluteString,
            "https://hub.example.ts.net"
        )
        XCTAssertEqual(
            PigeonStore.normalizeBaseURL("http://127.0.0.1:8787/prefix/")?.absoluteString,
            "http://127.0.0.1:8787/prefix"
        )
        XCTAssertNil(PigeonStore.normalizeBaseURL("ftp://example.com"))
        XCTAssertNil(PigeonStore.normalizeBaseURL("not a url"))
        XCTAssertNil(PigeonStore.normalizeBaseURL(""))
    }
}
