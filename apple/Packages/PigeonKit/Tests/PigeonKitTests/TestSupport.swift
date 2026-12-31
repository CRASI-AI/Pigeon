import Foundation
@testable import PigeonKit

enum Fixtures {
    static let digestA = String(repeating: "a", count: 64)
    static let digestB = String(repeating: "b", count: 64)

    static let snapshotJSON = """
    {
      "v": "0.1",
      "stream_id": "stream-alpha",
      "high_water": 42,
      "generated_at": "2026-12-25T08:00:00Z",
      "control": {"stream_id": "stream-alpha", "epoch": 3, "stopped": false, "rev": 7},
      "missions": [
        {"id": "mis_alpha", "title": "Alpha mission", "workspace_key": "repo:alpha",
         "template_ref": "core/0.1", "ledger_rev": 2, "state": "active", "rev": 5,
         "created_at": "2026-12-25T07:00:00Z", "updated_at": "2026-12-25T07:30:00Z"}
      ],
      "sessions": [
        {"id": "ses_1", "mission_id": "mis_alpha", "slot": "executor", "generation": 2,
         "active": true, "actor_id": "actor-executor", "state": "active", "run_id": "run_1",
         "active_turn_id": "trn_1", "rev": 3, "updated_at": "2026-12-25T07:50:00Z"}
      ],
      "gates": [
        {"gate_id": "gate_1", "mission_id": "mis_alpha", "run_id": "run_1", "kind": "plan",
         "state": "pending_human", "rev": 2, "blocked": true, "subject": "subject-alpha",
         "expires_at": "2026-12-26T08:00:00Z", "question": "Approve plan?",
         "options": ["yes", "no"], "proposal_ref": "art_alpha", "reason": "Plan gate",
         "decision": "", "reply_text": "", "selected_option": ""}
      ]
    }
    """

    static let gateViewJSON = """
    {"gate_id": "gate_2", "kind": "risk", "state": "pending_human", "rev": 1,
     "blocked": true, "subject": "subject-two", "expires_at": "2026-12-26T08:00:00Z",
     "question": "Push to main?", "options": ["approve", "reject"],
     "proposal_ref": "art_beta", "reason": "Risk gate", "decision": "",
     "reply_text": "", "selected_option": ""}
    """

    static let gateCardJSON = """
    {"gate_id": "gate_1", "kind": "plan", "state": "pending_human", "rev": 2,
     "blocked": true, "subject": "subject-alpha", "expires_at": "2026-12-26T08:00:00Z",
     "question": "Approve plan?", "options": ["yes", "no"], "proposal_ref": "art_alpha",
     "reason": "Plan gate", "decision": "", "reply_text": "", "selected_option": ""}
    """

    static let messageListJSON = """
    {
      "v": "0.1", "stream_id": "stream-alpha", "mission_id": "mis_alpha", "limit": 100,
      "high_water": 44, "has_more": true,
      "messages": [
        {"id": "msg_chat", "mission_id": "mis_alpha", "author_id": "device:mac", "kind": "chat.human",
         "body": {"text": "hello from the group"}, "created_at": "2026-12-25T08:00:01Z"},
        {"id": "msg_gate", "mission_id": "mis_alpha", "author_id": "actor-executor", "kind": "gate.card",
         "body": \(gateCardJSON), "entity_ref": "gate_1", "created_at": "2026-12-25T08:00:02Z"},
        {"id": "msg_art", "mission_id": "mis_alpha", "author_id": "actor-executor", "kind": "report.artifact",
         "body": {"kind": "artifact", "digest": "\(digestA)", "media_type": "text/markdown", "size": 1234},
         "entity_ref": "art_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "created_at": "2026-12-25T08:00:03Z"},
        {"id": "msg_progress", "mission_id": "mis_alpha", "author_id": "actor-executor", "kind": "report.progress",
         "body": {"kind": "progress", "phase": "build", "text": "compiling"}, "created_at": "2026-12-25T08:00:04Z"},
        {"id": "msg_ready", "mission_id": "mis_alpha", "author_id": "actor-executor", "kind": "report.ready",
         "body": {"kind": "ready", "pack_digest": "\(digestB)", "scope_ref": "scope:alpha", "next_ref": "next:review"},
         "created_at": "2026-12-25T08:00:05Z"},
        {"id": "msg_done", "mission_id": "mis_alpha", "author_id": "actor-executor", "kind": "report.done",
         "body": {"kind": "done", "outcome": "green", "artifact_ids": ["art_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"]},
         "created_at": "2026-12-25T08:00:06Z"},
        {"id": "msg_dispatch", "mission_id": "mis_alpha", "author_id": "device:mac", "kind": "command.dispatch",
         "body": {"run_id": "run_1", "operation_id": "op_1", "slot": "reviewer", "objective_ref": "objective:review"},
         "created_at": "2026-12-25T08:00:07Z"}
      ]
    }
    """

