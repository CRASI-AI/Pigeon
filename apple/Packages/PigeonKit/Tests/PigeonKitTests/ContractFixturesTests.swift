import XCTest
@testable import PigeonKit

/// Wave 7e cross-end `report.done` contract tests. The Go producer, the focused
/// fixture and this Swift consumer all read the same shared JSON file so the
/// two clients cannot drift silently.
final class ContractFixturesTests: XCTestCase {
    private struct Fixture: Decodable {
        let schema: String
        let maxImages: Int
        let maxImageBytes: Int
        let maxCommandTextBytes: Int
        let maxProposalCount: Int
        let newFormat: [FixtureCase]
        let legacyFormat: [FixtureCase]

        enum CodingKeys: String, CodingKey {
            case schema
            case maxImages = "max_images"
            case maxImageBytes = "max_image_bytes"
            case maxCommandTextBytes = "max_command_text_bytes"
            case maxProposalCount = "max_proposal_count"
            case newFormat = "new_format"
            case legacyFormat = "legacy_format"
        }
    }

    private struct FixtureCase: Decodable {
        let id: String
        let body: ReportDoneBody
        let expect: FixtureExpectation
    }

    private struct FixtureExpectation: Decodable {
        let isFailure: Bool
        let isExternalSync: Bool
        let isTruncated: Bool
        let pushOutcomeStatus: String

        enum CodingKeys: String, CodingKey {
            case isFailure = "is_failure"
            case isExternalSync = "is_external_sync"
            case isTruncated = "is_truncated"
            case pushOutcomeStatus = "push_outcome_status"
        }
    }

    private static let newCaseIDs = [
        "local_dispatch_done",
        "local_dispatch_failed",
        "external_sync_done_truncated",
        "recovery_interrupted",
        "mcp_report_done",
        "admin_report_done",
    ]

    private static let legacyCaseIDs = [
        "legacy_done",
        "legacy_failed",
        "legacy_external_sync",
    ]

    private static let requiredNewBodyKeys: Set<String> = [
        "kind", "outcome", "artifact_ids", "outcome_status", "origin",
    ]

    private static let legacyBodyKeys: Set<String> = [
        "kind", "outcome", "artifact_ids",
    ]

    private static let expectationKeys: Set<String> = [
        "is_failure", "is_external_sync", "is_truncated", "push_outcome_status",
    ]

    // MARK: - Fixture loading

    private func fixtureData() throws -> Data {
        let url = locateRepositoryRoot()
            .appendingPathComponent("testdata/contracts/report_done_fixtures.json")
        return try Data(contentsOf: url)
    }

    private func loadFixture() throws -> Fixture {
        try JSONDecoder().decode(Fixture.self, from: fixtureData())
    }

    private func rawFixture() throws -> [String: Any] {
        let object = try JSONSerialization.jsonObject(with: fixtureData())
        return try XCTUnwrap(object as? [String: Any])
    }

    // MARK: - Message helpers

    private func message(kind: String, body: JSONValue, id: String) -> MessageView {
        MessageView(
            id: id,
            missionID: "mis_contract",
            runID: nil,
            sessionID: nil,
            turnID: nil,
            authorID: "actor-executor",
            kind: kind,
            body: body,
            entityRef: nil,
            replyTo: nil,
            opID: nil,
            createdAt: "2026-12-31T08:00:00Z"
        )
    }

    private func reportDoneMessage(body: ReportDoneBody, id: String) -> MessageView {
        message(
            kind: PigeonMessageKind.reportDone,
            body: Fixtures.jsonValue(body),
            id: id
        )
    }

    private func decodeBody(_ object: [String: Any]) throws -> ReportDoneBody {
        let data = try JSONSerialization.data(withJSONObject: object, options: [])
        return try JSONDecoder().decode(ReportDoneBody.self, from: data)
    }

    private func encodedObject(of body: ReportDoneBody) throws -> [String: Any] {
        let data = try JSONEncoder().encode(body)
        let object = try JSONSerialization.jsonObject(with: data)
        return try XCTUnwrap(object as? [String: Any])
    }

