import XCTest
import CoreGraphics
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

    private func makeRole(
        slot: String,
        name: String,
        providerKind: String?,
        sortOrder: Int = 0,
        enabled: Bool = true
    ) -> RoleProfile {
        RoleProfile(
            slot: slot,
            displayName: name,
            providerKind: providerKind,
            sortOrder: sortOrder,
            enabled: enabled
        )
    }

    private func makeSession(
        slot: String,
        missionID: String = "mis_alpha",
        active: Bool = true,
        nativeRef: String? = nil
    ) -> SessionSnapshot {
        SessionSnapshot(
            id: "ses_\(missionID)_\(slot)_\(active)",
            missionID: missionID,
            slot: slot,
            generation: 1,
            active: active,
            actorID: "actor-\(slot)",
            state: "idle",
            runID: nil,
            activeTurnID: nil,
            rev: 1,
            updatedAt: "2026-12-27T08:00:00Z",
            nativeRef: nativeRef
        )
    }

    private func reportDoneMessage(outcome: String) -> MessageView {
        MessageView(
            id: "msg_done", missionID: "mis_alpha", runID: nil, sessionID: nil,
            turnID: nil, authorID: "reviewer", kind: PigeonMessageKind.reportDone,
            body: .object([
                "kind": .string("done"),
                "outcome": .string(outcome),
                "artifact_ids": .array([]),
            ]),
            entityRef: nil, replyTo: nil, opID: nil,
            createdAt: "2026-12-27T08:00:06Z"
        )
    }

    private func dispatchMessage(
        authorID: String = "device:mac",
        objectiveRef: String = "objective:dispatch"
    ) -> MessageView {
        MessageView(
            id: "msg_dispatch_summary", missionID: "mis_alpha", runID: "run_1",
            sessionID: nil, turnID: nil, authorID: authorID,
            kind: PigeonMessageKind.commandDispatch,
            body: .object([
                "run_id": .string("run_1"),
                "operation_id": .string("op_1"),
                "slot": .string("reviewer"),
                "objective_ref": .string(objectiveRef),
            ]),
            entityRef: nil, replyTo: nil, opID: nil,
            createdAt: "2026-12-27T08:00:07Z"
        )
    }

    private func streamMessage(
        id: String,
        kind: String,
        authorID: String,
        sessionID: String? = nil,
        progressText: String? = nil,
        outcome: String? = nil,
        chatText: String? = nil,
        dispatchSlot: String? = nil
    ) -> MessageView {
        let body: JSONValue
        switch kind {
        case PigeonMessageKind.reportProgress:
            body = .object([
                "kind": .string("progress"),
                "phase": .string("执行"),
                "text": .string(progressText ?? ""),
            ])
        case PigeonMessageKind.reportDone:
            body = .object([
                "kind": .string("done"),
                "outcome": .string(outcome ?? ""),
                "artifact_ids": .array([]),
            ])
        case PigeonMessageKind.commandDispatch:
            body = .object([
                "run_id": .string("run_\(id)"),
                "operation_id": .string("op_\(id)"),
                "slot": .string(dispatchSlot ?? authorID),
                "objective_ref": .string("objective:dispatch"),
            ])
        default:
            body = .object(["text": .string(chatText ?? "")])
        }
        return MessageView(
            id: id, missionID: "mis_alpha", runID: nil, sessionID: sessionID,
            turnID: nil, authorID: authorID, kind: kind, body: body,
            entityRef: nil, replyTo: nil, opID: nil,
            createdAt: "2026-12-29T10:00:00Z"
        )
    }

    func testMessageStreamProjectionHidesHistoricalProgressAfterDone() {
        let sessions = [makeSession(slot: "executor")]
        var history = [
            streamMessage(
                id: "msg_user", kind: PigeonMessageKind.chatHuman,
                authorID: "device:mac", chatText: "开始"
            )
        ]
        for index in 1...6 {
            history.append(
                streamMessage(
                    id: "msg_progress_\(index)",
                    kind: PigeonMessageKind.reportProgress,
                    authorID: "executor",
                    sessionID: sessions[0].id,
                    progressText: "Antigravity 正在生成答复…"
                )
            )
        }
        history.append(
            streamMessage(
                id: "msg_done", kind: PigeonMessageKind.reportDone,
                authorID: "executor", sessionID: sessions[0].id,
                outcome: "正式答复"
            )
        )
        let visible = MessageStreamProjection.visibleMessages(
            from: history, sessions: sessions
        )
        XCTAssertEqual(visible.map(\.id), ["msg_user", "msg_done"])
        XCTAssertEqual(history.count, 8, "projection must not mutate or delete stored messages")
    }

    func testMessageStreamProjectionKeepsOnlyLatestProgressWhileRunning() {
        let sessions = [
            makeSession(slot: "executor"),
            makeSession(slot: "orchestrator"),
        ]
        let messages = [
            streamMessage(
                id: "p1", kind: PigeonMessageKind.reportProgress,
                authorID: "executor", sessionID: sessions[0].id,
                progressText: "正在思考并处理中…"
            ),
            streamMessage(
                id: "p2", kind: PigeonMessageKind.reportProgress,
                authorID: "executor", sessionID: sessions[0].id,
                progressText: "Antigravity 正在生成答复…"
            ),
            streamMessage(
                id: "brain_progress", kind: PigeonMessageKind.reportProgress,
                authorID: "orchestrator", sessionID: sessions[1].id,
                progressText: "大脑正在分析"
            ),
            streamMessage(
                id: "p3", kind: PigeonMessageKind.reportProgress,
                authorID: "executor", sessionID: sessions[0].id,
                progressText: "正在收尾"
            ),
        ]
        let visible = MessageStreamProjection.visibleMessages(
            from: messages, sessions: sessions
        )
        XCTAssertEqual(visible.map(\.id), ["brain_progress", "p3"])
    }

    func testMessageStreamProjectionResetsOnDispatchAndMatchesRoles() {
        let sessions = [
            makeSession(slot: "executor"),
            makeSession(slot: "orchestrator"),
        ]
        let messages = [
            streamMessage(
                id: "p_old", kind: PigeonMessageKind.reportProgress,
                authorID: "executor", sessionID: sessions[0].id,
                progressText: "旧任务的临时提示"
            ),
            streamMessage(
                id: "dispatch_new", kind: PigeonMessageKind.commandDispatch,
                authorID: "device:mac", dispatchSlot: "executor"
            ),
            streamMessage(
                id: "p_new", kind: PigeonMessageKind.reportProgress,
                authorID: "executor", sessionID: sessions[0].id,
                progressText: "新任务的临时提示"
            ),
            streamMessage(
                id: "p_brain", kind: PigeonMessageKind.reportProgress,
                authorID: "orchestrator", sessionID: sessions[1].id,
                progressText: "大脑进度"
            ),
            streamMessage(
                id: "done_brain", kind: PigeonMessageKind.reportDone,
                authorID: "orchestrator", sessionID: sessions[1].id,
                outcome: "大脑答复"
            ),
            streamMessage(
                id: "p_reviewer", kind: PigeonMessageKind.reportProgress,
                authorID: "reviewer", progressText: "评审进度"
            ),
            streamMessage(
                id: "done_executor", kind: PigeonMessageKind.reportDone,
                authorID: "executor", outcome: "执行官答复"
            ),
        ]
        let visible = MessageStreamProjection.visibleMessages(
            from: messages, sessions: sessions
        )
        XCTAssertEqual(
            visible.map(\.id),
            ["dispatch_new", "done_brain", "p_reviewer", "done_executor"]
        )
    }

    func testMessageStreamProjectionShowsProgressAfterEarlierDone() {
        let sessions = [makeSession(slot: "executor")]
        let messages = [
            streamMessage(
                id: "p1", kind: PigeonMessageKind.reportProgress,
                authorID: "executor", sessionID: sessions[0].id,
                progressText: "第一轮"
            ),
            streamMessage(
                id: "d1", kind: PigeonMessageKind.reportDone,
                authorID: "executor", sessionID: sessions[0].id,
                outcome: "第一轮答复"
            ),
            streamMessage(
                id: "p2", kind: PigeonMessageKind.reportProgress,
                authorID: "executor", sessionID: sessions[0].id,
                progressText: "第二轮"
            ),
        ]
        let visible = MessageStreamProjection.visibleMessages(
            from: messages, sessions: sessions
        )
        XCTAssertEqual(visible.map(\.id), ["d1", "p2"])

        let completed = messages + [
            streamMessage(
                id: "d2", kind: PigeonMessageKind.reportDone,
                authorID: "executor", sessionID: sessions[0].id,
                outcome: "第二轮答复"
            )
        ]
        XCTAssertEqual(
            MessageStreamProjection.visibleMessages(
                from: completed, sessions: sessions
            ).map(\.id),
            ["d1", "d2"]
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
        XCTAssertTrue(decoded.sessions.first?.resumable ?? false)
        XCTAssertNil(decoded.sessions.first?.origin)

        let legacyRefJSON = """
        {"provider":"agy","session_id":"legacy","short_ref":"legacy",
         "title":"旧版会话","updated_at":"2026-12-27T08:00:00Z","source":"fixture"}
        """
        let legacyRef = try JSONDecoder().decode(
            WorkspaceSessionRef.self, from: Data(legacyRefJSON.utf8)
        )
        XCTAssertTrue(legacyRef.resumable)
        XCTAssertNil(legacyRef.origin)

        let desktopRefJSON = """
        {"provider":"agy","session_id":"desktop","short_ref":"desktop",
         "title":"桌面会话","updated_at":"2026-12-27T08:00:00Z","source":"fixture",
         "resumable":false,"origin":"desktop"}
        """
        let desktopRef = try JSONDecoder().decode(
            WorkspaceSessionRef.self, from: Data(desktopRefJSON.utf8)
        )
        XCTAssertFalse(desktopRef.resumable)
        XCTAssertEqual(desktopRef.origin, "desktop")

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
        XCTAssertEqual(CommandAction.bindSession, "bind_session")
        XCTAssertEqual(CommandAction.unbindSession, "unbind_session")

        let sessionJSON = """
        {"id":"ses_1","mission_id":"mis_alpha","slot":"reviewer","generation":1,
         "active":true,"actor_id":"runner:reviewer:mis_alpha","state":"idle",
         "rev":2,"updated_at":"2026-12-27T08:00:00Z","native_ref":"session-alpha"}
        """
        let session = try JSONDecoder().decode(SessionSnapshot.self, from: Data(sessionJSON.utf8))
        XCTAssertEqual(session.nativeRef, "session-alpha")
        XCTAssertEqual(session.slot, "reviewer")
        let legacySession = try JSONDecoder().decode(SessionSnapshot.self, from: Data("""
        {"id":"ses_1","mission_id":"mis_alpha","slot":"reviewer","generation":1,
         "active":true,"actor_id":"actor","state":"idle",
         "rev":1,"updated_at":"2026-12-27T08:00:00Z"}
        """.utf8))
        XCTAssertNil(legacySession.nativeRef)

        let bind = DeviceCommand(
            msgID: "cmd_bind", action: CommandAction.bindSession, expectedRev: 5,
            missionID: "mis_alpha", slot: "reviewer", nativeRef: "session-alpha"
        )
        let bindObject = try XCTUnwrap(
            JSONSerialization.jsonObject(with: JSONEncoder().encode(bind)) as? [String: Any]
        )
        XCTAssertEqual(bindObject["action"] as? String, "bind_session")
        XCTAssertEqual(bindObject["slot"] as? String, "reviewer")
        XCTAssertEqual(bindObject["native_ref"] as? String, "session-alpha")

        let unbind = DeviceCommand(
            msgID: "cmd_unbind", action: CommandAction.unbindSession, expectedRev: 6,
            missionID: "mis_alpha", slot: "reviewer"
        )
        let unbindObject = try XCTUnwrap(
            JSONSerialization.jsonObject(with: JSONEncoder().encode(unbind)) as? [String: Any]
        )
        XCTAssertEqual(unbindObject["action"] as? String, "unbind_session")
        XCTAssertEqual(unbindObject["mission_id"] as? String, "mis_alpha")
        XCTAssertEqual(unbindObject["slot"] as? String, "reviewer")
        let detached = try JSONDecoder().decode(SessionDetachedResult.self, from: Data("""
        {"mission_id":"mis_alpha","slot":"reviewer","detached":true,"rev":6}
        """.utf8))
        XCTAssertEqual(detached, SessionDetachedResult(
            missionID: "mis_alpha", slot: "reviewer", detached: true, rev: 6
        ))
    }

    func testSessionUpdatedRequestsSnapshotRefreshForNativeRefWriteback() {
        var state = PigeonState()
        let event = EventView(
            seq: 51, missionID: "mis_alpha", kind: "session.updated",
            entityRef: "ses_alpha", entityRev: 2, opID: nil,
            projection: .object([
                "session_id": .string("ses_alpha"),
                "state": .string("running"),
                "rev": .number(2),
            ]),
            at: "2026-12-27T08:05:00Z"
        )
        let effects = PigeonReducer.apply(
            events: [event], streamID: "stream-alpha", highWater: event.seq, to: &state
        )
        XCTAssertTrue(effects.snapshotRefresh)
        XCTAssertEqual(state.cursor, event.seq)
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
                    title: "真实会话标题", updatedAt: "2026-12-27T08:00:00Z", source: "fixture"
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

    func testBindSessionReplacesRoleSessionAndRefreshesTelemetry() async throws {
        let http = FakeHTTPTransport()
        http.snapshotHandler = { Fixtures.snapshot() }
        http.messagesHandler = { _, _ in Fixtures.emptyMessageList() }
        http.eventsHandler = { after, _ in Fixtures.emptyEvents(after: after) }
        http.quotasHandler = { Fixtures.emptyQuotaList() }
        let mounted = SessionSnapshot(
            id: "ses_reviewer", missionID: "mis_alpha", slot: "reviewer",
            generation: 1, active: true, actorID: "runner:reviewer:mis_alpha",
            state: "idle", runID: nil, activeTurnID: nil, rev: 1,
            updatedAt: "2026-12-27T08:00:00Z", nativeRef: "session-alpha"
        )
        var bound: DeviceCommand?
        http.commandHandler = { command in
            guard command.action == CommandAction.bindSession else {
                throw PigeonClientError.commandFailed(
                    code: "UNEXPECTED", message: command.action, retryable: false
                )
            }
            bound = command
            return CommandResponse(
                v: "0.1", msgID: command.msgID, status: "ok",
                result: Fixtures.jsonValue(mounted), error: nil, eventSeq: 120, replay: false
            )
        }
        http.missionTelemetryHandler = { missionID in
            MissionTelemetryList(
                v: "0.1", missionID: missionID, generatedAt: "2026-12-27T08:00:00Z",
                telemetry: [SessionTelemetry(
                    slot: "reviewer", provider: "codex", status: "ok",
                    nativeRef: "session-alpha", inputTokens: 42, contextUsedTokens: 85,
                    contextWindow: 100, contextUsedPercent: 85, compactionCount: 2,
                    healthTier: TelemetryHealthTier.recommended.rawValue,
                    source: "fixture", sessionID: mounted.id
                )]
            )
        }

        let ws = FakeWSStreaming()
        let (stream, continuation) = AsyncThrowingStream<PigeonWSFrame, Error>.makeStream()
        continuation.yield(helloFrame())
        ws.queued = [stream]
        let store = PigeonStore(
            http: http, ws: ws, tokenStore: InMemoryTokenStore(initial: "token-bind"),
            profileStore: InMemoryProfileStore(baseURL: baseURL, device: device())
        )
        await store.restore()
        let online = await waitFor { store.connectionState == .online }
        XCTAssertTrue(online)

        let ok = await store.bindSession(
            missionID: "mis_alpha", slot: "reviewer", nativeRef: "  session-alpha  "
        )
        XCTAssertTrue(ok, store.lastCommandErrorMessage ?? "")
        let command = try XCTUnwrap(bound)
        XCTAssertEqual(command.action, CommandAction.bindSession)
        XCTAssertEqual(command.expectedRev, 5)
        XCTAssertEqual(command.missionID, "mis_alpha")
        XCTAssertEqual(command.slot, "reviewer")
        XCTAssertEqual(command.nativeRef, "session-alpha")
        XCTAssertEqual(http.missionTelemetryCalls, ["mis_alpha"])

        let reviewerSessions = store.sessions(for: "mis_alpha").filter { session in
            session.slot == "reviewer"
        }
        XCTAssertEqual(reviewerSessions.map(\.id), ["ses_reviewer"])
        XCTAssertEqual(reviewerSessions.first?.nativeRef, "session-alpha")
        XCTAssertTrue(store.sessions(for: "mis_alpha").contains { session in
            session.slot == "executor"
        })
        let telemetry = try XCTUnwrap(store.missionTelemetry(missionID: "mis_alpha", slot: "reviewer"))
        XCTAssertEqual(telemetry.compactionCount, 2)
        XCTAssertEqual(telemetry.contextUsedPercent, 85)
        XCTAssertEqual(telemetry.sessionID, "ses_reviewer")

        // A second mount for the same role replaces the previous local
        // generation instead of leaving two active capsules behind.
        var state = PigeonState()
        _ = PigeonReducer.apply(snapshot: Fixtures.snapshot(), to: &state)
        let previous = SessionSnapshot(
            id: "ses_old", missionID: "mis_alpha", slot: "reviewer",
            generation: 1, active: true, actorID: "actor", state: "idle",
            runID: nil, activeTurnID: nil, rev: 1,
            updatedAt: "2026-12-27T07:00:00Z", nativeRef: "session-old"
        )
        PigeonReducer.apply(attachedSession: previous, to: &state)
        PigeonReducer.apply(attachedSession: mounted, to: &state)
        let reviewer = state.sessions.filter { session in
            session.missionID == "mis_alpha" && session.slot == "reviewer"
        }
        XCTAssertEqual(reviewer.map(\.id), ["ses_reviewer"])
        XCTAssertEqual(reviewer.first?.nativeRef, "session-alpha")
        XCTAssertTrue(state.sessions.contains { session in session.slot == "executor" })

        continuation.finish()
        store.unpairLocal()
    }

    func testRenameMissionSendsCommandAndUpdatesMissionReceipt() async throws {
        let http = FakeHTTPTransport()
        http.snapshotHandler = { Fixtures.snapshot() }
        http.messagesHandler = { _, _ in Fixtures.emptyMessageList() }
        http.eventsHandler = { after, _ in Fixtures.emptyEvents(after: after) }
        http.quotasHandler = { Fixtures.emptyQuotaList() }
        let renamed = Fixtures.decode(MissionSnapshot.self, """
        {"id":"mis_alpha","title":"新的群聊名称","workspace_key":"repo:alpha",
         "template_ref":"core/0.1","ledger_rev":2,"state":"active","rev":6,
         "created_at":"2026-12-25T07:00:00Z","updated_at":"2026-12-25T08:20:00Z"}
        """)
        var renameCommand: DeviceCommand?
        http.commandHandler = { command in
            guard command.action == CommandAction.renameMission else {
                throw PigeonClientError.commandFailed(
                    code: "UNEXPECTED", message: command.action, retryable: false
                )
            }
            renameCommand = command
            return CommandResponse(
                v: "0.1", msgID: command.msgID, status: "ok",
                result: Fixtures.jsonValue(renamed), error: nil, eventSeq: 120, replay: false
            )
        }
        let ws = FakeWSStreaming()
        let (stream, continuation) = AsyncThrowingStream<PigeonWSFrame, Error>.makeStream()
        continuation.yield(helloFrame())
        ws.queued = [stream]
        let store = PigeonStore(
            http: http, ws: ws, tokenStore: InMemoryTokenStore(initial: "token-rename"),
            profileStore: InMemoryProfileStore(baseURL: baseURL, device: device())
        )
        await store.restore()
        let online = await waitFor { store.connectionState == .online }
        XCTAssertTrue(online)

        let ok = await store.renameMission(
            missionID: "mis_alpha", title: "  新的群聊名称  ", expectedRev: 5
        )
        XCTAssertTrue(ok, store.lastCommandErrorMessage ?? "")
        let command = try XCTUnwrap(renameCommand)
        XCTAssertEqual(command.action, CommandAction.renameMission)
        XCTAssertEqual(command.expectedRev, 5)
        XCTAssertEqual(command.missionID, "mis_alpha")
        XCTAssertEqual(command.title, "新的群聊名称")
        XCTAssertEqual(store.missions.first?.title, "新的群聊名称")
        XCTAssertEqual(store.missions.first?.rev, 6)
        XCTAssertEqual(store.missions.first?.updatedAt, "2026-12-25T08:20:00Z")
        XCTAssertEqual(CommandAction.renameMission, "rename_mission")

        // Blank names are rejected locally before any command is sent.
        let before = http.commandCalls.count
        let blankOK = await store.renameMission(
            missionID: "mis_alpha", title: "   ", expectedRev: 6
        )
        XCTAssertFalse(blankOK)
        XCTAssertEqual(http.commandCalls.count, before)

        continuation.finish()
        store.unpairLocal()
    }

    func testUnbindSessionClearsRoleProjectionAndRefreshesTelemetry() async throws {
        let http = FakeHTTPTransport()
        http.snapshotHandler = { Fixtures.snapshot() }
        http.messagesHandler = { _, _ in Fixtures.emptyMessageList() }
        http.eventsHandler = { after, _ in Fixtures.emptyEvents(after: after) }
        http.quotasHandler = { Fixtures.emptyQuotaList() }
        let mounted = SessionSnapshot(
            id: "ses_reviewer", missionID: "mis_alpha", slot: "reviewer",
            generation: 1, active: true, actorID: "runner:reviewer:mis_alpha",
            state: "idle", runID: nil, activeTurnID: nil, rev: 1,
            updatedAt: "2026-12-27T08:00:00Z", nativeRef: "session-alpha"
        )
        var bound: DeviceCommand?
        var unbound: DeviceCommand?
        http.commandHandler = { command in
            switch command.action {
            case CommandAction.bindSession:
                bound = command
                return CommandResponse(
                    v: "0.1", msgID: command.msgID, status: "ok",
                    result: Fixtures.jsonValue(mounted), error: nil, eventSeq: 120, replay: false
                )
            case CommandAction.unbindSession:
                unbound = command
                return CommandResponse(
                    v: "0.1", msgID: command.msgID, status: "ok",
                    result: Fixtures.jsonValue(SessionDetachedResult(
                        missionID: "mis_alpha", slot: "reviewer", detached: true, rev: 6
                    )),
                    error: nil, eventSeq: 121, replay: false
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
            http: http, ws: ws, tokenStore: InMemoryTokenStore(initial: "token-unbind"),
            profileStore: InMemoryProfileStore(baseURL: baseURL, device: device())
        )
        await store.restore()
        let online = await waitFor { store.connectionState == .online }
        XCTAssertTrue(online)

        let bindOK = await store.bindSession(
            missionID: "mis_alpha", slot: "reviewer", nativeRef: "session-alpha"
        )
        XCTAssertTrue(bindOK, store.lastCommandErrorMessage ?? "")
        XCTAssertEqual(try XCTUnwrap(bound).action, CommandAction.bindSession)
        XCTAssertTrue(store.sessions(for: "mis_alpha").contains { session in
            session.slot == "reviewer" && session.active
        })

        let unbindOK = await store.unbindSession(missionID: "mis_alpha", slot: "reviewer")
        XCTAssertTrue(unbindOK, store.lastCommandErrorMessage ?? "")
        let command = try XCTUnwrap(unbound)
        XCTAssertEqual(command.action, CommandAction.unbindSession)
        XCTAssertEqual(command.expectedRev, 5)
        XCTAssertEqual(command.missionID, "mis_alpha")
        XCTAssertEqual(command.slot, "reviewer")
        XCTAssertEqual(command.nativeRef, nil)
        XCTAssertTrue(store.sessions(for: "mis_alpha").filter { session in
            session.slot == "reviewer"
        }.isEmpty)
        XCTAssertTrue(store.sessions(for: "mis_alpha").contains { session in
            session.slot == "executor"
        })
        XCTAssertEqual(store.missions.first { mission in
            mission.id == "mis_alpha"
        }?.rev, 6)
        XCTAssertEqual(http.missionTelemetryCalls, ["mis_alpha", "mis_alpha"])

        // A session.detached event clears the local role projection even
        // before the snapshot refresh lands, and still requests that refresh.
        var state = PigeonState()
        _ = PigeonReducer.apply(snapshot: Fixtures.snapshot(), to: &state)
        PigeonReducer.apply(attachedSession: mounted, to: &state)
        let event = EventView(
            seq: 122, missionID: "mis_alpha", kind: "session.detached",
            entityRef: "mis_alpha", entityRev: 6, opID: nil,
            projection: .object([
                "mission_id": .string("mis_alpha"),
                "slot": .string("reviewer"),
                "detached": .bool(true),
                "rev": .number(6),
            ]),
            at: "2026-12-27T08:00:00Z"
        )
        let effects = PigeonReducer.apply(
            events: [event], streamID: "stream-alpha", highWater: event.seq, to: &state
        )
        XCTAssertTrue(effects.snapshotRefresh)
        XCTAssertTrue(state.sessions.filter { session in
            session.missionID == "mis_alpha" && session.slot == "reviewer" && session.active
        }.isEmpty)
        XCTAssertEqual(state.missions.first { mission in
            mission.id == "mis_alpha"
        }?.rev, 6)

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

    func testComposerRoutingEngineReadiness() {
        let ready = [
            "codex", "agy", "antigravity", "dsh", "dsf", "mcode", "m4",
            "minimax", "minimax-code", "deepseek", "deepseek-flash",
            " Codex ", "ANTIGRAVITY", "DSH", "DsF", " MCode ", "M4",
        ]
        for provider in ready {
            XCTAssertTrue(
                isExecutionEngineReady(provider),
                "expected ready engine for \(provider)"
            )
            XCTAssertTrue(ComposerRouting.isExecutionEngineReady(provider))
        }
        let unavailable: [String?] = [
            "mystery", "", "   ", "unknown", nil,
        ]
        for provider in unavailable {
            XCTAssertFalse(
                isExecutionEngineReady(provider),
                "expected unavailable engine for \(provider ?? "nil")"
            )
            XCTAssertFalse(ComposerRouting.isExecutionEngineReady(provider))
        }
        XCTAssertEqual(
            ComposerRouting.engineNotReadyCapsuleHint,
            "该角色引擎暂未接入执行器"
        )
        XCTAssertEqual(
            ComposerRouting.engineNotReadyMentionMessage,
            "该角色引擎暂未接入执行器"
        )
    }

    func testComposerRoutingResolvesMentionsAndBlocksNotReadyRoles() throws {
        let roles = [
            makeRole(slot: "orchestrator", name: "大脑", providerKind: "codex", sortOrder: 0),
            makeRole(slot: "reviewer", name: "评审", providerKind: "agy", sortOrder: 1),
            makeRole(slot: "executor", name: "执行官", providerKind: "dsf", sortOrder: 2),
            makeRole(slot: "mapper", name: "测绘", providerKind: "mcode", sortOrder: 3),
            makeRole(slot: "dshAlias", name: "DSH助手", providerKind: "dsh", sortOrder: 4),
            makeRole(slot: "m4Alias", name: "M4助手", providerKind: "m4", sortOrder: 5),
            makeRole(
                slot: "antigravitySeat", name: "引力", providerKind: "antigravity",
                sortOrder: 6
            ),
            makeRole(
                slot: "mystery", name: "未知", providerKind: "mystery-engine", sortOrder: 7
            ),
            makeRole(slot: "unbound", name: "未绑定", providerKind: nil, sortOrder: 8),
        ]

        let displayMention = try resolveSubmission(
            rawText: "  @大脑 告知进度  ",
            selectedTarget: .noteOnly,
            roles: roles
        )
        XCTAssertEqual(displayMention.target, .role(slot: "orchestrator"))
        XCTAssertEqual(displayMention.text, "告知进度")

        let slotMention = try resolveSubmission(
            rawText: "@orchestrator:检查仓库",
            selectedTarget: .noteOnly,
            roles: roles
        )
        XCTAssertEqual(slotMention.target, .role(slot: "orchestrator"))
        XCTAssertEqual(slotMention.text, "检查仓库")

        let chineseColonMention = try resolveSubmission(
            rawText: "@评审：\n看一下",
            selectedTarget: .noteOnly,
            roles: roles
        )
        XCTAssertEqual(chineseColonMention.target, .role(slot: "reviewer"))
        XCTAssertEqual(chineseColonMention.text, "看一下")

        let newlineMention = try resolveSubmission(
            rawText: "@reviewer\n看一下",
            selectedTarget: .noteOnly,
            roles: roles
        )
        XCTAssertEqual(newlineMention.target, .role(slot: "reviewer"))
        XCTAssertEqual(newlineMention.text, "看一下")

        let plainNote = try resolveSubmission(
            rawText: " 普通备忘 ",
            selectedTarget: .noteOnly,
            roles: roles
        )
        XCTAssertEqual(plainNote.target, .noteOnly)
        XCTAssertEqual(plainNote.text, "普通备忘")

        let selectedRole = try resolveSubmission(
            rawText: "普通任务",
            selectedTarget: .role(slot: "reviewer"),
            roles: roles
        )
        XCTAssertEqual(selectedRole.target, .role(slot: "reviewer"))
        XCTAssertEqual(selectedRole.text, "普通任务")

        let unmatchedMention = try resolveSubmission(
            rawText: "@不存在 你好",
            selectedTarget: .role(slot: "reviewer"),
            roles: roles
        )
        XCTAssertEqual(unmatchedMention.target, .role(slot: "reviewer"))
        XCTAssertEqual(unmatchedMention.text, "@不存在 你好")

        let nonBoundaryMention = try resolveSubmission(
            rawText: "@大脑洞 你好",
            selectedTarget: .noteOnly,
            roles: roles
        )
        XCTAssertEqual(nonBoundaryMention.target, .noteOnly)
        XCTAssertEqual(nonBoundaryMention.text, "@大脑洞 你好")

        let readyFamilyMentions: [(raw: String, slot: String, text: String)] = [
            ("@执行官 启动", "executor", "启动"),
            ("@executor:启动", "executor", "启动"),
            ("@测绘\n跑一下", "mapper", "跑一下"),
            ("@mapper 规划", "mapper", "规划"),
            ("@DSH助手 看看", "dshAlias", "看看"),
            ("@m4Alias 检查", "m4Alias", "检查"),
            ("@引力 调研", "antigravitySeat", "调研"),
        ]
        for readyMention in readyFamilyMentions {
            let submission = try resolveSubmission(
                rawText: readyMention.raw,
                selectedTarget: .noteOnly,
                roles: roles
            )
            XCTAssertEqual(
                submission.target, .role(slot: readyMention.slot),
                "unexpected target for \(readyMention.raw)"
            )
            XCTAssertEqual(submission.text, readyMention.text)
        }

        for raw in ["@大脑", "@大脑：   ", "@reviewer\n"] {
            XCTAssertThrowsError(
                try resolveSubmission(
                    rawText: raw,
                    selectedTarget: .noteOnly,
                    roles: roles
                )
            ) { error in
                XCTAssertEqual(error as? ComposerRoutingError, .emptyText)
                XCTAssertFalse(error.localizedDescription.isEmpty)
            }
        }

        XCTAssertThrowsError(
            try resolveSubmission(rawText: "   ", selectedTarget: .noteOnly, roles: roles)
        ) { error in
            XCTAssertEqual(error as? ComposerRoutingError, .emptyText)
        }

        for raw in ["@未知 启动", "@mystery:启动", "@未绑定\n跑一下", "@unbound：启动"] {
            XCTAssertThrowsError(
                try resolveSubmission(
                    rawText: raw,
                    selectedTarget: .role(slot: "reviewer"),
                    roles: roles
                )
            ) { error in
                XCTAssertEqual(error as? ComposerRoutingError, .engineNotReady)
                XCTAssertEqual(
                    error.localizedDescription,
                    "该角色引擎暂未接入执行器"
                )
            }
        }

        XCTAssertEqual(
            ComposerRouting.shortSessionReference("session-337174d0"),
            "337174d0"
        )
        XCTAssertEqual(ComposerRouting.shortSessionReference("  "), "")
    }

    func testComposerDefaultTargetPrefersBoundReadySeatBySortOrder() {
        let roles = [
            makeRole(slot: "executor", name: "执行官", providerKind: "dsf", sortOrder: 0),
            makeRole(
                slot: "orchestrator", name: "大脑", providerKind: "codex", sortOrder: 2
            ),
            makeRole(
                slot: "reviewer", name: "评审", providerKind: "antigravity", sortOrder: 1
            ),
            makeRole(slot: "mapper", name: "测绘", providerKind: "mcode", sortOrder: 3),
            makeRole(
                slot: "unknownSeat", name: "未知", providerKind: "mystery-engine",
                sortOrder: -2
            ),
            makeRole(
                slot: "disabled", name: "停用", providerKind: "codex",
                sortOrder: -1, enabled: false
            ),
        ]
        let sessions = [
            makeSession(slot: "orchestrator", nativeRef: "session-orch"),
            makeSession(slot: "reviewer", nativeRef: "session-rev"),
            makeSession(slot: "executor", nativeRef: "session-exec"),
            makeSession(slot: "mapper", nativeRef: "session-map"),
            makeSession(slot: "unknownSeat", nativeRef: "session-unknown"),
            makeSession(slot: "disabled", nativeRef: "session-disabled"),
        ]

        XCTAssertEqual(
            defaultTarget(
                for: "mis_alpha", sessions: sessions, roles: roles,
                workspaceBinding: binding()
            ),
            .role(slot: "executor")
        )
        XCTAssertEqual(
            ComposerRouting.defaultTarget(
                for: "mis_alpha", sessions: sessions, roles: roles,
                workspaceBinding: binding()
            ),
            .role(slot: "executor")
        )
        XCTAssertEqual(
            defaultTarget(
                for: "mis_alpha", sessions: sessions, roles: roles,
                workspaceBinding: nil
            ),
            .noteOnly
        )
        XCTAssertEqual(
            defaultTarget(
                for: "mis_alpha",
                sessions: [
                    makeSession(slot: "reviewer", nativeRef: nil),
                    makeSession(slot: "orchestrator", nativeRef: "   "),
                ],
                roles: roles,
                workspaceBinding: binding()
            ),
            .noteOnly
        )
        XCTAssertEqual(
            defaultTarget(
                for: "mis_alpha",
                sessions: [makeSession(slot: "reviewer", active: false, nativeRef: "session-rev")],
                roles: roles,
                workspaceBinding: binding()
            ),
            .noteOnly
        )
        XCTAssertEqual(
            defaultTarget(
                for: "mis_alpha",
                sessions: [
                    makeSession(
                        slot: "reviewer", missionID: "mis_other",
                        nativeRef: "session-rev"
                    ),
                ],
                roles: roles,
                workspaceBinding: binding()
            ),
            .noteOnly
        )
        XCTAssertEqual(
            defaultTarget(
                for: "mis_alpha",
                sessions: [
                    makeSession(slot: "disabled", nativeRef: "session-disabled"),
                    makeSession(slot: "unknownSeat", nativeRef: "session-unknown"),
                ],
                roles: roles,
                workspaceBinding: binding()
            ),
            .noteOnly
        )
        XCTAssertEqual(
            defaultTarget(
                for: "mis_alpha",
                sessions: [
                    makeSession(slot: "mapper", nativeRef: "session-map"),
                    makeSession(
                        slot: "executor", active: false, nativeRef: "session-exec"
                    ),
                ],
                roles: roles,
                workspaceBinding: binding()
            ),
            .role(slot: "mapper")
        )
        XCTAssertEqual(
            defaultTarget(
                for: "mis_alpha",
                sessions: [
                    makeSession(slot: "disabled", nativeRef: "session-disabled"),
                    makeSession(slot: "executor", nativeRef: "session-exec"),
                ],
                roles: roles,
                workspaceBinding: binding()
            ),
            .role(slot: "executor")
        )
    }

    func testReportDoneFailureOutcomeDoesNotGainCompletedPrefix() {
        let failure = "执行失败：AGY 参数错误"
        let failedMessage = reportDoneMessage(outcome: failure)
        XCTAssertEqual(MessagePresentation.fallbackText(for: failedMessage), failure)
        XCTAssertFalse(MessagePresentation.fallbackText(for: failedMessage).hasPrefix("已完成："))

        XCTAssertEqual(
            MessagePresentation.fallbackText(for: reportDoneMessage(outcome: "执行失败")),
            "执行失败"
        )
        XCTAssertEqual(
            MessagePresentation.fallbackText(for: reportDoneMessage(outcome: "全量测试通过")),
            "已完成：全量测试通过"
        )
    }

    func testOwnDeviceDispatchUsesHumanAuthor() {
        let roles = [makeRole(slot: "reviewer", name: "评审", providerKind: "codex")]
        let own = HumanPresentation.authorDisplay(
            for: dispatchMessage(authorID: "device:dev_8d522e"),
            sessions: [],
            roles: roles
        )
        XCTAssertEqual(own.name, "我")
        XCTAssertNil(own.slot)
        XCTAssertTrue(own.isHuman)

        let role = HumanPresentation.authorDisplay(
            for: dispatchMessage(authorID: "reviewer"),
            sessions: [],
            roles: roles
        )
        XCTAssertEqual(role.name, "评审")
        XCTAssertEqual(role.slot, "reviewer")
        XCTAssertFalse(role.isHuman)
    }

    func testDefaultDispatchObjectiveRefsAreOmittedFromMessageSummary() {
        for ref in ["objective:dispatch", "objective:handoff-dispatch"] {
            let message = dispatchMessage(objectiveRef: ref)
            XCTAssertEqual(MessagePresentation.fallbackText(for: message), "派发给 reviewer")
            XCTAssertFalse(MessagePresentation.fallbackText(for: message).contains("objective:"))
            XCTAssertNil(MessagePresentation.dispatchObjectiveLabel(ref))
        }

        let custom = dispatchMessage(objectiveRef: "objective:review")
        XCTAssertEqual(
            MessagePresentation.fallbackText(for: custom),
            "派发给 reviewer · objective:review"
        )
        XCTAssertEqual(
            MessagePresentation.dispatchObjectiveLabel(" objective:review "),
            "objective:review"
        )
        XCTAssertNil(MessagePresentation.dispatchObjectiveLabel("   "))
    }

    func testFailedReportDoneShowsFailureBadgeInsteadOfCompleted() {
        let failed = reportDoneMessage(outcome: "执行失败：AGY 参数错误")
        XCTAssertTrue(MessagePresentation.isFailedReportDone(failed))
        XCTAssertEqual(MessagePresentation.statusBadgeLabel(for: failed), "失败")

        let completed = reportDoneMessage(outcome: "全量测试通过")
        XCTAssertFalse(MessagePresentation.isFailedReportDone(completed))
        XCTAssertEqual(MessagePresentation.statusBadgeLabel(for: completed), "完成")

        let mentioned = reportDoneMessage(outcome: "未执行失败处理路径")
        XCTAssertFalse(MessagePresentation.isFailedReportDone(mentioned))
        XCTAssertEqual(MessagePresentation.statusBadgeLabel(for: mentioned), "完成")

        let progress = MessageView(
            id: "msg_progress_badge", missionID: "mis_alpha", runID: "run_1",
            sessionID: nil, turnID: nil, authorID: "executor",
            kind: PigeonMessageKind.reportProgress,
            body: .object([
                "kind": .string("progress"),
                "phase": .string("执行"),
                "text": .string("执行失败前的检查"),
            ]),
            entityRef: nil, replyTo: nil, opID: nil,
            createdAt: "2026-12-27T08:00:08Z"
        )
        XCTAssertFalse(MessagePresentation.isFailedReportDone(progress))
        XCTAssertEqual(MessagePresentation.statusBadgeLabel(for: progress), "进度")
    }

    func testDispatchDisplayDetailsRemainAvailableForMessageStream() {
        let message = MessageView(
            id: "msg_dispatch_details", missionID: "mis_alpha", runID: "run_1",
            sessionID: nil, turnID: nil, authorID: "device:mac",
            kind: PigeonMessageKind.commandDispatch,
            body: .object([
                "run_id": .string("run_1"),
                "operation_id": .string("op_1"),
                "slot": .string("reviewer"),
                "objective_ref": .string("objective:dispatch"),
                "provider_kind": .string("codex"),
                "permission_tier": .string("elevated_once"),
                "prompt": .string("检查仓库"),
                "native_session_id": .string("session-alpha"),
            ]),
            entityRef: nil, replyTo: nil, opID: nil,
            createdAt: "2026-12-27T08:00:07Z"
        )
        let details = message.dispatchDisplayDetails
        XCTAssertEqual(details?.providerKind, "codex")
        XCTAssertEqual(details?.permissionTier, "elevated_once")
        XCTAssertEqual(details?.prompt, "检查仓库")
        XCTAssertEqual(details?.nativeSessionID, "session-alpha")
        XCTAssertNil(reportDoneMessage(outcome: "ok").dispatchDisplayDetails)
    }

    func testHandoffGateSnapshotDecodesOptionalFieldsAndLegacyProposalRef() throws {
        let modernJSON = """
        {
          "gate_id": "gate_h_modern",
          "mission_id": "mis_alpha",
          "kind": "handoff",
          "state": "pending_human",
          "rev": 1,
          "blocked": true,
          "subject": "subject-modern",
          "question": "批准提案？",
          "reason": "完整提示词正文",
          "reply_text": "",
          "selected_option": "",
          "target_slot": "executor",
          "target_provider": "dsf",
          "session_mode": "resume",
          "permission_tier": "workspace",
          "task_summary": "施工单摘要",
          "prompt_preview": "完整提示词正文",
          "source_slot": "orchestrator",
          "native_ref": "existing-123"
        }
        """
        let modern = try JSONDecoder().decode(
            GateSnapshot.self, from: Data(modernJSON.utf8)
        )
        XCTAssertEqual(modern.kind, "handoff")
        XCTAssertEqual(modern.targetSlot, "executor")
        XCTAssertEqual(modern.targetProvider, "dsf")
        XCTAssertEqual(modern.sessionMode, "resume")
        XCTAssertEqual(modern.permissionTier, "workspace")
        XCTAssertEqual(modern.taskSummary, "施工单摘要")
        XCTAssertEqual(modern.promptPreview, "完整提示词正文")
        XCTAssertEqual(modern.sourceSlot, "orchestrator")
        XCTAssertEqual(modern.nativeRef, "existing-123")

        let roles = [
            RoleProfile(slot: "executor", displayName: "执行官", providerKind: "dsf"),
            RoleProfile(slot: "reviewer", displayName: "评审", providerKind: "codex"),
        ]
        XCTAssertEqual(
            HandoffDispatchPresentation.targetSlot(for: modern), "executor"
        )
        XCTAssertEqual(
            HandoffDispatchPresentation.targetLabel(
                slot: "executor", provider: "dsf", roles: roles
            ),
            "执行官 · DSF"
        )
        XCTAssertEqual(
            HandoffDispatchPresentation.sessionModeLabel(
                HandoffDispatchPresentation.sessionMode(for: modern)
            ),
            "续接当前会话"
        )
        XCTAssertEqual(
            HandoffDispatchPresentation.permissionLabel(
                HandoffDispatchPresentation.permissionTier(for: modern)
            ),
            "工作区读写"
        )
        XCTAssertEqual(
            HandoffDispatchPresentation.taskSummary(for: modern),
            "施工单摘要"
        )
        XCTAssertEqual(
            HandoffDispatchPresentation.fullPrompt(for: modern),
            "完整提示词正文"
        )
        XCTAssertEqual(HandoffDispatchPresentation.sessionModeLabel("new"), "新开干净会话")
        XCTAssertEqual(HandoffDispatchPresentation.permissionLabel("readonly"), "只读")
        XCTAssertEqual(
            HandoffDispatchPresentation.permissionLabel("elevated_once"), "单次提权"
        )
        XCTAssertTrue(HandoffDispatchPresentation.permissionIsElevated("elevated_once"))
        XCTAssertFalse(HandoffDispatchPresentation.permissionIsElevated("readonly"))

        // Older servers only send question/reason/proposal_ref. The new
        // client must decode them and recover the structured display values
        // from the proposal reference without failing the JSON decode.
        let legacyJSON = """
        {
          "gate_id": "gate_h_legacy",
          "mission_id": "mis_alpha",
          "kind": "handoff",
          "state": "pending_human",
          "rev": 1,
          "blocked": true,
          "subject": "subject-legacy",
          "question": "旧提案标题",
          "reason": "旧完整提示词",
          "proposal_ref": "handoff_dispatch|target_slot=reviewer|target_provider=codex|session_mode=new|permission_tier=readonly|source_slot=orchestrator|native_ref=new",
          "reply_text": "",
          "selected_option": ""
        }
        """
        let legacy = try JSONDecoder().decode(
            GateSnapshot.self, from: Data(legacyJSON.utf8)
        )
        XCTAssertNil(legacy.targetSlot)
        XCTAssertNil(legacy.promptPreview)
        XCTAssertEqual(HandoffDispatchPresentation.targetSlot(for: legacy), "reviewer")
        XCTAssertEqual(HandoffDispatchPresentation.targetProvider(for: legacy), "codex")
        XCTAssertEqual(HandoffDispatchPresentation.sessionMode(for: legacy), "new")
        XCTAssertEqual(HandoffDispatchPresentation.permissionTier(for: legacy), "readonly")
        XCTAssertEqual(
            HandoffDispatchPresentation.sourceSlot(for: legacy), "orchestrator"
        )
        XCTAssertEqual(
            HandoffDispatchPresentation.sessionModeLabel(
                HandoffDispatchPresentation.sessionMode(for: legacy)
            ),
            "新开干净会话"
        )
        XCTAssertEqual(
            HandoffDispatchPresentation.permissionLabel(
                HandoffDispatchPresentation.permissionTier(for: legacy)
            ),
            "只读"
        )
        XCTAssertEqual(HandoffDispatchPresentation.taskSummary(for: legacy), "旧提案标题")
        XCTAssertEqual(
            HandoffDispatchPresentation.fullPrompt(for: legacy), "旧完整提示词"
        )
        XCTAssertEqual(
            HandoffDispatchPresentation.targetLabel(
                slot: "reviewer", provider: "codex", roles: roles
            ),
            "评审 · Codex"
        )
    }

    func testHandoffQuickForwardFiltersSeatsAndExtractsReplyBody() {
        let roles = [
            makeRole(slot: "reviewer", name: "评审", providerKind: "unknown", sortOrder: 0),
            makeRole(
                slot: "disabled", name: "停用", providerKind: "codex",
                sortOrder: 1, enabled: false
            ),
            makeRole(slot: "orchestrator", name: "大脑", providerKind: "codex", sortOrder: 1),
            makeRole(slot: "executor", name: "执行官", providerKind: "dsf", sortOrder: 2),
            makeRole(slot: "mapper", name: "测绘", providerKind: "mcode", sortOrder: 3),
        ]
        XCTAssertEqual(
            HandoffQuickForward.eligibleRoles(roles).map(\.slot),
            ["orchestrator", "executor", "mapper"]
        )

        let done = reportDoneMessage(outcome: "  \n 最终结论 \n ")
        XCTAssertEqual(HandoffQuickForward.bodyText(for: done), "最终结论")
        let progress = MessageView(
            id: "msg_progress_forward", missionID: "mis_alpha", runID: "run_1",
            sessionID: nil, turnID: nil, authorID: "executor",
            kind: PigeonMessageKind.reportProgress,
            body: .object([
                "kind": .string("progress"),
                "phase": .string("执行"),
                "text": .string(" 正在复核 "),
            ]),
            entityRef: nil, replyTo: nil, opID: nil,
            createdAt: "2026-12-27T08:00:08Z"
        )
        XCTAssertEqual(HandoffQuickForward.bodyText(for: progress), "正在复核")

        let human = MessageView(
            id: "msg_human_forward", missionID: "mis_alpha", runID: nil,
            sessionID: nil, turnID: nil, authorID: "device:mac",
            kind: PigeonMessageKind.chatHuman,
            body: .object(["text": .string("你好")]),
            entityRef: nil, replyTo: nil, opID: nil,
            createdAt: "2026-12-27T08:00:09Z"
        )
        XCTAssertNil(HandoffQuickForward.bodyText(for: human))
        let gateCard = MessageView(
            id: "msg_gate_forward", missionID: "mis_alpha", runID: nil,
            sessionID: nil, turnID: nil, authorID: "hub:handoff",
            kind: PigeonMessageKind.gateCard,
            body: .object(["gate_id": .string("gate_h")]),
            entityRef: "gate_h", replyTo: nil, opID: nil,
            createdAt: "2026-12-27T08:00:10Z"
        )
        XCTAssertNil(HandoffQuickForward.bodyText(for: gateCard))
        XCTAssertNil(HandoffQuickForward.bodyText(for: reportDoneMessage(outcome: "   ")))
    }

    func testCodeBlockForwardTargetsIncludeAllReadyExecutionRoles() {
        let roles = [
            makeRole(
                slot: "orchestrator", name: "大脑", providerKind: "codex",
                sortOrder: 0
            ),
            makeRole(
                slot: "executor", name: "执行官", providerKind: "dsf",
                sortOrder: 1
            ),
            makeRole(
                slot: "reviewer", name: "评审", providerKind: "codex",
                sortOrder: 2
            ),
            makeRole(
                slot: "mapper", name: "测绘", providerKind: "mcode",
                sortOrder: 3
            ),
            makeRole(
                slot: "disabled", name: "停用", providerKind: "codex",
                sortOrder: 4, enabled: false
            ),
        ]
        XCTAssertEqual(
            HandoffQuickForward.eligibleRoles(roles).map(\.slot),
            ["orchestrator", "executor", "reviewer", "mapper"]
        )
    }

    func testArtifactPreviewOffersMarkdownRenderingForMarkdownOrFences() {
        XCTAssertTrue(
            ArtifactPreviewPresentation.supportsMarkdownRendering(
                mediaType: "text/markdown; charset=utf-8",
                content: "# 标题\n正文"
            )
        )
        XCTAssertTrue(
            ArtifactPreviewPresentation.supportsMarkdownRendering(
                mediaType: "text/plain",
                content: "外层说明\n```markdown\n@执行官\n施工\n```"
            )
        )
        XCTAssertTrue(
            ArtifactPreviewPresentation.supportsMarkdownRendering(
                mediaType: "application/octet-stream",
                content: "> - 列表\n>   ```markdown\n>   @评审\n>   ```"
            )
        )
        XCTAssertFalse(
            ArtifactPreviewPresentation.supportsMarkdownRendering(
                mediaType: "text/plain",
                content: "只有普通文本，没有围栏代码。"
            )
        )
    }

    func testDiscoveredProjectModelsProviderLabelsAndRoleAuthorResolution() throws {
        let json = """
        {
          "v": "0.1",
          "generated_at": "2026-12-29T10:00:00Z",
          "projects": [
            {
              "display_name": "Alpha",
              "suggested_workspace_key": "Alpha",
              "primary_path": "fixtures/alpha",
              "providers": ["mcode", "agy", "codex", "dsh"],
              "session_count": 17,
              "last_active_at": "2026-12-29T10:00:00Z",
              "provider_hints": {"agy": "project-alpha"},
              "already_bound": true,
              "bound_workspace_key": "repo:alpha"
            }
          ]
        }
        """
        let list = try JSONDecoder().decode(
            DiscoveredProjectList.self, from: Data(json.utf8)
        )
        XCTAssertEqual(list.v, "0.1")
        XCTAssertEqual(list.generatedAt, "2026-12-29T10:00:00Z")
        let project = try XCTUnwrap(list.projects.first)
        XCTAssertEqual(project.id, "fixtures/alpha")
        XCTAssertEqual(project.displayName, "Alpha")
        XCTAssertEqual(project.suggestedWorkspaceKey, "Alpha")
        XCTAssertEqual(project.sessionCount, 17)
        XCTAssertEqual(project.lastActiveAt, "2026-12-29T10:00:00Z")
        XCTAssertEqual(project.providerHints, ["agy": "project-alpha"])
        XCTAssertTrue(project.alreadyBound)
        XCTAssertEqual(project.boundWorkspaceKey, "repo:alpha")
        XCTAssertEqual(
            project.providerLabels,
            ["MiniMax", "Antigravity", "Codex", "DSF"]
        )
        XCTAssertEqual(
            DiscoveredProject.providerLabel("unknown-provider"),
            "unknown-provider"
        )
        let roundTrip = try JSONDecoder().decode(
            DiscoveredProjectList.self, from: JSONEncoder().encode(list)
        )
        XCTAssertEqual(roundTrip, list)

        let minimal = try JSONDecoder().decode(
            DiscoveredProject.self,
            from: Data("{\"display_name\":\"Legacy\"}".utf8)
        )
        XCTAssertEqual(minimal.displayName, "Legacy")
        XCTAssertTrue(minimal.providers.isEmpty)
        XCTAssertTrue(minimal.providerHints.isEmpty)
        XCTAssertFalse(minimal.alreadyBound)
        XCTAssertNil(minimal.lastActiveAt)
        XCTAssertNil(minimal.boundWorkspaceKey)

        let role = makeRole(
            slot: "executor", name: "执行官", providerKind: "dsf", sortOrder: 2
        )
        let report = MessageView(
            id: "msg_admin_report", missionID: "mis_alpha", runID: nil,
            sessionID: nil, turnID: nil, authorID: "executor",
            kind: PigeonMessageKind.reportDone,
            body: .object([
                "kind": .string("done"),
                "outcome": .string("完成"),
                "artifact_ids": .array([]),
            ]),
            entityRef: nil, replyTo: nil, opID: nil,
            createdAt: "2026-12-29T10:00:01Z"
        )
        let display = HumanPresentation.authorDisplay(
            for: report, sessions: [], roles: [role]
        )
        XCTAssertEqual(display.name, "执行官")
        XCTAssertEqual(display.slot, "executor")
        XCTAssertFalse(display.isHuman)
    }

    func testSyncExternalSessionsRefreshesMessagesAndTelemetry() async throws {
        let http = SyncExternalHTTPTransport()
        http.inner.snapshotHandler = { Fixtures.snapshot() }
        http.inner.eventsHandler = { after, _ in Fixtures.emptyEvents(after: after) }
        http.inner.quotasHandler = { Fixtures.emptyQuotaList() }
        var replyVisible = false
        http.inner.messagesHandler = { missionID, _ in
            if replyVisible {
                return Fixtures.decode(MessageList.self, """
                {"v":"0.1","stream_id":"stream-alpha","mission_id":"\(missionID)",
                 "limit":100,"high_water":43,"has_more":false,
                 "messages":[{"id":"msg_sync","mission_id":"\(missionID)",
                   "author_id":"reviewer","kind":"report.done",
                   "body":{"kind":"done","outcome":"最新同步回复","artifact_ids":[]},
                   "created_at":"2026-12-29T10:00:00Z"}]}
                """)
            }
            return Fixtures.emptyMessageList(missionID: missionID)
        }
        http.inner.missionTelemetryHandler = { missionID in
            MissionTelemetryList(
                v: "0.1", missionID: missionID, generatedAt: "2026-12-29T10:00:00Z",
                telemetry: [SessionTelemetry(
                    slot: "executor", provider: "codex", status: "ok",
                    nativeRef: "session-sync", inputTokens: 77, source: "fixture"
                )]
            )
        }
        http.syncHandler = { missionID in
            replyVisible = true
            return 1
        }

        let ws = FakeWSStreaming()
        let (stream, continuation) = AsyncThrowingStream<PigeonWSFrame, Error>.makeStream()
        continuation.yield(helloFrame())
        ws.queued = [stream]
        let store = PigeonStore(
            http: http, ws: ws,
            tokenStore: InMemoryTokenStore(initial: "token-sync-external"),
            profileStore: InMemoryProfileStore(baseURL: baseURL, device: device())
        )
        await store.restore()
        let online = await waitFor { store.connectionState == .online }
        XCTAssertTrue(online)

        let synced = await store.syncExternalSessions(missionID: "  mis_alpha  ")
        XCTAssertEqual(synced, 1)
        XCTAssertEqual(http.syncCalls, ["mis_alpha"])
        XCTAssertTrue(http.inner.missionTelemetryCalls.contains("mis_alpha"))
        XCTAssertTrue(store.messages(for: "mis_alpha").contains { message in message.id == "msg_sync" })
        let telemetry = try XCTUnwrap(store.missionTelemetry(missionID: "mis_alpha", slot: "executor"))
        XCTAssertEqual(telemetry.inputTokens, 77)
        XCTAssertFalse(store.isSyncingExternalSessions)

        // Offline clients never send the sync request and return nil.
        store.unpairLocal()
        let offline = await store.syncExternalSessions(missionID: "mis_alpha")
        XCTAssertNil(offline)
        XCTAssertEqual(http.syncCalls, ["mis_alpha"])

        continuation.finish()
    }

    func testStoreLoadsDiscoveredProjectsCachesAndRefreshes() async throws {
        let http = DiscoveredHTTPTransport()
        http.inner.snapshotHandler = { Fixtures.snapshot() }
        http.inner.messagesHandler = { _, _ in Fixtures.emptyMessageList() }
        http.inner.eventsHandler = { after, _ in Fixtures.emptyEvents(after: after) }
        http.inner.quotasHandler = { Fixtures.emptyQuotaList() }

        let first = DiscoveredProject(
            displayName: "Alpha",
            suggestedWorkspaceKey: "Alpha",
            primaryPath: "fixtures/alpha",
            providers: ["codex"],
            sessionCount: 1,
            providerHints: ["agy": "project-alpha"]
        )
        let second = DiscoveredProject(
            displayName: "Alpha",
            suggestedWorkspaceKey: "Alpha",
            primaryPath: "fixtures/alpha",
            providers: ["codex", "dsh"],
            sessionCount: 3,
            providerHints: ["agy": "project-alpha"],
            alreadyBound: true,
            boundWorkspaceKey: "repo:alpha"
        )
        var version = 1
        http.discoveredHandler = {
            if version == 1 {
                return DiscoveredProjectList(
                    generatedAt: "2026-12-29T10:00:00Z", projects: [first]
                )
            }
            return DiscoveredProjectList(
                generatedAt: "2026-12-29T10:05:00Z", projects: [second]
            )
        }

        let ws = FakeWSStreaming()
        let (stream, continuation) = AsyncThrowingStream<PigeonWSFrame, Error>.makeStream()
        continuation.yield(helloFrame())
        ws.queued = [stream]
        let store = PigeonStore(
            http: http, ws: ws,
            tokenStore: InMemoryTokenStore(initial: "token-discovery"),
            profileStore: InMemoryProfileStore(baseURL: baseURL, device: device())
        )
        await store.restore()
        let online = await waitFor { store.connectionState == .online }
        XCTAssertTrue(online)
        let autoLoaded = await waitFor { store.discoveredProjects == [first] }
        XCTAssertTrue(autoLoaded)
        let callsAfterAuto = http.discoveredCalls
        XCTAssertGreaterThanOrEqual(callsAfterAuto, 1)
        XCTAssertNil(store.discoveredProjectsError)

        await store.loadDiscoveredProjects()
        XCTAssertEqual(http.discoveredCalls, callsAfterAuto)
        XCTAssertEqual(store.discoveredProjects, [first])

        version = 2
        http.discoveredHandler = {
            try await Task.sleep(nanoseconds: 80_000_000)
            return DiscoveredProjectList(
                generatedAt: "2026-12-29T10:05:00Z", projects: [second]
            )
        }
        let reload = Task { await store.loadDiscoveredProjects(force: true) }
        let sawLoading = await waitFor { store.discoveredProjectsLoading }
        XCTAssertTrue(sawLoading)
        await reload.value
        XCTAssertEqual(http.discoveredCalls, callsAfterAuto + 1)
        XCTAssertEqual(store.discoveredProjects, [second])
        XCTAssertFalse(store.discoveredProjectsLoading)
        XCTAssertNil(store.discoveredProjectsError)

        continuation.finish()
        store.unpairLocal()
        XCTAssertTrue(store.discoveredProjects.isEmpty)
        XCTAssertNil(store.discoveredProjectsError)
    }

    func testNotificationNavigationTargetSurvivesSnapshotLoadUntilConsumed() async {
        let http = FakeHTTPTransport()
        http.snapshotHandler = {
            try? await Task.sleep(nanoseconds: 200_000_000)
            return Fixtures.snapshot()
        }
        http.messagesHandler = { _, _ in Fixtures.emptyMessageList() }
        http.eventsHandler = { after, _ in Fixtures.emptyEvents(after: after) }
        http.quotasHandler = { Fixtures.emptyQuotaList() }
        let ws = FakeWSStreaming()
        ws.queued = [FakeWSStreaming.stream(frames: [helloFrame()])]
        let store = PigeonStore(
            http: http, ws: ws,
            tokenStore: InMemoryTokenStore(initial: "token-notification-route"),
            profileStore: InMemoryProfileStore(baseURL: baseURL, device: device())
        )

        // A cold-start tap arrives before any snapshot or mission list exists.
        store.openMissionFromNotification(missionID: "  mis_alpha\n")
        XCTAssertEqual(store.pendingNavigationMissionID, "mis_alpha")

        await store.restore()
        XCTAssertNil(store.state.control)
        XCTAssertEqual(store.pendingNavigationMissionID, "mis_alpha")

        // Foreground catch-up while the snapshot is still loading must not
        // consume the target or clear it.
        await store.resumeFromForeground()
        XCTAssertEqual(store.pendingNavigationMissionID, "mis_alpha")
        XCTAssertNil(store.state.control)

        let snapshotLoaded = await waitFor { store.state.control != nil }
        XCTAssertTrue(snapshotLoaded)
        XCTAssertEqual(store.pendingNavigationMissionID, "mis_alpha")
        XCTAssertTrue(store.missions.contains { mission in mission.id == "mis_alpha" })

        // The route is consumed only after the snapshot contains the target.
        store.consumePendingNavigationMissionID()
        XCTAssertNil(store.pendingNavigationMissionID)

        store.openMissionFromNotification(missionID: "   ")
        XCTAssertNil(store.pendingNavigationMissionID)
    }

    func testSessionHistoryModelsDecodeWireShapeAndDefaults() throws {
        let json = """
        {"v":"0.1","mission_id":"mis_alpha","slot":"executor","provider":"agy",
         "native_ref":"native-ref-1","title":"合成会话",
         "generated_at":"2026-12-29T10:00:00Z","has_more":true,
         "total_items":3,"note":"仅显示最近记录",
         "items":[
           {"id":"item_1","role":"user","content":"第一问",
            "created_at":"2026-12-29T10:00:01Z","turn_index":4},
           {"id":"item_2","role":"assistant","content":"**第一答**",
            "created_at":"2026-12-29T10:00:02Z","truncated":true,"turn_index":5}
         ]}
        """
        let list = Fixtures.decode(SessionHistoryList.self, json)
        XCTAssertEqual(list.missionID, "mis_alpha")
        XCTAssertEqual(list.slot, "executor")
        XCTAssertEqual(list.provider, "agy")
        XCTAssertEqual(list.nativeRef, "native-ref-1")
        XCTAssertEqual(list.title, "合成会话")
        XCTAssertEqual(list.note, "仅显示最近记录")
        XCTAssertTrue(list.hasMore)
        XCTAssertEqual(list.totalItems, 3)
        XCTAssertEqual(list.items.count, 2)
        XCTAssertTrue(list.items[0].isUser)
        XCTAssertEqual(list.items[0].turnIndex, 4)
        XCTAssertEqual(list.items[0].createdAt, "2026-12-29T10:00:01Z")
        XCTAssertFalse(list.items[0].truncated)
        XCTAssertEqual(list.items[1].role, "assistant")
        XCTAssertFalse(list.items[1].isUser)
        XCTAssertTrue(list.items[1].truncated)
        XCTAssertEqual(list.items[1].turnIndex, 5)

        let roundTrip = try JSONDecoder().decode(
            SessionHistoryList.self, from: JSONEncoder().encode(list)
        )
        XCTAssertEqual(roundTrip, list)

        let minimal = Fixtures.decode(SessionHistoryList.self, "{}")
        XCTAssertEqual(minimal.v, "0.1")
        XCTAssertTrue(minimal.items.isEmpty)
        XCTAssertFalse(minimal.hasMore)
        XCTAssertNil(minimal.title)
        XCTAssertNil(minimal.note)
        let minimalItem = Fixtures.decode(
            SessionHistoryItem.self, "{\"id\":\"legacy\",\"content\":\"旧记录\"}"
        )
        XCTAssertEqual(minimalItem.id, "legacy")
        XCTAssertEqual(minimalItem.role, "user")
        XCTAssertFalse(minimalItem.truncated)
        XCTAssertEqual(minimalItem.turnIndex, 0)
    }

    func testStoreLoadsSessionHistoryValidatesEnvelopeAndBoundsLimit() async throws {
        let http = HistoryHTTPTransport()
        http.inner.snapshotHandler = { Fixtures.snapshot() }
        http.inner.eventsHandler = { after, _ in Fixtures.emptyEvents(after: after) }
        http.inner.quotasHandler = { Fixtures.emptyQuotaList() }
        http.inner.messagesHandler = { _, _ in Fixtures.emptyMessageList() }
        let expected = SessionHistoryList(
            v: "0.1", missionID: "mis_alpha", slot: "orchestrator",
            provider: "agy", nativeRef: "native-ref-1",
            generatedAt: "2026-12-29T10:00:00Z", hasMore: true, totalItems: 3,
            items: [
                SessionHistoryItem(
                    id: "h1", role: "user", content: "第一问",
                    createdAt: "2026-12-29T10:00:01Z", turnIndex: 0
                ),
                SessionHistoryItem(
                    id: "h2", role: "assistant", content: "**第一答**",
                    createdAt: "2026-12-29T10:00:02Z", turnIndex: 1
                ),
            ]
        )
        http.historyHandler = { _, _, _ in expected }

        let ws = FakeWSStreaming()
        let (stream, continuation) = AsyncThrowingStream<PigeonWSFrame, Error>.makeStream()
        continuation.yield(helloFrame())
        ws.queued = [stream]
        let store = PigeonStore(
            http: http, ws: ws,
            tokenStore: InMemoryTokenStore(initial: "token-session-history"),
            profileStore: InMemoryProfileStore(baseURL: baseURL, device: device())
        )
        await store.restore()
        let online = await waitFor { store.connectionState == .online }
        XCTAssertTrue(online)

        let loaded = await store.loadSessionHistory(
            missionID: "  mis_alpha  ", slot: " orchestrator ", limit: 80
        )
        XCTAssertEqual(loaded, expected)
        XCTAssertEqual(http.historyCalls.count, 1)
        XCTAssertEqual(http.historyCalls[0].missionID, "mis_alpha")
        XCTAssertEqual(http.historyCalls[0].slot, "orchestrator")
        XCTAssertEqual(http.historyCalls[0].limit, 80)
        XCTAssertNil(store.sessionHistoryError)

        _ = await store.loadSessionHistory(
            missionID: "mis_alpha", slot: "orchestrator", limit: 500
        )
        XCTAssertEqual(http.historyCalls.last?.limit, 100)
        _ = await store.loadSessionHistory(
            missionID: "mis_alpha", slot: "orchestrator", limit: 0
        )
        XCTAssertEqual(http.historyCalls.last?.limit, 1)

        http.historyHandler = { _, _, _ in
            SessionHistoryList(
                missionID: "mis_other", slot: "orchestrator", items: []
            )
        }
        let rejected = await store.loadSessionHistory(
            missionID: "mis_alpha", slot: "orchestrator", limit: 40
        )
        XCTAssertNil(rejected)
        XCTAssertNotNil(store.sessionHistoryError)

        http.historyHandler = { _, _, _ in
            SessionHistoryList(
                missionID: "mis_alpha", slot: "other_slot", items: []
            )
        }
        let rejectedSlot = await store.loadSessionHistory(
            missionID: "mis_alpha", slot: "orchestrator", limit: 40
        )
        XCTAssertNil(rejectedSlot)
        XCTAssertNotNil(store.sessionHistoryError)

        store.unpairLocal()
        let offline = await store.loadSessionHistory(
            missionID: "mis_alpha", slot: "orchestrator", limit: 40
        )
        XCTAssertNil(offline)
        continuation.finish()
    }

    func testReportDoneArtifactIDsAreTrimmedFilteredAndDeduplicated() {
        func reportDone(kind: String = PigeonMessageKind.reportDone, ids: [String]) -> MessageView {
            MessageView(
                id: "msg_report_done_artifacts", missionID: "mis_alpha", runID: nil,
                sessionID: nil, turnID: nil, authorID: "reviewer", kind: kind,
                body: .object([
                    "kind": .string("done"),
                    "outcome": .string("截断正文\n…全文见只读产物卡"),
                    "artifact_ids": .array(ids.map { id in .string(id) }),
                ]),
                entityRef: nil, replyTo: nil, opID: nil,
                createdAt: "2026-12-29T10:00:00Z"
            )
        }

        let message = reportDone(ids: [
            "  art_first  ",
            "",
            " \n\t ",
            "art_second",
            "art_first",
            "\nart_second\n",
            "art_third",
        ])
        XCTAssertEqual(
            ReportDoneArtifacts.normalizedIDs(for: message),
            ["art_first", "art_second", "art_third"]
        )
        XCTAssertTrue(
            ReportDoneArtifacts.normalizedIDs(for: reportDone(ids: ["", "   "])).isEmpty
        )
        XCTAssertTrue(
            ReportDoneArtifacts.normalizedIDs(
                for: reportDone(kind: PigeonMessageKind.chatHuman, ids: ["art_first"])
            ).isEmpty
        )

        let missingIDs = MessageView(
            id: "msg_report_done_legacy", missionID: "mis_alpha", runID: nil,
            sessionID: nil, turnID: nil, authorID: "reviewer",
            kind: PigeonMessageKind.reportDone,
            body: .object([
                "kind": .string("done"),
                "outcome": .string("旧格式正文"),
            ]),
            entityRef: nil, replyTo: nil, opID: nil,
            createdAt: "2026-12-29T10:00:00Z"
        )
        XCTAssertTrue(ReportDoneArtifacts.normalizedIDs(for: missingIDs).isEmpty)
    }

    func testArtifactPreviewLimitsStartAtDefaultAndExpandToBackendCap() {
        XCTAssertEqual(ArtifactPreviewLimits.initialMaxBytes, 256 * 1024)
        XCTAssertEqual(ArtifactPreviewLimits.maximumMaxBytes, 1024 * 1024)
        XCTAssertEqual(
            ArtifactPreviewLimits.nextMaxBytes(
                current: 64 * 1024, truncated: true
            ),
            ArtifactPreviewLimits.initialMaxBytes
        )
        XCTAssertEqual(
            ArtifactPreviewLimits.nextMaxBytes(
                current: ArtifactPreviewLimits.initialMaxBytes, truncated: true
            ),
            ArtifactPreviewLimits.maximumMaxBytes
        )
        XCTAssertNil(
            ArtifactPreviewLimits.nextMaxBytes(
                current: ArtifactPreviewLimits.initialMaxBytes, truncated: false
            )
        )
        XCTAssertNil(
            ArtifactPreviewLimits.nextMaxBytes(
                current: ArtifactPreviewLimits.maximumMaxBytes, truncated: true
            )
        )
        XCTAssertNil(
            ArtifactPreviewLimits.nextMaxBytes(
                current: ArtifactPreviewLimits.maximumMaxBytes, truncated: false
            )
        )
    }

    func testArtifactPreviewExpansionRequestsBackendDefaultThenCap() async throws {
        let http = FakeHTTPTransport()
        http.snapshotHandler = { Fixtures.snapshot() }
        http.messagesHandler = { _, _ in Fixtures.emptyMessageList() }
        http.eventsHandler = { after, _ in Fixtures.emptyEvents(after: after) }
        http.quotasHandler = { Fixtures.emptyQuotaList() }
        var requestedMaxBytes: [Int?] = []
        http.artifactHandler = { artifactID, maxBytes in
            requestedMaxBytes.append(maxBytes)
            return ArtifactPreview(
                v: "0.1", artifactID: artifactID, missionID: "mis_alpha",
                mediaType: "text/markdown", digest: Fixtures.digestA,
                bytes: 700_000, preview: "# 预览片段",
                previewBytes: 16, previewSHA256: Fixtures.digestB,
                truncated: (maxBytes ?? 0) < 700_000
            )
        }
        let ws = FakeWSStreaming()
        let (stream, continuation) = AsyncThrowingStream<PigeonWSFrame, Error>.makeStream()
        continuation.yield(helloFrame())
        ws.queued = [stream]
        let store = PigeonStore(
            http: http, ws: ws,
            tokenStore: InMemoryTokenStore(initial: "token-artifact-limits"),
            profileStore: InMemoryProfileStore(baseURL: baseURL, device: device())
        )
        await store.restore()
        let online = await waitFor { store.connectionState == .online }
        XCTAssertTrue(online)

        let initialPreview = await store.loadArtifactPreview(
            artifactID: "art_preview", maxBytes: ArtifactPreviewLimits.initialMaxBytes
        )
        let initial = try XCTUnwrap(initialPreview)
        XCTAssertTrue(initial.truncated)
        let nextMaxBytes = try XCTUnwrap(
            ArtifactPreviewLimits.nextMaxBytes(
                current: ArtifactPreviewLimits.initialMaxBytes,
                truncated: initial.truncated
            )
        )
        let expandedPreview = await store.loadArtifactPreview(
            artifactID: "art_preview", maxBytes: nextMaxBytes
        )
        let expanded = try XCTUnwrap(expandedPreview)
        XCTAssertFalse(expanded.truncated)
        XCTAssertEqual(
            requestedMaxBytes,
            [ArtifactPreviewLimits.initialMaxBytes, ArtifactPreviewLimits.maximumMaxBytes]
        )
        XCTAssertNil(store.lastArtifactError)

        continuation.finish()
        store.unpairLocal()
    }

    func testWave5dProtocolCatalogImageAndReasoningModels() throws {
        let catalogJSON = """
        {
          "v": "0.1",
          "generated_at": "2026-12-29T08:00:00Z",
          "engines": [
            {
              "provider": "engine-a",
              "supports_model": true,
              "supports_effort": true,
              "supports_images": true,
              "default_efforts": ["low", "medium", "high"],
              "models": [
                {"id":"model-a","display_name":"Model A","default_effort":"medium",
                 "efforts":["low","medium","high"]}
              ],
              "note": "fixture"
            },
            {
              "provider": "engine-b",
              "supports_model": false,
              "supports_effort": false,
              "supports_images": true,
              "models": [],
              "note": "default config"
            }
          ]
        }
        """
        let catalog = Fixtures.decode(EngineCatalog.self, catalogJSON)
        XCTAssertEqual(catalog.v, "0.1")
        XCTAssertEqual(catalog.generatedAt, "2026-12-29T08:00:00Z")
        XCTAssertEqual(catalog.engines.count, 2)
        XCTAssertEqual(catalog.engines[0].provider, "engine-a")
        XCTAssertTrue(catalog.engines[0].supportsModel)
        XCTAssertTrue(catalog.engines[0].supportsEffort)
        XCTAssertTrue(catalog.engines[0].supportsImages)
        XCTAssertEqual(catalog.engines[0].defaultEfforts, ["low", "medium", "high"])
        XCTAssertEqual(catalog.engines[0].models.first?.id, "model-a")
        XCTAssertEqual(catalog.engines[0].models.first?.displayName, "Model A")
        XCTAssertEqual(catalog.engines[0].models.first?.defaultEffort, "medium")
        XCTAssertEqual(catalog.engines[0].models.first?.efforts, ["low", "medium", "high"])
        XCTAssertEqual(catalog.engines[0].note, "fixture")
        XCTAssertFalse(catalog.engines[1].supportsModel)
        XCTAssertTrue(catalog.engines[1].models.isEmpty)

        let attachmentID = "art_" + String(repeating: "a", count: 32)
        let upload = Fixtures.decode(UploadedAttachment.self, """
        {"id":"\(attachmentID)","media_type":"image/png","bytes":12,
         "digest":"\(Fixtures.digestA)"}
        """)
        XCTAssertEqual(upload.id, attachmentID)
        XCTAssertEqual(upload.mediaType, "image/png")
        XCTAssertEqual(upload.bytes, 12)
        XCTAssertEqual(upload.digest, Fixtures.digestA)

        let command = DeviceCommand(
            msgID: "cmd_wave5d", action: CommandAction.dispatch, expectedRev: 5,
            missionID: "mis_alpha", text: "检查图片", slot: "executor",
            providerKind: "engine-a", permissionTier: "readonly",
            model: "model-a", reasoningEffort: "high",
            attachmentIDs: [attachmentID]
        )
        let commandObject = try XCTUnwrap(
            JSONSerialization.jsonObject(with: JSONEncoder().encode(command)) as? [String: Any]
        )
        XCTAssertEqual(commandObject["model"] as? String, "model-a")
        XCTAssertEqual(commandObject["reasoning_effort"] as? String, "high")
        XCTAssertEqual(commandObject["attachment_ids"] as? [String], [attachmentID])

        let legacyCommand = Fixtures.decode(DeviceCommand.self, """
        {"v":"0.1","msg_id":"legacy","action":"dispatch","expected_rev":1,
         "mission_id":"mis_alpha"}
        """)
        XCTAssertNil(legacyCommand.model)
        XCTAssertNil(legacyCommand.reasoningEffort)
        XCTAssertNil(legacyCommand.attachmentIDs)

        let body = try JSONDecoder().decode(CommandDispatchBody.self, from: Data("""
        {"run_id":"run_1","operation_id":"op_1","slot":"executor",
         "objective_ref":"objective:dispatch","model":"model-a",
         "reasoning_effort":"high","attachment_ids":["\(attachmentID)"]}
        """.utf8))
        XCTAssertEqual(body.model, "model-a")
        XCTAssertEqual(body.reasoningEffort, "high")
        XCTAssertEqual(body.attachmentIDs, [attachmentID])
        let legacyBody = try JSONDecoder().decode(DispatchMessageBody.self, from: Data("""
        {"run_id":"run_1","operation_id":"op_1","slot":"executor",
         "objective_ref":"objective:dispatch"}
        """.utf8))
        XCTAssertNil(legacyBody.model)
        XCTAssertNil(legacyBody.reasoningEffort)
        XCTAssertNil(legacyBody.attachmentIDs)

        let mappings: [(String, String)] = [
            ("none", "不思考"),
            ("low", "低推理"),
            ("medium", "中推理"),
            ("high", "高推理"),
            ("xhigh", "超高推理"),
            ("max", "极致推理"),
            ("ultra", "极深推理"),
            ("HIGH", "高推理"),
        ]
        for (raw, expected) in mappings {
            XCTAssertEqual(HumanPresentation.reasoningEffortDisplayName(raw), expected)
            XCTAssertEqual(HumanPresentation.reasoningEffortLabel(raw), expected)
        }
        XCTAssertEqual(HumanPresentation.reasoningEffortDisplayName(""), "默认推理")
        XCTAssertEqual(HumanPresentation.reasoningEffortDisplayName("custom"), "custom")
    }

    func testDispatchTaskPassesModelEffortAndAttachmentIDs() async throws {
        let http = FakeHTTPTransport()
        let existing = binding(rev: 1)
        http.snapshotHandler = { Fixtures.snapshot() }
        http.messagesHandler = { _, _ in Fixtures.emptyMessageList() }
        http.eventsHandler = { after, _ in Fixtures.emptyEvents(after: after) }
        http.quotasHandler = { Fixtures.emptyQuotaList() }
        var commands: [DeviceCommand] = []
        http.commandHandler = { command in
            commands.append(command)
            switch command.action {
            case CommandAction.upsertWorkspace:
                return CommandResponse(
                    v: "0.1", msgID: command.msgID, status: "ok",
                    result: Fixtures.jsonValue(existing), error: nil,
                    eventSeq: 100, replay: false
                )
            case CommandAction.dispatch:
                return CommandResponse(
                    v: "0.1", msgID: command.msgID, status: "ok",
                    result: Fixtures.jsonValue(DispatchReceipt(
                        runID: "run_1", state: "queued", slot: "executor",
                        objectiveRef: "objective:dispatch", permissionTier: "readonly",
                        providerKind: "engine-a", workspaceKey: "repo:alpha", gateID: ""
                    )),
                    error: nil, eventSeq: 101, replay: false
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
            http: http, ws: ws,
            tokenStore: InMemoryTokenStore(initial: "token-wave5d"),
            profileStore: InMemoryProfileStore(baseURL: baseURL, device: device())
        )
        await store.restore()
        let online = await waitFor { store.connectionState == .online }
        XCTAssertTrue(online)
        let saved = await store.upsertWorkspace(
            workspaceKey: "repo:alpha", primaryPath: "fixtures/project-alpha"
        )
        XCTAssertTrue(saved, store.lastCommandErrorMessage ?? "")

        let first = "art_" + String(repeating: "a", count: 32)
        let second = "art_" + String(repeating: "b", count: 32)
        let sent = await store.dispatchTask(
            missionID: "mis_alpha",
            slot: "executor",
            providerKind: "engine-a",
            permission: .readonly,
            prompt: "   ",
            model: "  model-a  ",
            reasoningEffort: " high ",
            attachmentIDs: [first, " ", second]
        )
        XCTAssertTrue(sent, store.lastCommandErrorMessage ?? "")
        let dispatch = try XCTUnwrap(commands.last)
        XCTAssertEqual(dispatch.action, CommandAction.dispatch)
        XCTAssertEqual(dispatch.model, "model-a")
        XCTAssertEqual(dispatch.reasoningEffort, "high")
        XCTAssertEqual(dispatch.attachmentIDs, [first, second])
        XCTAssertNil(dispatch.text)
        XCTAssertEqual(store.messages(for: "mis_alpha").count, 0)

        continuation.finish()
        store.unpairLocal()
    }

    func testWorkspaceFilePreviewDecodesWireShapeAndDefaults() {
        let preview = Fixtures.decode(WorkspaceFilePreview.self, """
        {
          "v": "0.1",
          "mission_id": "mis_alpha",
          "workspace_key": "repo:alpha",
          "display_name": "App.swift",
          "relative_path": "Sources/App.swift",
          "kind": "code",
          "language": "swift",
          "content": "let value = 1\\n",
          "total_lines": 1,
          "highlight_start": 10,
          "highlight_end": 25,
          "bytes": 14,
          "truncated": false,
          "modified_at": "2026-12-30T00:00:00Z"
        }
        """)
        XCTAssertEqual(preview.v, "0.1")
        XCTAssertEqual(preview.missionID, "mis_alpha")
        XCTAssertEqual(preview.workspaceKey, "repo:alpha")
        XCTAssertEqual(preview.displayName, "App.swift")
        XCTAssertEqual(preview.relativePath, "Sources/App.swift")
        XCTAssertEqual(preview.kind, "code")
        XCTAssertEqual(preview.language, "swift")
        XCTAssertEqual(preview.content, "let value = 1\n")
        XCTAssertEqual(preview.totalLines, 1)
        XCTAssertEqual(preview.highlightStart, 10)
        XCTAssertEqual(preview.highlightEnd, 25)
        XCTAssertEqual(preview.bytes, 14)
        XCTAssertFalse(preview.truncated)
        XCTAssertEqual(preview.modifiedAt, "2026-12-30T00:00:00Z")
        XCTAssertTrue(preview.isCode)
        XCTAssertFalse(preview.isMarkdown)

        let minimal = Fixtures.decode(WorkspaceFilePreview.self, """
        {"mission_id":"mis_alpha","kind":"markdown","content":"# 标题"}
        """)
        XCTAssertEqual(minimal.v, "0.1")
        XCTAssertEqual(minimal.kind, "markdown")
        XCTAssertEqual(minimal.content, "# 标题")
        XCTAssertEqual(minimal.highlightStart, 0)
        XCTAssertEqual(minimal.highlightEnd, 0)
        XCTAssertFalse(minimal.truncated)
        XCTAssertTrue(minimal.isMarkdown)
    }

    func testWorkspaceCodeHighlighterClassifiesKeywordsCommentsStringsAndNumbers() {
        let source = """
        // comment line
        let value = "text"
        let count = 42
        /* block
        still comment */
        """
        let lines = WorkspaceCodeHighlighter.highlightLines(source, language: "swift")
        XCTAssertEqual(lines.count, 5)
        XCTAssertEqual(lines.map(\.number), [1, 2, 3, 4, 5])
        XCTAssertTrue(lines[0].tokens.allSatisfy { token in token.kind == .comment })
        XCTAssertTrue(lines[1].tokens.contains { token in
            token.text == "let" && token.kind == .keyword
        })
        XCTAssertTrue(lines[1].tokens.contains { token in
            token.text == "\"text\"" && token.kind == .string
        })
        XCTAssertTrue(lines[2].tokens.contains { token in
            token.text == "42" && token.kind == .number
        })
        XCTAssertTrue(lines[3].tokens.allSatisfy { token in token.kind == .comment })
        XCTAssertTrue(lines[4].tokens.allSatisfy { token in token.kind == .comment })

        let goTokens = WorkspaceCodeHighlighter.tokens(
            in: "func main() { return 1 } // note",
            language: "go"
        )
        XCTAssertTrue(goTokens.contains { token in
            token.text == "func" && token.kind == .keyword
        })
        XCTAssertTrue(goTokens.contains { token in token.kind == .number })
        XCTAssertTrue(goTokens.contains { token in token.kind == .comment })

        let textTokens = WorkspaceCodeHighlighter.tokens(
            in: "let value = 1", language: "text"
        )
        XCTAssertTrue(textTokens.allSatisfy { token in token.kind == .plain })
    }

    func testEffortOptionsRespectExplicitEmptyModelEfforts() async {
        let catalog = EngineCatalog(engines: [
            EngineCatalogEntry(
                provider: "agy",
                supportsModel: true,
                supportsEffort: true,
                supportsImages: true,
                defaultEfforts: ["none", "low", "medium", "high", "xhigh", "max"],
                models: [
                    EngineModelOption(
                        id: "gemini-4-neon", displayName: "Gemini Neon",
                        defaultEffort: "high",
                        efforts: ["low", "medium", "high", "xhigh"]
                    ),
                    EngineModelOption(
                        id: "gemini-pro-orchestrator-neon",
                        displayName: "Orchestrator (Neon)",
                        efforts: []
                    ),
                    EngineModelOption(
                        id: "gemini-pro-orchestrator",
                        displayName: "Orchestrator (Carbon)"
                    ),
                ]
            )
        ])
        let http = CatalogHTTPTransport(catalog: catalog)
        http.inner.snapshotHandler = { Fixtures.snapshot() }
        http.inner.messagesHandler = { missionID, _ in
            Fixtures.emptyMessageList(missionID: missionID)
        }
        http.inner.eventsHandler = { after, _ in Fixtures.emptyEvents(after: after) }
        http.inner.quotasHandler = { Fixtures.emptyQuotaList() }
        let ws = FakeWSStreaming()
        let (stream, continuation) = AsyncThrowingStream<PigeonWSFrame, Error>.makeStream()
        continuation.yield(helloFrame())
        ws.queued = [stream]
        let store = PigeonStore(
            http: http, ws: ws,
            tokenStore: InMemoryTokenStore(initial: "token-catalog-effort"),
            profileStore: InMemoryProfileStore(baseURL: baseURL, device: device())
        )
        await store.restore()
        let catalogLoaded = await waitFor {
            store.engineCatalogEntry(for: "agy") != nil
        }
        XCTAssertTrue(catalogLoaded)

        let role = RoleProfile(
            slot: "executor", displayName: "执行", providerKind: "agy"
        )
        let view = MissionChatView(store: store, missionID: "mis_alpha")
        XCTAssertEqual(
            view.effortOptions(for: role, modelID: "gemini-pro-orchestrator-neon"),
            []
        )
        XCTAssertEqual(
            view.effortOptions(for: role, modelID: "gemini-pro-orchestrator"),
            []
        )
        XCTAssertEqual(
            view.effortOptions(for: role, modelID: "gemini-4-neon"),
            ["low", "medium", "high", "xhigh"]
        )
        XCTAssertEqual(
            view.effortOptions(for: role, modelID: nil),
            ["none", "low", "medium", "high", "xhigh", "max"]
        )

        continuation.finish()
        store.unpairLocal()
    }

    func testIPadSidebarWidthClampBoundaries() {
        XCTAssertEqual(
            clampIPadSidebarWidth(290, containerWidth: 1024), 290, accuracy: 0.001
        )
        XCTAssertEqual(
            clampIPadSidebarWidth(100, containerWidth: 1024), 220, accuracy: 0.001
        )
        XCTAssertEqual(
            clampIPadSidebarWidth(600, containerWidth: 1366), 420, accuracy: 0.001
        )
        XCTAssertEqual(
            clampIPadSidebarWidth(300, containerWidth: 400), 260, accuracy: 0.001
        )
        XCTAssertEqual(
            clampIPadSidebarWidth(-100, containerWidth: 1024), 220, accuracy: 0.001
        )
        XCTAssertEqual(
            clampIPadSidebarWidth(10_000, containerWidth: 2000), 420, accuracy: 0.001
        )
        XCTAssertEqual(
            clampIPadSidebarWidth(100, containerWidth: 200), 220, accuracy: 0.001
        )
    }
}

private final class CatalogHTTPTransport: PigeonHTTPTransport {
    let inner = FakeHTTPTransport()
    let catalog: EngineCatalog

    init(catalog: EngineCatalog) {
        self.catalog = catalog
    }

    var baseURL: URL? {
        get { inner.baseURL }
        set { inner.baseURL = newValue }
    }

    var bearerToken: String? {
        get { inner.bearerToken }
        set { inner.bearerToken = newValue }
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

    func fetchEngineCatalog(refresh: Bool) async throws -> EngineCatalog {
        catalog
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

private final class DiscoveredHTTPTransport: PigeonHTTPTransport {
    let inner = FakeHTTPTransport()
    var discoveredCalls = 0
    var discoveredHandler: (() async throws -> DiscoveredProjectList)?

    var baseURL: URL? {
        get { inner.baseURL }
        set { inner.baseURL = newValue }
    }

    var bearerToken: String? {
        get { inner.bearerToken }
        set { inner.bearerToken = newValue }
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

    func fetchDiscoveredProjects() async throws -> DiscoveredProjectList {
        discoveredCalls += 1
        if let discoveredHandler {
            return try await discoveredHandler()
        }
        return DiscoveredProjectList()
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

private final class SyncExternalHTTPTransport: PigeonHTTPTransport {
    let inner = FakeHTTPTransport()
    var syncCalls: [String] = []
    var syncHandler: ((String) async throws -> Int)?

    var baseURL: URL? {
        get { inner.baseURL }
        set { inner.baseURL = newValue }
    }

    var bearerToken: String? {
        get { inner.bearerToken }
        set { inner.bearerToken = newValue }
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

    func missionTelemetry(missionID: String) async throws -> MissionTelemetryList {
        try await inner.missionTelemetry(missionID: missionID)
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

    func syncMissionExternal(missionID: String) async throws -> Int {
        syncCalls.append(missionID)
        if let syncHandler {
            return try await syncHandler(missionID)
        }
        return 0
    }
}

private final class HistoryHTTPTransport: PigeonHTTPTransport {
    struct Call: Equatable {
        let missionID: String
        let slot: String
        let limit: Int
    }

    let inner = FakeHTTPTransport()
    var historyCalls: [Call] = []
    var historyHandler: ((String, String, Int) async throws -> SessionHistoryList)?

    var baseURL: URL? {
        get { inner.baseURL }
        set { inner.baseURL = newValue }
    }

    var bearerToken: String? {
        get { inner.bearerToken }
        set { inner.bearerToken = newValue }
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

    func fetchSessionHistory(
        missionID: String, slot: String, limit: Int
    ) async throws -> SessionHistoryList {
        historyCalls.append(Call(missionID: missionID, slot: slot, limit: limit))
        if let historyHandler {
            return try await historyHandler(missionID, slot, limit)
        }
        return SessionHistoryList.empty(missionID: missionID, slot: slot)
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
