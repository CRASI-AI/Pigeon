import XCTest
@testable import PigeonKit

final class PigeonReducerTests: XCTestCase {
    private func event(seq: Int64, kind: String, projection: String,
                       missionID: String? = "mis_alpha", entityRef: String = "entity") -> EventView {
        let missionField = missionID.map { mission in "\"mission_id\":\"\(mission)\"," } ?? ""
        let json = """
        {"seq":\(seq),\(missionField)"kind":"\(kind)","entity_ref":"\(entityRef)",
         "entity_rev":1,"projection":\(projection),"at":"2026-12-25T08:00:10Z"}
        """
        return Fixtures.decode(EventView.self, json)
    }

    private func seededState() -> PigeonState {
        var state = PigeonState()
        _ = PigeonReducer.apply(snapshot: Fixtures.snapshot(), to: &state)
        return state
    }

    func testSnapshotHydrationSetsCursorAndHistoryNeverMovesIt() {
        var state = seededState()
        XCTAssertEqual(state.cursor, 42)
        XCTAssertEqual(state.highWater, 42)
        XCTAssertEqual(state.missions.count, 1)
        XCTAssertEqual(state.sessions.count, 1)
        XCTAssertEqual(state.gates["gate_1"]?.rev, 2)

        let messages = Fixtures.messageList()
        let effects = PigeonReducer.apply(messageList: messages, to: &state)
        XCTAssertFalse(effects.streamReset)
        XCTAssertEqual(state.cursor, 42, "chat history must not move the event cursor")
        XCTAssertEqual(state.highWater, 44)
        XCTAssertEqual(state.messagesByMission["mis_alpha"]?.count, 7)
        XCTAssertEqual(state.gates["gate_1"]?.state, "pending_human")

        // Replaying the same history is idempotent by message id.
        _ = PigeonReducer.apply(messageList: messages, to: &state)
        XCTAssertEqual(state.messagesByMission["mis_alpha"]?.count, 7)
    }

    func testEventsDedupBySeqAndApplyOutOfOrderBatchesInSeqOrder() {
        var state = seededState()
        let list = Fixtures.messageList()
        let first = list.messages[0]
        let second = list.messages[1]
        let third = list.messages[2]

        let e43 = Fixtures.messageAppendedEvent(seq: 43, message: first)
        _ = PigeonReducer.apply(events: [e43], streamID: "stream-alpha", highWater: 43, to: &state)
        XCTAssertEqual(state.messagesByMission["mis_alpha"]?.count, 1)
        XCTAssertEqual(state.cursor, 43)

        // A duplicate seq is a no-op.
        _ = PigeonReducer.apply(events: [e43], streamID: "stream-alpha", highWater: 43, to: &state)
        XCTAssertEqual(state.messagesByMission["mis_alpha"]?.count, 1)

        // Batch is deliberately out of order; reducer sorts by seq and applies
        // each seq exactly once.
        let e45 = Fixtures.messageAppendedEvent(seq: 45, message: third)
        let e44 = Fixtures.messageAppendedEvent(seq: 44, message: second)
        let effects = PigeonReducer.apply(
            events: [e45, e44], streamID: "stream-alpha", highWater: 45, to: &state
        )
        XCTAssertFalse(effects.streamReset)
        XCTAssertEqual(state.cursor, 45)
        XCTAssertTrue(state.appliedSeqs.isSuperset(of: [43, 44, 45]))
        XCTAssertEqual(state.messagesByMission["mis_alpha"]?.count, 3)
        XCTAssertEqual(state.messagesByMission["mis_alpha"]?.map(\.id), [first.id, second.id, third.id])
    }