    /// Push classification precedence: external sync first, then failure,
    /// otherwise done. The shared expectations must agree with Swift semantics.
    private func expectedPushOutcomeStatus(_ expect: FixtureExpectation) -> String {
        if expect.isExternalSync { return "external_sync" }
        if expect.isFailure { return "failed" }
        return "done"
    }

    // MARK: - Shared assertions

    private func assertFixtureCase(
        _ testCase: FixtureCase,
        file: StaticString = #filePath,
        line: UInt = #line
    ) {
        let id = testCase.id
        let body = testCase.body
        let expect = testCase.expect
        let message = reportDoneMessage(body: body, id: "msg_" + id)

        XCTAssertEqual(message.reportDoneBody, body, id, file: file, line: line)
        XCTAssertEqual(body.isFailure, expect.isFailure, id, file: file, line: line)
        XCTAssertEqual(body.isExternalSync, expect.isExternalSync, id, file: file, line: line)
        XCTAssertEqual(body.isTruncated, expect.isTruncated, id, file: file, line: line)
        XCTAssertEqual(
            MessagePresentation.isFailedReportDone(message),
            expect.isFailure, id, file: file, line: line
        )
        XCTAssertEqual(
            MessagePresentation.isExternalSyncReportDone(message),
            expect.isExternalSync, id, file: file, line: line
        )
        XCTAssertEqual(
            MessagePresentation.isTruncatedReportDone(message),
            expect.isTruncated, id, file: file, line: line
        )
        XCTAssertEqual(
            MessagePresentation.statusBadgeLabel(for: message),
            expect.isFailure ? "失败" : "完成",
            id, file: file, line: line
        )
        XCTAssertEqual(
            MessagePresentation.fallbackText(for: message),
            expect.isFailure ? body.outcome : "已完成：" + body.outcome,
            id, file: file, line: line
        )
        XCTAssertEqual(
            MessagePresentation.rawBodyText(for: message),
            body.outcome, id, file: file, line: line
        )

        let rendered = MessagePresentation.renderedBody(for: message)
        XCTAssertEqual(
            rendered.isExternalSync, expect.isExternalSync,
            id, file: file, line: line
        )
        if expect.isExternalSync {
            let split = MessagePresentation.splitExternalSyncPrefix(body.outcome)
            XCTAssertEqual(rendered.text, split.body, id, file: file, line: line)
            if split.isExternal {
                XCTAssertFalse(
                    rendered.text.hasPrefix(MessagePresentation.externalSyncPrefix),
                    id, file: file, line: line
                )
            }
        } else {
            XCTAssertEqual(rendered.text, body.outcome, id, file: file, line: line)
        }

        XCTAssertEqual(
            expect.pushOutcomeStatus,
            expectedPushOutcomeStatus(expect),
            id, file: file, line: line
        )
    }

    private func assertCodableRoundtrip(
        _ testCase: FixtureCase,
        file: StaticString = #filePath,
        line: UInt = #line
    ) throws {
        let id = testCase.id
        let encoded = try JSONEncoder().encode(testCase.body)
        let roundtripped = try JSONDecoder().decode(ReportDoneBody.self, from: encoded)
        XCTAssertEqual(roundtripped, testCase.body, id, file: file, line: line)
        let keys = Set(try encodedObject(of: testCase.body).keys)
        let requiredKeys: Set<String> = ["kind", "outcome", "artifact_ids"]
        XCTAssertTrue(requiredKeys.isSubset(of: keys), id, file: file, line: line)
        XCTAssertEqual(
            keys.contains("truncated"),
            testCase.body.truncated != nil,
            id, file: file, line: line
        )
    }

    // MARK: - Fixture-level contract

