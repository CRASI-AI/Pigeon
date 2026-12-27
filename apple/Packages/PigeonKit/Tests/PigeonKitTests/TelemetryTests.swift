import XCTest
@testable import PigeonKit

private let telemetryJSON = """
{
  "v": "0.1",
  "generated_at": "2026-12-27T08:00:00Z",
  "telemetry": [
    {
      "slot": "executor",
      "session_id": "ses_fixture",
      "provider": "dsh",
      "status": "ok",
      "native_ref": "61b845d6",
      "input_tokens": 150998,
      "output_tokens": 104545,
      "cache_read_tokens": 12270080,
      "total_tokens": 12525623,
      "context_used_tokens": 259847,
      "context_window": 1048576,
      "context_used_percent": 24.78,
      "compaction_count": 2,
      "last_compacted_at": "2026-12-26T10:05:00Z",
      "health_tier": "recommended",
      "health_reason": "fixture explanation",
      "active_sessions_scanned": 1,
      "sampled_at": "2026-12-27T07:59:00Z",
      "expires_at": "2026-12-27T08:01:00Z",
      "source": "dsh session.v4.jsonl.zstd",
      "note": "fixture note",
      "future_field": {"ignored": true}
    }
  ]
}
"""

private func makeTelemetry(
    status: String = "ok",
    percent: Double? = 64,
    compaction: Int = 1,
    window: Int64 = 100,
    contextUsed: Int64 = 64,
    healthTier: String = "attention",
    sessionID: String? = "ses_fixture"
) -> SessionTelemetry {
    SessionTelemetry(
        slot: "executor", provider: "dsh", status: status, nativeRef: "fixture",
        inputTokens: 1200, outputTokens: 34, cacheReadTokens: 567, totalTokens: 1801,
        contextUsedTokens: contextUsed, contextWindow: window,
        contextUsedPercent: percent, compactionCount: compaction,
        lastCompactedAt: "2026-12-26T10:05:00Z", healthTier: healthTier,
        healthReason: "fixture explanation", activeSessionsScanned: 1,
        sampledAt: "2026-12-27T07:59:00Z", expiresAt: "2026-12-27T08:01:00Z",
        source: "fixture source", note: nil, sessionID: sessionID
    )
}

final class TelemetryModelTests: XCTestCase {
    func testTelemetryListDecodesAllFields() throws {
        let list = try JSONDecoder().decode(TelemetryList.self, from: Data(telemetryJSON.utf8))
        XCTAssertEqual(list.v, "0.1")
        XCTAssertEqual(list.generatedAt, "2026-12-27T08:00:00Z")
        XCTAssertEqual(list.telemetry.count, 1)
        let item = try XCTUnwrap(list.telemetry.first)
        XCTAssertEqual(item.slot, "executor")
        XCTAssertEqual(item.sessionID, "ses_fixture")
        XCTAssertEqual(item.provider, "dsh")
        XCTAssertEqual(item.status, "ok")
        XCTAssertEqual(item.nativeRef, "61b845d6")
        XCTAssertEqual(item.inputTokens, 150998)
        XCTAssertEqual(item.outputTokens, 104545)
        XCTAssertEqual(item.cacheReadTokens, 12270080)
        XCTAssertEqual(item.totalTokens, 12525623)
        XCTAssertEqual(item.contextUsedTokens, 259847)
        XCTAssertEqual(item.contextWindow, 1048576)
        XCTAssertEqual(try XCTUnwrap(item.contextUsedPercent), 24.78, accuracy: 0.0001)
        XCTAssertEqual(item.compactionCount, 2)
        XCTAssertEqual(item.lastCompactedAt, "2026-12-26T10:05:00Z")
        XCTAssertEqual(item.healthTier, "recommended")
        XCTAssertEqual(item.healthReason, "fixture explanation")
        XCTAssertEqual(item.activeSessionsScanned, 1)
        XCTAssertEqual(item.sampledAt, "2026-12-27T07:59:00Z")
        XCTAssertEqual(item.expiresAt, "2026-12-27T08:01:00Z")
        XCTAssertEqual(item.source, "dsh session.v4.jsonl.zstd")
        XCTAssertEqual(item.note, "fixture note")
        XCTAssertEqual(item.health, .recommended)
        XCTAssertTrue(item.isUsable)
        XCTAssertEqual(try XCTUnwrap(item.contextFraction), 0.2478, accuracy: 0.0001)
    }