    func testGateEventsUpdateAuthoritativeGateAndRequestHistoryRefresh() {
        var state = seededState()
        let approved = """
        {"gate_id":"gate_1","kind":"plan","state":"approved","rev":3,"blocked":false,
         "subject":"subject-alpha","question":"Approve plan?","options":["yes","no"],
         "proposal_ref":"art_alpha","reason":"Plan gate","decision":"approve",
         "reply_text":"go","selected_option":"yes","decided_at":"2026-12-25T08:00:20Z"}
        """
        let changed = event(seq: 46, kind: "gate.changed", projection: approved)
        let effects = PigeonReducer.apply(
            events: [changed], streamID: "stream-alpha", highWater: 46, to: &state
        )
        XCTAssertTrue(effects.snapshotRefresh)
        XCTAssertEqual(state.gates["gate_1"]?.state, "approved")
        XCTAssertEqual(state.gates["gate_1"]?.rev, 3)
        XCTAssertEqual(state.gates["gate_1"]?.decision, "approve")
        XCTAssertFalse(state.gates["gate_1"]?.blocked ?? true)

        let created = event(
            seq: 47, kind: "gate.created", projection: Fixtures.gateViewJSON,
            entityRef: "gate_2"
        )
        let createdEffects = PigeonReducer.apply(
            events: [created], streamID: "stream-alpha", highWater: 47, to: &state
        )
        XCTAssertTrue(createdEffects.refreshMissionIDs.contains("mis_alpha"))
        XCTAssertEqual(state.gates["gate_2"]?.missionID, "mis_alpha")
        XCTAssertEqual(state.gates["gate_2"]?.kind, "risk")
        XCTAssertEqual(state.gates["gate_2"]?.options, ["approve", "reject"])
    }

    func testClosedGateIsNeverDowngradedByOlderHistoryCardBody() {
        var state = seededState()
        let approved = """
        {"gate_id":"gate_1","kind":"plan","state":"approved","rev":3,"blocked":false,
         "subject":"subject-alpha","question":"Approve plan?","options":["yes","no"],
         "reply_text":"go","selected_option":"yes","decision":"approve"}
        """
        _ = PigeonReducer.apply(
            events: [event(seq: 46, kind: "gate.changed", projection: approved)],
            streamID: "stream-alpha", highWater: 46, to: &state
        )
        // Fixtures.messageList() carries the older pending gate.card body rev 2.
        _ = PigeonReducer.apply(messageList: Fixtures.messageList(), to: &state)
        XCTAssertEqual(state.gates["gate_1"]?.state, "approved")
        XCTAssertEqual(state.gates["gate_1"]?.rev, 3)
    }

    func testReportMessageEventRequestsAuthoritativeHistoryRefresh() {
        var state = seededState()
        let reportEvent = event(
            seq: 48, kind: "message.appended",
            projection: #"{"message_id":"msg_new","kind":"report.artifact","artifact_id":"art_new"}"#,
            entityRef: "msg_new"
        )
        let effects = PigeonReducer.apply(
            events: [reportEvent], streamID: "stream-alpha", highWater: 48, to: &state
        )
        XCTAssertEqual(effects.refreshMissionIDs, ["mis_alpha"])
        XCTAssertEqual(state.cursor, 48)

        let chatMessage = Fixtures.messageList().messages[0]
        let chatEvent = Fixtures.messageAppendedEvent(seq: 49, message: chatMessage)
        let chatEffects = PigeonReducer.apply(
            events: [chatEvent], streamID: "stream-alpha", highWater: 49, to: &state
        )
        XCTAssertTrue(chatEffects.refreshMissionIDs.isEmpty)
        XCTAssertTrue(state.messagesByMission["mis_alpha"]?.contains(where: { message in message.id == chatMessage.id }) ?? false)
    }