    func testFixtureSchemaAndBoundaryConstants() throws {
        let fixture = try loadFixture()
        XCTAssertEqual(fixture.schema, "pigeon.report_done.contract_fixtures.v1")
        XCTAssertEqual(fixture.maxImages, 4)
        XCTAssertEqual(fixture.maxImageBytes, 10_485_760)
        XCTAssertEqual(fixture.maxCommandTextBytes, 32_768)
        XCTAssertEqual(fixture.maxProposalCount, 3)

        XCTAssertEqual(fixture.newFormat.map(\.id), Self.newCaseIDs)
        XCTAssertEqual(fixture.legacyFormat.map(\.id), Self.legacyCaseIDs)

        // The shared proposal bound is the cap the Swift fence parser enforces.
        let fence = """
        ```pigeon-dispatch
        {"target_slot":"executor","prompt":"补全跨端契约测试"}
        ```
        """
        let text = Array(repeating: fence, count: fixture.maxProposalCount + 1)
            .joined(separator: "\n")
        XCTAssertEqual(
            MessagePresentation.dispatchProposals(in: text).count,
            fixture.maxProposalCount
        )
    }

    func testRawFixtureRequiredKeysAndLegacyAbsence() throws {
        let raw = try rawFixture()
        let newCases = try XCTUnwrap(raw["new_format"] as? [[String: Any]])
        let legacyCases = try XCTUnwrap(raw["legacy_format"] as? [[String: Any]])
        XCTAssertEqual(newCases.count, Self.newCaseIDs.count)
        XCTAssertEqual(legacyCases.count, Self.legacyCaseIDs.count)

        let newIDs = newCases.compactMap { rawCase in rawCase["id"] as? String }
        XCTAssertEqual(newIDs, Self.newCaseIDs)
        let legacyIDs = legacyCases.compactMap { rawCase in rawCase["id"] as? String }
        XCTAssertEqual(legacyIDs, Self.legacyCaseIDs)

        for rawCase in newCases {
            let id = try XCTUnwrap(rawCase["id"] as? String)
            let body = try XCTUnwrap(rawCase["body"] as? [String: Any])
            let expect = try XCTUnwrap(rawCase["expect"] as? [String: Any])

            XCTAssertTrue(Self.requiredNewBodyKeys.isSubset(of: Set(body.keys)), id)
            XCTAssertTrue(
                Set(body.keys).isSubset(of: Self.requiredNewBodyKeys.union(["truncated"])),
                id
            )
            XCTAssertEqual(Set(expect.keys), Self.expectationKeys, id)
            XCTAssertFalse((body["outcome_status"] as? String ?? "").isEmpty, id)
            XCTAssertFalse((body["origin"] as? String ?? "").isEmpty, id)

            if id == "external_sync_done_truncated" {
                XCTAssertEqual(body["truncated"] as? Bool, true, id)
            } else {
                XCTAssertNil(body["truncated"], id)
            }
        }

        for rawCase in legacyCases {
            let id = try XCTUnwrap(rawCase["id"] as? String)
            let body = try XCTUnwrap(rawCase["body"] as? [String: Any])
            let expect = try XCTUnwrap(rawCase["expect"] as? [String: Any])

            XCTAssertEqual(Set(body.keys), Self.legacyBodyKeys, id)
            XCTAssertNil(body["outcome_status"], id)
            XCTAssertNil(body["origin"], id)
            XCTAssertNil(body["truncated"], id)
            XCTAssertEqual(Set(expect.keys), Self.expectationKeys, id)
        }
    }

    func testNewFormatFixtureCasesDecodeAndRenderWithStructuredSemantics() throws {
        let fixture = try loadFixture()
        XCTAssertEqual(fixture.newFormat.count, 6)
        for testCase in fixture.newFormat {
            let id = testCase.id
            XCTAssertEqual(testCase.body.kind, "done", id)
            XCTAssertNotNil(testCase.body.outcomeStatus, id)
            XCTAssertNotNil(testCase.body.origin, id)
            if id == "external_sync_done_truncated" {
                XCTAssertEqual(testCase.body.truncated, true, id)
                XCTAssertTrue(testCase.expect.isTruncated, id)
            } else {
                XCTAssertNil(testCase.body.truncated, id)
                XCTAssertFalse(testCase.expect.isTruncated, id)
            }

            assertFixtureCase(testCase)
            try assertCodableRoundtrip(testCase)
            let encodedKeys = Set(try encodedObject(of: testCase.body).keys)
            XCTAssertTrue(Self.requiredNewBodyKeys.isSubset(of: encodedKeys), id)
        }
    }

