import XCTest
@testable import PigeonKit

/// Cross-language closed loop: real `go build ./cmd/pigeond`, real
/// `pigeond serve` over loopback HTTP/WS + UDS admin, real `pigeond mcp`
/// stdio JSON-RPC, and the real PigeonHTTPClient / PigeonWSClient / PigeonStore.
final class PigeonIntegrationTests: XCTestCase {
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

    func testSwiftPigeonKitAgainstRealPigeondAcrossUDSAndHTTP() async throws {
        // Keep the data directory short: Unix-domain socket paths are capped
        // near 104 bytes on macOS, and FileManager's temporaryDirectory lives
        // under a long /var/folders prefix.
        let workDir = URL(fileURLWithPath: "/tmp")
            .appendingPathComponent("pk3a-\(UUID().uuidString.prefix(8))", isDirectory: true)
        try FileManager.default.createDirectory(at: workDir, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: workDir) }

        let binary = try buildPigeond(into: workDir)
        let server = try PigeonDaemon(binary: binary, dataDir: workDir.appendingPathComponent("data"))
        defer { server.stop() }
        try await server.waitUntilReady()

        // --- one-time pairing via the local admin UDS, completed over HTTP ---
        let pairing = try server.admin(
            "pair", ["--ttl-seconds", "90", "--name", "Swift E2E Mac", "--platform", "macos"]
        )
        let code = try requireString(pairing, "code")

        let httpClient = PigeonHTTPClient()
        let wsClient = PigeonWSClient()
        let tokenStore = InMemoryTokenStore()
        let profileStore = InMemoryProfileStore()
        let store = await MainActor.run {
            PigeonStore(
                http: httpClient, ws: wsClient, tokenStore: tokenStore, profileStore: profileStore
            )
        }

        let paired = await store.pair(
            serverURL: server.baseURL, code: code, deviceName: "Swift E2E Mac", platform: "macos"
        )
        let pairError = await store.lastErrorMessage ?? ""
        XCTAssertTrue(paired, "pair failed: \(pairError)")
        try await waitUntil("store online after pairing") { store.connectionState == .online }
        let pairedDevice = await MainActor.run { store.pairedDevice }
        let deviceID = try XCTUnwrap(pairedDevice?.id)
        XCTAssertEqual(pairedDevice?.name, "Swift E2E Mac")
        XCTAssertEqual(tokenStore.load()?.isEmpty, false)

        // --- create_mission via POST /v0/commands as the paired device ---
        let created = await store.createMission(
            title: "Swift E2E Mission", workspaceKey: "repo:swift-e2e"
        )
        XCTAssertTrue(created)
        let createdMission = await MainActor.run {
            store.missions.first(where: { candidate in candidate.title == "Swift E2E Mission" })
        }
        let mission = try XCTUnwrap(createdMission)
        XCTAssertEqual(mission.rev, 1)

        let posted = await store.postMessage(
            missionID: mission.id, text: "Hello from Swift PigeonKit"
        )
        XCTAssertTrue(posted)
        try await waitUntil("posted chat message visible in store") {
            store.messages(for: mission.id).contains(where: { message in message.chatText == "Hello from Swift PigeonKit" })
        }
        let revAfterPost = await MainActor.run {
            store.missions.first(where: { candidate in candidate.id == mission.id })?.rev
        }
        XCTAssertEqual(revAfterPost, 2)

        // --- Swift HTTPClient reads the new GET /v0/missions/{id}/messages ---
        let token = try XCTUnwrap(tokenStore.load())
        let direct = PigeonHTTPClient(baseURL: URL(string: server.baseURL), bearerToken: token)
        let history = try await direct.messages(missionID: mission.id, limit: 100)
        XCTAssertEqual(history.v, "0.1")
        XCTAssertEqual(history.missionID, mission.id)
        XCTAssertEqual(history.limit, 100)
        XCTAssertFalse(history.hasMore)
        XCTAssertTrue(history.messages.contains(where: { message in message.chatText == "Hello from Swift PigeonKit" }))