    func testTelemetryDecodeToleratesMissingFieldsAndUnknownHealth() throws {
        let json = """
        {"v":"0.1","generated_at":"x","telemetry":[
          {"slot":"mapper","provider":"mcode","status":"unconfigured","health_tier":"future-tier"},
          {"slot":"new","provider":"x","status":"ok","context_window":0}
        ]}
        """
        let list = try JSONDecoder().decode(TelemetryList.self, from: Data(json.utf8))
        XCTAssertEqual(list.telemetry.count, 2)
        let unknown = list.telemetry[0]
        XCTAssertEqual(unknown.health, .unknown)
        XCTAssertEqual(unknown.compactionCount, 0)
        XCTAssertEqual(unknown.totalTokens, 0)
        XCTAssertFalse(unknown.isUsable)
        XCTAssertTrue(unknown.isUnconfigured)
        XCTAssertNil(unknown.contextUsedPercent)
        XCTAssertNil(unknown.contextFraction)
        XCTAssertEqual(list.telemetry[1].status, "ok")
        XCTAssertTrue(list.telemetry[1].isUsable)
    }

    func testTelemetryListEmptyAndUnknownHealthTierFallback() {
        XCTAssertTrue(TelemetryList.empty.telemetry.isEmpty)
        XCTAssertEqual(TelemetryHealthTier(wire: "future-tier"), .unknown)
        XCTAssertEqual(TelemetryHealthTier(wire: "healthy"), .healthy)
    }

    func testMissionTelemetryListDecodesOnlyTheRequestedMissionSessions() throws {
        let json = """
        {"v":"0.1","mission_id":"mis_alpha","generated_at":"2026-12-27T08:00:00Z",
         "telemetry":[
           {"slot":"orchestrator","session_id":"ses_brain","provider":"agy","status":"ok",
            "context_used_tokens":139000,"compaction_count":1,"health_tier":"attention",
            "native_ref":"12345678"},
           {"slot":"executor","session_id":"ses_exec","provider":"dsh","status":"unavailable",
            "health_tier":"unknown","note":"该会话尚未产出本地会话引用"},
           {"slot":"reviewer","provider":"codex","status":"ok","compaction_count":0,
            "context_used_percent":31,"context_window":100}
         ],"future_field":true}
        """
        let list = try JSONDecoder().decode(MissionTelemetryList.self, from: Data(json.utf8))
        XCTAssertEqual(list.v, "0.1")
        XCTAssertEqual(list.missionID, "mis_alpha")
        XCTAssertEqual(list.generatedAt, "2026-12-27T08:00:00Z")
        XCTAssertEqual(list.telemetry.count, 3)
        XCTAssertEqual(list.telemetry[0].sessionID, "ses_brain")
        XCTAssertEqual(list.telemetry[0].nativeRef, "12345678")
        XCTAssertEqual(list.telemetry[0].compactionCount, 1)
        XCTAssertEqual(list.telemetry[0].health, .attention)
        XCTAssertEqual(list.telemetry[1].sessionID, "ses_exec")
        XCTAssertFalse(list.telemetry[1].isUsable)
        XCTAssertEqual(list.telemetry[1].health, .unknown)
        XCTAssertEqual(list.telemetry[1].note, "该会话尚未产出本地会话引用")
        XCTAssertNil(list.telemetry[2].sessionID)
        XCTAssertEqual(list.telemetry[2].slot, "reviewer")
        XCTAssertEqual(list.telemetry[2].compactionCount, 0)
        XCTAssertEqual(list.telemetry[2].contextUsedPercent ?? -1, 31, accuracy: 0.0001)
        XCTAssertTrue(MissionTelemetryList.empty(missionID: "mis_empty").telemetry.isEmpty)
        XCTAssertEqual(MissionTelemetryList.empty(missionID: "mis_empty").missionID, "mis_empty")
    }
}

