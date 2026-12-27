import XCTest
@testable import PigeonKit

@MainActor
final class WorkspaceDispatchTests: XCTestCase {
    private let baseURL = URL(string: "http://127.0.0.1:8787")!

    private func helloFrame() -> PigeonWSFrame {
        .hello(WSHelloFrame(
            type: "hello", v: "0.1", streamID: "stream-alpha", after: 42, highWater: 42
        ))
    }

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

    private func binding(rev: Int64 = 1, defaultPermission: String = "readonly") -> WorkspaceBinding {
        WorkspaceBinding(
            workspaceKey: "repo:alpha",
            primaryPath: "fixtures/project-alpha",
            extraPaths: ["fixtures/extra-alpha"],
            providerHints: ["agy": "project-alpha"],
            defaultPermission: defaultPermission,
            rev: rev,
            createdAt: "2026-12-27T08:00:00Z",
            updatedAt: "2026-12-27T08:00:00Z"
        )
    }

    func testSnapshotAndEventsMaintainWorkspaceBindings() throws {
        let bindingJSON = Fixtures.jsonValue(binding(rev: 2))
        let encoded = try String(data: JSONEncoder().encode(bindingJSON), encoding: .utf8) ?? "{}"
        let snapshotJSON = Fixtures.snapshotJSON.replacingOccurrences(
            of: "\"gates\": [",
            with: "\"workspace_bindings\": [\(encoded)],\n      \"gates\": ["
        )
        let snapshot = try JSONDecoder().decode(PigeonSnapshot.self, from: Data(snapshotJSON.utf8))
        XCTAssertEqual(snapshot.workspaceBindings, [binding(rev: 2)])

        var state = PigeonState()
        _ = PigeonReducer.apply(snapshot: snapshot, to: &state)
        XCTAssertEqual(state.workspaceBindings, [binding(rev: 2)])

        let updated = binding(rev: 3, defaultPermission: "workspace")
        let upsertEvent = EventView(
            seq: 43, missionID: nil, kind: "workspace.upserted",
            entityRef: "repo:alpha", entityRev: 3, opID: "op_ws", projection: Fixtures.jsonValue(updated),
            at: "2026-12-27T08:10:00Z"
        )
        _ = PigeonReducer.apply(
            events: [upsertEvent], streamID: snapshot.streamID,
            highWater: 43, to: &state
        )
        XCTAssertEqual(state.workspaceBindings.first?.rev, 3)
        XCTAssertEqual(state.workspaceBindings.first?.defaultPermission, "workspace")

        let deleteEvent = EventView(
            seq: 44, missionID: nil, kind: "workspace.deleted",
            entityRef: "repo:alpha", entityRev: 4, opID: "op_ws_del",
            projection: .object(["workspace_key": .string("repo:alpha"), "deleted": .bool(true)]),
            at: "2026-12-27T08:11:00Z"
        )
        _ = PigeonReducer.apply(
            events: [deleteEvent], streamID: snapshot.streamID,
            highWater: 44, to: &state
        )
        XCTAssertTrue(state.workspaceBindings.isEmpty)
    }

    func testWorkspaceProtocolModelsAndCommandFieldsRoundTrip() throws {
        let ref = WorkspaceSessionRef(
            provider: "codex", sessionID: "session-alpha", shortRef: "session",
            title: "Codex 会话", updatedAt: "2026-12-27T08:00:00Z", source: "fixture"
        )
        let list = WorkspaceSessionList(workspaceKey: "repo:alpha", sessions: [ref])
        let decoded = try JSONDecoder().decode(
            WorkspaceSessionList.self, from: JSONEncoder().encode(list)
        )
        XCTAssertEqual(decoded, list)

        let telemetryJSON = """
        {"v":"0.1","generated_at":"2026-12-27T08:00:00Z","scope":"workspace",
         "workspace_key":"repo:alpha","fallback_reason":"","telemetry":[]}
        """
        let telemetry = try JSONDecoder().decode(TelemetryList.self, from: Data(telemetryJSON.utf8))
        XCTAssertEqual(telemetry.scope, "workspace")
        XCTAssertEqual(telemetry.workspaceKey, "repo:alpha")
        XCTAssertEqual(telemetry.fallbackReason, "")

        let command = DeviceCommand(
            msgID: "cmd_ws", action: CommandAction.upsertWorkspace, expectedRev: 0,
            workspaceKey: "repo:alpha", workspacePrimaryPath: "fixtures/project-alpha",
            workspaceExtraPaths: ["fixtures/extra-alpha"],
            workspaceProviderHints: ["agy": "project-alpha"],
            workspaceDefaultPermission: "workspace"
        )
        let json = try JSONEncoder().encode(command)
        let object = try XCTUnwrap(JSONSerialization.jsonObject(with: json) as? [String: Any])
        XCTAssertEqual(object["workspace_primary_path"] as? String, "fixtures/project-alpha")
        XCTAssertEqual(object["workspace_default_permission"] as? String, "workspace")
        XCTAssertEqual(object["workspace_provider_hints"] as? [String: String], ["agy": "project-alpha"])
        XCTAssertEqual(object["workspace_extra_paths"] as? [String], ["fixtures/extra-alpha"])

        let dispatch = DeviceCommand(
            msgID: "cmd_dispatch", action: CommandAction.dispatch, expectedRev: 5,
            missionID: "mis_alpha", text: "inspect", slot: "reviewer",
            providerKind: "codex", permissionTier: "elevated_once", nativeRef: "session-alpha"
        )
        let dispatchJSON = try JSONEncoder().encode(dispatch)
        let dispatchObject = try XCTUnwrap(
            JSONSerialization.jsonObject(with: dispatchJSON) as? [String: Any]
        )
        XCTAssertEqual(dispatchObject["permission_tier"] as? String, "elevated_once")
        XCTAssertEqual(dispatchObject["native_ref"] as? String, "session-alpha")
        XCTAssertEqual(CommandAction.deleteWorkspace, "delete_workspace")
    }