    func testControlStoppedAndRearmedProjectionsUpdateControl() {
        var state = seededState()
        let stopped = event(
            seq: 50, kind: "control.stopped",
            projection: #"{"stopped":true,"epoch":4,"rev":8,"reason":"test"}"#,
            missionID: nil, entityRef: "control:global"
        )
        _ = PigeonReducer.apply(events: [stopped], streamID: "stream-alpha", highWater: 50, to: &state)
        XCTAssertTrue(state.control?.stopped ?? false)
        XCTAssertEqual(state.control?.epoch, 4)
        XCTAssertEqual(state.control?.rev, 8)

        let rearmed = event(
            seq: 51, kind: "control.rearmed",
            projection: #"{"stopped":false,"epoch":4,"rev":9}"#,
            missionID: nil, entityRef: "control:global"
        )
        _ = PigeonReducer.apply(events: [rearmed], streamID: "stream-alpha", highWater: 51, to: &state)
        XCTAssertFalse(state.control?.stopped ?? true)
        XCTAssertEqual(state.control?.rev, 9)
    }

    func testStreamIDChangeDropsEverythingAndReportsReset() {
        var state = seededState()
        _ = PigeonReducer.apply(messageList: Fixtures.messageList(), to: &state)
        XCTAssertFalse(state.messagesByMission.isEmpty)

        let hello = PigeonWSFrame.hello(WSHelloFrame(
            type: "hello", v: "0.1", streamID: "stream-beta", after: 0, highWater: 0
        ))
        let effects = PigeonReducer.apply(frame: hello, to: &state)
        XCTAssertTrue(effects.streamReset)
        XCTAssertEqual(state, PigeonState())

        var other = seededState()
        let effects2 = PigeonReducer.apply(
            events: [Fixtures.messageAppendedEvent(seq: 43, message: Fixtures.messageList().messages[0])],
            streamID: "stream-beta", highWater: 43, to: &other
        )
        XCTAssertTrue(effects2.streamReset)
        XCTAssertEqual(other, PigeonState())
    }

    func testRefreshingSnapshotOnSameStreamNeverMovesCursor() {
        var state = seededState()
        let list = Fixtures.messageList()
        let e43 = Fixtures.messageAppendedEvent(seq: 43, message: list.messages[0])
        _ = PigeonReducer.apply(events: [e43], streamID: "stream-alpha", highWater: 43, to: &state)
        XCTAssertEqual(state.cursor, 43)

        let newerJSON = Fixtures.snapshotJSON.replacingOccurrences(
            of: "\"high_water\": 42", with: "\"high_water\": 50"
        )
        let newer = Fixtures.decode(PigeonSnapshot.self, newerJSON)
        let effects = PigeonReducer.apply(snapshot: newer, to: &state)
        XCTAssertFalse(effects.streamReset)
        XCTAssertEqual(state.cursor, 43, "same-stream snapshot refresh must not jump the cursor")
        XCTAssertEqual(state.highWater, 50)
    }

    func testServerReceiptsUpdateMissionRevGateAndControl() throws {
        var state = seededState()
        let postJSON = """
        {"message":{"id":"msg_posted","mission_id":"mis_alpha","author_id":"device:mac",
         "kind":"chat.human","body":{"text":"posted"},"created_at":"2026-12-25T08:01:00Z"},
         "rev":6,"event_seq":51}
        """
        let post = try JSONDecoder().decode(PostMessageResult.self, from: Data(postJSON.utf8))
        PigeonReducer.apply(postResult: post, to: &state)
        XCTAssertEqual(state.missions.first?.rev, 6)
        XCTAssertTrue(state.messagesByMission["mis_alpha"]?.contains(where: { message in message.id == "msg_posted" }) ?? false)

        let gateJSON = """
        {"gate_id":"gate_1","kind":"plan","state":"approved","rev":3,"blocked":false,
         "subject":"subject-alpha","reply_text":"go","selected_option":"yes","decision":"approve"}
        """
        let gate = try JSONDecoder().decode(GateSnapshot.self, from: Data(gateJSON.utf8))
        PigeonReducer.apply(gate: gate, to: &state)
        XCTAssertEqual(state.gates["gate_1"]?.missionID, "mis_alpha")
        XCTAssertEqual(state.gates["gate_1"]?.state, "approved")

        let control = ControlView(streamID: "stream-alpha", epoch: 4, stopped: false, rev: 9, eventSeq: 52)
        PigeonReducer.apply(control: control, to: &state)
        XCTAssertEqual(state.control?.epoch, 4)
        XCTAssertEqual(state.control?.rev, 9)
        XCTAssertFalse(state.control?.stopped ?? true)

        let stop = StopResponse(v: "0.1", status: "ok", streamID: "stream-alpha", epoch: 5,
                                stopped: true, rev: 10, eventSeq: 53)
        PigeonReducer.apply(stop: stop, to: &state)
        XCTAssertTrue(state.control?.stopped ?? false)
        XCTAssertEqual(state.control?.epoch, 5)
    }

