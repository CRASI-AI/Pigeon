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
        defaultModel: String = "",
        defaultReasoningEffort: String = "",
        defaultPermission: String = "",
        sortOrder: Int = 2,
        enabled: Bool = true,
        rev: Int64 = 1
    ) -> RoleProfile {
        RoleProfile(
            slot: slot, displayName: displayName, description: description,
            colorToken: colorToken, providerKind: providerKind,
            defaultModel: defaultModel,
            defaultReasoningEffort: defaultReasoningEffort,
            defaultPermission: defaultPermission,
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
        let archivedMission = await store.archiveMission(missionID: "mis_alpha")
        XCTAssertFalse(archivedMission)
        XCTAssertEqual(http.commandCalls.count, commandsBefore)
        let deletedMission = await store.deleteMission(missionID: "mis_alpha")
        XCTAssertFalse(deletedMission)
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

    func testKeychainStoreResolvesServiceFromBundleIdentifier() {
        XCTAssertEqual(
            KeychainTokenStore.resolvedService(bundleIdentifier: "org.example.custom.pigeon"),
            "org.example.custom.pigeon.device-token"
        )
        XCTAssertEqual(
            KeychainTokenStore.resolvedService(bundleIdentifier: "  org.example.custom.pigeon  "),
            "org.example.custom.pigeon.device-token"
        )
        XCTAssertEqual(
            KeychainTokenStore.resolvedService(bundleIdentifier: nil),
            KeychainTokenStore.legacyService
        )
        XCTAssertEqual(
            KeychainTokenStore.resolvedService(bundleIdentifier: "   "),
            KeychainTokenStore.legacyService
        )
        XCTAssertEqual(
            KeychainTokenStore.resolvedService(bundleIdentifier: "com.apple.dt.xctest.tool"),
            KeychainTokenStore.legacyService
        )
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
        let created = makeRole(
            defaultModel: "model-alpha",
            defaultReasoningEffort: "high",
            defaultPermission: "workspace"
        )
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
            XCTAssertEqual(command.defaultModel, "model-alpha")
            XCTAssertEqual(command.defaultReasoningEffort, "high")
            XCTAssertEqual(command.defaultPermission, "workspace")
            XCTAssertEqual(command.defaultSessionMode, "resume")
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
            enabled: false, expectedRev: 0,
            defaultModel: "model-alpha", defaultReasoningEffort: "high",
            defaultPermission: "workspace", defaultSessionMode: " RESUME "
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

    func testArchiveMissionSendsCurrentRevisionAppliesReceiptAndClearsSessions() async {
        let http = FakeHTTPTransport()
        http.snapshotHandler = { Fixtures.snapshot() }
        http.messagesHandler = { _, _ in Fixtures.emptyMessageList() }
        http.eventsHandler = { after, _ in Fixtures.emptyEvents(after: after) }
        http.quotasHandler = { Fixtures.emptyQuotaList() }
        var sentCommand: DeviceCommand?
        http.commandHandler = { command in
            sentCommand = command
            XCTAssertEqual(command.action, CommandAction.archiveMission)
            XCTAssertEqual(command.expectedRev, 5)
            XCTAssertEqual(command.missionID, "mis_alpha")
            XCTAssertFalse(command.msgID.isEmpty)
            let archived = Fixtures.decode(MissionSnapshot.self, """
            {"id":"mis_alpha","title":"Alpha mission","workspace_key":"repo:alpha",
             "template_ref":"core/0.1","ledger_rev":2,"state":"archived","rev":6,
             "created_at":"2026-12-25T07:00:00Z","updated_at":"2026-12-25T08:20:00Z"}
            """)
            return CommandResponse(
                v: "0.1", msgID: command.msgID, status: "ok",
                result: Fixtures.jsonValue(archived), error: nil, eventSeq: 45, replay: false
            )
        }
        let ws = FakeWSStreaming()
        let (stream, continuation) = AsyncThrowingStream<PigeonWSFrame, Error>.makeStream()
        continuation.yield(helloFrame())
        ws.queued = [stream]
        let store = PigeonStore(
            http: http, ws: ws, tokenStore: InMemoryTokenStore(initial: "token-archive"),
            profileStore: InMemoryProfileStore(baseURL: baseURL, device: device())
        )

        await store.restore()
        let reachedOnline = await waitFor { store.connectionState == .online }
        XCTAssertTrue(reachedOnline)
        XCTAssertEqual(store.state.sessions.count, 1)
        let cursorBefore = store.state.cursor

        let archived = await store.archiveMission(missionID: "mis_alpha")
        XCTAssertTrue(archived, store.lastCommandErrorMessage ?? "")
        XCTAssertEqual(http.commandCalls.count, 1)
        XCTAssertEqual(sentCommand?.action, CommandAction.archiveMission)
        XCTAssertEqual(sentCommand?.expectedRev, 5)
        XCTAssertFalse(sentCommand?.msgID.isEmpty ?? true)
        XCTAssertEqual(store.missions.first?.state, "archived")
        XCTAssertEqual(store.missions.first?.rev, 6)
        XCTAssertTrue(store.state.sessions.isEmpty)
        XCTAssertFalse(store.isArchivingMission)
        XCTAssertEqual(store.state.cursor, cursorBefore)
        XCTAssertTrue(store.state.messagesByMission["mis_alpha"]?.isEmpty ?? true)

        continuation.finish()
        store.unpairLocal()
    }

    func testArchiveMissionStaleRevisionRefreshesSnapshotWithoutMovingCursor() async {
        let initial = Fixtures.snapshot()
        let archivedMission = Fixtures.decode(MissionSnapshot.self, """
        {"id":"mis_alpha","title":"Alpha mission","workspace_key":"repo:alpha",
         "template_ref":"core/0.1","ledger_rev":2,"state":"archived","rev":6,
         "created_at":"2026-12-25T07:00:00Z","updated_at":"2026-12-25T08:20:00Z"}
        """)
        let refreshed = PigeonSnapshot(
            v: initial.v, streamID: initial.streamID, highWater: initial.highWater,
            generatedAt: initial.generatedAt, control: initial.control,
            missions: [archivedMission], sessions: [], gates: []
        )
        var snapshotIndex = 0
        let snapshots = [initial, refreshed]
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
            XCTAssertEqual(command.action, CommandAction.archiveMission)
            XCTAssertEqual(command.expectedRev, 5)
            throw PigeonClientError.http(
                status: 409, code: "STALE_REV", message: "mission revision is stale"
            )
        }
        let ws = FakeWSStreaming()
        let (stream, continuation) = AsyncThrowingStream<PigeonWSFrame, Error>.makeStream()
        continuation.yield(helloFrame())
        ws.queued = [stream]
        let store = PigeonStore(
            http: http, ws: ws, tokenStore: InMemoryTokenStore(initial: "token-archive-stale"),
            profileStore: InMemoryProfileStore(baseURL: baseURL, device: device())
        )

        await store.restore()
        let reachedOnline = await waitFor { store.connectionState == .online }
        XCTAssertTrue(reachedOnline)
        let cursorBefore = store.state.cursor

        let archived = await store.archiveMission(missionID: "mis_alpha")
        XCTAssertFalse(archived)
        XCTAssertEqual(
            store.lastCommandErrorMessage,
            "状态刚刚已变化，已为你同步最新结果，请核对后再操作。"
        )
        let recovered = await waitFor {
            http.snapshotCalls == 2 && store.missions.first?.state == "archived"
        }
        XCTAssertTrue(recovered)
        XCTAssertEqual(store.missions.first?.rev, 6)
        XCTAssertTrue(store.state.sessions.isEmpty)
        XCTAssertEqual(store.state.cursor, cursorBefore)

        continuation.finish()
        store.unpairLocal()
    }

    func testDeleteMissionSendsCurrentRevisionClearsStateAndIsNotRefetchedAfterDeletion() async {
        let http = FakeHTTPTransport()
        http.snapshotHandler = { Fixtures.snapshot() }
        http.messagesHandler = { _, _ in Fixtures.messageList() }
        http.eventsHandler = { after, _ in Fixtures.emptyEvents(after: after) }
        http.quotasHandler = { Fixtures.emptyQuotaList() }
        var sentCommand: DeviceCommand?
        http.commandHandler = { command in
            sentCommand = command
            XCTAssertEqual(command.action, CommandAction.deleteMission)
            XCTAssertEqual(command.expectedRev, 5)
            XCTAssertEqual(command.missionID, "mis_alpha")
            XCTAssertFalse(command.msgID.isEmpty)
            return CommandResponse(
                v: "0.1", msgID: command.msgID, status: "ok",
                result: .object([
                    "mission_id": .string("mis_alpha"), "rev": .number(6), "deleted": .bool(true),
                ]),
                error: nil, eventSeq: 47, replay: false
            )
        }
        let ws = FakeWSStreaming()
        let (stream, continuation) = AsyncThrowingStream<PigeonWSFrame, Error>.makeStream()
        continuation.yield(helloFrame())
        ws.queued = [stream]
        let store = PigeonStore(
            http: http, ws: ws, tokenStore: InMemoryTokenStore(initial: "token-delete"),
            profileStore: InMemoryProfileStore(baseURL: baseURL, device: device())
        )

        await store.restore()
        let reachedOnline = await waitFor { store.connectionState == .online }
        XCTAssertTrue(reachedOnline)
        XCTAssertEqual(store.state.messagesByMission["mis_alpha"]?.count, 7)
        XCTAssertFalse(store.state.gates.isEmpty)
        let cursorBefore = store.state.cursor

        let deleted = await store.deleteMission(missionID: "mis_alpha")
        XCTAssertTrue(deleted, store.lastCommandErrorMessage ?? "")
        XCTAssertEqual(http.commandCalls.count, 1)
        XCTAssertEqual(sentCommand?.action, CommandAction.deleteMission)
        XCTAssertEqual(sentCommand?.expectedRev, 5)
        XCTAssertTrue(store.missions.isEmpty)
        XCTAssertTrue(store.state.sessions.isEmpty)
        XCTAssertTrue(store.state.gates.isEmpty)
        XCTAssertNil(store.state.messagesByMission["mis_alpha"])
        XCTAssertFalse(store.hasLoadedMessages(for: "mis_alpha"))
        XCTAssertFalse(store.isDeletingMission)
        XCTAssertEqual(store.state.cursor, cursorBefore)
        XCTAssertEqual(http.messageCalls, 1, "deleting a mission must not refetch its history")

        continuation.finish()
        store.unpairLocal()
    }

    func testDeleteMissionStaleRevisionRefreshesSnapshotWithoutMovingCursor() async {
        let initial = Fixtures.snapshot()
        let archivedMission = Fixtures.decode(MissionSnapshot.self, """
        {"id":"mis_alpha","title":"Alpha mission","workspace_key":"repo:alpha",
         "template_ref":"core/0.1","ledger_rev":2,"state":"archived","rev":6,
         "created_at":"2026-12-25T07:00:00Z","updated_at":"2026-12-25T08:20:00Z"}
        """)
        let refreshed = PigeonSnapshot(
            v: initial.v, streamID: initial.streamID, highWater: initial.highWater,
            generatedAt: initial.generatedAt, control: initial.control,
            missions: [archivedMission], sessions: [], gates: []
        )
        var snapshotIndex = 0
        let snapshots = [initial, refreshed]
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
            XCTAssertEqual(command.action, CommandAction.deleteMission)
            XCTAssertEqual(command.expectedRev, 5)
            throw PigeonClientError.http(
                status: 409, code: "STALE_REV", message: "mission revision is stale"
            )
        }
        let ws = FakeWSStreaming()
        let (stream, continuation) = AsyncThrowingStream<PigeonWSFrame, Error>.makeStream()
        continuation.yield(helloFrame())
        ws.queued = [stream]
        let store = PigeonStore(
            http: http, ws: ws, tokenStore: InMemoryTokenStore(initial: "token-delete-stale"),
            profileStore: InMemoryProfileStore(baseURL: baseURL, device: device())
        )

        await store.restore()
        let reachedOnline = await waitFor { store.connectionState == .online }
        XCTAssertTrue(reachedOnline)
        let cursorBefore = store.state.cursor

        let deleted = await store.deleteMission(missionID: "mis_alpha")
        XCTAssertFalse(deleted)
        XCTAssertEqual(
            store.lastCommandErrorMessage,
            "状态刚刚已变化，已为你同步最新结果，请核对后再操作。"
        )
        let recovered = await waitFor {
            http.snapshotCalls == 2 && store.missions.first?.state == "archived"
        }
        XCTAssertTrue(recovered)
        XCTAssertEqual(store.missions.first?.rev, 6)
        XCTAssertEqual(store.state.cursor, cursorBefore)

        continuation.finish()
        store.unpairLocal()
    }

    // MARK: Wave 3b APNs registration, permission and notification navigation

    private let apnsHexA = String(repeating: "ab", count: 32)
    private let apnsHexB = String(repeating: "cd", count: 32)

    private func configureLiveHandlers(_ http: FakeHTTPTransport) {
        http.snapshotHandler = { Fixtures.snapshot() }
        http.messagesHandler = { _, _ in Fixtures.emptyMessageList() }
        http.eventsHandler = { after, _ in Fixtures.emptyEvents(after: after) }
        http.quotasHandler = { Fixtures.emptyQuotaList() }
    }

    private func liveAPNsStream() -> (
        stream: AsyncThrowingStream<PigeonWSFrame, Error>,
        continuation: AsyncThrowingStream<PigeonWSFrame, Error>.Continuation
    ) {
        let (stream, continuation) = AsyncThrowingStream<PigeonWSFrame, Error>.makeStream()
        continuation.yield(helloFrame())
        return (stream, continuation)
    }

    func testAPNSTokenRegisteredBeforeRestoreUploadsAutomatically() async {
        let http = FakeHTTPTransport()
        configureLiveHandlers(http)
        let recorder = APNsRecordingTransport(inner: http)
        let ws = FakeWSStreaming()
        let (stream, continuation) = liveAPNsStream()
        ws.queued = [stream]
        let tokens = InMemoryTokenStore(initial: "token-apns")
        let profiles = InMemoryProfileStore(baseURL: baseURL, device: device())
        let store = PigeonStore(
            http: recorder, ws: ws, tokenStore: tokens, profileStore: profiles,
            apnsTokenTransportFactory: { _, _ in APNsRecordingTransport(inner: FakeHTTPTransport()) }
        )

        let beforeRestore = await store.registerAPNSToken(apnsHexA.uppercased())
        XCTAssertFalse(beforeRestore)
        XCTAssertTrue(recorder.apnsUpdates.isEmpty, "an unpaired store must not call the upload endpoint")

        await store.restore()
        let uploaded = await waitFor { store.connectionState == .online && recorder.apnsUpdates == [self.apnsHexA] }
        XCTAssertTrue(uploaded, "restore should automatically upload the in-memory APNs token")
        XCTAssertEqual(recorder.apnsUpdates, [apnsHexA], "the token is normalized to lowercase hex")

        continuation.finish()
        store.unpairLocal()
    }

    func testRegisterAPNSTokenUploadsImmediatelyWhenPaired() async {
        let http = FakeHTTPTransport()
        configureLiveHandlers(http)
        let recorder = APNsRecordingTransport(inner: http)
        let ws = FakeWSStreaming()
        let (stream, continuation) = liveAPNsStream()
        ws.queued = [stream]
        let store = PigeonStore(
            http: recorder, ws: ws,
            tokenStore: InMemoryTokenStore(initial: "token-apns-online"),
            profileStore: InMemoryProfileStore(baseURL: baseURL, device: device()),
            apnsTokenTransportFactory: { _, _ in APNsRecordingTransport(inner: FakeHTTPTransport()) }
        )

        await store.restore()
        let online = await waitFor { store.connectionState == .online }
        XCTAssertTrue(online)
        try? await Task.sleep(nanoseconds: 60_000_000)

        let uploaded = await store.registerAPNSToken(apnsHexB)
        XCTAssertTrue(uploaded)
        XCTAssertEqual(recorder.apnsUpdates, [apnsHexB])

        continuation.finish()
        store.unpairLocal()
    }

    func testPairUploadsPendingAPNSTokenAfterSuccess() async {
        let http = FakeHTTPTransport()
        configureLiveHandlers(http)
        http.pairHandler = { _, _, _ in
            Fixtures.decode(PairCompleteResponse.self, """
            {"v":"0.1","device":{"id":"dev_apns","name":"APNs phone","platform":"ios","active":true},
             "token":"one-time-pair-token"}
            """)
        }
        let recorder = APNsRecordingTransport(inner: http)
        let ws = FakeWSStreaming()
        let (stream, continuation) = liveAPNsStream()
        ws.queued = [stream]
        let store = PigeonStore(
            http: recorder, ws: ws, tokenStore: InMemoryTokenStore(), profileStore: InMemoryProfileStore(),
            apnsTokenTransportFactory: { _, _ in APNsRecordingTransport(inner: FakeHTTPTransport()) }
        )

        let pending = await store.registerAPNSToken(apnsHexA)
        XCTAssertFalse(pending)
        XCTAssertTrue(recorder.apnsUpdates.isEmpty)

        let paired = await store.pair(
            serverURL: "http://127.0.0.1:8787", code: "one-time-code",
            deviceName: "APNs phone", platform: "ios"
        )
        XCTAssertTrue(paired)
        let uploaded = await waitFor { recorder.apnsUpdates == [self.apnsHexA] }
        XCTAssertTrue(uploaded, "pair should automatically upload a token registered before pairing")

        continuation.finish()
        store.unpairLocal()
    }

    func testUnpairLocalBestEffortClearsServerAPNSTokenWithCapturedCredentials() async {
        let http = FakeHTTPTransport()
        configureLiveHandlers(http)
        let recorder = APNsRecordingTransport(inner: http)
        let ws = FakeWSStreaming()
        let (stream, continuation) = liveAPNsStream()
        ws.queued = [stream]
        var clearTransports: [APNsRecordingTransport] = []
        let tokens = InMemoryTokenStore(initial: "token-apns-unpair")
        let store = PigeonStore(
            http: recorder, ws: ws, tokenStore: tokens,
            profileStore: InMemoryProfileStore(baseURL: baseURL, device: device()),
            apnsTokenTransportFactory: { url, bearer in
                let transport = APNsRecordingTransport(inner: FakeHTTPTransport())
                transport.baseURL = url
                transport.bearerToken = bearer
                clearTransports.append(transport)
                return transport
            }
        )

        await store.restore()
        let online = await waitFor { store.connectionState == .online }
        XCTAssertTrue(online)
        let uploaded = await store.registerAPNSToken(apnsHexA)
        XCTAssertTrue(uploaded)
        XCTAssertEqual(recorder.apnsUpdates, [apnsHexA])

        store.unpairLocal()
        XCTAssertEqual(store.connectionState, .unpaired)
        XCTAssertNil(store.pairedDevice)
        XCTAssertNil(tokens.load())
        XCTAssertNil(recorder.bearerToken)

        let cleared = await waitFor { clearTransports.first?.apnsUpdates == [""] }
        XCTAssertTrue(cleared, "local unpair must best-effort clear the server-side APNs token")
        XCTAssertEqual(clearTransports.first?.bearerToken, "token-apns-unpair")
        XCTAssertEqual(clearTransports.first?.baseURL, baseURL)
        XCTAssertEqual(recorder.apnsUpdates, [apnsHexA], "the clear must not reuse the now-unauthenticated main transport")

        continuation.finish()
    }

    func testNotificationPermissionStatesAndRequestHooks() async {
        let store = PigeonStore(
            http: FakeHTTPTransport(), ws: FakeWSStreaming(),
            tokenStore: InMemoryTokenStore(), profileStore: InMemoryProfileStore()
        )
        XCTAssertEqual(store.notificationPermission, .notDetermined)
        XCTAssertEqual(store.notificationPermission.label, "未申请")

        var currentState = NotificationPermissionState.notDetermined
        var requestOutcome = NotificationPermissionState.authorized
        var requestCalls = 0
        var registerCalls = 0
        store.notificationPermissionReader = { currentState }
        store.notificationPermissionRequester = {
            requestCalls += 1
            return requestOutcome
        }
        store.remoteNotificationRegistrar = { registerCalls += 1 }

        await store.refreshNotificationPermission()
        XCTAssertEqual(store.notificationPermission, .notDetermined)

        let enabled = await store.enableNotificationPermission()
        XCTAssertTrue(enabled)
        XCTAssertEqual(requestCalls, 1)
        XCTAssertEqual(registerCalls, 1)
        XCTAssertEqual(store.notificationPermission, .authorized)
        XCTAssertEqual(store.notificationPermission.label, "已开启")

        currentState = .denied
        requestOutcome = .denied
        await store.refreshNotificationPermission()
        XCTAssertEqual(store.notificationPermission, .denied)
        XCTAssertEqual(store.notificationPermission.label, "系统设置已关闭")
        let deniedAgain = await store.enableNotificationPermission()
        XCTAssertFalse(deniedAgain)
        XCTAssertEqual(requestCalls, 2)
        XCTAssertEqual(registerCalls, 1)
        XCTAssertEqual(store.notificationPermission, .denied)
    }

    func testNotificationTapMissionNavigationState() {
        let store = PigeonStore(
            http: FakeHTTPTransport(), ws: FakeWSStreaming(),
            tokenStore: InMemoryTokenStore(), profileStore: InMemoryProfileStore()
        )
        XCTAssertNil(store.pendingNavigationMissionID)

        store.openMissionFromNotification(missionID: "  mis_alpha\n")
        XCTAssertEqual(store.pendingNavigationMissionID, "mis_alpha")

        store.consumePendingNavigationMissionID()
        XCTAssertNil(store.pendingNavigationMissionID)

        store.openMissionFromNotification(missionID: "   ")
        XCTAssertNil(store.pendingNavigationMissionID)
    }

    func testResumeDuringBootstrapKeepsTargetMissionMessages() async {
        let http = FakeHTTPTransport()
        let betaMission = """
        {"id":"mis_beta","title":"Beta mission","workspace_key":"repo:beta",
         "template_ref":"core/0.1","ledger_rev":1,"state":"active","rev":1,
         "created_at":"2026-12-25T07:10:00Z","updated_at":"2026-12-25T07:10:00Z"}
        """
        let snapshotJSON = Fixtures.snapshotJSON.replacingOccurrences(
            of: "\"missions\": [",
            with: "\"missions\": [\n        \(betaMission),"
        )
        let snapshot = Fixtures.decode(PigeonSnapshot.self, snapshotJSON)
        var requestedMissions: [String] = []
        http.snapshotHandler = { snapshot }
        http.messagesHandler = { missionID, limit in
            requestedMissions.append(missionID)
            XCTAssertEqual(limit, 100)
            if missionID == "mis_alpha" {
                try await Task.sleep(nanoseconds: 250_000_000)
                return Fixtures.messageList()
            }
            return Fixtures.emptyMessageList(missionID: missionID)
        }
        http.eventsHandler = { after, _ in Fixtures.emptyEvents(after: after) }
        http.quotasHandler = { Fixtures.emptyQuotaList() }
        let ws = FakeWSStreaming()
        let (stream, continuation) = AsyncThrowingStream<PigeonWSFrame, Error>.makeStream()
        continuation.yield(helloFrame())
        ws.queued = [stream]
        let store = PigeonStore(
            http: http, ws: ws,
            tokenStore: InMemoryTokenStore(initial: "token-bootstrap-resume"),
            profileStore: InMemoryProfileStore(baseURL: baseURL, device: device())
        )

        store.openMissionFromNotification(missionID: "mis_alpha")
        await store.restore()
        let reachedTargetFetch = await waitFor {
            store.state.control != nil && store.isLoadingMessages(for: "mis_alpha")
        }
        XCTAssertTrue(reachedTargetFetch)
        XCTAssertEqual(requestedMissions.first, "mis_alpha")

        await store.resumeFromForeground()
        let loaded = await waitFor {
            store.hasLoadedMessages(for: "mis_alpha") && store.hasLoadedMessages(for: "mis_beta")
        }
        XCTAssertTrue(loaded)
        XCTAssertEqual(store.messages(for: "mis_alpha").count, 7)
        XCTAssertEqual(store.pendingNavigationMissionID, "mis_alpha")

        continuation.finish()
        store.unpairLocal()
        XCTAssertTrue(store.loadedMessageMissionIDs.isEmpty)
        XCTAssertFalse(store.isLoadingMessages(for: "mis_alpha"))
    }

    func testEnsureMessagesLoadedFetchesMissingMissionHistory() async throws {
        let http = FakeHTTPTransport()
        http.snapshotHandler = { Fixtures.snapshot() }
        let betaHistory = Fixtures.decode(MessageList.self, """
        {"v":"0.1","stream_id":"stream-alpha","mission_id":"mis_beta","limit":100,
         "high_water":43,"has_more":false,
         "messages":[
           {"id":"msg_beta","mission_id":"mis_beta","author_id":"device:mac",
            "kind":"chat.human","body":{"text":"beta history"},
            "created_at":"2026-12-25T08:00:11Z"}
         ]}
        """)
        var requestedMissions: [String] = []
        http.messagesHandler = { missionID, _ in
            requestedMissions.append(missionID)
            if missionID == "mis_beta" {
                try await Task.sleep(nanoseconds: 120_000_000)
                return betaHistory
            }
            return Fixtures.emptyMessageList(missionID: missionID)
        }
        http.eventsHandler = { after, _ in Fixtures.emptyEvents(after: after) }
        http.quotasHandler = { Fixtures.emptyQuotaList() }
        let ws = FakeWSStreaming()
        let (stream, continuation) = AsyncThrowingStream<PigeonWSFrame, Error>.makeStream()
        continuation.yield(helloFrame())
        continuation.yield(Fixtures.wsFrame("""
        {"type":"events","v":"0.1","stream_id":"stream-alpha","high_water":43,
         "events":[
           {"seq":43,"kind":"mission.created","entity_ref":"mis_beta","entity_rev":1,
            "projection":{"title":"Beta mission","workspace_key":"repo:beta",
                          "template_ref":"core/0.1"},
            "at":"2026-12-25T08:00:10Z"}
         ]}
        """))
        ws.queued = [stream]
        let store = PigeonStore(
            http: http, ws: ws,
            tokenStore: InMemoryTokenStore(initial: "token-ensure-messages"),
            profileStore: InMemoryProfileStore(baseURL: baseURL, device: device())
        )

        await store.restore()
        let eventApplied = await waitFor {
            store.connectionState == .online &&
                store.missions.contains(where: { mission in mission.id == "mis_beta" })
        }
        XCTAssertTrue(eventApplied)
        XCTAssertTrue(store.hasLoadedMessages(for: "mis_alpha"))
        XCTAssertFalse(store.hasLoadedMessages(for: "mis_beta"))
        let callsBefore = requestedMissions.filter { missionID in missionID == "mis_beta" }.count

        let loadTask = Task { await store.ensureMessagesLoaded(missionID: "mis_beta") }
        let sawLoading = await waitFor { store.isLoadingMessages(for: "mis_beta") }
        XCTAssertTrue(sawLoading)
        await loadTask.value
        XCTAssertTrue(store.hasLoadedMessages(for: "mis_beta"))
        XCTAssertEqual(store.messages(for: "mis_beta").map(\.id), ["msg_beta"])
        let callsAfter = requestedMissions.filter { missionID in missionID == "mis_beta" }.count
        XCTAssertEqual(callsAfter, callsBefore + 1)

        await store.ensureMessagesLoaded(missionID: "mis_beta")
        XCTAssertEqual(requestedMissions.filter { missionID in missionID == "mis_beta" }.count, callsAfter)

        store.unpairLocal()
        XCTAssertFalse(store.hasLoadedMessages(for: "mis_beta"))
        continuation.finish()
    }

    func testForegroundResumeRetriesPendingMessageRefreshAfterCursorAdvance() async {
        let http = FakeHTTPTransport()
        http.snapshotHandler = { Fixtures.snapshot() }
        let reportDoneEvent = Fixtures.decode(EventView.self, """
        {"seq":43,"mission_id":"mis_alpha","kind":"message.appended",
         "entity_ref":"msg_done","entity_rev":1,
         "projection":{"message_id":"msg_done","kind":"report.done"},
         "at":"2026-12-25T08:00:10Z"}
        """)
        let finalHistory = Fixtures.decode(MessageList.self, """
        {"v":"0.1","stream_id":"stream-alpha","mission_id":"mis_alpha","limit":100,
         "high_water":43,"has_more":false,
         "messages":[
           {"id":"msg_done","mission_id":"mis_alpha","author_id":"actor-executor",
            "kind":"report.done",
            "body":{"kind":"done","outcome":"green","artifact_ids":[]},
            "created_at":"2026-12-25T08:00:10Z"}
         ]}
        """)
        var history = Fixtures.emptyMessageList()
        var failNextMessageFetch = false
        var refreshFailed = false
        http.messagesHandler = { _, _ in
            if failNextMessageFetch {
                failNextMessageFetch = false
                refreshFailed = true
                throw CancellationError()
            }
            return history
        }
        var eventsAfter: [Int64] = []
        var deliveredReport = false
        http.eventsHandler = { after, _ in
            eventsAfter.append(after)
            if !deliveredReport {
                deliveredReport = true
                return EventsBatch(
                    v: "0.1", streamID: "stream-alpha", after: after,
                    highWater: 43, hasMore: false, events: [reportDoneEvent]
                )
            }
            return Fixtures.emptyEvents(after: after, highWater: 43)
        }
        http.quotasHandler = { Fixtures.emptyQuotaList() }
        let ws = FakeWSStreaming()
        ws.queued = [FakeWSStreaming.stream(frames: [helloFrame()])]
        let store = PigeonStore(
            http: http, ws: ws,
            tokenStore: InMemoryTokenStore(initial: "token-pending-refresh"),
            profileStore: InMemoryProfileStore(baseURL: baseURL, device: device())
        )

        await store.restore()
        let initialLoaded = await waitFor {
            store.state.control != nil && store.hasLoadedMessages(for: "mis_alpha") &&
                http.messageCalls == 1
        }
        XCTAssertTrue(initialLoaded)
        // History is already marked loaded, so only the pending refresh set
        // can bring back the report.done card after the GET is cancelled.
        failNextMessageFetch = true
        history = finalHistory
        let cursorAdvanced = await waitFor {
            refreshFailed && store.state.cursor == 43 && http.messageCalls == 2
        }
        XCTAssertTrue(
            cursorAdvanced,
            "cursor=\(store.state.cursor) calls=\(http.messageCalls) " +
                "events=\(eventsAfter) state=\(store.connectionState) " +
                "error=\(store.lastErrorMessage ?? "nil")"
        )
        XCTAssertFalse(store.messages(for: "mis_alpha").contains { message in message.id == "msg_done" })
        XCTAssertTrue(store.hasLoadedMessages(for: "mis_alpha"))

        let (resumeStream, resumeContinuation) = AsyncThrowingStream<PigeonWSFrame, Error>.makeStream()
        resumeContinuation.yield(helloFrame())
        ws.queued = [resumeStream]
        await store.resumeFromForeground()
        let recovered = await waitFor {
            store.messages(for: "mis_alpha").contains { message in message.id == "msg_done" }
        }
        XCTAssertTrue(recovered)
        XCTAssertEqual(http.messageCalls, 3)
        XCTAssertTrue(eventsAfter.contains(43))
        XCTAssertEqual(store.state.cursor, 43)

        resumeContinuation.finish()
        store.unpairLocal()
    }

    func testRefreshMissionMessagesForcesFetchWhenHistoryAlreadyLoaded() async {
        let http = FakeHTTPTransport()
        http.snapshotHandler = { Fixtures.snapshot() }
        let latestHistory = Fixtures.decode(MessageList.self, """
        {"v":"0.1","stream_id":"stream-alpha","mission_id":"mis_alpha","limit":100,
         "high_water":43,"has_more":false,
         "messages":[
           {"id":"msg_latest","mission_id":"mis_alpha","author_id":"actor-executor",
            "kind":"report.done",
            "body":{"kind":"done","outcome":"green","artifact_ids":[]},
            "created_at":"2026-12-25T08:00:12Z"}
         ]}
        """)
        var history = Fixtures.emptyMessageList()
        http.messagesHandler = { _, _ in history }
        http.eventsHandler = { after, _ in Fixtures.emptyEvents(after: after) }
        http.quotasHandler = { Fixtures.emptyQuotaList() }
        let ws = FakeWSStreaming()
        let (stream, continuation) = AsyncThrowingStream<PigeonWSFrame, Error>.makeStream()
        continuation.yield(helloFrame())
        ws.queued = [stream]
        let store = PigeonStore(
            http: http, ws: ws,
            tokenStore: InMemoryTokenStore(initial: "token-force-refresh"),
            profileStore: InMemoryProfileStore(baseURL: baseURL, device: device())
        )

        await store.restore()
        let loaded = await waitFor {
            store.connectionState == .online && store.hasLoadedMessages(for: "mis_alpha")
        }
        XCTAssertTrue(loaded)
        XCTAssertTrue(store.messages(for: "mis_alpha").isEmpty)
        let callsBefore = http.messageCalls

        history = latestHistory
        await store.refreshMissionMessages(missionID: "mis_alpha")
        XCTAssertEqual(http.messageCalls, callsBefore + 1)
        XCTAssertTrue(store.hasLoadedMessages(for: "mis_alpha"))
        XCTAssertEqual(store.messages(for: "mis_alpha").map(\.id), ["msg_latest"])

        continuation.finish()
        store.unpairLocal()
    }

    func testRoleProfileDecodesLegacyPayloadsAndExecutionDefaults() throws {
        let legacyJSON = """
        {"slot":"alpha","display_name":"甲","color_token":"blue","sort_order":1,
         "enabled":true,"rev":2,"created_at":"2026-12-25T08:00:00Z",
         "updated_at":"2026-12-25T08:05:00Z"}
        """
        let legacy = try JSONDecoder().decode(RoleProfile.self, from: Data(legacyJSON.utf8))
        XCTAssertEqual(legacy.defaultModel, "")
        XCTAssertEqual(legacy.defaultReasoningEffort, "")
        XCTAssertEqual(legacy.defaultPermission, "")
        XCTAssertEqual(legacy.defaultSessionMode, "")
        XCTAssertNil(legacy.defaultSessionModeValue)

        let modernJSON = """
        {"slot":"alpha","display_name":"甲","color_token":"pink",
         "provider_kind":"engine-a","default_model":"model-alpha",
         "default_reasoning_effort":"high","default_permission":"workspace",
         "default_session_mode":"new",
         "sort_order":2,"enabled":true,"rev":3,
         "created_at":"2026-12-25T08:00:00Z","updated_at":"2026-12-25T08:05:00Z"}
        """
        let modern = try JSONDecoder().decode(RoleProfile.self, from: Data(modernJSON.utf8))
        XCTAssertEqual(modern.defaultModel, "model-alpha")
        XCTAssertEqual(modern.defaultReasoningEffort, "high")
        XCTAssertEqual(modern.defaultPermission, "workspace")
        XCTAssertEqual(modern.defaultSessionMode, "new")
        XCTAssertEqual(modern.defaultSessionModeValue, .new)
        let roundTrip = try JSONDecoder().decode(
            RoleProfile.self, from: JSONEncoder().encode(modern)
        )
        XCTAssertEqual(roundTrip, modern)
    }

    func testDeviceCommandEncodesRoleDefaultFieldsWithSnakeCase() throws {
        let command = DeviceCommand(
            msgID: "cmd-role-defaults", action: CommandAction.upsertRole, expectedRev: 0,
            slot: "alpha", displayName: "甲",
            defaultModel: "model-alpha", defaultReasoningEffort: "high",
            defaultPermission: "workspace", defaultSessionMode: "resume"
        )
        let data = try JSONEncoder().encode(command)
        let object = try XCTUnwrap(
            JSONSerialization.jsonObject(with: data) as? [String: Any]
        )
        XCTAssertEqual(object["default_model"] as? String, "model-alpha")
        XCTAssertEqual(object["default_reasoning_effort"] as? String, "high")
        XCTAssertEqual(object["default_permission"] as? String, "workspace")
        XCTAssertEqual(object["default_session_mode"] as? String, "resume")
        XCTAssertNil(object["defaultModel"])
        XCTAssertEqual(RoleSessionMode.resume.displayName, "续接会话")
        XCTAssertEqual(RoleSessionMode.new.displayName, "新开会话")
    }

    func testRoleExecutionResolutionPrefersMissionOverrideThenRoleDefault() {
        let role = RoleProfile(
            slot: "alpha", displayName: "甲",
            defaultModel: "role-model",
            defaultReasoningEffort: "high",
            defaultPermission: "workspace",
            defaultSessionMode: "new"
        )
        let defaultsOnly = role.resolvedExecution(
            preference: nil, workspaceDefaultPermission: .readonly
        )
        XCTAssertEqual(defaultsOnly.model, "role-model")
        XCTAssertEqual(defaultsOnly.reasoningEffort, "high")
        XCTAssertEqual(defaultsOnly.permission, .workspace)
        XCTAssertEqual(defaultsOnly.sessionMode, .new)

        let override = role.resolvedExecution(
            preference: MissionRoleExecutionPreference(
                model: "mission-model", reasoningEffort: "low",
                permission: "elevated_once", sessionMode: "resume"
            ),
            workspaceDefaultPermission: .readonly
        )
        XCTAssertEqual(override.model, "mission-model")
        XCTAssertEqual(override.reasoningEffort, "low")
        XCTAssertEqual(override.permission, .elevatedOnce)
        XCTAssertEqual(override.sessionMode, .resume)

        let bareRole = RoleProfile(slot: "beta", displayName: "乙")
        let fallback = bareRole.resolvedExecution(
            preference: MissionRoleExecutionPreference(model: "model-beta"),
            workspaceDefaultPermission: .workspace
        )
        XCTAssertEqual(fallback.model, "model-beta")
        XCTAssertEqual(fallback.reasoningEffort, "")
        XCTAssertEqual(fallback.permission, .workspace)
        XCTAssertEqual(fallback.sessionMode, .resume)
        XCTAssertNil(fallback.reasoningEffortOrNil)
        XCTAssertEqual(fallback.permission.rawValue, "workspace")
    }

    func testMissionRolePreferencesAreIsolatedPerMissionAndReloadFromProfileStore() {
        let profiles = InMemoryProfileStore()
        let store = PigeonStore(tokenStore: InMemoryTokenStore(), profileStore: profiles)
        let role = RoleProfile(
            slot: "alpha", displayName: "甲",
            defaultModel: "role-model",
            defaultReasoningEffort: "high",
            defaultPermission: "workspace"
        )

        store.setMissionRoleModel(missionID: "mis_a", slot: "alpha", model: " mission-model ")
        store.setMissionRoleReasoningEffort(
            missionID: "mis_a", slot: "alpha", reasoningEffort: " low "
        )
        store.setMissionRolePermission(
            missionID: "mis_a", slot: "alpha", permission: .elevatedOnce
        )
        store.setMissionRoleSessionMode(
            missionID: "mis_a", slot: "alpha", sessionMode: .new
        )
        let resolved = store.resolvedRoleExecution(
            missionID: "mis_a", slot: "alpha", role: role,
            workspaceDefaultPermission: .readonly
        )
        XCTAssertEqual(resolved.model, "mission-model")
        XCTAssertEqual(resolved.reasoningEffort, "low")
        XCTAssertEqual(resolved.permission, .elevatedOnce)
        XCTAssertEqual(resolved.sessionMode, .new)

        XCTAssertNil(store.missionRolePreference(missionID: "mis_b", slot: "alpha"))
        XCTAssertNil(store.missionRolePreference(missionID: "mis_a", slot: "beta"))
        let reloaded = PigeonStore(tokenStore: InMemoryTokenStore(), profileStore: profiles)
        XCTAssertEqual(
            reloaded.missionRolePreference(missionID: "mis_a", slot: "alpha"),
            MissionRoleExecutionPreference(
                model: "mission-model", reasoningEffort: "low",
                permission: "elevated_once", sessionMode: "new"
            )
        )

        // Model and effort are remembered independently for the mission role.
        store.setMissionRoleModel(
            missionID: "mis_a", slot: "alpha", model: "mission-model-2"
        )
        let afterModel = store.resolvedRoleExecution(
            missionID: "mis_a", slot: "alpha", role: role,
            workspaceDefaultPermission: .readonly
        )
        XCTAssertEqual(afterModel.model, "mission-model-2")
        XCTAssertEqual(afterModel.reasoningEffort, "low")
        XCTAssertEqual(afterModel.permission, .elevatedOnce)
        XCTAssertEqual(afterModel.sessionMode, .new)

        store.setMissionRolePermission(
            missionID: "mis_a", slot: "alpha", permission: nil
        )
        XCTAssertEqual(
            store.resolvedRoleExecution(
                missionID: "mis_a", slot: "alpha", role: role,
                workspaceDefaultPermission: .readonly
            ).permission,
            .workspace
        )
        store.setMissionRoleModel(missionID: "mis_a", slot: "alpha", model: nil)
        let clearedModel = store.resolvedRoleExecution(
            missionID: "mis_a", slot: "alpha", role: role,
            workspaceDefaultPermission: .readonly
        )
        XCTAssertEqual(clearedModel.model, "role-model")
        XCTAssertEqual(clearedModel.reasoningEffort, "low")
        XCTAssertEqual(clearedModel.sessionMode, .new)
        store.setMissionRoleReasoningEffort(
            missionID: "mis_a", slot: "alpha", reasoningEffort: nil
        )
        store.setMissionRoleSessionMode(
            missionID: "mis_a", slot: "alpha", sessionMode: nil
        )
        let cleared = store.resolvedRoleExecution(
            missionID: "mis_a", slot: "alpha", role: role,
            workspaceDefaultPermission: .readonly
        )
        XCTAssertEqual(cleared.model, "role-model")
        XCTAssertEqual(cleared.reasoningEffort, "high")
        XCTAssertNil(store.missionRolePreference(missionID: "mis_a", slot: "alpha"))
    }

    func testRoleSessionModePreferenceCodableSessionModeAndLegacyCompatibility() throws {
        let legacyJSON = """
        {"model":"model-a","reasoningEffort":"high","permission":"workspace"}
        """
        let legacy = try JSONDecoder().decode(
            MissionRoleExecutionPreference.self, from: Data(legacyJSON.utf8)
        )
        XCTAssertEqual(legacy.sessionMode, "")
        XCTAssertEqual(legacy.normalized.sessionMode, "")
        XCTAssertFalse(legacy.isEmpty)

        let modern = MissionRoleExecutionPreference(
            model: "model-a", reasoningEffort: "high",
            permission: "workspace", sessionMode: " NEW "
        )
        XCTAssertEqual(modern.normalized.sessionMode, "new")
        let encoded = try JSONEncoder().encode(modern)
        let object = try XCTUnwrap(
            JSONSerialization.jsonObject(with: encoded) as? [String: Any]
        )
        XCTAssertEqual(object["sessionMode"] as? String, " NEW ")
        let decoded = try JSONDecoder().decode(
            MissionRoleExecutionPreference.self, from: encoded
        )
        XCTAssertEqual(decoded, modern)

        let onlySessionMode = MissionRoleExecutionPreference(sessionMode: "resume")
        XCTAssertFalse(onlySessionMode.isEmpty)
        let empty = MissionRoleExecutionPreference(sessionMode: "   ")
        XCTAssertTrue(empty.normalized.isEmpty)
    }

    func testMissionRoleSessionModeIsIndependentPerRoleAndPersists() {
        let profiles = InMemoryProfileStore()
        let store = PigeonStore(tokenStore: InMemoryTokenStore(), profileStore: profiles)
        let roleA = RoleProfile(
            slot: "alpha", displayName: "甲",
            defaultReasoningEffort: "high", defaultSessionMode: "resume"
        )
        let roleB = RoleProfile(
            slot: "beta", displayName: "乙", defaultSessionMode: "new"
        )

        store.setMissionRoleSessionMode(
            missionID: "mis_a", slot: "alpha", sessionMode: .new
        )
        store.setMissionRoleSessionMode(
            missionID: "mis_a", slot: "beta", sessionMode: .resume
        )
        store.setMissionRoleReasoningEffort(
            missionID: "mis_a", slot: "alpha", reasoningEffort: "low"
        )
        store.setMissionRoleReasoningEffort(
            missionID: "mis_a", slot: "beta", reasoningEffort: "xhigh"
        )

        let resolvedA = store.resolvedRoleExecution(
            missionID: "mis_a", slot: "alpha", role: roleA,
            workspaceDefaultPermission: .readonly
        )
        let resolvedB = store.resolvedRoleExecution(
            missionID: "mis_a", slot: "beta", role: roleB,
            workspaceDefaultPermission: .readonly
        )
        XCTAssertEqual(resolvedA.sessionMode, .new)
        XCTAssertEqual(resolvedA.reasoningEffort, "low")
        XCTAssertEqual(resolvedB.sessionMode, .resume)
        XCTAssertEqual(resolvedB.reasoningEffort, "xhigh")

        let reloaded = PigeonStore(tokenStore: InMemoryTokenStore(), profileStore: profiles)
        XCTAssertEqual(
            reloaded.resolvedRoleExecution(
                missionID: "mis_a", slot: "alpha", role: roleA,
                workspaceDefaultPermission: .readonly
            ).sessionMode,
            .new
        )
        XCTAssertEqual(
            reloaded.resolvedRoleExecution(
                missionID: "mis_a", slot: "beta", role: roleB,
                workspaceDefaultPermission: .readonly
            ).sessionMode,
            .resume
        )
        XCTAssertEqual(
            reloaded.resolvedRoleExecution(
                missionID: "mis_b", slot: "alpha", role: roleA,
                workspaceDefaultPermission: .readonly
            ).sessionMode,
            .resume
        )
        XCTAssertEqual(
            reloaded.resolvedRoleExecution(
                missionID: "mis_b", slot: "beta", role: roleB,
                workspaceDefaultPermission: .readonly
            ).sessionMode,
            .new
        )
    }

    func testRoleEffortAvailabilityExplainsReadOnlyCases() {
        let dsf = EngineCatalogEntry(
            provider: "dsh", supportsModel: false, supportsEffort: false,
            supportsImages: true, defaultEfforts: nil, models: [], note: nil
        )
        let dsfAvailability = dsf.effortAvailability(selectedModelID: nil)
        XCTAssertFalse(dsfAvailability.canChoose)
        XCTAssertEqual(dsfAvailability.readOnlyHint, "当前引擎沿用默认推理配置")

        let modelWithoutEfforts = EngineCatalogEntry(
            provider: "agy", supportsModel: true, supportsEffort: true,
            supportsImages: true, defaultEfforts: ["high"],
            models: [
                EngineModelOption(
                    id: "independent", displayName: "Independent",
                    defaultEffort: nil, efforts: []
                )
            ], note: nil
        )
        let modelAvailability = modelWithoutEfforts.effortAvailability(
            selectedModelID: "independent"
        )
        XCTAssertFalse(modelAvailability.canChoose)
        XCTAssertEqual(
            modelAvailability.readOnlyHint, "所选模型不提供单独推理程度"
        )

        let codex = EngineCatalogEntry(
            provider: "codex", supportsModel: true, supportsEffort: true,
            supportsImages: true, defaultEfforts: ["low", "medium", "high", "xhigh"],
            models: [
                EngineModelOption(
                    id: "listed", displayName: "Listed",
                    defaultEffort: "medium", efforts: ["low", "medium", "high"]
                )
            ], note: nil
        )
        let engineDefault = codex.effortAvailability(selectedModelID: nil)
        XCTAssertTrue(engineDefault.canChoose)
        XCTAssertEqual(
            engineDefault.options, ["low", "medium", "high", "xhigh"]
        )
        XCTAssertNil(engineDefault.readOnlyHint)
        let modelScoped = codex.effortAvailability(selectedModelID: "listed")
        XCTAssertEqual(modelScoped.options, ["low", "medium", "high"])

        let noCatalogEffort = EngineCatalogEntry(
            provider: "codex", supportsModel: true, supportsEffort: true,
            supportsImages: true, defaultEfforts: [], models: [], note: nil
        )
        let emptyAvailability = noCatalogEffort.effortAvailability(selectedModelID: nil)
        XCTAssertFalse(emptyAvailability.canChoose)
        XCTAssertEqual(emptyAvailability.readOnlyHint, "当前引擎沿用默认推理配置")
    }

    func testUserDefaultsProfileStorePersistsMissionRolePreferences() {
        let suite = "pigeon.tests.mission-role.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suite)!
        defer { defaults.removePersistentDomain(forName: suite) }
        let key = MissionRoleExecutionPreference.storageKey(
            missionID: "mis_a", slot: "alpha"
        )
        let preferences = [
            key: MissionRoleExecutionPreference(
                model: "model-a", reasoningEffort: "high", permission: "workspace",
                sessionMode: "resume"
            )
        ]
        let first = UserDefaultsProfileStore(defaults: defaults)
        first.saveMissionRolePreferences(preferences)
        let second = UserDefaultsProfileStore(defaults: defaults)
        XCTAssertEqual(second.loadMissionRolePreferences(), preferences)
        second.saveMissionRolePreferences([:])
        XCTAssertTrue(
            UserDefaultsProfileStore(defaults: defaults).loadMissionRolePreferences().isEmpty
        )
    }

    /// Wave 7a-2: device B receives device A's message.appended broadcast
    /// carrying mission_rev=6, applies it without reloading the snapshot, and
    /// immediately posts using the revision derived from that event.
    func testDeviceBUsesEventDerivedMissionRevForNextPostWithoutSnapshotReload() async {
        let snapshot = Fixtures.snapshot() // mission mis_alpha at rev 5, cursor 42
        let http = FakeHTTPTransport()
        http.snapshotHandler = { snapshot }
        http.messagesHandler = { _, _ in Fixtures.emptyMessageList() }
        http.eventsHandler = { after, _ in Fixtures.emptyEvents(after: after) }
        http.quotasHandler = { Fixtures.emptyQuotaList() }
        http.commandHandler = { command in
            XCTAssertEqual(command.action, CommandAction.post)
            XCTAssertEqual(
                command.expectedRev, 6,
                "B must send the revision advanced by A's broadcast event"
            )
            XCTAssertEqual(command.missionID, "mis_alpha")
            XCTAssertEqual(command.text, "from B")
            return Fixtures.decode(CommandResponse.self, """
            {"v":"0.1","status":"ok",
             "result":{"message":{"id":"msg_b_post","mission_id":"mis_alpha",
              "author_id":"device:b","kind":"chat.human","body":{"text":"from B"},
              "created_at":"2026-12-25T08:01:00Z"},"rev":7,"event_seq":44},
             "event_seq":44}
            """)
        }
        let broadcast = """
        {"seq":43,"mission_id":"mis_alpha","kind":"message.appended",
         "entity_ref":"msg_from_a","entity_rev":1,
         "projection":{"message":{"id":"msg_from_a","mission_id":"mis_alpha",
          "author_id":"device:a","kind":"chat.human","body":{"text":"from A"},
          "created_at":"2026-12-25T08:00:30Z"},"mission_rev":6},
         "at":"2026-12-25T08:00:30Z"}
        """
        let eventsFrame = """
        {"type":"events","v":"0.1","stream_id":"stream-alpha","after":42,"high_water":43,
         "events":[\(broadcast)]}
        """
        let ws = FakeWSStreaming()
        let (stream, continuation) = AsyncThrowingStream<PigeonWSFrame, Error>.makeStream()
        continuation.yield(helloFrame())
        continuation.yield(Fixtures.wsFrame(eventsFrame))
        ws.queued = [stream]
        let tokens = InMemoryTokenStore(initial: "token-mission-rev")
        let profiles = InMemoryProfileStore(baseURL: baseURL, device: device())
        let store = PigeonStore(
            http: http, ws: ws, tokenStore: tokens, profileStore: profiles
        )

        await store.restore()
        let online = await waitFor { store.connectionState == .online }
        XCTAssertTrue(online, "store did not reach online: \(store.lastErrorMessage ?? "nil")")
        let applied = await waitFor { store.state.missions.first?.rev == 6 }
        XCTAssertTrue(applied, "A's broadcast mission_rev=6 did not reach B's state")
        XCTAssertEqual(store.state.cursor, 43)
        XCTAssertEqual(
            http.snapshotCalls, 1,
            "B must not reload the snapshot to learn mission_rev"
        )
        let fromA = store.messages(for: "mis_alpha").first { message in
            message.id == "msg_from_a"
        }
        XCTAssertEqual(fromA?.body.objectValue?["text"]?.stringValue, "from A")

        let posted = await store.postMessage(missionID: "mis_alpha", text: "from B")
        XCTAssertTrue(posted, "post failed: \(store.lastCommandErrorMessage ?? "nil")")
        XCTAssertEqual(http.commandCalls.count, 1)
        XCTAssertEqual(http.commandCalls.first?.expectedRev, 6)
        XCTAssertEqual(store.state.missions.first?.rev, 7)
        XCTAssertEqual(http.snapshotCalls, 1)

        continuation.finish()
        store.unpairLocal()
    }

    // MARK: Wave 7d refresh arbitration (store wiring)

    /// Two concurrent `refreshMissionMessages` calls coalesce onto one fetch.
    /// The second demand arrives while the first fetch is suspended, so the
    /// first completion must NOT clear pending; the completion loop must issue
    /// a follow-up fetch whose response becomes the final history.
    func testConcurrentRefreshMissionMessagesCoalescesAndKeepsPendingForFollowUp() async throws {
        let http = FakeHTTPTransport()
        http.snapshotHandler = { Fixtures.snapshot() }
        let suspended = SuspendedFetch<MessageList>()
        var suspendRefreshes = false
        http.messagesHandler = { _, _ in
            if suspendRefreshes {
                return try await suspended.fetch()
            }
            return Fixtures.emptyMessageList()
        }
        http.eventsHandler = { after, _ in Fixtures.emptyEvents(after: after) }
        http.quotasHandler = { Fixtures.emptyQuotaList() }
        let ws = FakeWSStreaming()
        let (stream, continuation) = AsyncThrowingStream<PigeonWSFrame, Error>.makeStream()
        continuation.yield(helloFrame())
        ws.queued = [stream]
        let store = PigeonStore(
            http: http, ws: ws,
            tokenStore: InMemoryTokenStore(initial: "token-concurrent-refresh"),
            profileStore: InMemoryProfileStore(baseURL: baseURL, device: device())
        )

        await store.restore()
        let loaded = await waitFor {
            store.connectionState == .online && store.hasLoadedMessages(for: "mis_alpha")
        }
        XCTAssertTrue(loaded)
        XCTAssertEqual(http.messageCalls, 1)
        suspendRefreshes = true

        let firstHistory = Fixtures.decode(MessageList.self, """
        {"v":"0.1","stream_id":"stream-alpha","mission_id":"mis_alpha","limit":100,
         "high_water":43,"has_more":false,
         "messages":[
           {"id":"msg_refresh_first","mission_id":"mis_alpha","author_id":"actor-executor",
            "kind":"report.progress","body":{"kind":"progress","phase":"build","text":"first"},
            "created_at":"2026-12-25T08:00:20Z"}
         ]}
        """)
        let secondHistory = Fixtures.decode(MessageList.self, """
        {"v":"0.1","stream_id":"stream-alpha","mission_id":"mis_alpha","limit":100,
         "high_water":43,"has_more":false,
         "messages":[
           {"id":"msg_refresh_first","mission_id":"mis_alpha","author_id":"actor-executor",
            "kind":"report.progress","body":{"kind":"progress","phase":"build","text":"first"},
            "created_at":"2026-12-25T08:00:20Z"},
           {"id":"msg_refresh_second","mission_id":"mis_alpha","author_id":"actor-executor",
            "kind":"report.progress","body":{"kind":"progress","phase":"review","text":"second"},
            "created_at":"2026-12-25T08:00:21Z"}
         ]}
        """)

        let firstRefresh = Task { await store.refreshMissionMessages(missionID: "mis_alpha") }
        let secondRefresh = Task { await store.refreshMissionMessages(missionID: "mis_alpha") }

        let firstSuspended = await waitFor {
            suspended.pendingCount == 1 && http.messageCalls == 2
        }
        XCTAssertTrue(firstSuspended)
        // The second refresh coalesces onto the in-flight request: no parallel
        // fetch is started while the first read is suspended.
        try await Task.sleep(nanoseconds: 80_000_000)
        XCTAssertEqual(http.messageCalls, 2)
        XCTAssertEqual(suspended.pendingCount, 1)

        suspended.resumeNext(with: firstHistory)
        // The first response applied, but the newer demand keeps pending set so
        // a follow-up fetch must start.
        let followUpStarted = await waitFor {
            suspended.pendingCount == 1 && http.messageCalls == 3
        }
        XCTAssertTrue(
            followUpStarted,
            "pending was mis-cleared after the first completion; calls=\(http.messageCalls)"
        )
        XCTAssertTrue(store.messages(for: "mis_alpha").contains { message in message.id == "msg_refresh_first" })
        XCTAssertFalse(store.messages(for: "mis_alpha").contains { message in message.id == "msg_refresh_second" })

        suspended.resumeNext(with: secondHistory)
        await firstRefresh.value
        await secondRefresh.value
        let settled = await waitFor {
            store.messages(for: "mis_alpha").map(\.id) == ["msg_refresh_first", "msg_refresh_second"] &&
                !store.isLoadingMessages(for: "mis_alpha")
        }
        XCTAssertTrue(settled)
        XCTAssertEqual(http.messageCalls, 3)
        XCTAssertTrue(store.hasLoadedMessages(for: "mis_alpha"))

        continuation.finish()
        store.unpairLocal()
    }

    /// A message refresh response that arrives after unpair/reset must be
    /// rejected as stale and must never repopulate the cleared store.
    func testLateMessageResponseAfterUnpairIsRejected() async throws {
        let http = FakeHTTPTransport()
        http.snapshotHandler = { Fixtures.snapshot() }
        let suspended = SuspendedFetch<MessageList>()
        var suspendRefreshes = false
        http.messagesHandler = { _, _ in
            if suspendRefreshes {
                return try await suspended.fetch()
            }
            return Fixtures.emptyMessageList()
        }
        http.eventsHandler = { after, _ in Fixtures.emptyEvents(after: after) }
        http.quotasHandler = { Fixtures.emptyQuotaList() }
        let ws = FakeWSStreaming()
        let (stream, continuation) = AsyncThrowingStream<PigeonWSFrame, Error>.makeStream()
        continuation.yield(helloFrame())
        ws.queued = [stream]
        let store = PigeonStore(
            http: http, ws: ws,
            tokenStore: InMemoryTokenStore(initial: "token-late-refresh"),
            profileStore: InMemoryProfileStore(baseURL: baseURL, device: device())
        )

        await store.restore()
        let loaded = await waitFor {
            store.connectionState == .online && store.hasLoadedMessages(for: "mis_alpha")
        }
        XCTAssertTrue(loaded)
        suspendRefreshes = true

        let refresh = Task { await store.refreshMissionMessages(missionID: "mis_alpha") }
        let inFlight = await waitFor { suspended.pendingCount == 1 && http.messageCalls == 2 }
        XCTAssertTrue(inFlight)

        // Unpairing resets the refresh arbiter and the sync generation while
        // the old HTTP read is still suspended.
        store.unpairLocal()
        XCTAssertEqual(store.connectionState, .unpaired)
        XCTAssertNil(store.state.control)

        let lateHistory = Fixtures.decode(MessageList.self, """
        {"v":"0.1","stream_id":"stream-alpha","mission_id":"mis_alpha","limit":100,
         "high_water":43,"has_more":false,
         "messages":[
           {"id":"msg_late","mission_id":"mis_alpha","author_id":"actor-executor",
            "kind":"report.progress","body":{"kind":"progress","phase":"build","text":"late"},
            "created_at":"2026-12-25T08:00:20Z"}
         ]}
        """)
        suspended.resumeNext(with: lateHistory)
        await refresh.value
        try await Task.sleep(nanoseconds: 100_000_000)

        XCTAssertTrue(
            store.messages(for: "mis_alpha").isEmpty,
            "late response from before unpair must be dropped"
        )
        XCTAssertTrue(store.state.messagesByMission.isEmpty)
        XCTAssertFalse(store.hasLoadedMessages(for: "mis_alpha"))
        XCTAssertFalse(store.isLoadingMessages(for: "mis_alpha"))
        XCTAssertEqual(http.messageCalls, 2)

        continuation.finish()
    }

    /// A snapshot refresh demand registered (by a WS event) while a STALE_REV
    /// direct snapshot load is suspended must coalesce behind the in-flight
    /// load, survive its older completion, and trigger a follow-up fetch whose
    /// response becomes the final state. The older snapshot never wins.
    func testSnapshotRefreshRequestedDuringDirectLoadGetsFollowUpAndLatestSnapshotWins() async throws {
        var oldSnapshot = Fixtures.snapshot()
        oldSnapshot.roles = [makeRole(displayName: "旧名", rev: 1)]
        let newerSnapshot: PigeonSnapshot = {
            var snapshot = Fixtures.decode(
                PigeonSnapshot.self,
                Fixtures.snapshotJSON.replacingOccurrences(
                    of: "\"high_water\": 42", with: "\"high_water\": 43"
                )
            )
            snapshot.roles = [makeRole(displayName: "新名", rev: 2)]
            return snapshot
        }()
        let suspended = SuspendedFetch<PigeonSnapshot>()
        var suspendSnapshots = false
        let http = FakeHTTPTransport()
        http.snapshotHandler = {
            if suspendSnapshots {
                return try await suspended.fetch()
            }
            return Fixtures.snapshot()
        }
        http.messagesHandler = { _, _ in Fixtures.emptyMessageList() }
        http.eventsHandler = { after, _ in Fixtures.emptyEvents(after: after) }
        http.quotasHandler = { Fixtures.emptyQuotaList() }
        http.commandHandler = { command in
            XCTAssertEqual(command.action, CommandAction.decide)
            throw PigeonClientError.http(
                status: 409, code: "STALE_REV", message: "gate revision is stale"
            )
        }
        let ws = FakeWSStreaming()
        let (stream, continuation) = AsyncThrowingStream<PigeonWSFrame, Error>.makeStream()
        continuation.yield(helloFrame())
        ws.queued = [stream]
        let store = PigeonStore(
            http: http, ws: ws,
            tokenStore: InMemoryTokenStore(initial: "token-snapshot-followup"),
            profileStore: InMemoryProfileStore(baseURL: baseURL, device: device())
        )

        await store.restore()
        let online = await waitFor { store.connectionState == .online }
        XCTAssertTrue(online)
        XCTAssertEqual(http.snapshotCalls, 1)
        XCTAssertTrue(store.roles.isEmpty)

        suspendSnapshots = true
        let decided = await store.decide(gateID: "gate_1", decision: .approve)
        XCTAssertFalse(decided)
        let directLoadInFlight = await waitFor {
            http.snapshotCalls == 2 && suspended.pendingCount == 1
        }
        XCTAssertTrue(directLoadInFlight)

        // A WS event asks for a snapshot refresh while the STALE_REV direct
        // load is still suspended.
        let gateChanged = Fixtures.wsFrame("""
        {"type":"events","v":"0.1","stream_id":"stream-alpha","after":42,"high_water":43,
         "events":[
           {"seq":43,"mission_id":"mis_alpha","kind":"gate.changed","entity_ref":"gate_1","entity_rev":3,
            "projection":{"gate_id":"gate_1","mission_id":"mis_alpha","run_id":"run_1","kind":"plan",
             "state":"invalidated","rev":3,"blocked":false,"subject":"subject-alpha",
             "expires_at":"2026-12-26T08:00:00Z","question":"Approve plan?","options":["yes","no"],
             "proposal_ref":"art_alpha","reason":"Plan gate","decision":"","reply_text":"","selected_option":""},
            "at":"2026-12-25T08:00:10Z"}
         ]}
        """)
        continuation.yield(gateChanged)
        let eventApplied = await waitFor {
            store.state.gates["gate_1"]?.state == "invalidated" && store.state.highWater == 43
        }
        XCTAssertTrue(eventApplied)
        XCTAssertEqual(store.state.cursor, 43)
        try await Task.sleep(nanoseconds: 60_000_000)
        XCTAssertEqual(
            http.snapshotCalls, 2,
            "refresh demand must coalesce behind the in-flight direct load"
        )

        // The older suspended direct load completes. It is a same-generation
        // stale snapshot (highWater 42 < applied cursor 43), so P1-07 rejects
        // it and the coordinator forces a follow-up refresh for the newer
        // demand.
        suspended.resumeNext(with: oldSnapshot)
        let followUp = await waitFor {
            http.snapshotCalls == 3 && suspended.pendingCount == 1
        }
        XCTAssertTrue(followUp, "pending snapshot demand was mis-cleared")
        XCTAssertTrue(
            store.roles.isEmpty,
            "a same-generation snapshot older than the applied cursor must not apply"
        )
        XCTAssertEqual(store.state.cursor, 43)

        suspended.resumeNext(with: newerSnapshot)
        let latest = await waitFor {
            store.roles.first?.displayName == "新名" && store.roles.first?.rev == 2
        }
        XCTAssertTrue(latest)
        // The follow-up snapshot never moves the applied event cursor.
        XCTAssertEqual(store.state.cursor, 43)
        XCTAssertEqual(store.state.highWater, 43)
        // Let refreshAuthoritativeState finish its message load and settle.
        let settled = await waitFor {
            http.messageCalls == 2 && store.connectionState == .online
        }
        XCTAssertTrue(settled)
        try await Task.sleep(nanoseconds: 100_000_000)
        XCTAssertEqual(http.snapshotCalls, 3, "no extra snapshot fetch after pending drained")
        XCTAssertEqual(store.roles.first?.displayName, "新名")

        continuation.finish()
        store.unpairLocal()
    }

    /// Wave 7d B-1: `reconnectNow` bumps the sync generation while the first
    /// bootstrap's snapshot read is suspended. The new generation must
    /// supersede the old in-flight slot and hydrate normally; the old response
    /// arriving later must never overwrite the new state.
    func testReconnectDuringSuspendedBootstrapSupersedesOldSnapshotAndHydrates() async throws {
        var oldSnapshot = Fixtures.snapshot()   // high_water 42, no roles
        oldSnapshot.roles = [makeRole(displayName: "旧名", rev: 1)]
        var freshSnapshot = Fixtures.decode(
            PigeonSnapshot.self,
            Fixtures.snapshotJSON.replacingOccurrences(
                of: "\"high_water\": 42", with: "\"high_water\": 44"
            )
        )
        freshSnapshot.roles = [makeRole(displayName: "新名", rev: 2)]

        let suspended = SuspendedFetch<PigeonSnapshot>()
        var snapshotAttempt = 0
        let http = FakeHTTPTransport()
        http.snapshotHandler = {
            snapshotAttempt += 1
            if snapshotAttempt == 1 {
                return try await suspended.fetch()
            }
            return freshSnapshot
        }
        http.messagesHandler = { _, _ in Fixtures.emptyMessageList() }
        http.eventsHandler = { after, _ in Fixtures.emptyEvents(after: after, highWater: 44) }
        http.quotasHandler = { Fixtures.emptyQuotaList() }
        let ws = FakeWSStreaming()
        let (stream, continuation) = AsyncThrowingStream<PigeonWSFrame, Error>.makeStream()
        continuation.yield(.hello(WSHelloFrame(
            type: "hello", v: "0.1", streamID: "stream-alpha", after: 44, highWater: 44
        )))
        ws.queued = [stream]
        let store = PigeonStore(
            http: http, ws: ws,
            tokenStore: InMemoryTokenStore(initial: "token-bootstrap-reconnect"),
            profileStore: InMemoryProfileStore(baseURL: baseURL, device: device())
        )

        await store.restore()
        let firstBootstrapSuspended = await waitFor {
            suspended.pendingCount == 1 && http.snapshotCalls == 1
        }
        XCTAssertTrue(firstBootstrapSuspended)
        XCTAssertNil(store.state.control)
        XCTAssertTrue(store.isBootstrapping)

        // Network recovery / manual retry bumps the sync generation while the
        // first bootstrap's snapshot read is still suspended.
        await store.reconnectNow(resetTransport: true)
        let hydrated = await waitFor {
            store.state.control != nil && store.state.highWater == 44 &&
                store.roles.first?.displayName == "新名" &&
                store.connectionState == .online
        }
        XCTAssertTrue(
            hydrated,
            "new-generation bootstrap did not hydrate: control=\(String(describing: store.state.control)) " +
                "online=\(store.connectionState) calls=\(http.snapshotCalls) " +
                "error=\(store.lastErrorMessage ?? "nil")"
        )
        XCTAssertEqual(http.snapshotCalls, 2)
        XCTAssertFalse(store.isBootstrapping)
        XCTAssertTrue(store.hasLoadedMessages(for: "mis_alpha"))
        XCTAssertEqual(store.state.cursor, 44)
        XCTAssertEqual(ws.requestedAfter, [44], "WS must open at the new snapshot's cursor")

        // The old suspended bootstrap response finally arrives with different
        // data; it must be rejected and never overwrite the new state.
        suspended.resumeNext(with: oldSnapshot)
        try await Task.sleep(nanoseconds: 150_000_000)
        XCTAssertEqual(store.state.control?.streamID, "stream-alpha")
        XCTAssertEqual(store.state.highWater, 44)
        XCTAssertEqual(store.state.cursor, 44)
        XCTAssertEqual(store.roles.first?.displayName, "新名")
        XCTAssertEqual(store.roles.first?.rev, 2)
        XCTAssertEqual(store.connectionState, .online)
        XCTAssertEqual(http.snapshotCalls, 2, "old generation must not trigger a refetch")
        XCTAssertEqual(http.messageCalls, 1)
        XCTAssertTrue(suspended.pendingCount == 0)

        continuation.finish()
        store.unpairLocal()
    }

    // MARK: P1-07 same-generation stale snapshots (store wiring)

    private func snapshotWith(
        highWater: Int64, title: String, missionRev: Int64,
        roleName: String?, roleRev: Int64, gateState: String = "pending_human",
        gateRev: Int64 = 2
    ) -> PigeonSnapshot {
        let json = Fixtures.snapshotJSON
            .replacingOccurrences(of: "\"high_water\": 42", with: "\"high_water\": \(highWater)")
            .replacingOccurrences(of: "\"Alpha mission\"", with: "\"\(title)\"")
            .replacingOccurrences(of: "\"rev\": 5", with: "\"rev\": \(missionRev)")
            .replacingOccurrences(
                of: "\"state\": \"pending_human\", \"rev\": 2",
                with: "\"state\": \"\(gateState)\", \"rev\": \(gateRev)"
            )
        var snapshot = Fixtures.decode(PigeonSnapshot.self, json)
        if let roleName {
            snapshot.roles = [makeRole(displayName: roleName, rev: roleRev)]
        } else {
            snapshot.roles = []
        }
        return snapshot
    }

    private func wsEventFrame(
        seq: Int64, highWater: Int64, gateRev: Int64, gateState: String, missionRev: Int64
    ) -> PigeonWSFrame {
        let json = """
        {"type":"events","v":"0.1","stream_id":"stream-alpha","after":\(highWater - 1),
         "high_water":\(highWater),"events":[
           {"seq":\(seq),"mission_id":"mis_alpha","kind":"gate.changed",
            "entity_ref":"gate_1","entity_rev":\(gateRev),
            "projection":{"gate_id":"gate_1","mission_id":"mis_alpha","run_id":"run_1",
             "kind":"plan","state":"\(gateState)","rev":\(gateRev),"blocked":false,
             "subject":"subject-alpha","mission_rev":\(missionRev)},
            "at":"2026-12-25T08:30:00Z"}
         ]}
        """
        return Fixtures.wsFrame(json)
    }

    /// A same-generation snapshot carrying highWater 100 arrives after WS seq
    /// 101 has been applied: it must not overwrite WS state or clear pending;
    /// the loop refetches and only the highWater 101 snapshot applies.
    func testSameGenerationStaleSnapshotNeverOverwritesWSStateAndRefetches() async throws {
        let base = snapshotWith(
            highWater: 100, title: "Base", missionRev: 5, roleName: nil, roleRev: 1
        )
        let stale = snapshotWith(
            highWater: 100, title: "Stale Title", missionRev: 5,
            roleName: "Stale Role", roleRev: 1
        )
        let fresh = snapshotWith(
            highWater: 101, title: "Fresh Title", missionRev: 12,
            roleName: "Fresh Role", roleRev: 2, gateState: "invalidated", gateRev: 3
        )
        let suspended = SuspendedFetch<PigeonSnapshot>()
        var snapshotAttempt = 0
        let http = FakeHTTPTransport()
        http.snapshotHandler = {
            snapshotAttempt += 1
            if snapshotAttempt == 1 { return base }
            return try await suspended.fetch()
        }
        http.messagesHandler = { _, _ in Fixtures.emptyMessageList(highWater: 100) }
        http.eventsHandler = { after, _ in Fixtures.emptyEvents(after: after, highWater: 100) }
        http.quotasHandler = { Fixtures.emptyQuotaList() }
        let ws = FakeWSStreaming()
        let (stream, continuation) = AsyncThrowingStream<PigeonWSFrame, Error>.makeStream()
        continuation.yield(.hello(WSHelloFrame(
            type: "hello", v: "0.1", streamID: "stream-alpha", after: 100, highWater: 100
        )))
        continuation.yield(wsEventFrame(
            seq: 101, highWater: 101, gateRev: 3, gateState: "invalidated", missionRev: 12
        ))
        ws.queued = [stream]
        let store = PigeonStore(
            http: http, ws: ws,
            tokenStore: InMemoryTokenStore(initial: "token-stale-snapshot"),
            profileStore: InMemoryProfileStore(baseURL: baseURL, device: device())
        )

        await store.restore()
        let refreshSuspended = await waitFor {
            suspended.pendingCount == 1 && snapshotAttempt == 2
        }
        XCTAssertTrue(
            refreshSuspended,
            "event seq 101 should request a snapshot refresh: calls=\(snapshotAttempt) " +
                "cursor=\(store.state.cursor) error=\(store.lastErrorMessage ?? "nil")"
        )
        XCTAssertEqual(store.state.cursor, 101)
        XCTAssertEqual(store.state.highWater, 101)
        XCTAssertEqual(store.state.missions.first?.rev, 12)
        XCTAssertEqual(store.state.gates["gate_1"]?.state, "invalidated")
        XCTAssertTrue(store.roles.isEmpty)

        // The delayed snapshot only contains state up to highWater 100.
        suspended.resumeNext(with: stale)
        let retried = await waitFor {
            snapshotAttempt == 3 && suspended.pendingCount == 1
        }
        XCTAssertTrue(
            retried,
            "stale snapshot must keep the refresh demand and refetch: calls=\(snapshotAttempt) " +
                "pending=\(suspended.pendingCount)"
        )
        // Stale snapshot was never applied.
        XCTAssertTrue(store.roles.isEmpty, "stale snapshot must not apply")
        XCTAssertEqual(store.state.missions.first?.rev, 12)
        XCTAssertEqual(store.state.missions.first?.title, "Base")
        XCTAssertEqual(store.state.gates["gate_1"]?.state, "invalidated")
        XCTAssertEqual(store.state.cursor, 101)
        XCTAssertEqual(store.state.highWater, 101)

        suspended.resumeNext(with: fresh)
        let applied = await waitFor {
            store.roles.first?.displayName == "Fresh Role" &&
                store.state.missions.first?.title == "Fresh Title"
        }
        XCTAssertTrue(
            applied,
            "fresh snapshot should apply: calls=\(snapshotAttempt) " +
                "roles=\(store.roles.map(\.displayName))"
        )
        XCTAssertEqual(store.roles.first?.rev, 2)
        XCTAssertEqual(store.state.missions.first?.rev, 12)
        XCTAssertEqual(store.state.cursor, 101)
        try await Task.sleep(nanoseconds: 150_000_000)
        XCTAssertEqual(snapshotAttempt, 3, "pending demand must be cleared by the fresh snapshot")
        XCTAssertEqual(suspended.pendingCount, 0)
        XCTAssertEqual(store.connectionState, .online)

        continuation.finish()
        store.unpairLocal()
    }

    /// A server that keeps returning an older snapshot than the applied WS
    /// state must not spin forever; the pending demand survives the bounded
    /// refetches and is satisfied by the next fresh snapshot.
    func testStaleSnapshotRefetchIsBoundedAndKeepsPendingDemand() async throws {
        let base = snapshotWith(
            highWater: 100, title: "Base", missionRev: 5, roleName: nil, roleRev: 1
        )
        let stale = snapshotWith(
            highWater: 100, title: "Stale Title", missionRev: 5,
            roleName: "Stale Role", roleRev: 1
        )
        let fresh = snapshotWith(
            highWater: 102, title: "Fresh After Bound", missionRev: 13,
            roleName: "Fresh After Bound", roleRev: 2, gateState: "invalidated", gateRev: 4
        )
        var snapshotAttempt = 0
        let http = FakeHTTPTransport()
        http.snapshotHandler = {
            snapshotAttempt += 1
            if snapshotAttempt == 1 { return base }
            if snapshotAttempt <= 5 { return stale }
            return fresh
        }
        http.messagesHandler = { _, _ in Fixtures.emptyMessageList(highWater: 100) }
        http.eventsHandler = { after, _ in Fixtures.emptyEvents(after: after, highWater: 100) }
        http.quotasHandler = { Fixtures.emptyQuotaList() }
        let ws = FakeWSStreaming()
        let (stream, continuation) = AsyncThrowingStream<PigeonWSFrame, Error>.makeStream()
        continuation.yield(.hello(WSHelloFrame(
            type: "hello", v: "0.1", streamID: "stream-alpha", after: 100, highWater: 100
        )))
        continuation.yield(wsEventFrame(
            seq: 101, highWater: 101, gateRev: 3, gateState: "invalidated", missionRev: 12
        ))
        ws.queued = [stream]
        let store = PigeonStore(
            http: http, ws: ws,
            tokenStore: InMemoryTokenStore(initial: "token-stale-bound"),
            profileStore: InMemoryProfileStore(baseURL: baseURL, device: device())
        )

        await store.restore()
        let bounded = await waitFor { snapshotAttempt == 5 }
        XCTAssertTrue(
            bounded,
            "first stale refresh should be bounded to 1 + 3 retries: calls=\(snapshotAttempt)"
        )
        try await Task.sleep(nanoseconds: 150_000_000)
        XCTAssertEqual(snapshotAttempt, 5, "stale snapshot retries must be bounded")
        XCTAssertTrue(store.roles.isEmpty)
        XCTAssertEqual(store.state.missions.first?.rev, 12)
        XCTAssertEqual(store.state.cursor, 101)

        // Pending demand survived: the next event drains it and a fresh
        // snapshot applies.
        continuation.yield(wsEventFrame(
            seq: 102, highWater: 102, gateRev: 4, gateState: "approved", missionRev: 13
        ))
        let applied = await waitFor {
            store.roles.first?.displayName == "Fresh After Bound" &&
                store.state.missions.first?.rev == 13
        }
        XCTAssertTrue(
            applied,
            "pending demand should survive bounded stale refetches: calls=\(snapshotAttempt) " +
                "roles=\(store.roles.map(\.displayName))"
        )
        XCTAssertEqual(store.state.missions.first?.title, "Fresh After Bound")
        XCTAssertEqual(store.state.cursor, 102)
        XCTAssertEqual(store.state.highWater, 102)
        try await Task.sleep(nanoseconds: 120_000_000)
        XCTAssertEqual(snapshotAttempt, 6)

        continuation.finish()
        store.unpairLocal()
    }

    // MARK: P1-08 generation-scoped message load counts and sync loop

    /// G1's suspended message load leaves its count behind; after the sync
    /// generation advances, G2 must not be blocked by the old generation's
    /// count and must load the missing mission history.
    func testNewGenerationLoadsMissingMessagesDespiteStaleGenerationInFlightCount() async throws {
        let loadedHistory = Fixtures.decode(MessageList.self, """
        {"v":"0.1","stream_id":"stream-alpha","mission_id":"mis_alpha","limit":100,
         "high_water":43,"has_more":false,
         "messages":[
           {"id":"msg_generation_two","mission_id":"mis_alpha","author_id":"actor-executor",
            "kind":"report.progress","body":{"kind":"progress","phase":"build","text":"fresh generation"},
            "created_at":"2026-12-25T08:00:20Z"}
         ]}
        """)
        let suspended = SuspendedFetch<MessageList>()
        var messageAttempt = 0
        let http = FakeHTTPTransport()
        http.snapshotHandler = { Fixtures.snapshot() }
        http.messagesHandler = { _, _ in
            messageAttempt += 1
            if messageAttempt == 1 { return try await suspended.fetch() }
            return loadedHistory
        }
        http.eventsHandler = { after, _ in Fixtures.emptyEvents(after: after) }
        http.quotasHandler = { Fixtures.emptyQuotaList() }
        let ws = FakeWSStreaming()
        let (stream, continuation) = AsyncThrowingStream<PigeonWSFrame, Error>.makeStream()
        continuation.yield(helloFrame())
        ws.queued = [stream]
        let store = PigeonStore(
            http: http, ws: ws,
            tokenStore: InMemoryTokenStore(initial: "token-generation-count"),
            profileStore: InMemoryProfileStore(baseURL: baseURL, device: device())
        )

        await store.restore()
        let firstSuspended = await waitFor {
            suspended.pendingCount == 1 && http.messageCalls == 1 &&
                store.state.control != nil
        }
        XCTAssertTrue(firstSuspended)
        XCTAssertTrue(
            store.isLoadingMessages(for: "mis_alpha"),
            "G1's in-flight load is visible as loading in the current generation"
        )
        XCTAssertFalse(store.hasLoadedMessages(for: "mis_alpha"))

        await store.reconnectNow(resetTransport: true)
        let secondGenerationLoaded = await waitFor {
            http.messageCalls == 2 && store.hasLoadedMessages(for: "mis_alpha") &&
                store.messages(for: "mis_alpha").contains { message in
                    message.id == "msg_generation_two"
                } && store.connectionState == .online
        }
        XCTAssertTrue(
            secondGenerationLoaded,
            "G2 must not be blocked by G1's stale count: messageCalls=\(http.messageCalls) " +
                "loaded=\(store.hasLoadedMessages(for: "mis_alpha")) " +
                "state=\(store.connectionState)"
        )
        XCTAssertFalse(store.isLoadingMessages(for: "mis_alpha"))

        // G1's late response must not apply, must not double-decrement the
        // new generation's count and must not reload history.
        suspended.resumeNext(with: Fixtures.emptyMessageList())
        try await Task.sleep(nanoseconds: 120_000_000)
        XCTAssertEqual(http.messageCalls, 2)
        XCTAssertTrue(store.messages(for: "mis_alpha").contains { message in
            message.id == "msg_generation_two"
        })
        XCTAssertFalse(store.isLoadingMessages(for: "mis_alpha"))
        XCTAssertTrue(store.hasLoadedMessages(for: "mis_alpha"))

        continuation.finish()
        store.unpairLocal()
    }

    /// A transport-level `CancellationError` (the task itself is still alive
    /// and the generation is unchanged) is recoverable: the sync loop marks
    /// offline, backs off and retries instead of exiting.
    func testSyncLoopRecoversFromTransportCancellationAndReconnectsOnline() async throws {
        var eventAttempt = 0
        let http = FakeHTTPTransport()
        http.snapshotHandler = { Fixtures.snapshot() }
        http.messagesHandler = { _, _ in Fixtures.emptyMessageList() }
        http.eventsHandler = { after, _ in
            eventAttempt += 1
            if eventAttempt == 1 { throw CancellationError() }
            return Fixtures.emptyEvents(after: after)
        }
        http.quotasHandler = { Fixtures.emptyQuotaList() }
        let ws = FakeWSStreaming()
        // The first WS pass ends normally so the loop enters its catch-up
        // path (where events #1 throws CancellationError); the second WS
        // stream stays open and drives the recovered loop back online.
        let firstStream = FakeWSStreaming.stream(frames: [helloFrame()])
        let (stream, continuation) = AsyncThrowingStream<PigeonWSFrame, Error>.makeStream()
        continuation.yield(helloFrame())
        ws.queued = [firstStream, stream]
        let store = PigeonStore(
            http: http, ws: ws,
            tokenStore: InMemoryTokenStore(initial: "token-transport-cancel"),
            profileStore: InMemoryProfileStore(baseURL: baseURL, device: device())
        )

        await store.restore()
        let recovered = await waitFor(6) {
            http.eventsCalls >= 2 && store.connectionState == .online &&
                store.state.control != nil
        }
        XCTAssertTrue(
            recovered,
            "transport cancellation must retry and restore online: events=\(http.eventsCalls) " +
                "state=\(store.connectionState) error=\(store.lastErrorMessage ?? "nil")"
        )
        XCTAssertGreaterThanOrEqual(http.eventsCalls, 2)
        XCTAssertEqual(store.state.cursor, 42)

        continuation.finish()
        store.unpairLocal()
    }

    /// `.pairingEpochChanged` belongs to an old pairing; the sync loop must
    /// exit silently instead of reporting an offline error and retrying.
    func testSyncLoopExitsSilentlyOnPairingEpochChanged() async throws {
        let http = FakeHTTPTransport()
        http.snapshotHandler = { Fixtures.snapshot() }
        http.messagesHandler = { _, _ in Fixtures.emptyMessageList() }
        http.eventsHandler = { _, _ in throw PigeonClientError.pairingEpochChanged }
        http.quotasHandler = { Fixtures.emptyQuotaList() }
        let ws = FakeWSStreaming()
        ws.queued = [FakeWSStreaming.failingStream(PigeonClientError.pairingEpochChanged)]
        let store = PigeonStore(
            http: http, ws: ws,
            tokenStore: InMemoryTokenStore(initial: "token-epoch-changed"),
            profileStore: InMemoryProfileStore(baseURL: baseURL, device: device())
        )

        await store.restore()
        let attempted = await waitFor { store.state.control != nil }
        XCTAssertTrue(attempted)
        try await Task.sleep(nanoseconds: 250_000_000)
        XCTAssertEqual(http.eventsCalls, 0, "pairingEpochChanged must abort before event catch-up")
        XCTAssertNil(store.lastErrorMessage)
        XCTAssertNotEqual(store.connectionState, .offline)

        store.unpairLocal()
    }

    // MARK: P0-05 pairing epoch isolation (store)

    private func pairResponseB() -> PairCompleteResponse {
        Fixtures.decode(PairCompleteResponse.self, """
        {"v":"0.1","device":{"id":"dev_b","name":"B mac","platform":"macos","active":true},
         "token":"pair-token-b"}
        """)
    }

    private func uploadedAttachmentFixture() -> UploadedAttachment {
        Fixtures.decode(UploadedAttachment.self, """
        {"id":"att_epoch","media_type":"image/png","bytes":3,"digest":"\(Fixtures.digestA)"}
        """)
    }

    private func quotaListFixture(slot: String, remaining: Double) -> QuotaList {
        Fixtures.decode(QuotaList.self, """
        {"v":"0.1","generated_at":"2026-12-25T08:00:00Z","quotas":[
          {"slot":"\(slot)","provider":"codex","status":"ok","windows":[
            {"name":"weekly","remaining_percent":\(remaining)}
          ],"source":"rollout"}
        ]}
        """)
    }

    /// A read issued for pairing A that resolves after unpair + pairing B
    /// must be dropped silently: it cannot write A's data into B's state or
    /// clear B's credentials.
    func testOldPairingReadAfterRepairIsDiscardedAndNewCredentialsSurvive() async throws {
        let suspendedQuota = SuspendedFetch<QuotaList>()
        var quotaAttempt = 0
        let http = FakeHTTPTransport()
        http.pairHandler = { _, _, _ in self.pairResponseB() }
        http.snapshotHandler = { Fixtures.snapshot() }
        http.messagesHandler = { _, _ in Fixtures.emptyMessageList() }
        http.eventsHandler = { after, _ in Fixtures.emptyEvents(after: after) }
        http.quotasHandler = {
            quotaAttempt += 1
            if quotaAttempt == 1 { return try await suspendedQuota.fetch() }
            return Fixtures.emptyQuotaList()
        }
        let ws = FakeWSStreaming()
        let first = liveAPNsStream()
        let second = liveAPNsStream()
        ws.queued = [first.stream, second.stream]
        let tokens = InMemoryTokenStore(initial: "token-a")
        let profiles = InMemoryProfileStore(baseURL: baseURL, device: device())
        let store = PigeonStore(http: http, ws: ws, tokenStore: tokens, profileStore: profiles)

        await store.restore()
        let aSuspended = await waitFor {
            suspendedQuota.pendingCount == 1 && store.connectionState == .online
        }
        XCTAssertTrue(aSuspended)
        let epochA = store.pairingEpoch
        XCTAssertEqual(epochA, 1)
        XCTAssertEqual(http.pairingEpochs, [1])

        store.unpairLocal()
        XCTAssertEqual(store.pairingEpoch, 2)
        let paired = await store.pair(serverURL: "http://127.0.0.1:8788", code: "code-b", deviceName: "B mac", platform: "macos")
        XCTAssertTrue(paired)
        let bOnline = await waitFor {
            store.connectionState == .online && tokens.load() == "pair-token-b"
        }
        XCTAssertTrue(bOnline)
        XCTAssertEqual(store.pairingEpoch, 3)
        XCTAssertEqual(http.pairingEpochs, [1, 2, 3])
        XCTAssertEqual(store.serverURL?.absoluteString, "http://127.0.0.1:8788")
        XCTAssertEqual(http.bearerToken, "pair-token-b")

        suspendedQuota.resumeNext(with: quotaListFixture(slot: "pairing-a", remaining: 1))
        try await Task.sleep(nanoseconds: 150_000_000)
        XCTAssertTrue(store.quotas.isEmpty, "late quota read from pairing A must be dropped")
        XCTAssertNil(store.quotaError)
        XCTAssertEqual(tokens.load(), "pair-token-b")
        XCTAssertEqual(http.bearerToken, "pair-token-b")
        XCTAssertEqual(store.serverURL?.absoluteString, "http://127.0.0.1:8788")
        XCTAssertEqual(store.connectionState, .online)
        XCTAssertNil(store.lastErrorMessage)
        XCTAssertNotNil(store.state.control)

        first.continuation.finish()
        second.continuation.finish()
        store.unpairLocal()
    }

    /// A late 401 from pairing A's in-flight read must not clear pairing B's
    /// token/state or flip the connection to revoked.
    func testStaleUnauthorizedFromOldPairingDoesNotClearNewCredentials() async throws {
        let suspendedQuota = SuspendedFetch<QuotaList>()
        var quotaAttempt = 0
        let http = FakeHTTPTransport()
        http.pairHandler = { _, _, _ in self.pairResponseB() }
        http.snapshotHandler = { Fixtures.snapshot() }
        http.messagesHandler = { _, _ in Fixtures.emptyMessageList() }
        http.eventsHandler = { after, _ in Fixtures.emptyEvents(after: after) }
        http.quotasHandler = {
            quotaAttempt += 1
            if quotaAttempt == 1 { return try await suspendedQuota.fetch() }
            return Fixtures.emptyQuotaList()
        }
        let ws = FakeWSStreaming()
        let first = liveAPNsStream()
        let second = liveAPNsStream()
        ws.queued = [first.stream, second.stream]
        let tokens = InMemoryTokenStore(initial: "token-a")
        let store = PigeonStore(
            http: http, ws: ws, tokenStore: tokens,
            profileStore: InMemoryProfileStore(baseURL: baseURL, device: device())
        )

        await store.restore()
        let aSuspended = await waitFor {
            suspendedQuota.pendingCount == 1 && store.connectionState == .online
        }
        XCTAssertTrue(aSuspended)
        let epochA = store.pairingEpoch
        store.unpairLocal()
        let paired = await store.pair(serverURL: "http://127.0.0.1:8788", code: "code-b", deviceName: "B mac", platform: "macos")
        XCTAssertTrue(paired)
        let bOnline = await waitFor {
            store.connectionState == .online && tokens.load() == "pair-token-b"
        }
        XCTAssertTrue(bOnline)
        let epochB = store.pairingEpoch
        XCTAssertGreaterThan(epochB, epochA)

        suspendedQuota.failNext(with: PigeonClientError.unauthorized(
            code: "UNAUTHENTICATED", message: "old token revoked"
        ))
        try await Task.sleep(nanoseconds: 150_000_000)
        XCTAssertEqual(store.pairingEpoch, epochB, "stale 401 must not advance the new epoch")
        XCTAssertEqual(tokens.load(), "pair-token-b")
        XCTAssertEqual(http.bearerToken, "pair-token-b")
        XCTAssertNotNil(store.state.control)
        XCTAssertEqual(store.connectionState, .online)
        XCTAssertNil(store.lastErrorMessage)

        first.continuation.finish()
        second.continuation.finish()
        store.unpairLocal()
    }

    /// The composer entry points must reject a stale expected epoch before any
    /// network call and without writing an error message.
    func testComposerEntryPointsRejectStaleExpectedPairingEpochWithoutNetwork() async throws {
        let http = FakeHTTPTransport()
        http.pairHandler = { _, _, _ in self.pairResponseB() }
        http.snapshotHandler = { Fixtures.snapshot() }
        http.messagesHandler = { _, _ in Fixtures.emptyMessageList() }
        http.eventsHandler = { after, _ in Fixtures.emptyEvents(after: after) }
        http.quotasHandler = { Fixtures.emptyQuotaList() }
        var uploadCalls = 0
        http.uploadHandler = { _, _, _ in
            uploadCalls += 1
            return self.uploadedAttachmentFixture()
        }
        http.commandHandler = { command in
            switch command.action {
            case CommandAction.post:
                return Fixtures.decode(CommandResponse.self, """
                {"v":"0.1","status":"ok",
                 "result":{"message":{"id":"msg_b_post","mission_id":"mis_alpha",
                  "author_id":"device:b","kind":"chat.human","body":{"text":"from B"},
                  "created_at":"2026-12-25T08:01:00Z"},"rev":6,"event_seq":44},
                 "event_seq":44}
                """)
            case CommandAction.upsertWorkspace:
                return CommandResponse(
                    v: "0.1", msgID: command.msgID, status: "ok",
                    result: Fixtures.jsonValue(WorkspaceBinding(
                        workspaceKey: "repo:alpha", primaryPath: "/tmp/repo-alpha", rev: 1
                    )),
                    error: nil, eventSeq: 45, replay: false
                )
            case CommandAction.dispatch:
                return CommandResponse(
                    v: "0.1", msgID: command.msgID, status: "ok",
                    result: nil, error: nil, eventSeq: 46, replay: false
                )
            default:
                throw PigeonClientError.commandFailed(
                    code: "UNEXPECTED", message: command.action, retryable: false
                )
            }
        }
        let ws = FakeWSStreaming()
        let first = liveAPNsStream()
        let second = liveAPNsStream()
        ws.queued = [first.stream, second.stream]
        let tokens = InMemoryTokenStore(initial: "token-a")
        let store = PigeonStore(
            http: http, ws: ws, tokenStore: tokens,
            profileStore: InMemoryProfileStore(baseURL: baseURL, device: device())
        )

        await store.restore()
        let aOnline = await waitFor { store.connectionState == .online }
        XCTAssertTrue(aOnline)
        let epochA = store.pairingEpoch
        store.unpairLocal()
        let paired = await store.pair(serverURL: "http://127.0.0.1:8788", code: "code-b", deviceName: "B mac", platform: "macos")
        XCTAssertTrue(paired)
        let bOnline = await waitFor {
            store.connectionState == .online && tokens.load() == "pair-token-b"
        }
        XCTAssertTrue(bOnline)
        let currentEpoch = store.pairingEpoch

        // Leave a visible command error so the stale calls must not clear it.
        _ = await store.postMessage(missionID: "mis_alpha", text: "   ")
        XCTAssertEqual(store.lastCommandErrorMessage, "消息不能为空")
        let commandsBefore = http.commandCalls.count

        let stalePost = await store.postMessage(
            missionID: "mis_alpha", text: "stale", expectedPairingEpoch: epochA
        )
        XCTAssertFalse(stalePost)
        let staleUpload = await store.uploadAttachment(
            missionID: "mis_alpha", mediaType: "image/png", data: Data([1, 2, 3]),
            expectedPairingEpoch: epochA
        )
        XCTAssertNil(staleUpload)
        let staleDispatch = await store.dispatchTask(
            missionID: "mis_alpha", slot: "executor", providerKind: "codex",
            permission: .readonly, prompt: "stale dispatch",
            expectedPairingEpoch: epochA
        )
        XCTAssertFalse(staleDispatch)
        XCTAssertEqual(http.commandCalls.count, commandsBefore, "stale epoch must not send commands")
        XCTAssertEqual(uploadCalls, 0, "stale epoch must not upload bytes")
        XCTAssertEqual(store.lastCommandErrorMessage, "消息不能为空", "stale epoch must not write errors")
        XCTAssertEqual(store.pairingEpoch, currentEpoch)

        // Matching expectations still work and are captured as the request epoch.
        let upload = await store.uploadAttachment(
            missionID: "mis_alpha", mediaType: "image/png", data: Data([1, 2, 3]),
            expectedPairingEpoch: currentEpoch
        )
        XCTAssertNotNil(upload)
        XCTAssertEqual(uploadCalls, 1)
        let posted = await store.postMessage(
            missionID: "mis_alpha", text: "fresh", expectedPairingEpoch: currentEpoch
        )
        XCTAssertTrue(posted)
        XCTAssertNil(store.lastCommandErrorMessage)
        XCTAssertEqual(store.state.missions.first?.rev, 6)
        XCTAssertTrue(store.messages(for: "mis_alpha").contains { message in
            message.id == "msg_b_post"
        })

        let bound = await store.upsertWorkspace(
            workspaceKey: "repo:alpha", primaryPath: "/tmp/repo-alpha"
        )
        XCTAssertTrue(bound)
        let dispatched = await store.dispatchTask(
            missionID: "mis_alpha", slot: "executor", providerKind: "codex",
            permission: .readonly, prompt: "fresh dispatch",
            attachmentIDs: ["att_epoch"],
            expectedPairingEpoch: currentEpoch
        )
        XCTAssertTrue(
            dispatched,
            "dispatch failed: \(store.lastCommandErrorMessage ?? "nil")"
        )
        XCTAssertTrue(http.commandCalls.contains { command in
            command.action == CommandAction.dispatch && command.attachmentIDs == ["att_epoch"]
        })
        XCTAssertEqual(tokens.load(), "pair-token-b")
        XCTAssertEqual(store.pairingEpoch, currentEpoch)
        XCTAssertEqual(store.connectionState, .online)

        first.continuation.finish()
        second.continuation.finish()
        store.unpairLocal()
    }

    /// A post receipt for pairing A that arrives after pairing B must be
    /// discarded: no mission revision, message or error leaks into B.
    func testOldPairingCommandReceiptAfterRepairIsDiscarded() async throws {
        let suspendedCommand = SuspendedFetch<CommandResponse>()
        var commandAttempt = 0
        let http = FakeHTTPTransport()
        http.pairHandler = { _, _, _ in self.pairResponseB() }
        http.snapshotHandler = { Fixtures.snapshot() }
        http.messagesHandler = { _, _ in Fixtures.emptyMessageList() }
        http.eventsHandler = { after, _ in Fixtures.emptyEvents(after: after) }
        http.quotasHandler = { Fixtures.emptyQuotaList() }
        http.commandHandler = { _ in
            commandAttempt += 1
            if commandAttempt == 1 { return try await suspendedCommand.fetch() }
            throw PigeonClientError.commandFailed(
                code: "UNEXPECTED", message: "unexpected command", retryable: false
            )
        }
        let ws = FakeWSStreaming()
        let first = liveAPNsStream()
        let second = liveAPNsStream()
        ws.queued = [first.stream, second.stream]
        let tokens = InMemoryTokenStore(initial: "token-a")
        let store = PigeonStore(
            http: http, ws: ws, tokenStore: tokens,
            profileStore: InMemoryProfileStore(baseURL: baseURL, device: device())
        )

        await store.restore()
        let aOnline = await waitFor { store.connectionState == .online }
        XCTAssertTrue(aOnline)
        let epochA = store.pairingEpoch
        let postTask = Task { await store.postMessage(missionID: "mis_alpha", text: "from A") }
        let commandInFlight = await waitFor { suspendedCommand.pendingCount == 1 }
        XCTAssertTrue(commandInFlight)

        store.unpairLocal()
        let paired = await store.pair(serverURL: "http://127.0.0.1:8788", code: "code-b", deviceName: "B mac", platform: "macos")
        XCTAssertTrue(paired)
        let bOnline = await waitFor {
            store.connectionState == .online && tokens.load() == "pair-token-b"
        }
        XCTAssertTrue(bOnline)
        let epochB = store.pairingEpoch
        XCTAssertGreaterThan(epochB, epochA)
        XCTAssertEqual(store.state.missions.first?.rev, 5)

        let lateReceipt = Fixtures.decode(CommandResponse.self, """
        {"v":"0.1","status":"ok",
         "result":{"message":{"id":"msg_old_a","mission_id":"mis_alpha",
          "author_id":"device:a","kind":"chat.human","body":{"text":"from A"},
          "created_at":"2026-12-25T08:01:00Z"},"rev":99,"event_seq":44},
         "event_seq":44}
        """)
        suspendedCommand.resumeNext(with: lateReceipt)
        let posted = await postTask.value
        XCTAssertFalse(posted, "old pairing receipt must report failure")
        try await Task.sleep(nanoseconds: 80_000_000)
        XCTAssertEqual(store.state.missions.first?.rev, 5)
        XCTAssertFalse(store.messages(for: "mis_alpha").contains { message in
            message.id == "msg_old_a"
        })
        XCTAssertNil(store.lastCommandErrorMessage)
        XCTAssertEqual(store.pairingEpoch, epochB)
        XCTAssertEqual(tokens.load(), "pair-token-b")
        XCTAssertEqual(store.connectionState, .online)

        first.continuation.finish()
        second.continuation.finish()
        store.unpairLocal()
    }

    /// A late 401 command receipt from pairing A must not clear pairing B's
    /// credentials or enter the revoked state.
    func testOldPairingCommandUnauthorizedAfterRepairDoesNotClearNewCredentials() async throws {
        let suspendedCommand = SuspendedFetch<CommandResponse>()
        var commandAttempt = 0
        let http = FakeHTTPTransport()
        http.pairHandler = { _, _, _ in self.pairResponseB() }
        http.snapshotHandler = { Fixtures.snapshot() }
        http.messagesHandler = { _, _ in Fixtures.emptyMessageList() }
        http.eventsHandler = { after, _ in Fixtures.emptyEvents(after: after) }
        http.quotasHandler = { Fixtures.emptyQuotaList() }
        http.commandHandler = { _ in
            commandAttempt += 1
            if commandAttempt == 1 { return try await suspendedCommand.fetch() }
            throw PigeonClientError.commandFailed(
                code: "UNEXPECTED", message: "unexpected command", retryable: false
            )
        }
        let ws = FakeWSStreaming()
        let first = liveAPNsStream()
        let second = liveAPNsStream()
        ws.queued = [first.stream, second.stream]
        let tokens = InMemoryTokenStore(initial: "token-a")
        let store = PigeonStore(
            http: http, ws: ws, tokenStore: tokens,
            profileStore: InMemoryProfileStore(baseURL: baseURL, device: device())
        )

        await store.restore()
        let aOnline = await waitFor { store.connectionState == .online }
        XCTAssertTrue(aOnline)
        let postTask = Task { await store.postMessage(missionID: "mis_alpha", text: "from A") }
        let commandInFlight = await waitFor { suspendedCommand.pendingCount == 1 }
        XCTAssertTrue(commandInFlight)

        store.unpairLocal()
        let paired = await store.pair(serverURL: "http://127.0.0.1:8788", code: "code-b", deviceName: "B mac", platform: "macos")
        XCTAssertTrue(paired)
        let bOnline = await waitFor {
            store.connectionState == .online && tokens.load() == "pair-token-b"
        }
        XCTAssertTrue(bOnline)
        let epochB = store.pairingEpoch

        suspendedCommand.failNext(with: PigeonClientError.unauthorized(
            code: "UNAUTHENTICATED", message: "old token revoked"
        ))
        let posted = await postTask.value
        XCTAssertFalse(posted)
        try await Task.sleep(nanoseconds: 80_000_000)
        XCTAssertEqual(tokens.load(), "pair-token-b")
        XCTAssertEqual(http.bearerToken, "pair-token-b")
        XCTAssertNotNil(store.state.control)
        XCTAssertEqual(store.connectionState, .online)
        XCTAssertEqual(store.pairingEpoch, epochB)
        XCTAssertNil(store.lastErrorMessage)
        XCTAssertNil(store.lastCommandErrorMessage)

        first.continuation.finish()
        second.continuation.finish()
        store.unpairLocal()
    }

    /// An upload in flight for pairing A must not report success into pairing
    /// B or write an error after the repair.
    func testOldPairingUploadAfterRepairIsDiscarded() async throws {
        let suspendedUpload = SuspendedFetch<UploadedAttachment>()
        let http = FakeHTTPTransport()
        http.pairHandler = { _, _, _ in self.pairResponseB() }
        http.snapshotHandler = { Fixtures.snapshot() }
        http.messagesHandler = { _, _ in Fixtures.emptyMessageList() }
        http.eventsHandler = { after, _ in Fixtures.emptyEvents(after: after) }
        http.quotasHandler = { Fixtures.emptyQuotaList() }
        http.uploadHandler = { _, _, _ in try await suspendedUpload.fetch() }
        let ws = FakeWSStreaming()
        let first = liveAPNsStream()
        let second = liveAPNsStream()
        ws.queued = [first.stream, second.stream]
        let tokens = InMemoryTokenStore(initial: "token-a")
        let store = PigeonStore(
            http: http, ws: ws, tokenStore: tokens,
            profileStore: InMemoryProfileStore(baseURL: baseURL, device: device())
        )

        await store.restore()
        let aOnline = await waitFor { store.connectionState == .online }
        XCTAssertTrue(aOnline)
        let epochA = store.pairingEpoch
        let uploadTask = Task {
            await store.uploadAttachment(
                missionID: "mis_alpha", mediaType: "image/png", data: Data([1, 2, 3])
            )
        }
        let uploadInFlight = await waitFor { suspendedUpload.pendingCount == 1 }
        XCTAssertTrue(uploadInFlight)

        store.unpairLocal()
        let paired = await store.pair(serverURL: "http://127.0.0.1:8788", code: "code-b", deviceName: "B mac", platform: "macos")
        XCTAssertTrue(paired)
        let bOnline = await waitFor {
            store.connectionState == .online && tokens.load() == "pair-token-b"
        }
        XCTAssertTrue(bOnline)
        XCTAssertGreaterThan(store.pairingEpoch, epochA)

        suspendedUpload.resumeNext(with: uploadedAttachmentFixture())
        let uploaded = await uploadTask.value
        XCTAssertNil(uploaded, "upload from pairing A must not report success")
        try await Task.sleep(nanoseconds: 80_000_000)
        XCTAssertNil(store.lastCommandErrorMessage)
        XCTAssertEqual(tokens.load(), "pair-token-b")
        XCTAssertEqual(http.bearerToken, "pair-token-b")
        XCTAssertEqual(store.connectionState, .online)

        first.continuation.finish()
        second.continuation.finish()
        store.unpairLocal()
    }

    /// The APNs upload in flight for pairing A must not hold the "uploading"
    /// flag for pairing B: B uploads the device token promptly, and the late A
    /// completion is discarded.
    func testOldPairingAPNsUploadCannotBlockOrMarkNewPairingUpload() async throws {
        let suspendedAPNs = SuspendedFetch<String>()
        var apnsAttempt = 0
        let http = FakeHTTPTransport()
        http.pairHandler = { _, _, _ in self.pairResponseB() }
        http.snapshotHandler = { Fixtures.snapshot() }
        http.messagesHandler = { _, _ in Fixtures.emptyMessageList() }
        http.eventsHandler = { after, _ in Fixtures.emptyEvents(after: after) }
        http.quotasHandler = { Fixtures.emptyQuotaList() }
        http.apnsHandler = { _ in
            apnsAttempt += 1
            if apnsAttempt == 1 { _ = try await suspendedAPNs.fetch() }
        }
        let ws = FakeWSStreaming()
        let first = liveAPNsStream()
        let second = liveAPNsStream()
        ws.queued = [first.stream, second.stream]
        let tokens = InMemoryTokenStore(initial: "token-a")
        let store = PigeonStore(
            http: http, ws: ws, tokenStore: tokens,
            profileStore: InMemoryProfileStore(baseURL: baseURL, device: device())
        )

        await store.restore()
        let aOnline = await waitFor { store.connectionState == .online }
        XCTAssertTrue(aOnline)
        let registerTask = Task { await store.registerAPNSToken(self.apnsHexA) }
        let aUploadSuspended = await waitFor {
            suspendedAPNs.pendingCount == 1 && http.apnsUpdates == [self.apnsHexA]
        }
        XCTAssertTrue(aUploadSuspended)

        store.unpairLocal()
        let paired = await store.pair(serverURL: "http://127.0.0.1:8788", code: "code-b", deviceName: "B mac", platform: "macos")
        XCTAssertTrue(paired)
        let bUploaded = await waitFor {
            store.connectionState == .online &&
                http.apnsUpdates == [self.apnsHexA, self.apnsHexA]
        }
        XCTAssertTrue(
            bUploaded,
            "pairing B must upload the pending APNs token: updates=\(http.apnsUpdates)"
        )

        suspendedAPNs.resumeNext(with: "old-upload-completed")
        _ = await registerTask.value
        try await Task.sleep(nanoseconds: 80_000_000)
        XCTAssertEqual(http.apnsUpdates, [apnsHexA, apnsHexA])
        XCTAssertEqual(tokens.load(), "pair-token-b")
        XCTAssertEqual(store.connectionState, .online)
        XCTAssertNil(store.lastErrorMessage)

        first.continuation.finish()
        second.continuation.finish()
        store.unpairLocal()
    }

    /// The accepted unauthorized path advances the pairing epoch (and notifies
    /// the transport); unlike a stale 401 it does clear the credentials.
    func testAcceptedUnauthorizedAdvancesPairingEpochAndClearsCredentials() async {
        let http = FakeHTTPTransport()
        http.snapshotHandler = {
            throw PigeonClientError.unauthorized(code: "UNAUTHENTICATED", message: "revoked")
        }
        let ws = FakeWSStreaming()
        let tokens = InMemoryTokenStore(initial: "token-revoked")
        let store = PigeonStore(
            http: http, ws: ws, tokenStore: tokens,
            profileStore: InMemoryProfileStore(baseURL: baseURL, device: device())
        )

        await store.restore()
        let revoked = await waitFor { store.connectionState == .revoked }
        XCTAssertTrue(revoked)
        XCTAssertEqual(store.pairingEpoch, 2)
        XCTAssertEqual(http.pairingEpochs, [1, 2])
        XCTAssertNil(tokens.load())
        XCTAssertNil(http.bearerToken)
        XCTAssertNil(store.state.control)

        store.unpairLocal()
        XCTAssertEqual(store.pairingEpoch, 3)
        XCTAssertEqual(http.pairingEpochs, [1, 2, 3])
    }
}


