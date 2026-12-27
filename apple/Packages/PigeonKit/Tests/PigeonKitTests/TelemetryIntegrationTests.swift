import XCTest
@testable import PigeonKit

/// Cross-language closed loop for Wave 4a: real `pigeond` with
/// `--agy-brain-dir` / `--codex-sessions-dir` / `--dsh-sessions-dir` /
/// `--mcode-sessions-dir` / `--mcode-config-file`, real Swift
/// `PigeonHTTPClient` + `PigeonStore`, and a real role hot-reload through the
/// durable role command surface.
final class TelemetryIntegrationTests: XCTestCase {
    private func waitUntil(
        _ description: String, timeout: TimeInterval = 20,
        condition: @escaping @MainActor () -> Bool
    ) async throws {
        let deadline = Date().addingTimeInterval(timeout)
        while Date() < deadline {
            if await condition() { return }
            try await Task.sleep(nanoseconds: 40_000_000)
        }
        throw HarnessError.message("timed out waiting for \(description)")
    }

    private func write(_ content: String, to url: URL) throws {
        try FileManager.default.createDirectory(
            at: url.deletingLastPathComponent(), withIntermediateDirectories: true
        )
        try content.write(to: url, atomically: true, encoding: .utf8)
    }

    private func compressZstd(plain: URL, output: URL) throws {
        try FileManager.default.createDirectory(
            at: output.deletingLastPathComponent(), withIntermediateDirectories: true
        )
        let result = try runProcess(
            executable: URL(fileURLWithPath: "/usr/bin/env"),
            arguments: ["zstd", "-q", "-f", "-o", output.path, plain.path],
            environment: goEnvironment()
        )
        guard result.status == 0 else {
            throw HarnessError.message("zstd fixture compression failed: \(result.stderrText)")
        }
    }

    func testTelemetryClosedLoopAndRoleReconfiguration() async throws {
        let workDir = URL(fileURLWithPath: "/tmp")
            .appendingPathComponent("pt4a-\(UUID().uuidString.prefix(8))", isDirectory: true)
        try FileManager.default.createDirectory(at: workDir, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: workDir) }

        let agyRoot = workDir.appendingPathComponent("agy", isDirectory: true)
        let codexRoot = workDir.appendingPathComponent("codex", isDirectory: true)
        let dshRoot = workDir.appendingPathComponent("dsh", isDirectory: true)
        let mcodeRoot = workDir.appendingPathComponent("mcode", isDirectory: true)
        let mcodeConfig = workDir.appendingPathComponent("mcode-config.yaml")

        let agyUUID = "11111111-2222-3333-4444-555555555555"
        try write(
            [
                #"{"type":"PLANNER_RESPONSE","created_at":"2026-12-26T10:00:01Z","input_tokens":100,"output_tokens":20,"cache_read_tokens":30}"#,
                #"{"type":"CHECKPOINT","created_at":"2026-12-26T10:05:00Z","input_tokens":50,"output_tokens":5,"cache_read_tokens":10}"#,
            ].joined(separator: "\n") + "\n",
            to: agyRoot.appendingPathComponent(
                "\(agyUUID)/.system_generated/logs/transcript.jsonl"
            )
        )

        let codexName = "rollout-2026-12-27T08-10-26-aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee.jsonl"
        try write(
            [
                #"{"timestamp":"2026-12-27T08:11:10Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1000,"cached_input_tokens":400,"cache_write_input_tokens":0,"output_tokens":100,"reasoning_output_tokens":20,"total_tokens":1100},"last_token_usage":{"input_tokens":300,"cached_input_tokens":250,"cache_write_input_tokens":0,"output_tokens":20,"reasoning_output_tokens":5,"total_tokens":320},"model_context_window":100000}}}"#,
                #"{"timestamp":"2026-12-27T08:20:00Z","type":"compacted","payload":{"window_number":2}}"#,
            ].joined(separator: "\n") + "\n",
            to: codexRoot.appendingPathComponent("2026/12/27/\(codexName)")
        )

        let dshUUID = "22222222-3333-4444-5555-666666666666"
        let dshPlain = workDir.appendingPathComponent("dsh-fixture.jsonl")
        try write(
            [
                #"{"seq":1,"time":1798300000000,"type":"request/context","data":{"contextWindow":100000,"model":"fixture"}}"#,
                #"{"seq":2,"time":1798300001000,"type":"assistant/message","data":{"usage":{"inputTokens":1000,"outputTokens":100,"cacheReadTokens":9000,"cacheWriteTokens":0,"totalTokens":10100}}}"#,
                #"{"seq":3,"time":1798300002000,"type":"compaction/start","data":{"compactionId":"c1"}}"#,
                #"{"seq":4,"time":1798300003000,"type":"compaction/end","data":{"compactionId":"c1"}}"#,
            ].joined(separator: "\n") + "\n",
            to: dshPlain
        )
        try compressZstd(
            plain: dshPlain,
            output: dshRoot.appendingPathComponent("session-\(dshUUID)/session.v4.jsonl.zstd")
        )

