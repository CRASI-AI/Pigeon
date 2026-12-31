import Foundation

/// Pure, UI-independent state produced by replaying snapshots, message history
/// and the global event stream. The server remains the only source of truth:
/// nothing in this state machine evaluates approvals or predicts command
/// results.
public struct PigeonState: Equatable, Sendable {
    public var streamID: String = ""
    public var highWater: Int64 = 0
    /// Last global event sequence whose projection has been applied.
    public var cursor: Int64 = 0
    public var control: SnapshotControl?
    public var missions: [MissionSnapshot] = []
    public var sessions: [SessionSnapshot] = []
    public var gates: [String: GateSnapshot] = [:]
    public var roles: [RoleProfile] = []
    public var workspaceBindings: [WorkspaceBinding] = []
    public var messagesByMission: [String: [MessageView]] = [:]
    /// Server-authoritative message order captured from the latest history
    /// window of each mission. The wire timestamp has second resolution, so
    /// millisecond ordering inside one second must come from the server array.
    var serverMessageOrder: [String: [String: Int]] = [:]
    /// Exact-seq dedup; late/out-of-order events are still applied at most once.
    public var appliedSeqs: Set<Int64> = []

    public init() {}

    public var hasSnapshot: Bool { control != nil }
}

public struct PigeonReducerEffects: Equatable, Sendable {
    /// The stream_id changed; the caller must drop all state and reload a full
    /// snapshot (followed by history, then WS).
    public var streamReset = false
    /// Missions whose gate cards / report cards need a fresh history read.
    public var refreshMissionIDs: Set<String> = []
    /// Events changed snapshot-only projections (sessions etc.); refetch
    /// GET /v0/snapshot without moving the event cursor.
    public var snapshotRefresh = false

    public init(streamReset: Bool = false, refreshMissionIDs: Set<String> = [], snapshotRefresh: Bool = false) {
        self.streamReset = streamReset
        self.refreshMissionIDs = refreshMissionIDs
        self.snapshotRefresh = snapshotRefresh
    }
}

public enum PigeonReducer {
    // MARK: Snapshots and history

    @discardableResult
    public static func apply(snapshot: PigeonSnapshot, to state: inout PigeonState) -> PigeonReducerEffects {
        var effects = PigeonReducerEffects()
        if !state.streamID.isEmpty, state.streamID != snapshot.streamID {
            state = PigeonState()
            effects.streamReset = true
        }
        let freshStream = state.streamID.isEmpty
        state.streamID = snapshot.streamID
        state.highWater = max(state.highWater, snapshot.highWater)
        if let currentControl = state.control {
            if Self.isAtLeastAsNew(
                epoch: snapshot.control.epoch, rev: snapshot.control.rev, than: currentControl
            ) {
                state.control = snapshot.control
            }
        } else {
            state.control = snapshot.control
        }
        state.missions = mergeMissions(existing: state.missions, incoming: snapshot.missions)
        state.sessions = snapshot.sessions
        state.roles = sortedRoles(mergeRoles(existing: state.roles, incoming: snapshot.roles))
        state.workspaceBindings = sortedWorkspaceBindings(
            mergeWorkspaceBindings(
                existing: state.workspaceBindings, incoming: snapshot.workspaceBindings
            )
        )
        for gate in snapshot.gates {
            upsertGate(gate, into: &state)
        }
        if freshStream {
            // Initial hydration starts its WS subscription exactly at the
            // snapshot's high-water mark; message history itself never moves
            // the event cursor.
            state.cursor = snapshot.highWater
        }
        return effects
    }