    static func decode<T: Decodable>(_ type: T.Type, _ json: String) -> T {
        do { return try JSONDecoder().decode(type, from: Data(json.utf8)) }
        catch { fatalError("fixture decode \(T.self): \(error)") }
    }

    static func snapshot() -> PigeonSnapshot { decode(PigeonSnapshot.self, snapshotJSON) }
    static func messageList() -> MessageList { decode(MessageList.self, messageListJSON) }

    static func emptyMessageList(streamID: String = "stream-alpha", missionID: String = "mis_alpha",
                                 highWater: Int64 = 42) -> MessageList {
        MessageList(
            v: "0.1", streamID: streamID, missionID: missionID, limit: 100,
            highWater: highWater, hasMore: false, messages: []
        )
    }

    static func emptyEvents(streamID: String = "stream-alpha", after: Int64 = 42,
                            highWater: Int64 = 42) -> EventsBatch {
        EventsBatch(
            v: "0.1", streamID: streamID, after: after, highWater: highWater,
            hasMore: false, events: []
        )
    }

    static func emptyQuotaList() -> QuotaList {
        QuotaList(v: "0.1", generatedAt: "2026-12-25T08:00:00Z", quotas: [])
    }

    static func messageAppendedEvent(seq: Int64, message: MessageView) -> EventView {
        let projection: JSONValue = .object(["message": jsonValue(message)])
        return EventView(
            seq: seq, missionID: message.missionID, kind: "message.appended",
            entityRef: message.id, entityRev: 1, opID: nil, projection: projection,
            at: "2026-12-25T08:00:10Z"
        )
    }

    static func jsonValue<T: Encodable>(_ value: T) -> JSONValue {
        let data = try! JSONEncoder().encode(value)
        return try! JSONDecoder().decode(JSONValue.self, from: data)
    }

    static func wsFrame(_ json: String) -> PigeonWSFrame {
        decode(PigeonWSFrame.self, json)
    }
}

final class FakeHTTPTransport: PigeonHTTPTransport {
    enum Failure: Error { case unimplemented(String) }

    var baseURL: URL?
    var bearerToken: String?

    var snapshotCalls = 0
    var eventsCalls = 0
    var messageCalls = 0
    var commandCalls: [DeviceCommand] = []
    var stopCalls = 0
    var pairingEpochs: [UInt64] = []

    var snapshotHandler: (() async throws -> PigeonSnapshot)?
    var eventsHandler: ((Int64, Int) async throws -> EventsBatch)?
    var messagesHandler: ((String, Int) async throws -> MessageList)?
    var quotasHandler: (() async throws -> QuotaList)?
    var telemetryCalls = 0
    var telemetryHandler: (() async throws -> TelemetryList)?
    var scopedTelemetryHandler: ((String?) async throws -> TelemetryList)?
    var missionTelemetryCalls: [String] = []
    var missionTelemetryHandler: ((String) async throws -> MissionTelemetryList)?
    var workspaceSessionsCalls: [String] = []
    var workspaceSessionsHandler: ((String) async throws -> WorkspaceSessionList)?
    var commandHandler: ((DeviceCommand) async throws -> CommandResponse)?
    var stopHandler: ((String, String) async throws -> StopResponse)?
    var pairHandler: ((String, String, String) async throws -> PairCompleteResponse)?
    var artifactHandler: ((String, Int?) async throws -> ArtifactPreview)?
    var uploadHandler: ((String, String, Data) async throws -> UploadedAttachment)?
    var apnsUpdates: [String] = []
    var apnsHandler: ((String) async throws -> Void)?

    func setPairingEpoch(_ epoch: UInt64) {
        pairingEpochs.append(epoch)
    }

    func snapshot() async throws -> PigeonSnapshot {
        snapshotCalls += 1
        guard let snapshotHandler else { throw Failure.unimplemented("snapshot") }
        return try await snapshotHandler()
    }