    func testLegacyFormatFixtureCasesDecodeNilAndFallBackToTextSemantics() throws {
        let fixture = try loadFixture()
        XCTAssertEqual(fixture.legacyFormat.count, 3)
        for testCase in fixture.legacyFormat {
            let id = testCase.id
            XCTAssertNil(testCase.body.outcomeStatus, id)
            XCTAssertNil(testCase.body.origin, id)
            XCTAssertNil(testCase.body.truncated, id)

            assertFixtureCase(testCase)
            try assertCodableRoundtrip(testCase)
            let encodedKeys = Set(try encodedObject(of: testCase.body).keys)
            XCTAssertEqual(encodedKeys, Self.legacyBodyKeys, id)
        }
    }

    // MARK: - Structured precedence, conflicts and fallbacks

    func testStructuredOutcomeStatusWinsOverLegacyFailureText() throws {
        let doneOverFailureText = try decodeBody([
            "kind": "done",
            "outcome": "执行失败：这是旧文案，不应再决定成败标签。",
            "artifact_ids": [],
            "outcome_status": "done",
            "origin": "local_dispatch",
        ])
        XCTAssertFalse(doneOverFailureText.isFailure)
        let doneOverFailureMessage = reportDoneMessage(
            body: doneOverFailureText, id: "msg_done_over_failure_text"
        )
        XCTAssertFalse(MessagePresentation.isFailedReportDone(doneOverFailureMessage))
        XCTAssertEqual(
            MessagePresentation.statusBadgeLabel(for: doneOverFailureMessage), "完成"
        )
        XCTAssertEqual(
            MessagePresentation.fallbackText(for: doneOverFailureMessage),
            "已完成：" + doneOverFailureText.outcome
        )
        XCTAssertEqual(
            MessagePresentation.renderedBody(for: doneOverFailureMessage).text,
            doneOverFailureText.outcome
        )

        let failedOverNeutral = try decodeBody([
            "kind": "done",
            "outcome": "任务结束汇报，正文没有失败字样。",
            "artifact_ids": [],
            "outcome_status": "failed",
            "origin": "local_dispatch",
        ])
        XCTAssertTrue(failedOverNeutral.isFailure)
        let failedOverNeutralMessage = reportDoneMessage(
            body: failedOverNeutral, id: "msg_failed_over_neutral_text"
        )
        XCTAssertTrue(MessagePresentation.isFailedReportDone(failedOverNeutralMessage))
        XCTAssertEqual(
            MessagePresentation.statusBadgeLabel(for: failedOverNeutralMessage), "失败"
        )
        XCTAssertEqual(
            MessagePresentation.fallbackText(for: failedOverNeutralMessage),
            failedOverNeutral.outcome
        )
    }

    func testInterruptedStructuredStatusIsPresentedAsFailure() throws {
        let interrupted = try decodeBody([
            "kind": "done",
            "outcome": "服务已重启，在途执行被中断，请按需重新派发。",
            "artifact_ids": [],
            "outcome_status": "interrupted",
            "origin": "recovery",
        ])
        XCTAssertTrue(interrupted.isFailure)
        let message = reportDoneMessage(body: interrupted, id: "msg_interrupted")
        XCTAssertTrue(MessagePresentation.isFailedReportDone(message))
        XCTAssertEqual(MessagePresentation.statusBadgeLabel(for: message), "失败")
        XCTAssertEqual(MessagePresentation.fallbackText(for: message), interrupted.outcome)
        XCTAssertEqual(MessagePresentation.rawBodyText(for: message), interrupted.outcome)
        XCTAssertEqual(MessagePresentation.renderedBody(for: message).text, interrupted.outcome)
    }