    @discardableResult
    public static func apply(messageList: MessageList, to state: inout PigeonState) -> PigeonReducerEffects {
        var effects = PigeonReducerEffects()
        if !state.streamID.isEmpty, state.streamID != messageList.streamID {
            state = PigeonState()
            effects.streamReset = true
            return effects
        }
        if state.streamID.isEmpty { state.streamID = messageList.streamID }
        state.highWater = max(state.highWater, messageList.highWater)

        // Keep any already-known messages (union by id) while replacing bodies
        // with the server's newest window. The server returns messages ordered
        // by millisecond created_at, which the wire's second-resolution
        // created_at cannot express; keep that authoritative order per id.
        var serverOrder: [String: Int] = [:]
        for (index, message) in messageList.messages.enumerated() {
            serverOrder[message.id] = index
        }
        state.serverMessageOrder[messageList.missionID] = serverOrder
        var byID: [String: MessageView] = [:]
        for message in state.messagesByMission[messageList.missionID] ?? [] {
            byID[message.id] = message
        }
        for message in messageList.messages {
            byID[message.id] = message
        }
        state.messagesByMission[messageList.missionID] = sorted(
            Array(byID.values), serverOrder: serverOrder
        )

        // Gate cards carry a GateView body; once a gate has moved on (snapshot
        // or later gate.changed), never let an older history body overwrite it.
        for message in messageList.messages where message.kind == PigeonMessageKind.gateCard {
            guard let body = message.body.objectValue else { continue }
            var withMission = body
            if withMission["mission_id"] == nil {
                withMission["mission_id"] = .string(message.missionID)
            }
            if let gate = JSONValue.object(withMission).decoded(GateSnapshot.self) {
                upsertGate(gate, into: &state)
            }
        }
        return effects
    }

    // MARK: Event stream

    @discardableResult
    public static func apply(
        events: [EventView], streamID: String, highWater: Int64, to state: inout PigeonState
    ) -> PigeonReducerEffects {
        var effects = PigeonReducerEffects()
        if !state.streamID.isEmpty, state.streamID != streamID {
            state = PigeonState()
            effects.streamReset = true
            return effects
        }
        if state.streamID.isEmpty { state.streamID = streamID }
        state.highWater = max(state.highWater, highWater)

        for event in events.sorted(by: { lhs, rhs in lhs.seq < rhs.seq }) {
            if state.appliedSeqs.contains(event.seq) { continue }
            state.appliedSeqs.insert(event.seq)
            apply(event: event, to: &state, effects: &effects)
            state.cursor = max(state.cursor, event.seq)
        }
        return effects
    }

    @discardableResult
    public static func apply(frame: PigeonWSFrame, to state: inout PigeonState) -> PigeonReducerEffects {
        switch frame {
        case .hello(let hello):
            if state.streamID.isEmpty {
                state.streamID = hello.streamID
                return PigeonReducerEffects()
            }
            if state.streamID != hello.streamID {
                state = PigeonState()
                return PigeonReducerEffects(streamReset: true)
            }
            state.highWater = max(state.highWater, hello.highWater)
            return PigeonReducerEffects()
        case .events(let events):
            return apply(
                events: events.events, streamID: events.streamID,
                highWater: events.highWater, to: &state
            )
        case .heartbeat(let heartbeat):
            if let streamID = heartbeat.streamID, !streamID.isEmpty,
               !state.streamID.isEmpty, streamID != state.streamID {
                state = PigeonState()
                return PigeonReducerEffects(streamReset: true)
            }
            state.highWater = max(state.highWater, heartbeat.highWater)
            return PigeonReducerEffects()
        case .unknown:
            return PigeonReducerEffects()
        }
    }

