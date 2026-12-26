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

    private func makeRole(
        slot: String = "alpha",
        displayName: String = "审计员",
        description: String? = "检查质量",
        colorToken: String = "pink",
        providerKind: String? = "provider-a",
        sortOrder: Int = 2,
        enabled: Bool = true,
        rev: Int64 = 1
    ) -> RoleProfile {
        RoleProfile(
            slot: slot, displayName: displayName, description: description,
            colorToken: colorToken, providerKind: providerKind,
            sortOrder: sortOrder, enabled: enabled, rev: rev,
            createdAt: "2026-12-25T08:00:00Z", updatedAt: "2026-12-25T08:00:00Z"
        )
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
        let savedRole = await store.upsertRole(slot: "alpha", displayName: "离线角色")
        XCTAssertFalse(savedRole)
        XCTAssertEqual(http.commandCalls.count, commandsBefore)
        let deletedRole = await store.deleteRole(slot: "alpha")
        XCTAssertFalse(deletedRole)
        XCTAssertEqual(http.commandCalls.count, commandsBefore)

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
        let blockedRole = await store.upsertRole(slot: "alpha", displayName: "停用")
        XCTAssertFalse(blockedRole)
        XCTAssertEqual(http.commandCalls.count, 0)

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

    func testStaleRevisionOnDecideRefreshesStateWithoutMovingCursor() async {
        let staleSnapshot = Fixtures.snapshot()
        let refreshedSnapshot = PigeonSnapshot(
            v: staleSnapshot.v, streamID: staleSnapshot.streamID,
            highWater: staleSnapshot.highWater, generatedAt: staleSnapshot.generatedAt,
            control: staleSnapshot.control, missions: staleSnapshot.missions,
            sessions: staleSnapshot.sessions, gates: []
        )
        let refreshedMessages = Fixtures.decode(
            MessageList.self,
            Fixtures.messageListJSON.replacingOccurrences(
                of: "\"state\": \"pending_human\", \"rev\": 2",
                with: "\"state\": \"invalidated\", \"rev\": 3"
            )
        )

        var snapshotIndex = 0
        let snapshots = [staleSnapshot, refreshedSnapshot]
        var messageIndex = 0
        let messageLists = [Fixtures.messageList(), refreshedMessages]
        let http = FakeHTTPTransport()
        http.snapshotHandler = {
            let snapshot = snapshots[min(snapshotIndex, snapshots.count - 1)]
            snapshotIndex += 1
            return snapshot
        }
        http.messagesHandler = { missionID, limit in
            XCTAssertEqual(missionID, "mis_alpha")
            XCTAssertEqual(limit, 100)
            let list = messageLists[min(messageIndex, messageLists.count - 1)]
            messageIndex += 1
            return list
        }
        http.quotasHandler = { Fixtures.emptyQuotaList() }
        http.commandHandler = { command in
            XCTAssertEqual(command.action, CommandAction.decide)
            XCTAssertEqual(command.expectedRev, 2)
            throw PigeonClientError.http(
                status: 409, code: "STALE_REV", message: "gate revision is stale"
            )
        }
        let ws = FakeWSStreaming()
        let (stream, continuation) = AsyncThrowingStream<PigeonWSFrame, Error>.makeStream()
        continuation.yield(helloFrame())
        ws.queued = [stream]
        let tokens = InMemoryTokenStore(initial: "token-stale-rev")
        let profiles = InMemoryProfileStore(baseURL: baseURL, device: device())
        let store = PigeonStore(http: http, ws: ws, tokenStore: tokens, profileStore: profiles)

        await store.restore()
        let reachedOnline = await waitFor { store.connectionState == .online }
        XCTAssertTrue(reachedOnline)
        let cursorBefore = store.state.cursor
        XCTAssertEqual(cursorBefore, 42)
        XCTAssertEqual(store.state.gates["gate_1"]?.state, "pending_human")
        XCTAssertEqual(store.state.gates["gate_1"]?.rev, 2)

        let accepted = await store.decide(gateID: "gate_1", decision: .approve)
        XCTAssertFalse(accepted)
        XCTAssertEqual(
            store.lastCommandErrorMessage,
            "状态刚刚已变化，已为你同步最新结果，请核对后再操作。"
        )

        let refreshed = await waitFor {
            http.snapshotCalls == 2 && http.messageCalls == 2 &&
                store.state.gates["gate_1"]?.state == "invalidated"
        }
        XCTAssertTrue(refreshed)
        XCTAssertEqual(store.state.gates["gate_1"]?.rev, 3)
        let gateMessage = store.messages(for: "mis_alpha").first { message in message.id == "msg_gate" }
        XCTAssertEqual(gateMessage?.gateBody?.state, "invalidated")
        XCTAssertEqual(gateMessage?.gateBody?.rev, 3)
        XCTAssertEqual(store.state.cursor, cursorBefore)
        XCTAssertEqual(
            store.lastCommandErrorMessage,
            "状态刚刚已变化，已为你同步最新结果，请核对后再操作。"
        )

        continuation.finish()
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

    func testUpsertRoleSendsRoleFieldsAppliesReceiptAndRefreshesQuotas() async {
        let created = makeRole()
        let http = FakeHTTPTransport()
        http.snapshotHandler = { Fixtures.snapshot() }
        http.messagesHandler = { _, _ in Fixtures.emptyMessageList() }
        http.eventsHandler = { after, _ in Fixtures.emptyEvents(after: after) }
        var quotaCalls = 0
        http.quotasHandler = {
            quotaCalls += 1
            return Fixtures.emptyQuotaList()
        }
        http.commandHandler = { command in
            XCTAssertEqual(command.action, CommandAction.upsertRole)
            XCTAssertEqual(command.expectedRev, 0)
            XCTAssertEqual(command.slot, "alpha")
            XCTAssertEqual(command.displayName, "审计员")
            XCTAssertEqual(command.description, "检查质量")
            XCTAssertEqual(command.colorToken, "pink")
            XCTAssertEqual(command.providerKind, "provider-a")
            XCTAssertEqual(command.sortOrder, 2)
            XCTAssertEqual(command.enabled, false)
            XCTAssertFalse(command.msgID.isEmpty)
            return CommandResponse(
                v: "0.1", msgID: command.msgID, status: "ok",
                result: Fixtures.jsonValue(created), error: nil,
                eventSeq: 90, replay: false
            )
        }
        let ws = FakeWSStreaming()
        let (stream, continuation) = AsyncThrowingStream<PigeonWSFrame, Error>.makeStream()
        continuation.yield(helloFrame())
        ws.queued = [stream]
        let store = PigeonStore(
            http: http, ws: ws, tokenStore: InMemoryTokenStore(initial: "token-role"),
            profileStore: InMemoryProfileStore(baseURL: baseURL, device: device())
        )

        await store.restore()
        let reachedOnline = await waitFor { store.connectionState == .online }
        XCTAssertTrue(reachedOnline)
        let initialQuotaRead = await waitFor { quotaCalls >= 1 }
        XCTAssertTrue(initialQuotaRead)
        let quotaBaseline = quotaCalls

        let saved = await store.upsertRole(
            slot: "alpha", displayName: "审计员", description: "检查质量",
            colorToken: "pink", providerKind: "provider-a", sortOrder: 2,
            enabled: false, expectedRev: 0
        )
        XCTAssertTrue(saved, store.lastCommandErrorMessage ?? "")
        XCTAssertEqual(http.commandCalls.count, 1)
        XCTAssertEqual(store.roles, [created])
        let quotaRefreshed = await waitFor { quotaCalls > quotaBaseline }
        XCTAssertTrue(quotaRefreshed)
        XCTAssertEqual(quotaCalls, quotaBaseline + 1)

        continuation.finish()
        store.unpairLocal()
    }

    func testDeleteRoleUsesCurrentRevisionAppliesAndRefreshesQuotas() async {
        let existing = makeRole(rev: 3)
        var snapshot = Fixtures.snapshot()
        snapshot.roles = [existing]
        let http = FakeHTTPTransport()
        http.snapshotHandler = { snapshot }
        http.messagesHandler = { _, _ in Fixtures.emptyMessageList() }
        http.eventsHandler = { after, _ in Fixtures.emptyEvents(after: after) }
        var quotaCalls = 0
        http.quotasHandler = {
            quotaCalls += 1
            return Fixtures.emptyQuotaList()
        }
        http.commandHandler = { command in
            XCTAssertEqual(command.action, CommandAction.deleteRole)
            XCTAssertEqual(command.slot, "alpha")
            XCTAssertEqual(command.expectedRev, 3)
            XCTAssertNil(command.displayName)
            return CommandResponse(
                v: "0.1", msgID: command.msgID, status: "ok",
                result: .object([
                    "slot": .string("alpha"), "rev": .number(4), "deleted": .bool(true),
                ]),
                error: nil, eventSeq: 91, replay: false
            )
        }
        let ws = FakeWSStreaming()
        let (stream, continuation) = AsyncThrowingStream<PigeonWSFrame, Error>.makeStream()
        continuation.yield(helloFrame())
        ws.queued = [stream]
        let store = PigeonStore(
            http: http, ws: ws, tokenStore: InMemoryTokenStore(initial: "token-role-delete"),
            profileStore: InMemoryProfileStore(baseURL: baseURL, device: device())
        )

        await store.restore()
        let reachedOnline = await waitFor { store.connectionState == .online }
        XCTAssertTrue(reachedOnline)
        XCTAssertEqual(store.roles, [existing])
        let initialQuotaRead = await waitFor { quotaCalls >= 1 }
        XCTAssertTrue(initialQuotaRead)
        let quotaBaseline = quotaCalls

        let removed = await store.deleteRole(slot: "alpha")
        XCTAssertTrue(removed, store.lastCommandErrorMessage ?? "")
        XCTAssertEqual(http.commandCalls.count, 1)
        XCTAssertTrue(store.roles.isEmpty)
        let quotaRefreshed = await waitFor { quotaCalls > quotaBaseline }
        XCTAssertTrue(quotaRefreshed)

        let missing = await store.deleteRole(slot: "missing")
        XCTAssertFalse(missing)
        XCTAssertEqual(http.commandCalls.count, 1)

        continuation.finish()
        store.unpairLocal()
    }

    func testStaleRoleRevisionRefreshesSnapshotWithoutMovingCursor() async {
        var staleSnapshot = Fixtures.snapshot()
        staleSnapshot.roles = [makeRole(displayName: "旧名", rev: 1)]
        var refreshedSnapshot = Fixtures.snapshot()
        refreshedSnapshot.roles = [makeRole(displayName: "新名", rev: 2)]
        var snapshotIndex = 0
        let snapshots = [staleSnapshot, refreshedSnapshot]
        let http = FakeHTTPTransport()
        http.snapshotHandler = {
            let snapshot = snapshots[min(snapshotIndex, snapshots.count - 1)]
            snapshotIndex += 1
            return snapshot
        }
        http.messagesHandler = { _, _ in Fixtures.emptyMessageList() }
        http.eventsHandler = { after, _ in Fixtures.emptyEvents(after: after) }
        http.quotasHandler = { Fixtures.emptyQuotaList() }
        http.commandHandler = { command in
            XCTAssertEqual(command.action, CommandAction.upsertRole)
            XCTAssertEqual(command.expectedRev, 1)
            throw PigeonClientError.http(
                status: 409, code: "STALE_REV", message: "role revision is stale"
            )
        }
        let ws = FakeWSStreaming()
        let (stream, continuation) = AsyncThrowingStream<PigeonWSFrame, Error>.makeStream()
        continuation.yield(helloFrame())
        ws.queued = [stream]
        let store = PigeonStore(
            http: http, ws: ws, tokenStore: InMemoryTokenStore(initial: "token-role-stale"),
            profileStore: InMemoryProfileStore(baseURL: baseURL, device: device())
        )

        await store.restore()
        let reachedOnline = await waitFor { store.connectionState == .online }
        XCTAssertTrue(reachedOnline)
        XCTAssertEqual(http.snapshotCalls, 1)
        XCTAssertEqual(store.roles.first?.displayName, "旧名")
        let cursorBefore = store.state.cursor

        let saved = await store.upsertRole(
            slot: "alpha", displayName: "新名", description: "检查质量",
            colorToken: "pink", providerKind: "provider-a", sortOrder: 2,
            enabled: true, expectedRev: 1
        )
        XCTAssertFalse(saved)
        XCTAssertEqual(
            store.lastCommandErrorMessage,
            "状态刚刚已变化，已为你同步最新结果，请核对后再操作。"
        )

        let refreshed = await waitFor {
            http.snapshotCalls == 2 && store.roles.first?.rev == 2
        }
        XCTAssertTrue(refreshed)
        XCTAssertEqual(store.roles.first?.displayName, "新名")
        XCTAssertEqual(store.state.cursor, cursorBefore)

        continuation.finish()
        store.unpairLocal()
    }
}