final class TelemetryPresentationTests: XCTestCase {
    func testHealthLabelsAndExplanations() {
        XCTAssertEqual(HumanPresentation.contextHealthLabel("healthy"), "状态良好")
        XCTAssertEqual(HumanPresentation.contextHealthLabel("attention"), "注意衰减")
        XCTAssertEqual(HumanPresentation.contextHealthLabel("recommended"), "建议续接")
        XCTAssertEqual(HumanPresentation.contextHealthLabel("unknown"), "暂未采集")
        XCTAssertEqual(HumanPresentation.contextHealthLabel("future"), "暂未采集")
        for tier in ["healthy", "attention", "recommended", "unknown"] {
            XCTAssertFalse(HumanPresentation.contextHealthExplanation(tier).isEmpty)
        }
        XCTAssertTrue(HumanPresentation.contextHealthExplanation("recommended").contains("仅提醒"))
        XCTAssertTrue(HumanPresentation.contextHealthExplanation("recommended").contains("新建续接会话"))
    }

    func testCompactTokenFormatting() {
        XCTAssertEqual(HumanPresentation.compactTokenCount(0), "0")
        XCTAssertEqual(HumanPresentation.compactTokenCount(940), "940")
        XCTAssertEqual(HumanPresentation.compactTokenCount(12_400), "12.4K")
        XCTAssertEqual(HumanPresentation.compactTokenCount(1_050_000), "1.05M")
        XCTAssertEqual(HumanPresentation.compactTokenCount(1_000), "1K")
        XCTAssertEqual(HumanPresentation.compactTokenCount(2_000_000), "2M")
    }

    func testContextAndCompactionSummariesAreHonest() {
        let withWindow = makeTelemetry(percent: 64, compaction: 1, window: 100, contextUsed: 64)
        XCTAssertEqual(
            HumanPresentation.contextUsageSummary(for: withWindow),
            "64 / 100 · 64%"
        )
        XCTAssertTrue(HumanPresentation.tokenUsageSummary(for: withWindow).contains("1,200"))
        XCTAssertTrue(HumanPresentation.tokenUsageSummary(for: withWindow).contains("1,801"))
        XCTAssertTrue(HumanPresentation.compactionSummary(for: withWindow).hasPrefix("显式压缩 1 次"))
        XCTAssertTrue(HumanPresentation.compactionSummary(for: makeTelemetry(compaction: 0)) == "显式压缩 0 次")

        let noWindow = makeTelemetry(percent: nil, compaction: 0, window: 0, contextUsed: 5)
        XCTAssertEqual(HumanPresentation.contextUsageSummary(for: noWindow), "5 · 上下文窗口未知")
        XCTAssertNil(makeTelemetry(percent: nil, window: 0, contextUsed: 0).contextFraction)
        XCTAssertEqual(
            HumanPresentation.contextUsageSummary(for: makeTelemetry(percent: nil, window: 0, contextUsed: 0)),
            "上下文用量暂未采集"
        )
    }

    func testTelemetryCapsuleTextAndProviderAliases() {
        XCTAssertEqual(HumanPresentation.telemetryCapsuleText(for: makeTelemetry(percent: 64, compaction: 1)), "64% · 压1")
        XCTAssertEqual(HumanPresentation.telemetryCapsuleText(for: makeTelemetry(percent: nil, compaction: 2)), "压2")
        XCTAssertNil(HumanPresentation.telemetryCapsuleText(for: makeTelemetry(percent: nil, compaction: 0)))
        XCTAssertNil(HumanPresentation.telemetryCapsuleText(for: makeTelemetry(status: "unavailable")))
        XCTAssertEqual(HumanPresentation.telemetryCapsuleText(for: makeTelemetry(status: "stale")), "64% · 压1")
        XCTAssertEqual(HumanPresentation.quotaProviderDisplayName("dsh"), "DSF")
        XCTAssertEqual(HumanPresentation.quotaProviderDisplayName("dsf"), "DSF")
        XCTAssertEqual(HumanPresentation.quotaProviderDisplayName("mcode"), "MiniMax")
        XCTAssertEqual(HumanPresentation.quotaProviderDisplayName("m4"), "MiniMax")
    }
}

@MainActor
final class TelemetryStoreTests: XCTestCase {
    private let baseURL = URL(string: "http://127.0.0.1:8787")!