    private static func apply(event: EventView, to state: inout PigeonState, effects: inout PigeonReducerEffects) {
        // Every mission-scoped broadcast carries the authoritative mission
        // revision at the projection's top level. Merge it monotonically
        // before the event-specific branches so any kind (including events
        // added later, such as dispatch.recorded or gate.*) keeps the local
        // revision current, while an older or malformed value never rolls it
        // back and the branches below cannot lower it either.
        applyMissionRev(from: event, to: &state)
        switch event.kind {
        case "message.appended":
            if let projection = event.projection?.objectValue,
               let messageValue = projection["message"],
               let message = messageValue.decoded(MessageView.self) {
                upsertMessage(message, into: &state)
            } else if let missionID = event.missionID, !missionID.isEmpty {
                // report.* payloads only carry message_id/kind in the event;
                // the authoritative full card comes from the message endpoint.
                effects.refreshMissionIDs.insert(missionID)
            }
        case "gate.created", "gate.attached", "gate.reused":
            if let gate = gateFrom(projection: event.projection, missionID: event.missionID ?? "") {
                upsertGate(gate, into: &state)
                if !gate.missionID.isEmpty { effects.refreshMissionIDs.insert(gate.missionID) }
            }
            effects.snapshotRefresh = true
        case "gate.changed", "gate.consumed", "gate.expired":
            if let gate = gateFrom(projection: event.projection, missionID: event.missionID ?? "") {
                upsertGate(gate, into: &state)
            }
            effects.snapshotRefresh = true
        case "control.stopped", "control.rearmed":
            applyControlProjection(event.projection?.objectValue, kind: event.kind, to: &state)
            effects.snapshotRefresh = true
        case "mission.created":
            if let projection = event.projection?.objectValue, !event.entityRef.isEmpty,
               !state.missions.contains(where: { mission in mission.id == event.entityRef }) {
                state.missions.append(MissionSnapshot(
                    id: event.entityRef,
                    title: projection["title"]?.stringValue ?? "",
                    workspaceKey: projection["workspace_key"]?.stringValue ?? "",
                    templateRef: projection["template_ref"]?.stringValue ?? "",
                    ledgerRev: 0, state: "active", rev: event.entityRev,
                    createdAt: event.at, updatedAt: event.at
                ))
            }
        case "mission.updated":
            if let mission = event.projection?.decoded(MissionSnapshot.self),
               let index = state.missions.firstIndex(where: { candidate in candidate.id == mission.id }) {
                if state.missions[index].rev <= mission.rev {
                    state.missions[index] = mission
                }
            } else {
                // A projection that cannot be matched to a loaded mission means
                // this client missed its creation; refetch the snapshot.
                effects.snapshotRefresh = true
            }
        case "mission.archived":
            if let mission = event.projection?.decoded(MissionSnapshot.self) {
                apply(archivedMission: mission, to: &state)
            } else if !event.entityRef.isEmpty,
                      let index = state.missions.firstIndex(where: { mission in mission.id == event.entityRef }) {
                let current = state.missions[index]
                apply(archivedMission: MissionSnapshot(
                    id: current.id, title: current.title, workspaceKey: current.workspaceKey,
                    templateRef: current.templateRef, ledgerRev: current.ledgerRev, state: "archived",
                    rev: max(current.rev, event.entityRev), createdAt: current.createdAt,
                    updatedAt: event.at
                ), to: &state)
            }
            effects.snapshotRefresh = true
        case "mission.deleted":
            let projectionMissionID = event.projection?.objectValue?["mission_id"]?.stringValue ?? ""
            let missionID: String
            if !event.entityRef.isEmpty {
                missionID = event.entityRef
            } else if !projectionMissionID.isEmpty {
                missionID = projectionMissionID
            } else {
                missionID = event.missionID ?? ""
            }
            if !missionID.isEmpty {
                apply(deletedMissionID: missionID, to: &state)
            }
        case "session.attached", "session.updated", "run.created", "dispatch.recorded":
            effects.snapshotRefresh = true
        case "session.detached":
            if let detached = event.projection?.decoded(SessionDetachedResult.self) {
                apply(detachedSession: detached, to: &state)
            }
            effects.snapshotRefresh = true
        case "role.upserted":
            if let role = event.projection?.decoded(RoleProfile.self) {
                apply(upsertedRole: role, to: &state)
            } else {
                effects.snapshotRefresh = true
            }
        case "role.deleted":
            let projectionSlot = event.projection?.objectValue?["slot"]?.stringValue ?? ""
            let slot = event.entityRef.isEmpty ? projectionSlot : event.entityRef
            if !slot.isEmpty {
                apply(deletedRoleSlot: slot, to: &state)
            }
        case "workspace.upserted":
            if let binding = event.projection?.decoded(WorkspaceBinding.self) {
                apply(upsertedWorkspaceBinding: binding, to: &state)
            } else {
                effects.snapshotRefresh = true
            }
        case "workspace.deleted":
            let projectionKey = event.projection?.objectValue?["workspace_key"]?.stringValue ?? ""
            let key = event.entityRef.isEmpty ? projectionKey : event.entityRef
            if !key.isEmpty {
                apply(deletedWorkspaceKey: key, to: &state)
            }
        default:
            break
        }
    }