    func testOutcomeStatusNormalizationAndLegacyFallback() throws {
        let normalizedCases: [(status: String, outcome: String, expectedFailure: Bool)] = [
            ("  FAILED  ", "任务正常结束。", true),
            (" Interrupted ", "任务正常结束。", true),
            ("  Done ", "执行失败：旧文案不应生效。", false),
        ]
        for entry in normalizedCases {
            let body = try decodeBody([
                "kind": "done",
                "outcome": entry.outcome,
                "artifact_ids": [],
                "outcome_status": entry.status,
                "origin": "local_dispatch",
            ])
            XCTAssertEqual(body.isFailure, entry.expectedFailure, entry.status)
        }

        let unknownOverFailureText = try decodeBody([
            "kind": "done",
            "outcome": "执行失败：未知状态时回退到旧文案。",
            "artifact_ids": [],
            "outcome_status": "paused",
            "origin": "local_dispatch",
        ])
        XCTAssertTrue(unknownOverFailureText.isFailure)

        let unknownOverNeutralText = try decodeBody([
            "kind": "done",
            "outcome": "任务正常结束。",
            "artifact_ids": [],
            "outcome_status": "paused",
            "origin": "local_dispatch",
        ])
        XCTAssertFalse(unknownOverNeutralText.isFailure)

        let blankStatusOverFailureText = try decodeBody([
            "kind": "done",
            "outcome": "执行失败：空白状态回退到旧文案。",
            "artifact_ids": [],
            "outcome_status": "   ",
            "origin": "local_dispatch",
        ])
        XCTAssertTrue(blankStatusOverFailureText.isFailure)

        let missingStatusOverFailureText = try decodeBody([
            "kind": "done",
            "outcome": "执行失败：缺少状态回退到旧文案。",
            "artifact_ids": [],
        ])
        XCTAssertTrue(missingStatusOverFailureText.isFailure)
    }