/// Lets a test handler suspend an HTTP fetch and resume it explicitly with a
/// chosen response, so in-flight refresh coalescing/ordering is deterministic.
private final class SuspendedFetch<Value: Sendable>: @unchecked Sendable {
    private let lock = NSLock()
    private var continuations: [CheckedContinuation<Value, Error>] = []

    var pendingCount: Int {
        lock.lock()
        defer { lock.unlock() }
        return continuations.count
    }

    func fetch() async throws -> Value {
        try await withCheckedThrowingContinuation { continuation in
            lock.lock()
            continuations.append(continuation)
            lock.unlock()
        }
    }

    func resumeNext(with value: Value) {
        lock.lock()
        let continuation = continuations.isEmpty ? nil : continuations.removeFirst()
        lock.unlock()
        continuation?.resume(returning: value)
    }

    func failNext(with error: Error) {
        lock.lock()
        let continuation = continuations.isEmpty ? nil : continuations.removeFirst()
        lock.unlock()
        continuation?.resume(throwing: error)
    }
}


private final class APNsRecordingTransport: PigeonHTTPTransport {
    let inner: FakeHTTPTransport
    var apnsUpdates: [String] = []
    var apnsError: Error?

    init(inner: FakeHTTPTransport) { self.inner = inner }

    var baseURL: URL? {
        get { inner.baseURL }
        set { inner.baseURL = newValue }
    }

    var bearerToken: String? {
        get { inner.bearerToken }
        set { inner.bearerToken = newValue }
    }

    func snapshot() async throws -> PigeonSnapshot { try await inner.snapshot() }
    func events(after: Int64, limit: Int) async throws -> EventsBatch { try await inner.events(after: after, limit: limit) }
    func messages(missionID: String, limit: Int) async throws -> MessageList {
        try await inner.messages(missionID: missionID, limit: limit)
    }
    func artifactPreview(artifactID: String, maxBytes: Int?) async throws -> ArtifactPreview {
        try await inner.artifactPreview(artifactID: artifactID, maxBytes: maxBytes)
    }
    func quotas() async throws -> QuotaList { try await inner.quotas() }
    func command(_ command: DeviceCommand) async throws -> CommandResponse { try await inner.command(command) }
    func stop(reason: String, msgID: String) async throws -> StopResponse {
        try await inner.stop(reason: reason, msgID: msgID)
    }
    func pairComplete(code: String, name: String, platform: String) async throws -> PairCompleteResponse {
        try await inner.pairComplete(code: code, name: name, platform: platform)
    }
    func updateAPNSToken(_ token: String) async throws {
        apnsUpdates.append(token)
        if let apnsError { throw apnsError }
    }
}