    /// Merge the top-level integer `mission_rev` carried by an event
    /// projection into the already-loaded mission. Missing, non-integer and
    /// older values are ignored; the rest of the mission snapshot is kept.
    private static func applyMissionRev(from event: EventView, to state: inout PigeonState) {
        guard let projection = event.projection?.objectValue,
              let incoming = integerMissionRev(projection["mission_rev"]) else { return }
        let missionID = resolveMissionID(for: event, projection: projection, in: state)
        guard !missionID.isEmpty,
              let index = state.missions.firstIndex(where: { mission in mission.id == missionID })
        else { return }
        let current = state.missions[index]
        guard incoming > current.rev else { return }
        state.missions[index] = MissionSnapshot(
            id: current.id, title: current.title, workspaceKey: current.workspaceKey,
            templateRef: current.templateRef, ledgerRev: current.ledgerRev, state: current.state,
            rev: incoming, createdAt: current.createdAt, updatedAt: current.updatedAt
        )
    }

    /// Resolve the mission an event projection belongs to: the event envelope
    /// mission first, then the projection's own mission_id, then an entityRef
    /// that names a mission this client has loaded.
    private static func resolveMissionID(
        for event: EventView, projection: [String: JSONValue], in state: PigeonState
    ) -> String {
        if let missionID = event.missionID, !missionID.isEmpty { return missionID }
        if let projected = projection["mission_id"]?.stringValue, !projected.isEmpty {
            return projected
        }
        if !event.entityRef.isEmpty,
           state.missions.contains(where: { mission in mission.id == event.entityRef }) {
            return event.entityRef
        }
        return ""
    }

    /// JSON numbers are stored as Double. Only non-negative exact integers
    /// that are safely representable are accepted so a fractional value such
    /// as 12.5 never truncates into 12 and huge values never trap `Int64`.
    private static func integerMissionRev(_ value: JSONValue?) -> Int64? {
        guard let value, case .number(let raw) = value else { return nil }
        guard raw.isFinite, raw.rounded() == raw,
              raw >= 0, raw <= 9_007_199_254_740_991.0 else { return nil }
        return Int64(raw)
    }

    private static func applyControlProjection(
        _ projection: [String: JSONValue]?, kind: String, to state: inout PigeonState
    ) {
        guard let projection else { return }
        let current = state.control ?? SnapshotControl(streamID: state.streamID, epoch: 0, stopped: false, rev: 0)
        let epoch = projection["epoch"]?.int64Value ?? current.epoch
        let rev = projection["rev"]?.int64Value ?? current.rev
        let stopped = projection["stopped"]?.boolValue ?? (kind == "control.stopped")
        if let existing = state.control,
           !isAtLeastAsNew(epoch: epoch, rev: rev, than: existing) {
            return
        }
        state.control = SnapshotControl(streamID: current.streamID, epoch: epoch, stopped: stopped, rev: rev)
    }

    private static func gateFrom(projection: JSONValue?, missionID: String) -> GateSnapshot? {
        guard let projection, var object = projection.objectValue else { return nil }
        if object["mission_id"] == nil, !missionID.isEmpty {
            object["mission_id"] = .string(missionID)
        }
        return JSONValue.object(object).decoded(GateSnapshot.self)?.withMissionID(missionID)
    }

    // MARK: Server receipts (authoritative results, not optimistic guesses)

    public static func apply(createdMission mission: MissionSnapshot, to state: inout PigeonState) {
        if let index = state.missions.firstIndex(where: { candidate in candidate.id == mission.id }) {
            guard mission.rev >= state.missions[index].rev else { return }
            state.missions[index] = mission
        } else {
            state.missions.append(mission)
        }
    }