        // --- UDS admin: create run + attach-observe gives the MCP capability ---
        let runResult = try server.admin("create-run", ["--mission-id", mission.id])
        let runID = try requireString(runResult, "id")
        let attach = try server.admin("attach-observe", [
            "--mission-id", mission.id, "--run-id", runID, "--slot", "executor",
            "--actor-id", "swift-e2e-actor", "--ttl-seconds", "120",
        ])
        let sessionID = try requireString(attach, "session_id")
        let turnID = try requireString(attach, "turn_id")
        let observeOpID = try requireString(attach, "observe_op_id")
        let capabilityToken = try requireString(attach, "token")
        let generation = try requireInt(attach, "generation")

        try await waitUntil("session.attached reaches the Swift store") {
            store.sessions(for: mission.id).contains(where: { session in session.slot == "executor" && session.active })
        }

        let mcp = MCPStdioClient(binary: binary, socket: server.socketPath, token: capabilityToken)
        try mcp.start()
        defer { mcp.stop() }

        func envelope(msgID: String, body: [String: Any]) -> [String: Any] {
            [
                "v": "0.1", "msg_id": msgID, "mission_id": mission.id, "run_id": runID,
                "session_id": sessionID, "generation": generation, "turn_id": turnID,
                "caused_by": observeOpID, "body": body,
            ]
        }

        // --- report artifact over the real MCP stdio server ---
        let artifactText = "# Swift E2E artifact\n\nThis is a controlled plain text preview.\nNo HTML is rendered.\n"
        let artifactData = Data(artifactText.utf8)
        let digest = sha256Hex(artifactData)
        let artifactURL = server.dataDir
            .appendingPathComponent("staging", isDirectory: true)
            .appendingPathComponent("swift-e2e-artifact.md")
        try artifactData.write(to: artifactURL)

        let artifactReceipt = try mcp.callTool("report", arguments: envelope(
            msgID: "swift_e2e_artifact_1",
            body: [
                "kind": "artifact", "staged_path": artifactURL.path,
                "digest": digest, "media_type": "text/markdown",
            ]
        ))
        XCTAssertEqual(artifactReceipt["status"] as? String, "ok")
        let artifactResult = try XCTUnwrap(artifactReceipt["result"] as? [String: Any])
        let artifactID = try requireString(artifactResult, "artifact_id")

        try await waitUntil("report artifact message reaches the store") {
            store.messages(for: mission.id).contains(where: {
                message in message.kind == "report.artifact" && message.entityRef == artifactID
            })
        }
        let preview = await store.loadArtifactPreview(artifactID: artifactID, maxBytes: 32)
        let artifactPreview = try XCTUnwrap(preview)
        XCTAssertEqual(artifactPreview.digest, digest)
        XCTAssertEqual(artifactPreview.mediaType, "text/markdown")
        XCTAssertTrue(artifactPreview.truncated)
        XCTAssertTrue(artifactText.hasPrefix(artifactPreview.preview))
        let cachedPreview = await MainActor.run { store.artifactPreviews[artifactID] != nil }
        XCTAssertTrue(cachedPreview)

        let historyAfterArtifact = try await direct.messages(missionID: mission.id, limit: 100)
        let artifactMessage = try XCTUnwrap(
            historyAfterArtifact.messages.first(where: { message in message.entityRef == artifactID })
        )
        XCTAssertNil(artifactMessage.body["staged_path"], "read API must drop the host staging path")

        // --- ask_human via MCP -> gate.created -> Swift gate.card ---
        let askReceipt = try mcp.callTool("ask_human", arguments: envelope(
            msgID: "swift_e2e_ask_1",
            body: [
                "kind": "plan", "question": "Approve the Swift E2E plan?",
                "proposal_ref": artifactID, "options": ["yes", "no"], "wait_ms": 0,
            ]
        ))
        XCTAssertEqual(askReceipt["status"] as? String, "pending")
        let gateView = try XCTUnwrap(askReceipt["result"] as? [String: Any])
        let gateID = try requireString(gateView, "gate_id")
        let gateSubject = try requireString(gateView, "subject")
        XCTAssertEqual(gateView["state"] as? String, "pending_human")
        XCTAssertNotNil(gateSubject)