    private func role(
        slot: String,
        displayName: String,
        sortOrder: Int,
        rev: Int64 = 1,
        colorToken: String = "blue"
    ) -> RoleProfile {
        RoleProfile(
            slot: slot, displayName: displayName, colorToken: colorToken,
            sortOrder: sortOrder, enabled: true, rev: rev
        )
    }

    func testSnapshotHydratesRolesSortedBySortOrderThenSlot() {
        var snapshot = Fixtures.snapshot()
        snapshot.roles = [
            role(slot: "zeta", displayName: "后", sortOrder: 3),
            role(slot: "beta", displayName: "乙", sortOrder: 1),
            role(slot: "alpha", displayName: "甲", sortOrder: 1),
        ]
        var state = PigeonState()
        PigeonReducer.apply(snapshot: snapshot, to: &state)
        XCTAssertEqual(state.roles.map(\.slot), ["alpha", "beta", "zeta"])
        XCTAssertEqual(state.roles.map(\.displayName), ["甲", "乙", "后"])
    }

    func testRoleEventsUpsertSortAndDeleteWithoutSnapshotRefresh() {
        var state = seededState()
        let beta = role(slot: "beta", displayName: "乙", sortOrder: 4)
        let alpha = role(slot: "alpha", displayName: "甲", sortOrder: 1)
        let betaEvent = EventView(
            seq: 43, missionID: nil, kind: "role.upserted", entityRef: "beta",
            entityRev: 1, opID: nil, projection: Fixtures.jsonValue(beta),
            at: "2026-12-25T08:00:20Z"
        )
        let alphaEvent = EventView(
            seq: 44, missionID: nil, kind: "role.upserted", entityRef: "alpha",
            entityRev: 1, opID: nil, projection: Fixtures.jsonValue(alpha),
            at: "2026-12-25T08:00:21Z"
        )
        let effects = PigeonReducer.apply(
            events: [betaEvent, alphaEvent], streamID: "stream-alpha", highWater: 44, to: &state
        )
        XCTAssertFalse(effects.snapshotRefresh)
        XCTAssertEqual(state.roles.map(\.slot), ["alpha", "beta"])

        let renamed = role(slot: "beta", displayName: "乙二", sortOrder: 0, rev: 2)
        let changed = EventView(
            seq: 45, missionID: nil, kind: "role.upserted", entityRef: "beta",
            entityRev: 2, opID: nil, projection: Fixtures.jsonValue(renamed),
            at: "2026-12-25T08:00:22Z"
        )
        _ = PigeonReducer.apply(
            events: [changed], streamID: "stream-alpha", highWater: 45, to: &state
        )
        XCTAssertEqual(state.roles.map(\.slot), ["beta", "alpha"])
        XCTAssertEqual(state.roles.first?.displayName, "乙二")
        XCTAssertEqual(state.roles.first?.rev, 2)

        let removed = EventView(
            seq: 46, missionID: nil, kind: "role.deleted", entityRef: "beta",
            entityRev: 3, opID: nil, projection: nil, at: "2026-12-25T08:00:23Z"
        )
        let deleteEffects = PigeonReducer.apply(
            events: [removed], streamID: "stream-alpha", highWater: 46, to: &state
        )
        XCTAssertFalse(deleteEffects.snapshotRefresh)
        XCTAssertEqual(state.roles.map(\.slot), ["alpha"])
        XCTAssertEqual(state.cursor, 46)
    }