    private func waitFor(_ timeout: TimeInterval = 5, _ condition: @escaping () -> Bool) async -> Bool {
        let deadline = Date().addingTimeInterval(timeout)
        while Date() < deadline {
            if condition() { return true }
            try? await Task.sleep(nanoseconds: 20_000_000)
        }
        return condition()
    }

    private func device() -> DeviceView {
        Fixtures.decode(DeviceView.self, """
        {"id":"dev_1","name":"test mac","platform":"macos","active":true}
        """)
    }

    private func helloFrame() -> PigeonWSFrame {
        .hello(WSHelloFrame(
            type: "hello", v: "0.1", streamID: "stream-alpha", after: 42, highWater: 42
        ))
    }

    private func makeStore(http: FakeHTTPTransport) -> (
        PigeonStore, FakeWSStreaming, InMemoryTokenStore,
        AsyncThrowingStream<PigeonWSFrame, Error>.Continuation
    ) {
        let ws = FakeWSStreaming()
        let (stream, continuation) = AsyncThrowingStream<PigeonWSFrame, Error>.makeStream()
        continuation.yield(helloFrame())
        ws.queued = [stream]
        let tokens = InMemoryTokenStore(initial: "token-telemetry")
        let store = PigeonStore(
            http: http, ws: ws, tokenStore: tokens,
            profileStore: InMemoryProfileStore(baseURL: baseURL, device: device())
        )
        return (store, ws, tokens, continuation)
    }

    private func prepareHTTP() -> FakeHTTPTransport {
        let http = FakeHTTPTransport()
        http.snapshotHandler = { Fixtures.snapshot() }
        http.messagesHandler = { _, _ in Fixtures.emptyMessageList() }
        http.eventsHandler = { after, _ in Fixtures.emptyEvents(after: after) }
        http.quotasHandler = { Fixtures.emptyQuotaList() }
        http.telemetryHandler = { Fixtures.decode(TelemetryList.self, telemetryJSON) }
        return http
    }

    func testBootstrapLoadsTelemetryAndQueryHelperFindsSlot() async {
        let http = prepareHTTP()
        let (store, _, _, continuation) = makeStore(http: http)
        defer { continuation.finish() }
        await store.restore()
        let loaded = await waitFor { store.telemetry.count == 1 }
        XCTAssertTrue(loaded)
        XCTAssertEqual(store.telemetry(for: "executor")?.contextUsedPercent ?? -1, 24.78, accuracy: 0.0001)
        XCTAssertEqual(store.telemetry(for: "executor")?.compactionCount, 2)
        XCTAssertNil(store.telemetry(for: "missing"))
        XCTAssertNil(store.telemetryError)
        XCTAssertGreaterThanOrEqual(http.telemetryCalls, 1)

        http.telemetryHandler = { TelemetryList(v: "0.1", generatedAt: "x", telemetry: [makeTelemetry()]) }
        await store.refreshTelemetry()
        XCTAssertEqual(store.telemetry.first?.slot, "executor")
        XCTAssertNil(store.telemetryError)
        store.unpairLocal()
    }

    func testRefreshTelemetryFailureKeepsLastListAndSurfacesError() async {
        let http = prepareHTTP()
        let (store, _, _, continuation) = makeStore(http: http)
        defer { continuation.finish() }
        await store.restore()
        let loaded = await waitFor { store.telemetry.count == 1 }
        XCTAssertTrue(loaded)

        http.telemetryHandler = { throw PigeonClientError.transport("fixture offline") }
        await store.refreshTelemetry()
        XCTAssertNotNil(store.telemetryError)
        XCTAssertEqual(store.telemetry.count, 1)
        XCTAssertEqual(store.telemetry.first?.compactionCount, 2)

        http.telemetryHandler = { TelemetryList(v: "0.1", generatedAt: "y", telemetry: []) }
        await store.refreshTelemetry()
        XCTAssertNil(store.telemetryError)
        XCTAssertTrue(store.telemetry.isEmpty)
        store.unpairLocal()
    }