    /// Apply an authoritative rename receipt. The server already advanced the
    /// mission revision, so a late receipt must never roll the title back.
    public static func apply(renamedMission mission: MissionSnapshot, to state: inout PigeonState) {
        if let index = state.missions.firstIndex(where: { candidate in candidate.id == mission.id }) {
            if state.missions[index].rev > mission.rev { return }
            state.missions[index] = mission
        } else {
            state.missions.append(mission)
        }
    }

    /// Apply an authoritative archive receipt or event projection. The
    /// server also ends every active session of the mission in the same
    /// transaction, so the local active-session list drops them immediately.
    public static func apply(archivedMission mission: MissionSnapshot, to state: inout PigeonState) {
        if let index = state.missions.firstIndex(where: { candidate in candidate.id == mission.id }) {
            if state.missions[index].rev > mission.rev { return }
            state.missions[index] = mission
        } else {
            state.missions.append(mission)
        }
        state.sessions.removeAll { session in session.missionID == mission.id }
    }

    /// Apply a permanent-delete receipt or event. Every client-side projection
    /// keyed by the mission is removed; the server remains the source of truth
    /// for the event log itself.
    public static func apply(deletedMissionID missionID: String, to state: inout PigeonState) {
        guard !missionID.isEmpty else { return }
        state.missions.removeAll { mission in mission.id == missionID }
        state.sessions.removeAll { session in session.missionID == missionID }
        state.gates = state.gates.filter { entry in entry.value.missionID != missionID }
        state.messagesByMission.removeValue(forKey: missionID)
        state.serverMessageOrder.removeValue(forKey: missionID)
    }

    public static func apply(deletedMission result: MissionDeletedResult, to state: inout PigeonState) {
        apply(deletedMissionID: result.missionID, to: &state)
    }

    /// Apply the authoritative `bind_session` receipt. Snapshot sessions only
    /// contain active generations, so the previous active generation of this
    /// mission seat is retired locally before the mounted session is inserted.
    public static func apply(attachedSession session: SessionSnapshot, to state: inout PigeonState) {
        state.sessions.removeAll { existing in
            existing.missionID == session.missionID &&
                (existing.id == session.id || (existing.slot == session.slot && existing.active))
        }
        if session.active {
            state.sessions.append(session)
        }
    }

    /// Apply the authoritative `unbind_session` receipt or the matching
    /// `session.detached` event projection. The role's active session
    /// projection is retired immediately and the mission revision advances so
    /// the next command does not race the event-driven snapshot refresh.
    public static func apply(detachedSession result: SessionDetachedResult, to state: inout PigeonState) {
        guard !result.missionID.isEmpty else { return }
        // Check the authoritative mission revision before any side effect: a
        // late receipt from an older bind generation must not retire the newer
        // active session or advance the revision.
        guard let index = state.missions.firstIndex(where: { mission in
            mission.id == result.missionID
        }) else { return }
        let current = state.missions[index]
        guard result.rev >= current.rev else { return }
        state.sessions.removeAll { existing in
            existing.missionID == result.missionID &&
                existing.slot == result.slot && existing.active
        }
        guard result.rev > current.rev else { return }
        state.missions[index] = MissionSnapshot(
            id: current.id, title: current.title, workspaceKey: current.workspaceKey,
            templateRef: current.templateRef, ledgerRev: current.ledgerRev, state: current.state,
            rev: result.rev, createdAt: current.createdAt, updatedAt: current.updatedAt
        )
    }

    public static func apply(postResult result: PostMessageResult, to state: inout PigeonState) {
        if let index = state.missions.firstIndex(where: { candidate in candidate.id == result.message.missionID }) {
            let current = state.missions[index]
            if result.rev > current.rev {
                state.missions[index] = MissionSnapshot(
                    id: current.id, title: current.title, workspaceKey: current.workspaceKey,
                    templateRef: current.templateRef, ledgerRev: current.ledgerRev, state: current.state,
                    rev: result.rev, createdAt: current.createdAt, updatedAt: current.updatedAt
                )
            }
        }
        upsertMessage(result.message, into: &state)
    }