    func testRoleReceiptsApplyAndIgnoreOlderUpsertRevision() {
        var state = PigeonState()
        let first = role(slot: "alpha", displayName: "旧名", sortOrder: 2, rev: 1)
        PigeonReducer.apply(upsertedRole: first, to: &state)
        XCTAssertEqual(state.roles, [first])

        let newer = role(slot: "alpha", displayName: "新名", sortOrder: 1, rev: 2)
        PigeonReducer.apply(upsertedRole: newer, to: &state)
        XCTAssertEqual(state.roles, [newer])

        // A late older receipt must not roll the projection backwards.
        PigeonReducer.apply(upsertedRole: first, to: &state)
        XCTAssertEqual(state.roles, [newer])

        let beta = role(slot: "beta", displayName: "乙", sortOrder: 3, rev: 1)
        PigeonReducer.apply(upsertedRole: beta, to: &state)
        XCTAssertEqual(state.roles.map(\.slot), ["alpha", "beta"])
        PigeonReducer.apply(deletedRoleSlot: "alpha", to: &state)
        XCTAssertEqual(state.roles.map(\.slot), ["beta"])
        XCTAssertEqual(state.roles.first?.displayName, "乙")
    }

    func testMissionArchivedEventUpdatesMissionClearsSessionsAndRequestsSnapshotRefresh() {
        var state = seededState()
        XCTAssertEqual(state.sessions.count, 1)
        let archived = Fixtures.decode(MissionSnapshot.self, """
        {"id":"mis_alpha","title":"Alpha mission","workspace_key":"repo:alpha",
         "template_ref":"core/0.1","ledger_rev":2,"state":"archived","rev":6,
         "created_at":"2026-12-25T07:00:00Z","updated_at":"2026-12-25T08:20:00Z"}
        """)
        let archivedEvent = EventView(
            seq: 43, missionID: "mis_alpha", kind: "mission.archived", entityRef: "mis_alpha",
            entityRev: 6, opID: nil, projection: Fixtures.jsonValue(archived),
            at: "2026-12-25T08:20:00Z"
        )
        let effects = PigeonReducer.apply(
            events: [archivedEvent], streamID: "stream-alpha", highWater: 43, to: &state
        )
        XCTAssertEqual(state.missions.first?.state, "archived")
        XCTAssertEqual(state.missions.first?.rev, 6)
        XCTAssertTrue(state.sessions.isEmpty)
        XCTAssertTrue(effects.snapshotRefresh)
        XCTAssertEqual(state.cursor, 43)

        // The command receipt is applied through the same authoritative path.
        var receiptState = seededState()
        PigeonReducer.apply(archivedMission: archived, to: &receiptState)
        XCTAssertEqual(receiptState.missions.first, archived)
        XCTAssertTrue(receiptState.sessions.isEmpty)

        // A late older revision must not roll the archived mission back.
        let stale = Fixtures.decode(MissionSnapshot.self, """
        {"id":"mis_alpha","title":"Alpha mission","workspace_key":"repo:alpha",
         "template_ref":"core/0.1","ledger_rev":2,"state":"active","rev":5,
         "created_at":"2026-12-25T07:00:00Z","updated_at":"2026-12-25T07:30:00Z"}
        """)
        PigeonReducer.apply(archivedMission: stale, to: &receiptState)
        XCTAssertEqual(receiptState.missions.first?.state, "archived")
        XCTAssertEqual(receiptState.missions.first?.rev, 6)
    }

