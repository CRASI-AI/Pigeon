import XCTest
@testable import PigeonKit

final class ProtocolContractTests: XCTestCase {
    func testSnapshotDecodesFrozenSyncContract() throws {
        let snap = Fixtures.snapshot()
        XCTAssertEqual(snap.v, "0.1")
        XCTAssertEqual(snap.streamID, "stream-alpha")
        XCTAssertEqual(snap.highWater, 42)
        XCTAssertEqual(snap.control.epoch, 3)
        XCTAssertEqual(snap.control.rev, 7)
        XCTAssertFalse(snap.control.stopped)
        XCTAssertEqual(snap.missions.first?.id, "mis_alpha")
        XCTAssertEqual(snap.missions.first?.workspaceKey, "repo:alpha")
        XCTAssertEqual(snap.missions.first?.ledgerRev, 2)
        XCTAssertEqual(snap.sessions.first?.slot, "executor")
        XCTAssertEqual(snap.sessions.first?.generation, 2)
        XCTAssertEqual(snap.sessions.first?.activeTurnID, "trn_1")
        XCTAssertEqual(snap.gates.first?.gateID, "gate_1")
        XCTAssertEqual(snap.gates.first?.missionID, "mis_alpha")
        XCTAssertEqual(snap.gates.first?.options, ["yes", "no"])
        XCTAssertTrue(snap.gates.first?.blocked ?? false)
        XCTAssertEqual(snap.gates.first?.kindDisplayName, "方案")
        XCTAssertTrue(snap.gates.first?.isPending ?? false)
        XCTAssertTrue(snap.roles.isEmpty, "old snapshots without roles decode as an empty role list")
    }

    func testSnapshotDecodesRoleProfilesAndDefaultsMissingRolesToEmpty() throws {
        let old = Fixtures.snapshot()
        XCTAssertEqual(old.roles, [])

        let rolesJSON = """
        "roles": [
          {"slot":"alpha","display_name":"审计员","description":"检查质量","color_token":"pink",
           "provider_kind":"provider-a","sort_order":2,"enabled":true,"rev":3,
           "created_at":"2026-12-25T08:00:00Z","updated_at":"2026-12-25T08:05:00Z"},
          {"slot":"beta","display_name":"乙","color_token":"green","sort_order":1,
           "enabled":false,"rev":1,"created_at":"2026-12-25T08:00:00Z",
           "updated_at":"2026-12-25T08:00:00Z"}
        ],
        "gates": [
        """
        let json = Fixtures.snapshotJSON.replacingOccurrences(of: "\"gates\": [", with: rolesJSON)
        let snapshot = try JSONDecoder().decode(PigeonSnapshot.self, from: Data(json.utf8))
        XCTAssertEqual(snapshot.roles.count, 2)
        let alpha = try XCTUnwrap(snapshot.roles.first(where: { role in role.slot == "alpha" }))
        XCTAssertEqual(alpha.displayName, "审计员")
        XCTAssertEqual(alpha.description, "检查质量")
        XCTAssertEqual(alpha.colorToken, "pink")
        XCTAssertEqual(alpha.providerKind, "provider-a")
        XCTAssertEqual(alpha.sortOrder, 2)
        XCTAssertTrue(alpha.enabled)
        XCTAssertEqual(alpha.rev, 3)
        XCTAssertEqual(alpha.createdAt, "2026-12-25T08:00:00Z")
        XCTAssertEqual(alpha.updatedAt, "2026-12-25T08:05:00Z")
        let beta = try XCTUnwrap(snapshot.roles.first(where: { role in role.slot == "beta" }))
        XCTAssertNil(beta.description)
        XCTAssertNil(beta.providerKind)
        XCTAssertFalse(beta.enabled)

        let roundTripped = try JSONDecoder().decode(
            PigeonSnapshot.self, from: JSONEncoder().encode(snapshot)
        )
        XCTAssertEqual(roundTripped, snapshot)
    }