        try await waitUntil("gate.created reaches the Swift store") {
            store.state.gates[gateID]?.state == "pending_human"
        }
        try await waitUntil("gate.card enters the chat stream") {
            store.messages(for: mission.id).contains(where: {
                message in message.kind == "gate.card" && message.entityRef == gateID
            })
        }

        // --- Swift client decides approve; the WS gate.changed is applied ---
        let cursorBeforeDecision = await MainActor.run { store.state.cursor }
        let decided = await store.decide(
            gateID: gateID, decision: .approve,
            replyText: "approved by Swift client", selectedOption: "yes"
        )
        let decideError = await MainActor.run { store.lastCommandErrorMessage ?? "" }
        XCTAssertTrue(decided, "decide failed: \(decideError)")
        try await waitUntil("WS gate.changed applied to the Swift store") {
            store.state.cursor > cursorBeforeDecision
                && store.state.gates[gateID]?.state == "approved"
                && store.state.gates[gateID]?.decision == "approve"
        }
        let approvedGate = await MainActor.run { store.state.gates[gateID] }
        XCTAssertEqual(approvedGate?.replyText, "approved by Swift client")
        XCTAssertEqual(approvedGate?.selectedOption, "yes")

        // --- POST /v0/stop -> control.stopped via WS; writes disabled ---
        let cursorBeforeStop = await MainActor.run { store.state.cursor }
        let controlBeforeStop = await MainActor.run { store.state.control }
        let stopped = await store.stop(reason: "Swift E2E kill switch")
        let stopError = await MainActor.run { store.lastCommandErrorMessage ?? "" }
        XCTAssertTrue(stopped, "stop failed: \(stopError)")
        try await waitUntil("WS control.stopped applied to the Swift store") {
            store.state.cursor > cursorBeforeStop && store.state.control?.stopped == true
        }
        let controlAfterStop = await MainActor.run { store.state.control }
        XCTAssertTrue(controlAfterStop?.stopped ?? false)
        XCTAssertEqual(controlAfterStop?.epoch, (controlBeforeStop?.epoch ?? 0) + 1)
        let canWriteAfterStop = await MainActor.run { store.canWrite }
        XCTAssertFalse(canWriteAfterStop)

        // --- rearm while stopped -> POST /v0/commands (action=rearm) ---
        let cursorBeforeRearm = await MainActor.run { store.state.cursor }
        let rearmed = await store.rearm()
        let rearmError = await MainActor.run { store.lastCommandErrorMessage ?? "" }
        XCTAssertTrue(rearmed, "rearm after stop failed: \(rearmError)")
        try await waitUntil("WS control.rearmed applied to the Swift store") {
            store.state.cursor > cursorBeforeRearm && store.state.control?.stopped == false
        }
        let controlAfterRearm = await MainActor.run { store.state.control }
        XCTAssertFalse(controlAfterRearm?.stopped ?? true)
        XCTAssertEqual(controlAfterRearm?.epoch, controlAfterStop?.epoch)
        let canWriteAfterRearm = await MainActor.run { store.canWrite }
        XCTAssertTrue(canWriteAfterRearm)

        // --- revoke-device -> transport 401 -> clear token/state, WS closed ---
        try server.admin("revoke-device", ["--device-id", deviceID])
        try await waitUntil("401 revocation clears state and stops reconnecting", timeout: 25) {
            store.connectionState == .revoked
        }
        let stateAfterRevoke = await MainActor.run { store.state }
        XCTAssertNil(stateAfterRevoke.control)
        XCTAssertTrue(stateAfterRevoke.messagesByMission.isEmpty)
        XCTAssertNil(stateAfterRevoke.gates[gateID])
        XCTAssertNil(tokenStore.load())
        let deviceAfterRevoke = await MainActor.run { store.pairedDevice }
        XCTAssertNil(deviceAfterRevoke)
        let stillToken = await MainActor.run { store.tokenIsPresent }
        XCTAssertFalse(stillToken)
        let needsPairing = await MainActor.run { store.connectionState.needsPairing }
        XCTAssertTrue(needsPairing)
        let revokedMessage = await store.lastErrorMessage ?? ""
        XCTAssertTrue(revokedMessage.contains("401"))
    }
}
