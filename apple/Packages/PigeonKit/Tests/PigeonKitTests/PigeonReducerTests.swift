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

    // MARK: Wave 7a-2 mission revision from event projections

    private func missionRevEvent(
        seq: Int64, kind: String, missionRev: JSONValue?,
        missionID: String? = "mis_alpha", entityRef: String = "mis_alpha",
        projection: [String: JSONValue] = [:]
    ) -> EventView {
        var object = projection
        if let missionRev { object["mission_rev"] = missionRev }
        return EventView(
            seq: seq, missionID: missionID, kind: kind, entityRef: entityRef,
            entityRev: 1, opID: nil, projection: .object(object),
            at: "2026-12-25T08:00:30Z"
        )
    }

    private func attachedSessionProjection(
        id: String = "ses_reviewer", slot: String = "reviewer"
    ) -> [String: JSONValue] {
        let session = SessionSnapshot(
            id: id, missionID: "mis_alpha", slot: slot, generation: 3,
            active: true, actorID: "actor-\(slot)", state: "idle", runID: nil,
            activeTurnID: nil, rev: 2, updatedAt: "2026-12-25T08:00:30Z",
            nativeRef: "session-\(slot)-1"
        )
        return Fixtures.jsonValue(session).objectValue ?? [:]
    }

    func testMissionRevAdvancesMonotonicallyForEveryBroadcastEventShape() {
        var state = seededState()
        XCTAssertEqual(state.missions.first?.rev, 5)

        // 1. message.appended with an embedded full message advances to 6.
        let chat = Fixtures.messageList().messages[0]
        let appended = EventView(
            seq: 43, missionID: "mis_alpha", kind: "message.appended", entityRef: chat.id,
            entityRev: 1, opID: nil,
            projection: .object(["message": Fixtures.jsonValue(chat), "mission_rev": .number(6)]),
            at: "2026-12-25T08:00:10Z"
        )
        var effects = PigeonReducer.apply(
            events: [appended], streamID: "stream-alpha", highWater: 43, to: &state
        )
        XCTAssertEqual(state.missions.first?.rev, 6)
        XCTAssertTrue(
            state.messagesByMission["mis_alpha"]?.contains { message in message.id == chat.id } ?? false
        )
        XCTAssertTrue(effects.refreshMissionIDs.isEmpty)

        // 2. message.appended without an embedded message still updates rev to 7
        //    and still requests the authoritative history refresh.
        let report = missionRevEvent(
            seq: 44, kind: "message.appended", missionRev: .number(7),
            entityRef: "msg_report",
            projection: ["message_id": .string("msg_report"), "kind": .string("report.done")]
        )
        effects = PigeonReducer.apply(
            events: [report], streamID: "stream-alpha", highWater: 44, to: &state
        )
        XCTAssertEqual(state.missions.first?.rev, 7)
        XCTAssertEqual(effects.refreshMissionIDs, ["mis_alpha"])
        XCTAssertFalse(
            state.messagesByMission["mis_alpha"]?.contains { message in
                message.id == "msg_report"
            } ?? false
        )

        // 3. session.attached advances to 8.
        var attachedProjection = attachedSessionProjection()
        attachedProjection["mission_rev"] = .number(8)
        let attached = missionRevEvent(
            seq: 45, kind: "session.attached", missionRev: nil,
            entityRef: "ses_reviewer", projection: attachedProjection
        )
        effects = PigeonReducer.apply(
            events: [attached], streamID: "stream-alpha", highWater: 45, to: &state
        )
        XCTAssertEqual(state.missions.first?.rev, 8)
        XCTAssertTrue(effects.snapshotRefresh)

        // 4. session.detached advances to 9 (legacy rev field present as well).
        let detached = missionRevEvent(
            seq: 46, kind: "session.detached", missionRev: nil,
            projection: [
                "mission_id": .string("mis_alpha"), "slot": .string("executor"),
                "detached": .bool(true), "rev": .number(9), "mission_rev": .number(9),
            ]
        )
        effects = PigeonReducer.apply(
            events: [detached], streamID: "stream-alpha", highWater: 46, to: &state
        )
        XCTAssertEqual(state.missions.first?.rev, 9)
        XCTAssertTrue(effects.snapshotRefresh)
        XCTAssertTrue(state.sessions.isEmpty, "fixture executor session must be retired by detached")

        // 5. ledger.appended advances to 10.
        let ledger = missionRevEvent(
            seq: 47, kind: "ledger.appended", missionRev: .number(10), entityRef: "ledger:1",
            projection: [
                "n": .number(1), "kind": .string("decision"),
                "item_key": .string("scope:alpha"), "supersedes_n": .number(0),
            ]
        )
        effects = PigeonReducer.apply(
            events: [ledger], streamID: "stream-alpha", highWater: 47, to: &state
        )
        XCTAssertEqual(state.missions.first?.rev, 10)

        // 6. dispatch.recorded (a 7a-1 event shape) advances to 11.
        let dispatch = missionRevEvent(
            seq: 48, kind: "dispatch.recorded", missionRev: .number(11), entityRef: "op_1",
            projection: [
                "mission_id": .string("mis_alpha"), "operation_id": .string("op_1"),
                "slot": .string("reviewer"),
            ]
        )
        effects = PigeonReducer.apply(
            events: [dispatch], streamID: "stream-alpha", highWater: 48, to: &state
        )
        XCTAssertEqual(state.missions.first?.rev, 11)
        XCTAssertTrue(effects.snapshotRefresh)

        // 7. gate.created advances to 12 while still upserting the gate.
        var gateCreatedProjection =
            Fixtures.decode(JSONValue.self, Fixtures.gateViewJSON).objectValue ?? [:]
        gateCreatedProjection["mission_rev"] = .number(12)
        let gateCreated = missionRevEvent(
            seq: 49, kind: "gate.created", missionRev: nil,
            entityRef: "gate_2", projection: gateCreatedProjection
        )
        effects = PigeonReducer.apply(
            events: [gateCreated], streamID: "stream-alpha", highWater: 49, to: &state
        )
        XCTAssertEqual(state.missions.first?.rev, 12)
        XCTAssertEqual(state.gates["gate_2"]?.missionID, "mis_alpha")
        XCTAssertEqual(state.gates["gate_2"]?.kind, "risk")
        XCTAssertTrue(effects.refreshMissionIDs.contains("mis_alpha"))
        XCTAssertTrue(effects.snapshotRefresh)

        // 8. gate.consumed advances to 13 while still updating the gate state.
        let consumedJSON = """
        {"gate_id":"gate_1","kind":"plan","state":"approved","rev":3,"blocked":false,
         "subject":"subject-alpha","question":"Approve plan?","options":["yes","no"],
         "reply_text":"go","selected_option":"yes","decision":"approve"}
        """
        var gateConsumedProjection =
            Fixtures.decode(JSONValue.self, consumedJSON).objectValue ?? [:]
        gateConsumedProjection["mission_rev"] = .number(13)
        let gateConsumed = missionRevEvent(
            seq: 50, kind: "gate.consumed", missionRev: nil,
            entityRef: "gate_1", projection: gateConsumedProjection
        )
        effects = PigeonReducer.apply(
            events: [gateConsumed], streamID: "stream-alpha", highWater: 50, to: &state
        )
        XCTAssertEqual(state.missions.first?.rev, 13)
        XCTAssertEqual(state.gates["gate_1"]?.state, "approved")
        XCTAssertEqual(state.gates["gate_1"]?.rev, 3)
        XCTAssertTrue(effects.snapshotRefresh)
        XCTAssertEqual(state.cursor, 50)
    }

    func testStaleMissingAndNonIntegerMissionRevNeverRollBack() {
        var state = seededState()
        let chat = Fixtures.messageList().messages[0]
        let advance = EventView(
            seq: 43, missionID: "mis_alpha", kind: "message.appended", entityRef: chat.id,
            entityRev: 1, opID: nil,
            projection: .object(["message": Fixtures.jsonValue(chat), "mission_rev": .number(8)]),
            at: "2026-12-25T08:00:10Z"
        )
        _ = PigeonReducer.apply(
            events: [advance], streamID: "stream-alpha", highWater: 43, to: &state
        )
        XCTAssertEqual(state.missions.first?.rev, 8)

        // An older broadcast must not roll the revision back, but its own
        // event handling (history refresh) must still run.
        let olderReport = missionRevEvent(
            seq: 44, kind: "message.appended", missionRev: .number(6),
            entityRef: "msg_old",
            projection: ["message_id": .string("msg_old"), "kind": .string("report.done")]
        )
        var effects = PigeonReducer.apply(
            events: [olderReport], streamID: "stream-alpha", highWater: 44, to: &state
        )
        XCTAssertEqual(state.missions.first?.rev, 8)
        XCTAssertEqual(effects.refreshMissionIDs, ["mis_alpha"])

        // A missing mission_rev leaves the revision alone; the detached branch
        // still retires the session and requests a snapshot refresh.
        let noRevDetached = missionRevEvent(
            seq: 45, kind: "session.detached", missionRev: nil,
            projection: [
                "mission_id": .string("mis_alpha"), "slot": .string("executor"),
                "detached": .bool(true), "rev": .number(8),
            ]
        )
        effects = PigeonReducer.apply(
            events: [noRevDetached], streamID: "stream-alpha", highWater: 45, to: &state
        )
        XCTAssertEqual(state.missions.first?.rev, 8)
        XCTAssertTrue(state.sessions.isEmpty)
        XCTAssertTrue(effects.snapshotRefresh)

        // Non-integer mission_rev values are ignored. In particular 12.5 must
        // not be truncated to 12, and JSON null must read as missing.
        let nonIntegers: [(Int64, JSONValue)] = [
            (46, .string("9")), (47, .number(12.5)), (48, .bool(true)),
            (49, .null), (50, .number(1e30)),
        ]
        for (seq, value) in nonIntegers {
            let bogus = missionRevEvent(
                seq: seq, kind: "dispatch.recorded", missionRev: value,
                entityRef: "op_\(seq)"
            )
            effects = PigeonReducer.apply(
                events: [bogus], streamID: "stream-alpha", highWater: seq, to: &state
            )
            XCTAssertEqual(
                state.missions.first?.rev, 8,
                "non-integer mission_rev \(value) must not move the revision"
            )
            XCTAssertTrue(effects.snapshotRefresh)
        }

        // When both rev and mission_rev are present and disagree, the final
        // revision is their maximum.
        let higherMissionRev = missionRevEvent(
            seq: 51, kind: "session.detached", missionRev: nil,
            projection: [
                "mission_id": .string("mis_alpha"), "slot": .string("executor"),
                "detached": .bool(true), "rev": .number(7), "mission_rev": .number(9),
            ]
        )
        _ = PigeonReducer.apply(
            events: [higherMissionRev], streamID: "stream-alpha", highWater: 51, to: &state
        )
        XCTAssertEqual(state.missions.first?.rev, 9)

        let higherLegacyRev = missionRevEvent(
            seq: 52, kind: "session.detached", missionRev: nil,
            projection: [
                "mission_id": .string("mis_alpha"), "slot": .string("executor"),
                "detached": .bool(true), "rev": .number(10), "mission_rev": .number(8),
            ]
        )
        _ = PigeonReducer.apply(
            events: [higherLegacyRev], streamID: "stream-alpha", highWater: 52, to: &state
        )
        XCTAssertEqual(state.missions.first?.rev, 10)

        // An older gate.created still processes its gate while leaving the
        // newer mission revision untouched.
        var gateProjection =
            Fixtures.decode(JSONValue.self, Fixtures.gateViewJSON).objectValue ?? [:]
        gateProjection["mission_rev"] = .number(4)
        let staleGate = missionRevEvent(
            seq: 53, kind: "gate.created", missionRev: nil,
            entityRef: "gate_2", projection: gateProjection
        )
        effects = PigeonReducer.apply(
            events: [staleGate], streamID: "stream-alpha", highWater: 53, to: &state
        )
        XCTAssertEqual(state.missions.first?.rev, 10)
        XCTAssertEqual(state.gates["gate_2"]?.missionID, "mis_alpha")
        XCTAssertTrue(effects.refreshMissionIDs.contains("mis_alpha"))
    }

    func testMissionRevResolutionOrderAndDualDeviceDerivedExpectedRev() {
        var state = seededState()
        XCTAssertEqual(state.missions.first?.rev, 5)

        // event.missionID wins over a conflicting projection mission_id.
        let byEnvelope = missionRevEvent(
            seq: 43, kind: "dispatch.recorded", missionRev: .number(6),
            missionID: "mis_alpha", entityRef: "op_1",
            projection: ["mission_id": .string("mis_other")]
        )
        _ = PigeonReducer.apply(
            events: [byEnvelope], streamID: "stream-alpha", highWater: 43, to: &state
        )
        XCTAssertEqual(state.missions.first?.rev, 6)

        // projection.mission_id is used when the envelope has none.
        let byProjection = missionRevEvent(
            seq: 44, kind: "dispatch.recorded", missionRev: .number(7),
            missionID: nil, entityRef: "op_2",
            projection: ["mission_id": .string("mis_alpha")]
        )
        _ = PigeonReducer.apply(
            events: [byProjection], streamID: "stream-alpha", highWater: 44, to: &state
        )
        XCTAssertEqual(state.missions.first?.rev, 7)

        // entityRef is the last resort when it names a loaded mission.
        let byEntityRef = missionRevEvent(
            seq: 45, kind: "session.detached", missionRev: .number(8),
            missionID: nil, entityRef: "mis_alpha",
            projection: [
                "slot": .string("executor"), "detached": .bool(true), "rev": .number(8),
            ]
        )
        _ = PigeonReducer.apply(
            events: [byEntityRef], streamID: "stream-alpha", highWater: 45, to: &state
        )
        XCTAssertEqual(state.missions.first?.rev, 8)

        // Dual-device interleaving: A posts, B only applies A's broadcast
        // event (no snapshot reload), then B derives expected_rev for its
        // next command from the updated mission revision.
        let chat = Fixtures.messageList().messages[0]
        let fromA = EventView(
            seq: 46, missionID: "mis_alpha", kind: "message.appended", entityRef: chat.id,
            entityRev: 1, opID: nil,
            projection: .object(["message": Fixtures.jsonValue(chat), "mission_rev": .number(9)]),
            at: "2026-12-25T08:00:40Z"
        )
        _ = PigeonReducer.apply(
            events: [fromA], streamID: "stream-alpha", highWater: 46, to: &state
        )
        let mission = state.missions.first { mission in mission.id == "mis_alpha" }
        XCTAssertEqual(mission?.rev, 9)
        let expectedRev = mission?.rev ?? 0
        let nextCommand = DeviceCommand(
            msgID: "cmd_b_after_broadcast", action: CommandAction.post,
            expectedRev: expectedRev, missionID: "mis_alpha", text: "from B"
        )
        XCTAssertEqual(nextCommand.expectedRev, 9)
        XCTAssertNotEqual(nextCommand.expectedRev, 5, "pre-broadcast rev would hit STALE_REV")
    }

    // MARK: P1-06 monotonic command receipts

    private func missionSnapshot(
        id: String, title: String, rev: Int64, state: String = "active"
    ) -> MissionSnapshot {
        Fixtures.decode(MissionSnapshot.self, """
        {"id":"\(id)","title":"\(title)","workspace_key":"repo:\(id)",
         "template_ref":"core/0.1","ledger_rev":2,"state":"\(state)","rev":\(rev),
         "created_at":"2026-12-25T07:00:00Z","updated_at":"2026-12-25T07:30:00Z"}
        """)
    }

    func testPostResultNeverRollsBackMissionRevButStillUpsertsMessage() throws {
        var state = seededState()
        XCTAssertEqual(state.missions.first?.rev, 5)

        let newer = try JSONDecoder().decode(PostMessageResult.self, from: Data("""
        {"message":{"id":"msg_new","mission_id":"mis_alpha","author_id":"device:mac",
         "kind":"chat.human","body":{"text":"new"},"created_at":"2026-12-25T08:01:00Z"},
         "rev":12,"event_seq":51}
        """.utf8))
        PigeonReducer.apply(postResult: newer, to: &state)
        XCTAssertEqual(state.missions.first?.rev, 12)

        // A delayed receipt from before another device's write carries a lower
        // revision; it may still supply its message body but must not rewind
        // the mission revision.
        let late = try JSONDecoder().decode(PostMessageResult.self, from: Data("""
        {"message":{"id":"msg_late","mission_id":"mis_alpha","author_id":"device:mac",
         "kind":"chat.human","body":{"text":"late"},"created_at":"2026-12-25T08:01:01Z"},
         "rev":11,"event_seq":52}
        """.utf8))
        PigeonReducer.apply(postResult: late, to: &state)
        XCTAssertEqual(state.missions.first?.rev, 12, "late post receipt must not roll rev back")
        let ids = state.messagesByMission["mis_alpha"]?.map(\.id) ?? []
        XCTAssertTrue(ids.contains("msg_new"))
        XCTAssertTrue(ids.contains("msg_late"), "stale receipt still upserts its message")
    }

    func testCreatedMissionReceiptNeverOverwritesHigherRevision() {
        var state = seededState()
        let stale = missionSnapshot(id: "mis_alpha", title: "Stale", rev: 4)
        PigeonReducer.apply(createdMission: stale, to: &state)
        XCTAssertEqual(state.missions.first?.rev, 5)
        XCTAssertEqual(state.missions.first?.title, "Alpha mission")

        let newer = missionSnapshot(id: "mis_alpha", title: "Newer", rev: 6)
        PigeonReducer.apply(createdMission: newer, to: &state)
        XCTAssertEqual(state.missions.first?.rev, 6)
        XCTAssertEqual(state.missions.first?.title, "Newer")

        let beta = missionSnapshot(id: "mis_beta", title: "Beta", rev: 1)
        PigeonReducer.apply(createdMission: beta, to: &state)
        XCTAssertEqual(state.missions.map(\.id).sorted(), ["mis_alpha", "mis_beta"])
    }

    func testDetachedSessionReceiptChecksRevisionBeforeRemovingSessions() {
        var state = seededState()
        XCTAssertEqual(state.missions.first?.rev, 5)
        XCTAssertEqual(state.sessions.count, 1)

        let stale = SessionDetachedResult(
            missionID: "mis_alpha", slot: "executor", detached: true, rev: 4
        )
        PigeonReducer.apply(detachedSession: stale, to: &state)
        XCTAssertEqual(state.missions.first?.rev, 5)
        XCTAssertEqual(
            state.sessions.count, 1,
            "a stale detach receipt must not remove the newer active session"
        )

        let sameRev = SessionDetachedResult(
            missionID: "mis_alpha", slot: "executor", detached: true, rev: 5
        )
        PigeonReducer.apply(detachedSession: sameRev, to: &state)
        XCTAssertTrue(state.sessions.isEmpty, "same-revision receipt may retire the session")
        XCTAssertEqual(state.missions.first?.rev, 5)

        var rebound = seededState()
        let attached = SessionSnapshot(
            id: "ses_new", missionID: "mis_alpha", slot: "executor", generation: 3,
            active: true, actorID: "actor-executor", state: "active", runID: "run_2",
            activeTurnID: "trn_2", rev: 2, updatedAt: "2026-12-25T08:10:00Z"
        )
        PigeonReducer.apply(attachedSession: attached, to: &rebound)
        let newer = SessionDetachedResult(
            missionID: "mis_alpha", slot: "executor", detached: true, rev: 6
        )
        PigeonReducer.apply(detachedSession: newer, to: &rebound)
        XCTAssertEqual(rebound.missions.first?.rev, 6)
        XCTAssertTrue(rebound.sessions.isEmpty)
    }

    func testControlReceiptsMergeMonotonicallyByEpochAndRevision() {
        var state = seededState()
        XCTAssertEqual(state.control?.epoch, 3)
        XCTAssertEqual(state.control?.rev, 7)
        XCTAssertEqual(state.control?.stopped, false)

        // Same epoch, lower rev: stale stop receipt is ignored.
        PigeonReducer.apply(
            control: ControlView(
                streamID: "stream-alpha", epoch: 3, stopped: true, rev: 6, eventSeq: nil
            ),
            to: &state
        )
        XCTAssertEqual(state.control?.stopped, false)
        XCTAssertEqual(state.control?.rev, 7)

        // Older epoch with a huge rev still loses to the newer epoch.
        PigeonReducer.apply(
            control: ControlView(
                streamID: "stream-alpha", epoch: 2, stopped: true, rev: 99, eventSeq: nil
            ),
            to: &state
        )
        XCTAssertEqual(state.control?.epoch, 3)
        XCTAssertEqual(state.control?.stopped, false)

        // A newer epoch is accepted even with a lower rev.
        PigeonReducer.apply(
            control: ControlView(
                streamID: "stream-alpha", epoch: 4, stopped: true, rev: 1, eventSeq: nil
            ),
            to: &state
        )
        XCTAssertEqual(state.control?.epoch, 4)
        XCTAssertEqual(state.control?.rev, 1)
        XCTAssertEqual(state.control?.stopped, true)

        PigeonReducer.apply(
            control: ControlView(
                streamID: "stream-alpha", epoch: 4, stopped: false, rev: 2, eventSeq: nil
            ),
            to: &state
        )
        XCTAssertEqual(state.control?.stopped, false)
        XCTAssertEqual(state.control?.rev, 2)

        // Stale stop receipt from the same epoch is ignored.
        PigeonReducer.apply(
            stop: StopResponse(
                v: "0.1", status: "ok", streamID: "stream-alpha", epoch: 4,
                stopped: true, rev: 1, eventSeq: nil
            ),
            to: &state
        )
        XCTAssertEqual(state.control?.stopped, false)
        XCTAssertEqual(state.control?.rev, 2)

        // Same epoch, newer rev: accepted.
        PigeonReducer.apply(
            stop: StopResponse(
                v: "0.1", status: "ok", streamID: "stream-alpha", epoch: 4,
                stopped: true, rev: 3, eventSeq: nil
            ),
            to: &state
        )
        XCTAssertEqual(state.control?.stopped, true)
        XCTAssertEqual(state.control?.rev, 3)

        // Older epoch with a higher rev still loses.
        PigeonReducer.apply(
            stop: StopResponse(
                v: "0.1", status: "ok", streamID: "stream-alpha", epoch: 3,
                stopped: false, rev: 100, eventSeq: nil
            ),
            to: &state
        )
        XCTAssertEqual(state.control?.epoch, 4)
        XCTAssertEqual(state.control?.stopped, true)
    }

    func testArchivedEventWithoutProjectionNeverFabricatesHigherRev() {
        func archivedEvent(seq: Int64, entityRev: Int64) -> EventView {
            Fixtures.decode(EventView.self, """
            {"seq":\(seq),"mission_id":"mis_alpha","kind":"mission.archived",
             "entity_ref":"mis_alpha","entity_rev":\(entityRev),
             "at":"2026-12-25T08:20:00Z"}
            """)
        }

        var zeroRev = seededState()
        _ = PigeonReducer.apply(
            events: [archivedEvent(seq: 43, entityRev: 0)],
            streamID: "stream-alpha", highWater: 43, to: &zeroRev
        )
        XCTAssertEqual(zeroRev.missions.first?.state, "archived")
        XCTAssertEqual(
            zeroRev.missions.first?.rev, 5,
            "an archive event without a usable entity_rev must not invent current.rev + 1"
        )

        var lowerRev = seededState()
        _ = PigeonReducer.apply(
            events: [archivedEvent(seq: 43, entityRev: 3)],
            streamID: "stream-alpha", highWater: 43, to: &lowerRev
        )
        XCTAssertEqual(lowerRev.missions.first?.state, "archived")
        XCTAssertEqual(lowerRev.missions.first?.rev, 5)

        var higherRev = seededState()
        _ = PigeonReducer.apply(
            events: [archivedEvent(seq: 43, entityRev: 7)],
            streamID: "stream-alpha", highWater: 43, to: &higherRev
        )
        XCTAssertEqual(higherRev.missions.first?.state, "archived")
        XCTAssertEqual(higherRev.missions.first?.rev, 7)
    }

    // MARK: P1-07 same-generation snapshot merge

    func testSnapshotMergeKeepsHigherEntityRevisionsAndHighWater() {
        var state = seededState()
        PigeonReducer.apply(
            createdMission: missionSnapshot(id: "mis_alpha", title: "Local High", rev: 9),
            to: &state
        )
        let localRole = RoleProfile(
            slot: "alpha", displayName: "Local Role", sortOrder: 1, rev: 5
        )
        PigeonReducer.apply(upsertedRole: localRole, to: &state)
        let localBinding = WorkspaceBinding(
            workspaceKey: "repo:alpha", primaryPath: "/local", rev: 4
        )
        PigeonReducer.apply(upsertedWorkspaceBinding: localBinding, to: &state)
        let localGate = Fixtures.decode(GateSnapshot.self, """
        {"gate_id":"gate_1","mission_id":"mis_alpha","kind":"plan","state":"approved",
         "rev":6,"blocked":false,"subject":"subject-alpha"}
        """)
        PigeonReducer.apply(gate: localGate, to: &state)
        PigeonReducer.apply(
            control: ControlView(
                streamID: "stream-alpha", epoch: 4, stopped: true, rev: 10, eventSeq: nil
            ),
            to: &state
        )
        state.cursor = 50
        state.highWater = 60

        let snapshot = PigeonSnapshot(
            v: "0.1", streamID: "stream-alpha", highWater: 55,
            generatedAt: "2026-12-25T08:40:00Z",
            control: SnapshotControl(
                streamID: "stream-alpha", epoch: 4, stopped: false, rev: 9
            ),
            missions: [
                missionSnapshot(id: "mis_alpha", title: "Snapshot Lower", rev: 7),
                missionSnapshot(id: "mis_beta", title: "Snapshot Beta", rev: 1),
            ],
            sessions: [],
            gates: [
                Fixtures.decode(GateSnapshot.self, """
                {"gate_id":"gate_1","mission_id":"mis_alpha","kind":"plan",
                 "state":"invalidated","rev":5,"blocked":false,"subject":"subject-alpha"}
                """),
                Fixtures.decode(GateSnapshot.self, """
                {"gate_id":"gate_2","mission_id":"mis_beta","kind":"plan",
                 "state":"pending_human","rev":1,"blocked":true,"subject":"beta"}
                """),
            ],
            roles: [
                RoleProfile(slot: "alpha", displayName: "Snapshot Lower", sortOrder: 1, rev: 4),
                RoleProfile(slot: "beta", displayName: "Beta Role", sortOrder: 2, rev: 1),
            ],
            workspaceBindings: [
                WorkspaceBinding(workspaceKey: "repo:alpha", primaryPath: "/snapshot", rev: 3),
                WorkspaceBinding(workspaceKey: "repo:beta", primaryPath: "/beta", rev: 1),
            ]
        )
        let effects = PigeonReducer.apply(snapshot: snapshot, to: &state)
        XCTAssertFalse(effects.streamReset)
        XCTAssertEqual(state.highWater, 60, "highWater must never move backwards")
        XCTAssertEqual(state.cursor, 50, "same-stream snapshot refresh must not move cursor")

        let alpha = state.missions.first { mission in mission.id == "mis_alpha" }
        XCTAssertEqual(alpha?.rev, 9)
        XCTAssertEqual(alpha?.title, "Local High")
        XCTAssertEqual(
            state.missions.first { mission in mission.id == "mis_beta" }?.rev, 1
        )
        XCTAssertEqual(
            state.roles.first { role in role.slot == "alpha" }?.displayName, "Local Role"
        )
        XCTAssertEqual(
            state.roles.first { role in role.slot == "beta" }?.displayName, "Beta Role"
        )
        XCTAssertEqual(
            state.workspaceBindings.first { binding in binding.workspaceKey == "repo:alpha" }?.primaryPath,
            "/local"
        )
        XCTAssertEqual(
            state.workspaceBindings.first { binding in binding.workspaceKey == "repo:beta" }?.primaryPath,
            "/beta"
        )
        XCTAssertEqual(state.gates["gate_1"]?.rev, 6)
        XCTAssertEqual(state.gates["gate_1"]?.state, "approved")
        XCTAssertEqual(state.gates["gate_2"]?.rev, 1)
        XCTAssertEqual(state.control?.epoch, 4)
        XCTAssertEqual(state.control?.rev, 10)
        XCTAssertEqual(state.control?.stopped, true)

        // A snapshot with higher entity revisions replaces the local copies.
        let newer = PigeonSnapshot(
            v: "0.1", streamID: "stream-alpha", highWater: 56,
            generatedAt: "2026-12-25T08:41:00Z",
            control: SnapshotControl(
                streamID: "stream-alpha", epoch: 4, stopped: false, rev: 11
            ),
            missions: [missionSnapshot(id: "mis_alpha", title: "Server Higher", rev: 10)],
            sessions: [],
            gates: [],
            roles: [RoleProfile(slot: "alpha", displayName: "Server Role", sortOrder: 1, rev: 6)],
            workspaceBindings: [
                WorkspaceBinding(workspaceKey: "repo:alpha", primaryPath: "/server", rev: 5)
            ]
        )
        _ = PigeonReducer.apply(snapshot: newer, to: &state)
        XCTAssertEqual(
            state.missions.first { mission in mission.id == "mis_alpha" }?.title, "Server Higher"
        )
        XCTAssertEqual(
            state.roles.first { role in role.slot == "alpha" }?.displayName, "Server Role"
        )
        XCTAssertEqual(
            state.workspaceBindings.first { binding in binding.workspaceKey == "repo:alpha" }?.primaryPath,
            "/server"
        )
        XCTAssertEqual(state.control?.stopped, false)
        XCTAssertEqual(state.control?.rev, 11)
        XCTAssertEqual(state.highWater, 60)
    }
}