    func testMissionUpdatedEventRenamesInPlaceAndFallsBackToSnapshot() {
        var state = seededState()
        let renamed = Fixtures.decode(MissionSnapshot.self, """
        {"id":"mis_alpha","title":"改名后的群聊","workspace_key":"repo:alpha",
         "template_ref":"core/0.1","ledger_rev":2,"state":"active","rev":6,
         "created_at":"2026-12-25T07:00:00Z","updated_at":"2026-12-25T08:20:00Z"}
        """)
        let updatedEvent = EventView(
            seq: 43, missionID: "mis_alpha", kind: "mission.updated", entityRef: "mis_alpha",
            entityRev: 6, opID: nil, projection: Fixtures.jsonValue(renamed),
            at: "2026-12-25T08:20:00Z"
        )
        let effects = PigeonReducer.apply(
            events: [updatedEvent], streamID: "stream-alpha", highWater: 43, to: &state
        )
        XCTAssertFalse(effects.snapshotRefresh)
        XCTAssertEqual(state.missions.first?.title, "改名后的群聊")
        XCTAssertEqual(state.missions.first?.rev, 6)
        XCTAssertEqual(state.missions.first?.updatedAt, "2026-12-25T08:20:00Z")
        XCTAssertEqual(state.sessions.count, 1, "rename must not clear sessions")
        XCTAssertEqual(state.cursor, 43)

        // A late older revision never rolls the title back.
        let stale = Fixtures.decode(MissionSnapshot.self, """
        {"id":"mis_alpha","title":"旧群名","workspace_key":"repo:alpha",
         "template_ref":"core/0.1","ledger_rev":2,"state":"active","rev":5,
         "created_at":"2026-12-25T07:00:00Z","updated_at":"2026-12-25T07:30:00Z"}
        """)
        let staleEvent = EventView(
            seq: 44, missionID: "mis_alpha", kind: "mission.updated", entityRef: "mis_alpha",
            entityRev: 5, opID: nil, projection: Fixtures.jsonValue(stale),
            at: "2026-12-25T08:21:00Z"
        )
        _ = PigeonReducer.apply(
            events: [staleEvent], streamID: "stream-alpha", highWater: 44, to: &state
        )
        XCTAssertEqual(state.missions.first?.title, "改名后的群聊")
        XCTAssertEqual(state.missions.first?.rev, 6)

        // A rename for a mission this client has never seen forces a snapshot.
        let unknown = Fixtures.decode(MissionSnapshot.self, """
        {"id":"mis_unknown","title":"未加载的群","workspace_key":"repo:unknown",
         "template_ref":"core/0.1","ledger_rev":0,"state":"active","rev":2,
         "created_at":"2026-12-25T08:00:00Z","updated_at":"2026-12-25T08:22:00Z"}
        """)
        let unknownEvent = EventView(
            seq: 45, missionID: "mis_unknown", kind: "mission.updated", entityRef: "mis_unknown",
            entityRev: 2, opID: nil, projection: Fixtures.jsonValue(unknown),
            at: "2026-12-25T08:22:00Z"
        )
        let unknownEffects = PigeonReducer.apply(
            events: [unknownEvent], streamID: "stream-alpha", highWater: 45, to: &state
        )
        XCTAssertTrue(unknownEffects.snapshotRefresh)
    }

    func testMissionDeletedEventClearsMissionSessionsGatesAndMessages() {
        var state = seededState()
        _ = PigeonReducer.apply(messageList: Fixtures.messageList(), to: &state)
        XCTAssertEqual(state.messagesByMission["mis_alpha"]?.count, 7)
        XCTAssertFalse(state.gates.isEmpty)
        XCTAssertFalse(state.sessions.isEmpty)

        let deletedEvent = EventView(
            seq: 43, missionID: "mis_alpha", kind: "mission.deleted", entityRef: "mis_alpha",
            entityRev: 6, opID: nil,
            projection: .object([
                "mission_id": .string("mis_alpha"), "rev": .number(6), "deleted": .bool(true),
            ]),
            at: "2026-12-25T08:20:00Z"
        )
        let effects = PigeonReducer.apply(
            events: [deletedEvent], streamID: "stream-alpha", highWater: 43, to: &state
        )
        XCTAssertTrue(state.missions.isEmpty)
        XCTAssertTrue(state.sessions.isEmpty)
        XCTAssertTrue(state.gates.isEmpty)
        XCTAssertNil(state.messagesByMission["mis_alpha"])
        XCTAssertFalse(effects.snapshotRefresh)
        XCTAssertEqual(state.cursor, 43)

        // A delete receipt (and any replayed event) is idempotent.
        let result = Fixtures.decode(
            MissionDeletedResult.self,
            #"{"mission_id":"mis_alpha","rev":6,"deleted":true}"#
        )
        PigeonReducer.apply(deletedMission: result, to: &state)
        PigeonReducer.apply(deletedMissionID: "mis_alpha", to: &state)
        XCTAssertTrue(state.missions.isEmpty)
        XCTAssertTrue(state.sessions.isEmpty)
        XCTAssertTrue(state.gates.isEmpty)
        XCTAssertNil(state.messagesByMission["mis_alpha"])
    }