    func testWorkspaceCommandsDiscoveryAndScopedTelemetryInStore() async throws {
        let http = FakeHTTPTransport()
        let existing = binding(rev: 1)
        http.snapshotHandler = { Fixtures.snapshot() }
        http.messagesHandler = { _, _ in Fixtures.emptyMessageList() }
        http.eventsHandler = { after, _ in Fixtures.emptyEvents(after: after) }
        http.quotasHandler = { Fixtures.emptyQuotaList() }
        http.scopedTelemetryHandler = { key in
            TelemetryList(
                v: "0.1", generatedAt: "2026-12-27T08:00:00Z",
                telemetry: [SessionTelemetry(
                    slot: "executor", provider: "codex", status: "ok",
                    inputTokens: 100, totalTokens: 100, source: "fixture"
                )],
                scope: "workspace", workspaceKey: key, fallbackReason: ""
            )
        }
        http.workspaceSessionsHandler = { key in
            WorkspaceSessionList(
                workspaceKey: key, generatedAt: "2026-12-27T08:00:00Z",
                sessions: [WorkspaceSessionRef(
                    provider: "codex", sessionID: "session-alpha", shortRef: "session",
                    title: "Codex 会话", updatedAt: "2026-12-27T08:00:00Z", source: "fixture"
                )]
            )
        }
        var dispatched: DeviceCommand?
        http.commandHandler = { command in
            switch command.action {
            case CommandAction.upsertWorkspace:
                return CommandResponse(
                    v: "0.1", msgID: command.msgID, status: "ok",
                    result: Fixtures.jsonValue(existing), error: nil, eventSeq: 90, replay: false
                )
            case CommandAction.dispatch:
                dispatched = command
                return CommandResponse(
                    v: "0.1", msgID: command.msgID, status: "ok",
                    result: Fixtures.jsonValue(DispatchReceipt(
                        runID: "run_1", state: "pending_approval", slot: "reviewer",
                        objectiveRef: "objective:dispatch", permissionTier: "elevated_once",
                        providerKind: "codex", workspaceKey: "repo:alpha", gateID: "gate_1"
                    )),
                    error: nil, eventSeq: 91, replay: false
                )
            case CommandAction.deleteWorkspace:
                return CommandResponse(
                    v: "0.1", msgID: command.msgID, status: "ok",
                    result: .object(["workspace_key": .string("repo:alpha"), "deleted": .bool(true)]),
                    error: nil, eventSeq: 92, replay: false
                )
            default:
                throw PigeonClientError.commandFailed(
                    code: "UNEXPECTED", message: command.action, retryable: false
                )
            }
        }

        let ws = FakeWSStreaming()
        let (stream, continuation) = AsyncThrowingStream<PigeonWSFrame, Error>.makeStream()
        continuation.yield(helloFrame())
        ws.queued = [stream]
        let store = PigeonStore(
            http: http, ws: ws, tokenStore: InMemoryTokenStore(initial: "token-workspace"),
            profileStore: InMemoryProfileStore(baseURL: baseURL, device: device())
        )
        await store.restore()
        let online = await waitFor { store.connectionState == .online }
        XCTAssertTrue(online)

        let saved = await store.upsertWorkspace(
            workspaceKey: "repo:alpha", primaryPath: "fixtures/project-alpha",
            extraPaths: ["fixtures/extra-alpha"], providerHints: ["agy": "project-alpha"],
            defaultPermission: .workspace
        )
        XCTAssertTrue(saved, store.lastCommandErrorMessage ?? "")
        let upsertCommand = try XCTUnwrap(http.commandCalls.first)
        XCTAssertEqual(upsertCommand.action, CommandAction.upsertWorkspace)
        XCTAssertEqual(upsertCommand.expectedRev, 0)
        XCTAssertEqual(upsertCommand.workspacePrimaryPath, "fixtures/project-alpha")
        XCTAssertEqual(upsertCommand.workspaceDefaultPermission, "workspace")
        XCTAssertEqual(store.workspaceBinding(for: "repo:alpha"), existing)

        let sent = await store.dispatchTask(
            missionID: "mis_alpha", slot: "reviewer", providerKind: "codex",
            permission: .elevatedOnce, prompt: "  inspect the project  ",
            nativeSessionID: "session-alpha"
        )
        XCTAssertTrue(sent, store.lastCommandErrorMessage ?? "")
        let command = try XCTUnwrap(dispatched)
        XCTAssertEqual(command.expectedRev, 5)
        XCTAssertEqual(command.missionID, "mis_alpha")
        XCTAssertEqual(command.workspaceKey, "repo:alpha")
        XCTAssertEqual(command.text, "inspect the project")
        XCTAssertEqual(command.permissionTier, "elevated_once")
        XCTAssertEqual(command.providerKind, "codex")
        XCTAssertEqual(command.nativeRef, "session-alpha")
        XCTAssertEqual(command.workspacePrimaryPath, "fixtures/project-alpha")
        XCTAssertEqual(command.workspaceExtraPaths, ["fixtures/extra-alpha"])
        XCTAssertEqual(command.workspaceProviderHints, ["agy": "project-alpha"])
        XCTAssertEqual(command.workspaceDefaultPermission, "readonly")

        await store.loadWorkspaceSessions(for: "repo:alpha")
        XCTAssertEqual(http.workspaceSessionsCalls, ["repo:alpha"])
        XCTAssertEqual(store.workspaceSessions(for: "repo:alpha").first?.shortRef, "session")
        XCTAssertNil(store.workspaceSessionsError)

        await store.refreshWorkspaceTelemetry(for: "repo:alpha")
        XCTAssertEqual(store.workspaceTelemetry(for: "repo:alpha")?.scope, "workspace")
        XCTAssertEqual(store.workspaceTelemetry(for: "repo:alpha")?.telemetry.first?.provider, "codex")
        XCTAssertNil(store.workspaceTelemetryError)

        let deleted = await store.deleteWorkspace(workspaceKey: "repo:alpha", expectedRev: 1)
        XCTAssertTrue(deleted, store.lastCommandErrorMessage ?? "")
        XCTAssertNil(store.workspaceBinding(for: "repo:alpha"))
        XCTAssertNil(store.workspaceTelemetry(for: "repo:alpha"))
        XCTAssertTrue(store.workspaceSessions(for: "repo:alpha").isEmpty)
        XCTAssertEqual(http.commandCalls.last?.action, CommandAction.deleteWorkspace)
        XCTAssertEqual(http.commandCalls.last?.expectedRev, 1)

        continuation.finish()
        store.unpairLocal()
    }