    func testStructuredOriginWinsOverLegacyExternalPrefix() throws {
        let externalWithoutPrefix = try decodeBody([
            "kind": "done",
            "outcome": "已完成外部会话同步，正文没有旧前缀。",
            "artifact_ids": [],
            "outcome_status": "done",
            "origin": "external_sync",
        ])
        XCTAssertTrue(externalWithoutPrefix.isExternalSync)
        let externalWithoutPrefixMessage = reportDoneMessage(
            body: externalWithoutPrefix, id: "msg_external_without_prefix"
        )
        XCTAssertTrue(
            MessagePresentation.isExternalSyncReportDone(externalWithoutPrefixMessage)
        )
        let externalRendered = MessagePresentation.renderedBody(
            for: externalWithoutPrefixMessage
        )
        XCTAssertTrue(externalRendered.isExternalSync)
        XCTAssertEqual(externalRendered.text, externalWithoutPrefix.outcome)
        XCTAssertEqual(
            MessagePresentation.rawBodyText(for: externalWithoutPrefixMessage),
            externalWithoutPrefix.outcome
        )

        let localWithLegacyPrefix = try decodeBody([
            "kind": "done",
            "outcome": "【外部会话同步】\n这段前缀只是历史残留，不应再被当成外部同步。",
            "artifact_ids": [],
            "outcome_status": "done",
            "origin": "local_dispatch",
        ])
        XCTAssertFalse(localWithLegacyPrefix.isExternalSync)
        let localWithLegacyPrefixMessage = reportDoneMessage(
            body: localWithLegacyPrefix, id: "msg_local_with_legacy_prefix"
        )
        XCTAssertFalse(
            MessagePresentation.isExternalSyncReportDone(localWithLegacyPrefixMessage)
        )
        let localRendered = MessagePresentation.renderedBody(
            for: localWithLegacyPrefixMessage
        )
        XCTAssertFalse(localRendered.isExternalSync)
        XCTAssertEqual(localRendered.text, localWithLegacyPrefix.outcome)
        XCTAssertTrue(localRendered.text.hasPrefix(MessagePresentation.externalSyncPrefix))
        XCTAssertEqual(
            MessagePresentation.rawBodyText(for: localWithLegacyPrefixMessage),
            localWithLegacyPrefix.outcome
        )

        let externalWithPrefix = try decodeBody([
            "kind": "done",
            "outcome": "【外部会话同步】\n外部同步正文保留原有换行。\n第二行",
            "artifact_ids": [],
            "outcome_status": "done",
            "origin": "external_sync",
        ])
        XCTAssertTrue(externalWithPrefix.isExternalSync)
        let externalWithPrefixMessage = reportDoneMessage(
            body: externalWithPrefix, id: "msg_external_with_prefix"
        )
        let externalWithPrefixRendered = MessagePresentation.renderedBody(
            for: externalWithPrefixMessage
        )
        XCTAssertTrue(externalWithPrefixRendered.isExternalSync)
        XCTAssertEqual(
            externalWithPrefixRendered.text,
            "外部同步正文保留原有换行。\n第二行"
        )

        // Structured origin is normalized; any non-empty non-external origin
        // wins over the legacy prefix.
        let normalizedExternal = try decodeBody([
            "kind": "done",
            "outcome": "无前缀的大写来源正文。",
            "artifact_ids": [],
            "outcome_status": "done",
            "origin": "  EXTERNAL_SYNC  ",
        ])
        XCTAssertTrue(normalizedExternal.isExternalSync)

        let normalizedLocal = try decodeBody([
            "kind": "done",
            "outcome": "【外部会话同步】\n前缀正文",
            "artifact_ids": [],
            "outcome_status": "done",
            "origin": "  Local_Dispatch  ",
        ])
        XCTAssertFalse(normalizedLocal.isExternalSync)

        for origin in ["local_dispatch", "mcp_report", "recovery", "admin_report"] {
            let body = try decodeBody([
                "kind": "done",
                "outcome": "【外部会话同步】\n结构化来源非外部时正文保持原样。",
                "artifact_ids": [],
                "outcome_status": "done",
                "origin": origin,
            ])
            XCTAssertFalse(body.isExternalSync, origin)
            let originMessage = reportDoneMessage(
                body: body, id: "msg_origin_" + origin
            )
            XCTAssertFalse(
                MessagePresentation.isExternalSyncReportDone(originMessage), origin
            )
            let originRendered = MessagePresentation.renderedBody(for: originMessage)
            XCTAssertFalse(originRendered.isExternalSync, origin)
            XCTAssertEqual(originRendered.text, body.outcome, origin)
        }

        // Blank or absent origin still falls back to the legacy prefix.
        let blankOrigin = try decodeBody([
            "kind": "done",
            "outcome": "【外部会话同步】\n旧客户端只带前缀。",
            "artifact_ids": [],
            "outcome_status": "done",
            "origin": "   ",
        ])
        XCTAssertTrue(blankOrigin.isExternalSync)

        let absentOrigin = try decodeBody([
            "kind": "done",
            "outcome": "【外部会话同步】\n旧客户端没有结构化来源。",
            "artifact_ids": [],
        ])
        XCTAssertTrue(absentOrigin.isExternalSync)
    }