        try write(
            "defaultModelContextWindow: 400000\n",
            to: mcodeConfig
        )
        try write(
            [
                #"{"message":{"role":"assistant","timestamp":1798300000000,"usage":{"input":2000,"output":200,"cacheRead":6000,"cacheWrite":0,"totalTokens":8200}}}"#,
                #"{"message":{"role":"compactionSummary","timestamp":1798300001000,"tokensBefore":50000}}"#,
                #"{"message":{"role":"assistant","timestamp":1798300002000,"usage":{"input":2000,"output":200,"cacheRead":6000,"cacheWrite":0,"totalTokens":8200}}}"#,
            ].joined(separator: "\n") + "\n",
            to: mcodeRoot.appendingPathComponent("2026/12/27/fixture-session/messages.jsonl")
        )

        let binary = try buildPigeond(into: workDir)
        let server = try PigeonDaemon(
            binary: binary, dataDir: workDir.appendingPathComponent("data"),
            extraArguments: [
                "--agy-brain-dir", agyRoot.path,
                "--codex-sessions-dir", codexRoot.path,
                "--dsh-sessions-dir", dshRoot.path,
                "--mcode-sessions-dir", mcodeRoot.path,
                "--mcode-config-file", mcodeConfig.path,
            ]
        )
        defer { server.stop() }
        try await server.waitUntilReady()

        let pairing = try server.admin(
            "pair", ["--ttl-seconds", "90", "--name", "Swift Telemetry", "--platform", "macos"]
        )
        let code = try requireString(pairing, "code")

        let httpClient = PigeonHTTPClient()
        let tokenStore = InMemoryTokenStore()
        let store = await MainActor.run {
            PigeonStore(
                http: httpClient, ws: PigeonWSClient(), tokenStore: tokenStore,
                profileStore: InMemoryProfileStore()
            )
        }
        let paired = await store.pair(
            serverURL: server.baseURL, code: code, deviceName: "Swift Telemetry", platform: "macos"
        )
        let pairError = await store.lastErrorMessage ?? ""
        XCTAssertTrue(paired, "pair failed: \(pairError)")
        try await waitUntil("store online after pairing") { store.connectionState == .online }

        try await waitUntil("four telemetry slots to become ok", timeout: 30) {
            store.telemetry.count == 4
                && store.telemetry.allSatisfy { item in item.status == "ok" }
        }

        let telemetry = await MainActor.run { store.telemetry }
        let bySlot = Dictionary(uniqueKeysWithValues: telemetry.map { item in (item.slot, item) })

        let agy = try XCTUnwrap(bySlot["orchestrator"])
        XCTAssertEqual(agy.provider, "agy")
        XCTAssertEqual(agy.compactionCount, 1)
        XCTAssertEqual(agy.totalTokens, 215)
        XCTAssertEqual(agy.contextUsedTokens, 60)
        XCTAssertEqual(agy.contextWindow, 0)
        XCTAssertNil(agy.contextUsedPercent)
        XCTAssertEqual(agy.healthTier, "attention")
        XCTAssertEqual(agy.lastCompactedAt, "2026-12-26T10:05:00Z")

        let codex = try XCTUnwrap(bySlot["reviewer"])
        XCTAssertEqual(codex.provider, "codex")
        XCTAssertEqual(codex.compactionCount, 1)
        XCTAssertEqual(codex.totalTokens, 1100)
        XCTAssertEqual(codex.contextUsedTokens, 300)
        XCTAssertEqual(codex.contextWindow, 100000)
        XCTAssertEqual(try XCTUnwrap(codex.contextUsedPercent), 0.3, accuracy: 0.0001)
        XCTAssertEqual(codex.healthTier, "attention")

        let dsh = try XCTUnwrap(bySlot["executor"])
        XCTAssertEqual(dsh.provider, "dsh")
        XCTAssertEqual(dsh.compactionCount, 1)
        XCTAssertEqual(dsh.totalTokens, 10100)
        XCTAssertEqual(dsh.contextUsedTokens, 10000)
        XCTAssertEqual(dsh.contextWindow, 100000)
        XCTAssertEqual(try XCTUnwrap(dsh.contextUsedPercent), 10, accuracy: 0.0001)
        XCTAssertEqual(dsh.healthTier, "attention")

        let mcode = try XCTUnwrap(bySlot["mapper"])
        XCTAssertEqual(mcode.provider, "mcode")
        XCTAssertEqual(mcode.compactionCount, 1)
        XCTAssertEqual(mcode.contextUsedTokens, 8000)
        XCTAssertEqual(mcode.contextWindow, 400000)
        XCTAssertEqual(try XCTUnwrap(mcode.contextUsedPercent), 2, accuracy: 0.0001)
        XCTAssertEqual(mcode.healthTier, "attention")

        for item in telemetry {
            XCTAssertFalse(item.nativeRef?.contains("/") ?? false)
            XCTAssertFalse(item.source.contains(workDir.path))
            XCTAssertFalse(item.note?.contains(workDir.path) ?? false)
        }