    func testSameSecondProgressAndDoneKeepServerOrderAndHideCompletedSpinner() {
        var state = seededState()
        let progress = Fixtures.decode(MessageView.self, """
        {"id":"msg_b3bc5e03","mission_id":"mis_alpha","session_id":"ses_1",
         "author_id":"executor","kind":"report.progress",
         "body":{"kind":"progress","phase":"执行","text":"正在构建"},
         "created_at":"2026-12-30T04:00:00Z"}
        """)
        let done = Fixtures.decode(MessageView.self, """
        {"id":"msg_1dfb8999","mission_id":"mis_alpha","session_id":"ses_1",
         "author_id":"executor","kind":"report.done",
         "body":{"kind":"done","outcome":"完成任务","artifact_ids":[]},
         "created_at":"2026-12-30T04:00:00Z"}
        """)
        let list = MessageList(
            v: "0.1", streamID: "stream-alpha", missionID: "mis_alpha", limit: 100,
            highWater: 44, hasMore: false, messages: [progress, done]
        )
        _ = PigeonReducer.apply(messageList: list, to: &state)
        XCTAssertEqual(
            state.messagesByMission["mis_alpha"]?.map(\.id),
            ["msg_b3bc5e03", "msg_1dfb8999"],
            "the server's same-second millisecond order must beat lexicographic ids"
        )
        var visible = MessageStreamProjection.visibleMessages(
            from: state.messagesByMission["mis_alpha"] ?? [], sessions: state.sessions
        )
        XCTAssertEqual(visible.map(\.id), ["msg_1dfb8999"])
        XCTAssertFalse(visible.contains { message in
            message.kind == PigeonMessageKind.reportProgress
        })

        // Re-upserting the later done message must not push it behind the
        // earlier progress message within the same second.
        let doneEvent = Fixtures.messageAppendedEvent(seq: 43, message: done)
        _ = PigeonReducer.apply(
            events: [doneEvent], streamID: "stream-alpha", highWater: 43, to: &state
        )
        XCTAssertEqual(
            state.messagesByMission["mis_alpha"]?.map(\.id),
            ["msg_b3bc5e03", "msg_1dfb8999"]
        )
        visible = MessageStreamProjection.visibleMessages(
            from: state.messagesByMission["mis_alpha"] ?? [], sessions: state.sessions
        )
        XCTAssertEqual(visible.map(\.id), ["msg_1dfb8999"])

        // Without a server order map, the lifecycle rank still wins over the
        // lexicographically smaller done id.
        var eventState = seededState()
        let progressEvent = Fixtures.messageAppendedEvent(seq: 43, message: progress)
        let doneEvent44 = Fixtures.messageAppendedEvent(seq: 44, message: done)
        _ = PigeonReducer.apply(
            events: [doneEvent44, progressEvent],
            streamID: "stream-alpha", highWater: 44, to: &eventState
        )
        XCTAssertEqual(
            eventState.messagesByMission["mis_alpha"]?.map(\.id),
            ["msg_b3bc5e03", "msg_1dfb8999"]
        )
        PigeonReducer.upsertMessage(progress, into: &eventState)
        XCTAssertEqual(
            eventState.messagesByMission["mis_alpha"]?.map(\.id),
            ["msg_b3bc5e03", "msg_1dfb8999"]
        )
    }
}