    func events(after: Int64, limit: Int) async throws -> EventsBatch {
        eventsCalls += 1
        guard let eventsHandler else { throw Failure.unimplemented("events") }
        return try await eventsHandler(after, limit)
    }

    func messages(missionID: String, limit: Int) async throws -> MessageList {
        messageCalls += 1
        guard let messagesHandler else { throw Failure.unimplemented("messages") }
        return try await messagesHandler(missionID, limit)
    }

    func artifactPreview(artifactID: String, maxBytes: Int?) async throws -> ArtifactPreview {
        guard let artifactHandler else { throw Failure.unimplemented("artifact") }
        return try await artifactHandler(artifactID, maxBytes)
    }

    func quotas() async throws -> QuotaList {
        guard let quotasHandler else { throw Failure.unimplemented("quotas") }
        return try await quotasHandler()
    }

    func telemetry() async throws -> TelemetryList {
        telemetryCalls += 1
        guard let telemetryHandler else { return .empty }
        return try await telemetryHandler()
    }

    func telemetry(workspaceKey: String?) async throws -> TelemetryList {
        if let scopedTelemetryHandler {
            return try await scopedTelemetryHandler(workspaceKey)
        }
        guard let workspaceKey, !workspaceKey.isEmpty else {
            return try await telemetry()
        }
        telemetryCalls += 1
        guard let telemetryHandler else { return .empty }
        let list = try await telemetryHandler()
        return TelemetryList(
            v: list.v, generatedAt: list.generatedAt, telemetry: list.telemetry,
            scope: "global", workspaceKey: workspaceKey,
            fallbackReason: "transport_fallback"
        )
    }

    func missionTelemetry(missionID: String) async throws -> MissionTelemetryList {
        missionTelemetryCalls.append(missionID)
        if let missionTelemetryHandler {
            return try await missionTelemetryHandler(missionID)
        }
        return MissionTelemetryList.empty(missionID: missionID)
    }

    func workspaceSessions(workspaceKey: String) async throws -> WorkspaceSessionList {
        workspaceSessionsCalls.append(workspaceKey)
        if let workspaceSessionsHandler { return try await workspaceSessionsHandler(workspaceKey) }
        return WorkspaceSessionList(workspaceKey: workspaceKey)
    }

    func command(_ command: DeviceCommand) async throws -> CommandResponse {
        commandCalls.append(command)
        guard let commandHandler else { throw Failure.unimplemented("command") }
        return try await commandHandler(command)
    }

    func stop(reason: String, msgID: String) async throws -> StopResponse {
        stopCalls += 1
        guard let stopHandler else { throw Failure.unimplemented("stop") }
        return try await stopHandler(reason, msgID)
    }

    func pairComplete(code: String, name: String, platform: String) async throws -> PairCompleteResponse {
        guard let pairHandler else { throw Failure.unimplemented("pair") }
        return try await pairHandler(code, name, platform)
    }

    func uploadMissionAttachment(
        missionID: String, mediaType: String, data: Data
    ) async throws -> UploadedAttachment {
        guard let uploadHandler else { throw Failure.unimplemented("upload") }
        return try await uploadHandler(missionID, mediaType, data)
    }

    func updateAPNSToken(_ token: String) async throws {
        apnsUpdates.append(token)
        if let apnsHandler { try await apnsHandler(token) }
    }
}

final class FakeWSStreaming: PigeonWSStreaming {
    var queued: [AsyncThrowingStream<PigeonWSFrame, Error>] = []
    var requestedAfter: [Int64] = []
    var cancelCount = 0

    func frames(baseURL: URL, token: String, after: Int64) -> AsyncThrowingStream<PigeonWSFrame, Error> {
        requestedAfter.append(after)
        if queued.isEmpty {
            return AsyncThrowingStream { continuation in continuation.finish(throwing: PigeonClientError.transport("no fake stream")) }
        }
        return queued.removeFirst()
    }

    func cancel() { cancelCount += 1 }

    static func stream(frames: [PigeonWSFrame]) -> AsyncThrowingStream<PigeonWSFrame, Error> {
        AsyncThrowingStream { continuation in
            for frame in frames { continuation.yield(frame) }
            continuation.finish()
        }
    }

    static func failingStream(_ error: Error) -> AsyncThrowingStream<PigeonWSFrame, Error> {
        AsyncThrowingStream { continuation in continuation.finish(throwing: error) }
    }
}