        let token = try XCTUnwrap(tokenStore.load())
        let direct = PigeonHTTPClient(baseURL: URL(string: server.baseURL), bearerToken: token)
        let directList = try await direct.telemetry()
        XCTAssertEqual(directList.v, "0.1")
        XCTAssertEqual(directList.telemetry.count, 4)
        XCTAssertFalse(directList.generatedAt.isEmpty)

        // Per-mission telemetry: only this mission's active session, sampled
        // for its exact native reference, never the global four-slot list.
        let createdMission = await store.createMission(
            title: "Mission telemetry", workspaceKey: "repo:telemetry-mission"
        )
        let createMissionError = await store.lastCommandErrorMessage ?? ""
        XCTAssertTrue(createdMission, "create mission failed: \(createMissionError)")
        let missionIDValue = await MainActor.run {
            store.missions.first(where: { mission in mission.title == "Mission telemetry" })?.id
        }
        let missionID = try XCTUnwrap(missionIDValue)
        let run = try server.admin("create-run", ["--mission-id", missionID])
        let runID = try requireString(run, "id")
        let attached = try server.admin("attach-observe", [
            "--mission-id", missionID, "--run-id", runID, "--slot", "executor",
            "--actor-id", "swift-telemetry-actor", "--native-ref", dshUUID,
        ])
        let sessionID = try requireString(attached, "session_id")

        let missionList = try await direct.missionTelemetry(missionID: missionID)
        XCTAssertEqual(missionList.missionID, missionID)
        XCTAssertEqual(missionList.telemetry.count, 1)
        let missionItem = try XCTUnwrap(missionList.telemetry.first)
        XCTAssertEqual(missionItem.slot, "executor")
        XCTAssertEqual(missionItem.sessionID, sessionID)
        XCTAssertEqual(missionItem.provider, "dsh")
        XCTAssertEqual(missionItem.status, "ok")
        XCTAssertEqual(missionItem.compactionCount, 1)
        XCTAssertEqual(missionItem.contextWindow, 100000)
        XCTAssertEqual(missionItem.contextUsedTokens, 10000)
        XCTAssertEqual(try XCTUnwrap(missionItem.contextUsedPercent), 10, accuracy: 0.0001)
        XCTAssertEqual(missionItem.healthTier, "attention")
        XCTAssertEqual(missionItem.nativeRef, "22222222-333")
        XCTAssertFalse(missionItem.nativeRef?.contains("/") ?? false)
        XCTAssertFalse(missionItem.nativeRef?.contains(dshRoot.path) ?? false)
        XCTAssertFalse(missionItem.note?.contains(dshRoot.path) ?? false)

        try await waitUntil("mission session to appear in store state") {
            store.sessions(for: missionID).contains(where: { session in session.id == sessionID })
        }
        await store.refreshMissionTelemetry(missionID: missionID)
        let cachedMissionTelemetry = await MainActor.run {
            store.missionTelemetry(missionID: missionID, slot: "executor")
        }
        XCTAssertEqual(cachedMissionTelemetry?.sessionID, sessionID)
        XCTAssertEqual(cachedMissionTelemetry?.compactionCount, 1)
        let otherSlot = await MainActor.run {
            store.missionTelemetry(missionID: missionID, slot: "reviewer")
        }
        XCTAssertNil(otherSlot)

        // Role hot reload: the server hook must reconfigure the telemetry
        // aggregator too, and the new slot must appear with real dsh data.
        let created = await store.upsertRole(
            slot: "telemetry-extra", displayName: "遥测席位", description: "",
            colorToken: "blue", providerKind: "dsh", sortOrder: 20
        )
        let createError = await store.lastCommandErrorMessage ?? ""
        XCTAssertTrue(created, "upsert telemetry-extra failed: \(createError)")

        var extra: SessionTelemetry?
        let extraDeadline = Date().addingTimeInterval(15)
        while Date() < extraDeadline {
            await store.refreshTelemetry()
            let candidate = await MainActor.run { store.telemetry(for: "telemetry-extra") }
            if let item = candidate, item.status == "ok" {
                extra = item
                break
            }
            try await Task.sleep(nanoseconds: 150_000_000)
        }
        let extraItem = try XCTUnwrap(extra, "role hot reload never exposed telemetry-extra")
        XCTAssertEqual(extraItem.provider, "dsh")
        XCTAssertEqual(extraItem.compactionCount, 1)
        XCTAssertEqual(extraItem.contextWindow, 100000)

        let removed = await store.deleteRole(slot: "telemetry-extra")
        let removeError = await store.lastCommandErrorMessage ?? ""
        XCTAssertTrue(removed, removeError)
        var gone = false
        let goneDeadline = Date().addingTimeInterval(15)
        while Date() < goneDeadline {
            await store.refreshTelemetry()
            let stillThere = await MainActor.run { store.telemetry(for: "telemetry-extra") }
            if stillThere == nil {
                gone = true
                break
            }
            try await Task.sleep(nanoseconds: 150_000_000)
        }
        XCTAssertTrue(gone, "deleted role telemetry was not removed")

        await MainActor.run { store.unpairLocal() }
    }
}