    func testRefreshTelemetryUnauthorizedClearsStateAndRevokes() async {
        let http = prepareHTTP()
        let (store, _, tokens, continuation) = makeStore(http: http)
        defer { continuation.finish() }
        await store.restore()
        let loaded = await waitFor { store.telemetry.count == 1 }
        XCTAssertTrue(loaded)

        http.telemetryHandler = {
            throw PigeonClientError.unauthorized(code: "UNAUTHENTICATED", message: "revoked")
        }
        await store.refreshTelemetry()
        XCTAssertEqual(store.connectionState, .revoked)
        XCTAssertTrue(store.telemetry.isEmpty)
        XCTAssertNil(store.telemetryError)
        XCTAssertNil(tokens.load())
        XCTAssertNil(http.bearerToken)
    }

    func testUnpairLocalClearsTelemetry() async {
        let http = prepareHTTP()
        let (store, _, _, continuation) = makeStore(http: http)
        defer { continuation.finish() }
        await store.restore()
        let loaded = await waitFor { store.telemetry.count == 1 }
        XCTAssertTrue(loaded)
        store.unpairLocal()
        XCTAssertTrue(store.telemetry.isEmpty)
        XCTAssertNil(store.telemetryError)
    }

    func testUpsertAndDeleteRoleTriggerTelemetryRefreshInParallel() async {
        let created = RoleProfile(
            slot: "alpha", displayName: "审计员", description: "检查质量",
            colorToken: "pink", providerKind: "provider-a", sortOrder: 2,
            enabled: true, rev: 1, createdAt: "x", updatedAt: "x"
        )
        let http = prepareHTTP()
        http.commandHandler = { command in
            if command.action == CommandAction.upsertRole {
                return CommandResponse(
                    v: "0.1", msgID: command.msgID, status: "ok",
                    result: Fixtures.jsonValue(created), error: nil, eventSeq: 1, replay: false
                )
            }
            return CommandResponse(
                v: "0.1", msgID: command.msgID, status: "ok",
                result: .object([
                    "slot": .string("alpha"), "rev": .number(2), "deleted": .bool(true),
                ]),
                error: nil, eventSeq: 2, replay: false
            )
        }
        let (store, _, _, continuation) = makeStore(http: http)
        defer { continuation.finish() }
        await store.restore()
        let online = await waitFor { store.connectionState == .online }
        XCTAssertTrue(online)
        let initial = await waitFor { http.telemetryCalls >= 1 }
        XCTAssertTrue(initial)
        let baseline = http.telemetryCalls

        let saved = await store.upsertRole(
            slot: "alpha", displayName: "审计员", description: "检查质量",
            colorToken: "pink", providerKind: "provider-a", sortOrder: 2, expectedRev: 0
        )
        XCTAssertTrue(saved)
        let afterUpsert = await waitFor { http.telemetryCalls > baseline }
        XCTAssertTrue(afterUpsert)
        let afterUpsertCalls = http.telemetryCalls

        let removed = await store.deleteRole(slot: "alpha", expectedRev: 1)
        XCTAssertTrue(removed)
        let afterDelete = await waitFor { http.telemetryCalls > afterUpsertCalls }
        XCTAssertTrue(afterDelete)
        store.unpairLocal()
    }

    func testMissionTelemetryCachesByMissionAndMatchesTheActiveSession() async {
        let http = prepareHTTP()
        var responseSessionID = "ses_1"
        http.missionTelemetryHandler = { missionID in
            MissionTelemetryList(
                v: "0.1", missionID: missionID, generatedAt: "2026-12-27T08:00:00Z",
                telemetry: [
                    makeTelemetry(
                        percent: 31, compaction: 0, window: 100, contextUsed: 31,
                        sessionID: responseSessionID
                    ),
                ]
            )
        }
        let (store, _, _, continuation) = makeStore(http: http)
        defer { continuation.finish() }
        await store.restore()
        let online = await waitFor { store.connectionState == .online }
        XCTAssertTrue(online)

        await store.refreshMissionTelemetry(missionID: "mis_alpha")
        XCTAssertEqual(http.missionTelemetryCalls.last, "mis_alpha")
        let loaded = store.missionTelemetry(missionID: "mis_alpha", slot: "executor")
        XCTAssertEqual(loaded?.sessionID, "ses_1")
        XCTAssertEqual(loaded?.contextUsedPercent ?? -1, 31, accuracy: 0.0001)
        XCTAssertEqual(loaded?.compactionCount, 0)
        XCTAssertNil(store.missionTelemetry(missionID: "mis_alpha", slot: "reviewer"))
        XCTAssertNil(store.missionTelemetry(missionID: "mis_beta", slot: "executor"))

        // A stale generation for the same slot must not be shown as current.
        responseSessionID = "ses_old_generation"
        await store.refreshMissionTelemetry(missionID: "mis_alpha")
        XCTAssertFalse(store.missionTelemetryByMission["mis_alpha"]?.isEmpty ?? true)
        XCTAssertNil(store.missionTelemetry(missionID: "mis_alpha", slot: "executor"))

        responseSessionID = "ses_1"
        await store.refreshMissionTelemetry(missionID: "mis_alpha")
        XCTAssertEqual(
            store.missionTelemetry(missionID: "mis_alpha", slot: "executor")?.compactionCount, 0
        )
        store.unpairLocal()
    }