    func testPresentationHelpersForWorkspaceAndDispatch() {
        XCTAssertEqual(HumanPresentation.workspacePermissionDisplayName("readonly"), "只读调研")
        XCTAssertEqual(HumanPresentation.workspacePermissionDisplayName("workspace"), "工作区读写")
        XCTAssertEqual(HumanPresentation.workspacePermissionDisplayName("elevated_once"), "单次提权（需审批）")
        XCTAssertEqual(HumanPresentation.workspaceTelemetryScopeLabel("workspace"), "工作区")
        XCTAssertEqual(HumanPresentation.workspaceTelemetryScopeLabel("global"), "全局")
        XCTAssertEqual(HumanPresentation.quotaProviderDisplayName("agy"), "Antigravity")

        let roles = [RoleProfile(
            slot: "reviewer", displayName: "评审", providerKind: "codex"
        )]
        let message = MessageView(
            id: "msg_1", missionID: "mis_alpha", runID: nil, sessionID: nil, turnID: nil,
            authorID: "reviewer", kind: PigeonMessageKind.reportDone,
            body: .object(["kind": .string("done"), "outcome": .string("ok"), "artifact_ids": .array([])]),
            entityRef: nil, replyTo: nil, opID: nil, createdAt: "2026-12-27T08:00:00Z"
        )
        let author = HumanPresentation.authorDisplay(for: message, sessions: [], roles: roles)
        XCTAssertEqual(author.name, "评审")
        XCTAssertEqual(author.slot, "reviewer")
    }
}