    public static func apply(gate: GateSnapshot, to state: inout PigeonState) {
        var incoming = gate
        if incoming.missionID.isEmpty, let existing = state.gates[incoming.gateID] {
            incoming = incoming.withMissionID(existing.missionID)
        }
        upsertGate(incoming, into: &state)
    }

    public static func apply(control: ControlView, to state: inout PigeonState) {
        if let current = state.control,
           !isAtLeastAsNew(epoch: control.epoch, rev: control.rev, than: current) {
            return
        }
        state.control = SnapshotControl(
            streamID: control.streamID, epoch: control.epoch, stopped: control.stopped, rev: control.rev
        )
    }

    public static func apply(stop: StopResponse, to state: inout PigeonState) {
        if let current = state.control,
           !isAtLeastAsNew(epoch: stop.epoch, rev: stop.rev, than: current) {
            return
        }
        state.control = SnapshotControl(
            streamID: stop.streamID, epoch: stop.epoch, stopped: stop.stopped, rev: stop.rev
        )
    }

    public static func apply(upsertedRole role: RoleProfile, to state: inout PigeonState) {
        if let index = state.roles.firstIndex(where: { existing in existing.slot == role.slot }) {
            if state.roles[index].rev > role.rev { return }
            state.roles[index] = role
        } else {
            state.roles.append(role)
        }
        state.roles = sortedRoles(state.roles)
    }

    public static func apply(deletedRoleSlot slot: String, to state: inout PigeonState) {
        state.roles.removeAll { role in role.slot == slot }
        state.roles = sortedRoles(state.roles)
    }

    public static func apply(upsertedWorkspaceBinding binding: WorkspaceBinding, to state: inout PigeonState) {
        if let index = state.workspaceBindings.firstIndex(where: { existing in existing.workspaceKey == binding.workspaceKey }) {
            if state.workspaceBindings[index].rev > binding.rev { return }
            state.workspaceBindings[index] = binding
        } else {
            state.workspaceBindings.append(binding)
        }
        state.workspaceBindings = sortedWorkspaceBindings(state.workspaceBindings)
    }

    public static func apply(deletedWorkspaceKey key: String, to state: inout PigeonState) {
        state.workspaceBindings.removeAll { binding in binding.workspaceKey == key }
    }

    // MARK: Upserts

    static func sorted(
        _ messages: [MessageView], serverOrder: [String: Int] = [:]
    ) -> [MessageView] {
        messages.sorted { lhs, rhs in
            if lhs.createdAt != rhs.createdAt { return lhs.createdAt < rhs.createdAt }
            if let lhsOrder = serverOrder[lhs.id], let rhsOrder = serverOrder[rhs.id],
               lhsOrder != rhsOrder {
                return lhsOrder < rhsOrder
            }
            let lhsRank = messageKindRank(lhs.kind)
            let rhsRank = messageKindRank(rhs.kind)
            if lhsRank != rhsRank { return lhsRank < rhsRank }
            return lhs.id < rhs.id
        }
    }

    private static func messageKindRank(_ kind: String) -> Int {
        switch kind {
        case PigeonMessageKind.commandDispatch:
            return 0
        case PigeonMessageKind.reportProgress:
            return 2
        case PigeonMessageKind.reportArtifact, PigeonMessageKind.reportReady:
            return 3
        case PigeonMessageKind.reportDone:
            return 4
        case PigeonMessageKind.gateCard:
            return 5
        default:
            return 1
        }
    }

    /// Control state is ordered by `(epoch, rev)`: a newer epoch always wins,
    /// and within one epoch a higher revision wins. Equal identifiers are
    /// idempotent and accepted so snapshot/event copies converge.
    private static func isAtLeastAsNew(
        epoch: Int64, rev: Int64, than current: SnapshotControl
    ) -> Bool {
        if epoch != current.epoch { return epoch > current.epoch }
        return rev >= current.rev
    }