    func testRefreshMissionTelemetryUnauthorizedClearsCacheAndRevokes() async {
        let http = prepareHTTP()
        http.missionTelemetryHandler = { missionID in
            MissionTelemetryList(
                v: "0.1", missionID: missionID, generatedAt: "x",
                telemetry: [makeTelemetry(sessionID: "ses_1")]
            )
        }
        let (store, _, tokens, continuation) = makeStore(http: http)
        defer { continuation.finish() }
        await store.restore()
        let online = await waitFor { store.connectionState == .online }
        XCTAssertTrue(online)
        await store.refreshMissionTelemetry(missionID: "mis_alpha")
        XCTAssertNotNil(store.missionTelemetryByMission["mis_alpha"])

        http.missionTelemetryHandler = { _ in
            throw PigeonClientError.unauthorized(code: "UNAUTHENTICATED", message: "revoked")
        }
        await store.refreshMissionTelemetry(missionID: "mis_alpha")
        XCTAssertEqual(store.connectionState, .revoked)
        XCTAssertTrue(store.missionTelemetryByMission.isEmpty)
        XCTAssertNil(tokens.load())
        XCTAssertNil(http.bearerToken)
    }

    func testUnpairLocalClearsMissionTelemetryCache() async {
        let http = prepareHTTP()
        http.missionTelemetryHandler = { missionID in
            MissionTelemetryList(
                v: "0.1", missionID: missionID, generatedAt: "x",
                telemetry: [makeTelemetry(sessionID: "ses_1")]
            )
        }
        let (store, _, _, continuation) = makeStore(http: http)
        defer { continuation.finish() }
        await store.restore()
        let online = await waitFor { store.connectionState == .online }
        XCTAssertTrue(online)
        await store.refreshMissionTelemetry(missionID: "mis_alpha")
        XCTAssertNotNil(store.missionTelemetryByMission["mis_alpha"])
        store.unpairLocal()
        XCTAssertTrue(store.missionTelemetryByMission.isEmpty)
    }

    func testDeleteMissionClearsMissionTelemetryCache() async {
        let http = prepareHTTP()
        http.missionTelemetryHandler = { missionID in
            MissionTelemetryList(
                v: "0.1", missionID: missionID, generatedAt: "x",
                telemetry: [makeTelemetry(sessionID: "ses_1")]
            )
        }
        http.commandHandler = { command in
            XCTAssertEqual(command.action, CommandAction.deleteMission)
            return CommandResponse(
                v: "0.1", msgID: command.msgID, status: "ok",
                result: .object([
                    "mission_id": .string("mis_alpha"), "rev": .number(6),
                    "deleted": .bool(true),
                ]),
                error: nil, eventSeq: 47, replay: false
            )
        }
        let (store, _, _, continuation) = makeStore(http: http)
        defer { continuation.finish() }
        await store.restore()
        let online = await waitFor { store.connectionState == .online }
        XCTAssertTrue(online)
        await store.refreshMissionTelemetry(missionID: "mis_alpha")
        XCTAssertNotNil(store.missionTelemetryByMission["mis_alpha"])

        let deleted = await store.deleteMission(missionID: "mis_alpha")
        XCTAssertTrue(deleted, store.lastCommandErrorMessage ?? "")
        XCTAssertNil(store.missionTelemetryByMission["mis_alpha"])
        XCTAssertTrue(store.missions.isEmpty)
        store.unpairLocal()
    }
}