    func testAllMessageAndCardKindsDecodeWithoutLosingPayloads() throws {
        let list = Fixtures.messageList()
        XCTAssertEqual(list.messages.count, 7)
        XCTAssertEqual(list.hasMore, true)
        XCTAssertEqual(list.highWater, 44)
        XCTAssertEqual(Set(list.messages.map(\.kind)), Set([
            "chat.human", "gate.card", "report.artifact", "report.progress",
            "report.ready", "report.done", "command.dispatch",
        ]))

        let chat = try XCTUnwrap(list.messages.first(where: { message in message.kind == "chat.human" }))
        XCTAssertEqual(chat.chatText, "hello from the group")

        let gateCard = try XCTUnwrap(list.messages.first(where: { message in message.kind == "gate.card" }))
        let gateBody = try XCTUnwrap(gateCard.gateBody)
        XCTAssertEqual(gateBody.gateID, "gate_1")
        XCTAssertEqual(gateBody.kind, "plan")
        XCTAssertEqual(gateBody.options, ["yes", "no"])
        XCTAssertEqual(gateBody.withMissionID("mis_alpha").missionID, "mis_alpha")

        let artifact = try XCTUnwrap(list.messages.first(where: { message in message.kind == "report.artifact" }))
        XCTAssertEqual(artifact.artifactID, "art_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
        XCTAssertEqual(artifact.reportArtifactBody?.digest, Fixtures.digestA)
        XCTAssertEqual(artifact.reportArtifactBody?.mediaType, "text/markdown")
        XCTAssertEqual(artifact.reportArtifactBody?.size, 1234)

        let progress = try XCTUnwrap(list.messages.first(where: { message in message.kind == "report.progress" }))
        XCTAssertEqual(progress.reportProgressBody?.phase, "build")
        XCTAssertEqual(progress.reportProgressBody?.text, "compiling")
        XCTAssertTrue(MessagePresentation.fallbackText(for: progress).contains("compiling"))

        let ready = try XCTUnwrap(list.messages.first(where: { message in message.kind == "report.ready" }))
        XCTAssertEqual(ready.reportReadyBody?.packDigest, Fixtures.digestB)
        XCTAssertEqual(ready.reportReadyBody?.nextRef, "next:review")

        let done = try XCTUnwrap(list.messages.first(where: { message in message.kind == "report.done" }))
        XCTAssertEqual(done.reportDoneBody?.outcome, "green")

        let dispatch = try XCTUnwrap(list.messages.first(where: { message in message.kind == "command.dispatch" }))
        XCTAssertEqual(dispatch.dispatchBody?.slot, "reviewer")
        XCTAssertEqual(dispatch.dispatchBody?.operationID, "op_1")
    }

    func testAllFourGateCardKindsDecode() throws {
        XCTAssertEqual(GateKind.allCases.map(\.rawValue), ["question", "plan", "scope_change", "risk"])
        XCTAssertEqual(GateKind.allCases.map(\.displayName), ["提问", "方案", "范围变更", "风险"])
        for kind in GateKind.allCases {
            let json = Fixtures.gateCardJSON.replacingOccurrences(
                of: "\"kind\": \"plan\"", with: "\"kind\": \"\(kind.rawValue)\""
            )
            let gate = try JSONDecoder().decode(GateSnapshot.self, from: Data(json.utf8))
            XCTAssertEqual(gate.kind, kind.rawValue)
            XCTAssertEqual(gate.kindDisplayName, kind.displayName)
            XCTAssertEqual(gate.stateDisplayName, "待拍板")
            XCTAssertNil(gate.outcomeText)
        }
        let closed = Fixtures.gateCardJSON
            .replacingOccurrences(of: "\"state\": \"pending_human\"", with: "\"state\": \"approved\"")
            .replacingOccurrences(of: "\"decision\": \"\"", with: "\"decision\": \"approve\"")
            .replacingOccurrences(of: "\"reply_text\": \"\"", with: "\"reply_text\": \"LGTM\"")
        let gate = try JSONDecoder().decode(GateSnapshot.self, from: Data(closed.utf8))
        XCTAssertTrue(gate.isResolved)
        XCTAssertTrue(gate.outcomeText?.contains("已批准") ?? false)
        XCTAssertTrue(gate.outcomeText?.contains("LGTM") ?? false)
    }

    func testCommonCardShapeIsStable() throws {
        let json = """
        {"kind":"artifact","title":"Preview","fields":[{"label":"size","value":"small"}],
         "artifact_refs":["art_a"],"actions":[{"kind":"open","label":"Open"}],
         "entity_ref":"card_1","rev":2}
        """
        let card = try JSONDecoder().decode(PigeonCard.self, from: Data(json.utf8))
        XCTAssertEqual(card.kind, "artifact")
        XCTAssertEqual(card.fields.first?.label, "size")
        XCTAssertEqual(card.artifactRefs, ["art_a"])
        XCTAssertEqual(card.actions.first?.kind, "open")
        XCTAssertEqual(card.rev, 2)
    }

    func testAllWebSocketFramesDecode() throws {
        let hello = Fixtures.wsFrame("""
        {"type":"hello","v":"0.1","stream_id":"stream-alpha","after":42,"high_water":42}
        """)
        guard case .hello(let helloFrame) = hello else { return XCTFail("want hello") }
        XCTAssertEqual(helloFrame.streamID, "stream-alpha")
        XCTAssertEqual(helloFrame.after, 42)
        XCTAssertEqual(helloFrame.highWater, 42)

        let event = Fixtures.messageAppendedEvent(seq: 43, message: Fixtures.messageList().messages[0])
        let eventsFrame = PigeonWSFrame.events(WSEventsFrame(
            type: "events", v: "0.1", streamID: "stream-alpha", after: 42,
            highWater: 43, events: [event]
        ))
        let encoded = try JSONEncoder().encode(eventsFrame)
        let decoded = try JSONDecoder().decode(PigeonWSFrame.self, from: encoded)
        guard case .events(let decodedEvents) = decoded else { return XCTFail("want events") }
        XCTAssertEqual(decodedEvents.streamID, "stream-alpha")
        XCTAssertEqual(decodedEvents.events.first?.seq, 43)

        let heartbeat = Fixtures.wsFrame("""
        {"type":"heartbeat","v":"0.1","stream_id":"stream-alpha","high_water":43,"at":"2026-12-25T08:01:00Z"}
        """)
        guard case .heartbeat(let heartbeatFrame) = heartbeat else { return XCTFail("want heartbeat") }
        XCTAssertEqual(heartbeatFrame.highWater, 43)
        XCTAssertEqual(heartbeatFrame.at, "2026-12-25T08:01:00Z")

        let unknown = Fixtures.wsFrame("""
        {"type":"future.frame","v":"0.1","stream_id":"stream-alpha","high_water":44}
        """)
        XCTAssertEqual(unknown, .unknown(type: "future.frame"))
        XCTAssertEqual(unknown.typeName, "future.frame")
    }

    func testArtifactPreviewAndQuotaDecode() throws {
        let artifactJSON = """
        {"v":"0.1","artifact_id":"art_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","mission_id":"mis_alpha",
         "media_type":"text/markdown","sha256":"\(Fixtures.digestA)","bytes":1234,
         "preview":"# preview\\nplain text","preview_bytes":20,
         "preview_sha256":"\(Fixtures.digestB)","truncated":true}
        """
        let preview = try JSONDecoder().decode(ArtifactPreview.self, from: Data(artifactJSON.utf8))
        XCTAssertEqual(preview.digest, Fixtures.digestA)
        XCTAssertEqual(preview.previewSHA256, Fixtures.digestB)
        XCTAssertEqual(preview.mediaType, "text/markdown")
        XCTAssertTrue(preview.truncated)
        XCTAssertEqual(preview.previewBytes, 20)
        XCTAssertEqual(preview.preview, "# preview\nplain text")

        let quotaJSON = """
        {"v":"0.1","generated_at":"2026-12-25T08:00:00Z","quotas":[
          {"slot":"executor","provider":"dsf","status":"unconfigured","windows":[],"source":"unconfigured",
           "note":"not integrated yet"},
          {"slot":"reviewer","provider":"codex","status":"ok","windows":[
            {"name":"weekly","id":"w1","group":"codex","remaining_percent":62.5,
             "resets_at":"2026-12-26T08:00:00Z"}
          ],"sampled_at":"2026-12-25T08:00:00Z","source":"rollout"}
        ]}
        """
        let list = try JSONDecoder().decode(QuotaList.self, from: Data(quotaJSON.utf8))
        XCTAssertEqual(list.quotas.count, 2)
        let unconfigured = list.quotas[0]
        XCTAssertTrue(unconfigured.isUnconfigured)
        XCTAssertEqual(unconfigured.statusLabel, "暂未接入")
        XCTAssertEqual(unconfigured.windows.count, 0)
        XCTAssertEqual(list.quotas[1].windows.first?.remainingPercent, 62.5)
        XCTAssertEqual(list.quotas[1].source, "rollout")
    }

    func testDeviceCommandEncodesSnakeCaseAndOmitsNilFields() throws {
        let cmd = DeviceCommand(
            msgID: "cmd_1", action: "post", expectedRev: 5,
            missionID: "mis_alpha", text: "hi"
        )
        let data = try JSONEncoder().encode(cmd)
        let obj = try XCTUnwrap(JSONSerialization.jsonObject(with: data) as? [String: Any])
        XCTAssertEqual(obj["msg_id"] as? String, "cmd_1")
        XCTAssertEqual(obj["expected_rev"] as? Int, 5)
        XCTAssertEqual(obj["mission_id"] as? String, "mis_alpha")
        XCTAssertEqual(obj["action"] as? String, "post")
        XCTAssertNil(obj["gate_id"])
        XCTAssertNil(obj["expected_epoch"])
        let roundTrip = try JSONDecoder().decode(DeviceCommand.self, from: data)
        XCTAssertEqual(roundTrip, cmd)
    }

    func testRoleCommandFieldsEncodeSnakeCaseAndRoundTrip() throws {
        let cmd = DeviceCommand(
            msgID: "cmd_role", action: CommandAction.upsertRole, expectedRev: 4,
            slot: "alpha", displayName: "审计员", description: "检查质量",
            colorToken: "pink", providerKind: "provider-a",
            sortOrder: 7, enabled: false
        )
        let data = try JSONEncoder().encode(cmd)
        let obj = try XCTUnwrap(JSONSerialization.jsonObject(with: data) as? [String: Any])
        XCTAssertEqual(obj["action"] as? String, "upsert_role")
        XCTAssertEqual(obj["slot"] as? String, "alpha")
        XCTAssertEqual(obj["display_name"] as? String, "审计员")
        XCTAssertEqual(obj["color_token"] as? String, "pink")
        XCTAssertEqual(obj["provider_kind"] as? String, "provider-a")
        XCTAssertEqual(obj["sort_order"] as? Int, 7)
        XCTAssertEqual(obj["enabled"] as? Bool, false)

        let roundTrip = try JSONDecoder().decode(DeviceCommand.self, from: data)
        XCTAssertEqual(roundTrip, cmd)
        XCTAssertEqual(CommandAction.upsertRole, "upsert_role")
        XCTAssertEqual(CommandAction.deleteRole, "delete_role")
    }

    func testCommandResponseAndErrorEnvelopeDecode() throws {
        let json = """
        {"v":"0.1","msg_id":"cmd_1","status":"error","error":{"code":"STALE_REV","message":"stale","retryable":false}}
        """
        let response = try JSONDecoder().decode(CommandResponse.self, from: Data(json.utf8))
        XCTAssertEqual(response.status, "error")
        XCTAssertEqual(response.error?.code, "STALE_REV")
        XCTAssertFalse(response.error?.retryable ?? true)

        let okJSON = """
        {"v":"0.1","msg_id":"cmd_1","status":"ok","result":{"message":{"id":"msg_1","mission_id":"mis_alpha",
         "author_id":"a","kind":"chat.human","body":{"text":"hi"},"created_at":"2026-12-25T08:00:00Z"},
         "rev":6,"event_seq":44}}
        """
        let ok = try JSONDecoder().decode(CommandResponse.self, from: Data(okJSON.utf8))
        XCTAssertEqual(ok.status, "ok")
        let result = try XCTUnwrap(ok.result?.decoded(PostMessageResult.self))
        XCTAssertEqual(result.rev, 6)
        XCTAssertEqual(result.message.chatText, "hi")
    }

    func testPairCompleteResponseDecodesWithoutConfusingDeviceView() throws {
        let json = """
        {"v":"0.1","device":{"id":"dev_1","name":"sim","platform":"macos","active":true},
         "token":"test-token-value"}
        """
        let response = try JSONDecoder().decode(PairCompleteResponse.self, from: Data(json.utf8))
        XCTAssertEqual(response.device.name, "sim")
        XCTAssertTrue(response.device.active)
        XCTAssertEqual(response.token, "test-token-value")
    }

    func testDateAndQuotaPresentationHelpers() throws {
        let withFraction = QuotaPresentation.parseRFC3339("2026-12-25T08:00:00.250Z")
        XCTAssertNotNil(withFraction)
        let now = try XCTUnwrap(QuotaPresentation.parseRFC3339("2026-12-25T09:57:30Z"))
        let reset = try XCTUnwrap(QuotaPresentation.parseRFC3339("2026-12-25T10:00:00Z"))
        XCTAssertEqual(QuotaPresentation.resetCountdown(resetsAt: "2026-12-25T10:00:00Z", now: now), "2 分 30 秒")
        XCTAssertEqual(QuotaPresentation.resetCountdown(resetsAt: "2026-12-25T09:00:00Z", now: now), "即将重置")
        XCTAssertEqual(QuotaPresentation.remainingPercentText(62.5), "62.5%")
        XCTAssertEqual(QuotaPresentation.remainingPercentText(63), "63%")
        XCTAssertEqual(QuotaPresentation.progressFraction(62.5), 0.625, accuracy: 0.0001)
        XCTAssertGreaterThan(reset.timeIntervalSince(now), 0)
    }
}