    /// Entity-level merge for snapshots: never let a snapshot replace an
    /// already accepted newer version of the same entity. Entities absent from
    /// the snapshot are retained (they may have arrived through a command
    /// receipt after the snapshot was generated); the identity is still
    /// cleared by delete events/receipts and stream resets.
    private static func mergeMissions(
        existing: [MissionSnapshot], incoming: [MissionSnapshot]
    ) -> [MissionSnapshot] {
        var existingByID: [String: MissionSnapshot] = [:]
        existingByID.reserveCapacity(existing.count)
        for mission in existing where existingByID[mission.id] == nil {
            existingByID[mission.id] = mission
        }
        var incomingIDs: Set<String> = []
        var merged: [MissionSnapshot] = []
        merged.reserveCapacity(max(existing.count, incoming.count))
        for mission in incoming {
            incomingIDs.insert(mission.id)
            if let current = existingByID[mission.id], current.rev > mission.rev {
                merged.append(current)
            } else {
                merged.append(mission)
            }
        }
        for mission in existing where !incomingIDs.contains(mission.id) {
            merged.append(mission)
        }
        return merged
    }

    private static func mergeRoles(
        existing: [RoleProfile], incoming: [RoleProfile]
    ) -> [RoleProfile] {
        var existingBySlot: [String: RoleProfile] = [:]
        for role in existing where existingBySlot[role.slot] == nil {
            existingBySlot[role.slot] = role
        }
        var incomingSlots: Set<String> = []
        var merged: [RoleProfile] = []
        for role in incoming {
            incomingSlots.insert(role.slot)
            if let current = existingBySlot[role.slot], current.rev > role.rev {
                merged.append(current)
            } else {
                merged.append(role)
            }
        }
        for role in existing where !incomingSlots.contains(role.slot) {
            merged.append(role)
        }
        return merged
    }

    private static func mergeWorkspaceBindings(
        existing: [WorkspaceBinding], incoming: [WorkspaceBinding]
    ) -> [WorkspaceBinding] {
        var existingByKey: [String: WorkspaceBinding] = [:]
        for binding in existing where existingByKey[binding.workspaceKey] == nil {
            existingByKey[binding.workspaceKey] = binding
        }
        var incomingKeys: Set<String> = []
        var merged: [WorkspaceBinding] = []
        for binding in incoming {
            incomingKeys.insert(binding.workspaceKey)
            if let current = existingByKey[binding.workspaceKey], current.rev > binding.rev {
                merged.append(current)
            } else {
                merged.append(binding)
            }
        }
        for binding in existing where !incomingKeys.contains(binding.workspaceKey) {
            merged.append(binding)
        }
        return merged
    }

    private static func sortedRoles(_ roles: [RoleProfile]) -> [RoleProfile] {
        roles.sorted { lhs, rhs in
            if lhs.sortOrder != rhs.sortOrder { return lhs.sortOrder < rhs.sortOrder }
            return lhs.slot < rhs.slot
        }
    }

    private static func sortedWorkspaceBindings(_ bindings: [WorkspaceBinding]) -> [WorkspaceBinding] {
        bindings.sorted { lhs, rhs in lhs.workspaceKey < rhs.workspaceKey }
    }

    static func upsertMessage(_ message: MessageView, into state: inout PigeonState) {
        var list = state.messagesByMission[message.missionID] ?? []
        if let index = list.firstIndex(where: { existing in existing.id == message.id }) {
            list[index] = message
        } else {
            list.append(message)
        }
        state.messagesByMission[message.missionID] = sorted(
            list, serverOrder: state.serverMessageOrder[message.missionID] ?? [:]
        )
    }

    private static func upsertGate(_ gate: GateSnapshot, into state: inout PigeonState) {
        if gate.missionID.isEmpty { return }
        if let existing = state.gates[gate.gateID], existing.rev > gate.rev { return }
        state.gates[gate.gateID] = gate
    }
}