    func testTruncatedUsesExplicitFlagWithoutLegacyHeuristics() throws {
        let explicitTrue = try decodeBody([
            "kind": "done",
            "outcome": "完整正文",
            "artifact_ids": [],
            "outcome_status": "done",
            "origin": "external_sync",
            "truncated": true,
        ])
        XCTAssertEqual(explicitTrue.truncated, true)
        XCTAssertTrue(explicitTrue.isTruncated)
        let trueMessage = reportDoneMessage(body: explicitTrue, id: "msg_truncated_true")
        XCTAssertTrue(MessagePresentation.isTruncatedReportDone(trueMessage))

        let explicitFalse = try decodeBody([
            "kind": "done",
            "outcome": "完整正文",
            "artifact_ids": [],
            "outcome_status": "done",
            "origin": "external_sync",
            "truncated": false,
        ])
        XCTAssertEqual(explicitFalse.truncated, false)
        XCTAssertFalse(explicitFalse.isTruncated)
        let falseMessage = reportDoneMessage(body: explicitFalse, id: "msg_truncated_false")
        XCTAssertFalse(MessagePresentation.isTruncatedReportDone(falseMessage))
        XCTAssertEqual(try encodedObject(of: explicitFalse)["truncated"] as? Bool, false)

        // A long legacy outcome ending like a cut-off summary must not be
        // promoted to truncated without the structured flag.
        let legacyEllipsis = try decodeBody([
            "kind": "done",
            "outcome": "很长的旧报告……（全文见只读产物卡）",
            "artifact_ids": [],
        ])
        XCTAssertNil(legacyEllipsis.truncated)
        XCTAssertFalse(legacyEllipsis.isTruncated)
        XCTAssertFalse(
            MessagePresentation.isTruncatedReportDone(
                reportDoneMessage(body: legacyEllipsis, id: "msg_legacy_ellipsis")
            )
        )

        let omittedWithStructuredFields = try decodeBody([
            "kind": "done",
            "outcome": "结构化字段齐全但未声明截断的较长报告正文。",
            "artifact_ids": [],
            "outcome_status": "done",
            "origin": "external_sync",
        ])
        XCTAssertNil(omittedWithStructuredFields.truncated)
        XCTAssertFalse(omittedWithStructuredFields.isTruncated)
    }

    func testReportDoneHelpersGuardKindAndOtherKindsKeepLegacyPrefixSplitting() throws {
        let reportShapedBody: JSONValue = .object([
            "kind": .string("done"),
            "outcome": .string("执行失败：这是一条非 report.done 消息正文"),
            "artifact_ids": .array([]),
            "outcome_status": .string("failed"),
            "origin": .string("external_sync"),
            "truncated": .bool(true),
        ])
        let progressMessage = message(
            kind: PigeonMessageKind.reportProgress,
            body: reportShapedBody,
            id: "msg_progress_guard"
        )
        XCTAssertFalse(MessagePresentation.isFailedReportDone(progressMessage))
        XCTAssertFalse(MessagePresentation.isExternalSyncReportDone(progressMessage))
        XCTAssertFalse(MessagePresentation.isTruncatedReportDone(progressMessage))
        XCTAssertEqual(MessagePresentation.statusBadgeLabel(for: progressMessage), "进度")

        let chatMessage = message(
            kind: PigeonMessageKind.chatHuman,
            body: reportShapedBody,
            id: "msg_chat_guard"
        )
        XCTAssertFalse(MessagePresentation.isFailedReportDone(chatMessage))
        XCTAssertFalse(MessagePresentation.isExternalSyncReportDone(chatMessage))
        XCTAssertFalse(MessagePresentation.isTruncatedReportDone(chatMessage))
        XCTAssertEqual(MessagePresentation.statusBadgeLabel(for: chatMessage), "人类")

        // Non-report kinds keep the pre-Wave-7e prefix splitting behavior.
        let chatWithPrefix = message(
            kind: PigeonMessageKind.chatHuman,
            body: .object(["text": .string("【外部会话同步】\n普通外部消息")]),
            id: "msg_chat_external"
        )
        let chatRendered = MessagePresentation.renderedBody(for: chatWithPrefix)
        XCTAssertTrue(chatRendered.isExternalSync)
        XCTAssertEqual(chatRendered.text, "普通外部消息")

        // A malformed report.done body never crashes or invents semantics.
        let malformed = message(
            kind: PigeonMessageKind.reportDone,
            body: .object(["outcome_status": .string("failed")]),
            id: "msg_malformed_report_done"
        )
        XCTAssertFalse(MessagePresentation.isFailedReportDone(malformed))
        XCTAssertFalse(MessagePresentation.isExternalSyncReportDone(malformed))
        XCTAssertFalse(MessagePresentation.isTruncatedReportDone(malformed))
    }
}
