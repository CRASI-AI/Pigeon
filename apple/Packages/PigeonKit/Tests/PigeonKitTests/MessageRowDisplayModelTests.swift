import Foundation
import XCTest
@testable import PigeonKit

final class MessageRowDisplayModelTests: XCTestCase {
    private let alphaMissionID = "mis_alpha"

    // MARK: Fixtures

    private func makeRole(
        slot: String,
        name: String,
        providerKind: String? = "agy",
        sortOrder: Int = 0,
        enabled: Bool = true,
        colorToken: String = "blue"
    ) -> RoleProfile {
        RoleProfile(
            slot: slot,
            displayName: name,
            colorToken: colorToken,
            providerKind: providerKind,
            sortOrder: sortOrder,
            enabled: enabled
        )
    }

    private func makeSession(
        id: String,
        missionID: String = "mis_alpha",
        slot: String = "executor",
        active: Bool = true,
        state: String = "active",
        rev: Int64 = 1,
        nativeRef: String? = nil,
        generation: Int64 = 1,
        actorID: String? = nil,
        runID: String? = nil,
        activeTurnID: String? = nil,
        updatedAt: String = "2026-12-30T08:00:00Z"
    ) -> SessionSnapshot {
        SessionSnapshot(
            id: id,
            missionID: missionID,
            slot: slot,
            generation: generation,
            active: active,
            actorID: actorID ?? "actor-\(slot)",
            state: state,
            runID: runID,
            activeTurnID: activeTurnID,
            rev: rev,
            updatedAt: updatedAt,
            nativeRef: nativeRef
        )
    }

    private func makeMessage(
        id: String,
        missionID: String = "mis_alpha",
        authorID: String = "actor-executor",
        kind: String = PigeonMessageKind.chatHuman,
        sessionID: String? = nil,
        body: JSONValue = .object([:]),
        entityRef: String? = nil,
        runID: String? = nil,
        createdAt: String = "2026-12-30T08:00:00Z"
    ) -> MessageView {
        MessageView(
            id: id,
            missionID: missionID,
            runID: runID,
            sessionID: sessionID,
            turnID: nil,
            authorID: authorID,
            kind: kind,
            body: body,
            entityRef: entityRef,
            replyTo: nil,
            opID: nil,
            createdAt: createdAt
        )
    }

    private var roles: [RoleProfile] {
        [
            makeRole(
                slot: "orchestrator", name: "大脑", providerKind: "agy",
                sortOrder: 0, colorToken: "indigo"
            ),
            makeRole(
                slot: "reviewer", name: "评审", providerKind: "codex",
                sortOrder: 1, colorToken: "purple"
            ),
            makeRole(
                slot: "executor", name: "执行官", providerKind: "agy",
                sortOrder: 2, colorToken: "orange"
            ),
            makeRole(
                slot: "mapper", name: "测绘", providerKind: "dsh",
                sortOrder: 3, enabled: false, colorToken: "teal"
            ),
        ]
    }

    private var catalog: [String: EngineCatalogEntry] {
        [
            "agy": EngineCatalogEntry(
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
                        id: "gemini-pro-orchestrator",
                        displayName: "Orchestrator (Carbon)"
                    ),
                ]
            )
        ]
    }

    /// Mirrors the index `MissionChatView` builds once:
    /// all sessions of this mission, including inactive ones, keyed by id.
    private func sessionsIndex(
        _ sessions: [SessionSnapshot],
        missionID: String = "mis_alpha"
    ) -> [String: SessionSnapshot] {
        Dictionary(
            sessions
                .filter { session in session.missionID == missionID }
                .map { session in (session.id, session) },
            uniquingKeysWith: { _, latest in latest }
        )
    }

    /// Legacy per-row author resolution: the row filtered the raw session list
    /// by the message's mission on every render.
    private func legacyAuthor(
        for message: MessageView,
        allSessions: [SessionSnapshot],
        roles: [RoleProfile]
    ) -> (name: String, slot: String?, isHuman: Bool) {
        HumanPresentation.authorDisplay(
            for: message,
            sessions: allSessions.filter { session in
                session.missionID == message.missionID
            },
            roles: roles
        )
    }

    private func model(
        for message: MessageView,
        allSessions: [SessionSnapshot],
        index: [String: SessionSnapshot]? = nil,
        engineCatalog: [String: EngineCatalogEntry]? = nil,
        isArchivedMission: Bool = false,
        canWrite: Bool = true,
        isExpanded: Bool = false
    ) -> MessageRowDisplayModel {
        MessageRowDisplayModel.make(
            message: message,
            sessionsByID: index ?? sessionsIndex(allSessions),
            roles: roles,
            engineCatalog: engineCatalog ?? catalog,
            isArchivedMission: isArchivedMission,
            canWrite: canWrite,
            isExpanded: isExpanded
        )
    }

    private var mixedSessions: [SessionSnapshot] {
        [
            makeSession(
                id: "ses_exec", slot: "executor", active: true, state: "active",
                rev: 3, nativeRef: "session-mount-alpha"
            ),
            makeSession(
                id: "ses_rev_inactive", slot: "reviewer", active: false, state: "idle",
                rev: 9, nativeRef: "session-old-review"
            ),
            makeSession(
                id: "ses_beta", missionID: "mis_beta", slot: "executor",
                active: true, state: "active", rev: 1
            ),
        ]
    }

    private var mixedMessages: [MessageView] {
        [
            makeMessage(
                id: "msg_human", authorID: "device:mac",
                kind: PigeonMessageKind.chatHuman,
                body: .object(["text": .string("大家好")])
            ),
            makeMessage(
                id: "msg_human_session", authorID: "device:ipad",
                kind: PigeonMessageKind.chatHuman, sessionID: "ses_exec",
                body: .object(["text": .string("我带着会话发的人类消息")])
            ),
            makeMessage(
                id: "msg_done", authorID: "actor-executor",
                kind: PigeonMessageKind.reportDone, sessionID: "ses_exec",
                body: .object([
                    "kind": .string("done"),
                    "outcome": .string("全部完成"),
                    "artifact_ids": .array([
                        .string(" art_1 "), .string(""), .string("art_1"), .string("art_2"),
                    ]),
                ])
            ),
            makeMessage(
                id: "msg_progress_inactive", authorID: "actor-unmatched",
                kind: PigeonMessageKind.reportProgress,
                sessionID: "ses_rev_inactive",
                body: .object([
                    "kind": .string("progress"),
                    "phase": .string("复核"),
                    "text": .string("正在复核"),
                ])
            ),
            makeMessage(
                id: "msg_other_mission_session", authorID: "actor-ghost",
                kind: PigeonMessageKind.reportReady,
                sessionID: "ses_beta",
                body: .object([
                    "kind": .string("ready"),
                    "pack_digest": .string("digest"),
                    "scope_ref": .string("scope:alpha"),
                    "next_ref": .string("next:review"),
                ])
            ),
            makeMessage(
                id: "msg_gate", authorID: "actor-executor",
                kind: PigeonMessageKind.gateCard, sessionID: "ses_exec",
                entityRef: "gate_1"
            ),
            makeMessage(
                id: "msg_artifact", authorID: "actor-executor",
                kind: PigeonMessageKind.reportArtifact, sessionID: "ses_exec",
                body: .object([
                    "kind": .string("artifact"),
                    "media_type": .string("text/markdown"),
                ]),
                entityRef: "art_art_1"
            ),
        ]
    }

    // MARK: Equivalence with the legacy per-row behavior

    func testDisplayModelMatchesLegacyPerRowAuthorRoleAndRenderedFields() {
        let allSessions = mixedSessions
        let index = sessionsIndex(allSessions)
        let messages = mixedMessages
        XCTAssertEqual(messages.count, 7)

        for message in messages {
            let model = model(for: message, allSessions: allSessions, index: index)
            let legacy = legacyAuthor(for: message, allSessions: allSessions, roles: roles)

            XCTAssertEqual(model.authorName, legacy.name, message.id)
            XCTAssertEqual(model.authorSlot, legacy.slot, message.id)
            XCTAssertEqual(model.isHuman, legacy.isHuman, message.id)
            XCTAssertEqual(
                model.roleTone,
                HumanPresentation.roleTone(
                    slot: legacy.slot ?? legacy.name, roles: roles
                ),
                message.id
            )
            XCTAssertEqual(model.avatarLookup, legacy.slot ?? legacy.name, message.id)

            let rendered = MessagePresentation.renderedBody(for: message)
            XCTAssertEqual(model.renderedBody, rendered, message.id)
            XCTAssertEqual(model.isExternalSync, rendered.isExternalSync, message.id)

            XCTAssertEqual(
                model.statusBadgeLabel,
                MessagePresentation.statusBadgeLabel(for: message),
                message.id
            )
            XCTAssertEqual(
                model.isFailedReportDone,
                MessagePresentation.isFailedReportDone(message),
                message.id
            )
            XCTAssertEqual(
                model.quickForwardRoles.map(\.slot),
                ["orchestrator", "reviewer", "executor"],
                message.id
            )
            XCTAssertEqual(
                model.quickForwardBody,
                HandoffQuickForward.bodyText(for: message),
                message.id
            )
            XCTAssertEqual(
                model.copyText,
                message.kind == PigeonMessageKind.commandDispatch
                    ? model.plainText
                    : MessagePresentation.rawBodyText(for: message),
                message.id
            )
            XCTAssertEqual(
                model.isWideCard,
                message.kind == PigeonMessageKind.gateCard
                    || message.kind == PigeonMessageKind.reportArtifact,
                message.id
            )
            XCTAssertEqual(model.isRunningProgress, message.kind == PigeonMessageKind.reportProgress)
            XCTAssertEqual(model.id, message.id)
            XCTAssertEqual(model.roles, roles)
            XCTAssertFalse(model.isArchivedMission)
            XCTAssertTrue(model.canWrite)
        }
    }

    func testDisplayModelUsesAllMissionSessionsIncludingInactiveOnes() {
        let allSessions = mixedSessions
        let index = sessionsIndex(allSessions)

        // Active session resolves the seat and friendly role name.
        let done = mixedMessages.first { message in message.id == "msg_done" }!
        let doneModel = model(for: done, allSessions: allSessions, index: index)
        XCTAssertEqual(doneModel.authorName, "执行官")
        XCTAssertEqual(doneModel.authorSlot, "executor")
        XCTAssertFalse(doneModel.isHuman)
        XCTAssertEqual(doneModel.roleTone, .orange)

        // Inactive session of this mission still resolves the author (legacy
        // per-row filter included inactive sessions).
        let inactive = mixedMessages.first { message in message.id == "msg_progress_inactive" }!
        let inactiveModel = model(for: inactive, allSessions: allSessions, index: index)
        XCTAssertEqual(inactiveModel.authorName, "评审")
        XCTAssertEqual(inactiveModel.authorSlot, "reviewer")
        XCTAssertEqual(inactiveModel.roleTone, .purple)
        XCTAssertTrue(inactiveModel.isRunningProgress)
        XCTAssertEqual(inactiveModel.runningProgressText, "正在复核")

        // A session belonging to another mission is excluded, so resolution
        // falls back to the author id exactly like the old per-mission filter.
        let otherMission = mixedMessages.first { message in message.id == "msg_other_mission_session" }!
        let otherModel = model(for: otherMission, allSessions: allSessions, index: index)
        XCTAssertEqual(otherModel.authorName, "actor-ghost")
        XCTAssertNil(otherModel.authorSlot)
    }

    func testSessionsByIDIndexProducesIdenticalModelsToLegacyMissionFilter() {
        let allSessions = mixedSessions
        let indexFromAll = sessionsIndex(allSessions)
        let legacySessions = allSessions.filter { session in
            session.missionID == alphaMissionID
        }
        let indexFromLegacyFilter = Dictionary(
            uniqueKeysWithValues: legacySessions.map { session in
                (session.id, session)
            }
        )
        XCTAssertEqual(indexFromAll.count, indexFromLegacyFilter.count)
        XCTAssertEqual(Set(indexFromAll.keys), Set(indexFromLegacyFilter.keys))

        for message in mixedMessages {
            let indexModel = model(for: message, allSessions: allSessions, index: indexFromAll)
            let legacyModel = model(
                for: message, allSessions: allSessions, index: indexFromLegacyFilter
            )
            XCTAssertEqual(indexModel, legacyModel, message.id)
        }
    }

    /// The indexed author lookup (`sessionsByID:`) must resolve exactly like
    /// the legacy mission-filtered session array for every author shape:
    /// active/inactive sessions, cross-mission sessions, human messages,
    /// device dispatches and role-table fallbacks.
    func testAuthorDisplayDictionaryLookupMatchesLegacyMissionFilteredArray() {
        let legacySessions = mixedSessions.filter { session in
            session.missionID == alphaMissionID
        }
        let index = sessionsIndex(mixedSessions)
        for message in mixedMessages {
            let legacy = HumanPresentation.authorDisplay(
                for: message, sessions: legacySessions, roles: roles
            )
            let indexed = HumanPresentation.authorDisplay(
                for: message, sessionsByID: index, roles: roles
            )
            XCTAssertEqual(indexed.name, legacy.name, message.id)
            XCTAssertEqual(indexed.slot, legacy.slot, message.id)
            XCTAssertEqual(indexed.isHuman, legacy.isHuman, message.id)
        }
    }

    /// P2-04 source guard: row model construction must resolve the author
    /// through the mission-scoped `sessionsByID` dictionary instead of
    /// flattening it back into an array on every row render.
    func testMessageRowDisplayModelUsesDictionaryLookupWithoutLegacyArrayConversion() throws {
        let packageRoot = URL(fileURLWithPath: #filePath)
            .deletingLastPathComponent() // PigeonKitTests
            .deletingLastPathComponent() // Tests
            .deletingLastPathComponent() // PigeonKit
        let row = try String(
            contentsOf: packageRoot.appendingPathComponent(
                "Sources/PigeonKit/UI/MessageRowView.swift"
            ),
            encoding: .utf8
        )
        XCTAssertFalse(row.contains("Array(sessionsByID.values)"))
        XCTAssertTrue(row.contains("sessionsByID: sessionsByID"))
        XCTAssertTrue(row.contains("HumanPresentation.authorDisplay("))
    }

    func testHumanMessageIgnoresRoleTableAndSessionForAuthor() {
        let human = makeMessage(
            id: "msg_human_role", authorID: "executor",
            kind: PigeonMessageKind.chatHuman, sessionID: "ses_exec",
            body: .object(["text": .string("人类")])
        )
        let model = model(for: human, allSessions: mixedSessions)
        XCTAssertTrue(model.isHuman)
        XCTAssertEqual(model.authorName, "我")
        XCTAssertNil(model.authorSlot)
        XCTAssertEqual(model.avatarLookup, "我")
        XCTAssertEqual(model.roleTone, HumanPresentation.roleTone(slot: "我", roles: roles))
        XCTAssertFalse(model.canQuickForward)
        XCTAssertNil(model.quickForwardBody)
        XCTAssertEqual(model.copyText, "人类")
        XCTAssertEqual(model.plainText, "人类")
        XCTAssertFalse(model.isWideCard)
    }

    func testCustomRoleDisplayNameAndColorTokenResolveThroughRoleTable() {
        let extraRole = makeRole(
            slot: "qa", name: "质检", providerKind: "codex",
            sortOrder: 9, colorToken: "teal"
        )
        let customRoles = roles + [extraRole]
        let message = makeMessage(
            id: "msg_qa", authorID: "qa", kind: PigeonMessageKind.reportReady,
            body: .object([
                "kind": .string("ready"),
                "pack_digest": .string("digest"),
                "scope_ref": .string("s"),
                "next_ref": .string("n"),
            ])
        )
        let model = MessageRowDisplayModel.make(
            message: message,
            sessionsByID: sessionsIndex(mixedSessions),
            roles: customRoles,
            engineCatalog: catalog,
            isArchivedMission: false,
            canWrite: true
        )
        XCTAssertEqual(model.authorName, "质检")
        XCTAssertEqual(model.authorSlot, "qa")
        XCTAssertEqual(model.roleTone, .teal)
        XCTAssertEqual(model.avatarLookup, "qa")
    }

    // MARK: Dispatch heading, tags and copy text

    func testDispatchPlainTextTagsAndCopyMatchLegacyFormatting() {
        let dispatch = makeMessage(
            id: "msg_dispatch", authorID: "actor-executor",
            kind: PigeonMessageKind.commandDispatch, sessionID: "ses_exec",
            body: .object([
                "run_id": .string("run_1"),
                "operation_id": .string("op_1"),
                "slot": .string("executor"),
                "objective_ref": .string("objective:review"),
                "model": .string("gemini-4-neon"),
                "reasoning_effort": .string("xhigh"),
                "provider_kind": .string("antigravity"),
                "permission_tier": .string("workspace"),
                "prompt": .string("请复核这次变更"),
                "native_session_id": .string("session-abcdef1234567890"),
                "attachment_ids": .array([.string("art_img_1")]),
            ])
        )
        let model = model(for: dispatch, allSessions: mixedSessions)

        XCTAssertEqual(model.authorName, "执行官")
        XCTAssertEqual(model.authorSlot, "executor")
        XCTAssertFalse(model.isHuman)
        XCTAssertEqual(
            model.plainText,
            [
                "派发给 执行官 · Antigravity · 工作区读写 · objective:review",
                "续接会话 · session-abcd",
                "请复核这次变更",
            ].joined(separator: "\n")
        )
        XCTAssertEqual(model.copyText, model.plainText)
        XCTAssertEqual(model.dispatchModelTag, "Gemini Neon")
        XCTAssertEqual(model.dispatchEffortTag, "超高推理")
        XCTAssertEqual(model.message.dispatchAttachmentIDs, ["art_img_1"])
        XCTAssertNil(model.quickForwardBody)
        XCTAssertFalse(model.canQuickForward)
        XCTAssertFalse(model.isWideCard)
    }

    func testDeviceAuthoredDispatchIsHumanStyledAndKeepsPlainText() {
        let dispatch = makeMessage(
            id: "msg_dispatch_device", authorID: "device:mac",
            kind: PigeonMessageKind.commandDispatch,
            body: .object([
                "run_id": .string("run_1"),
                "operation_id": .string("op_1"),
                "slot": .string("reviewer"),
                "objective_ref": .string("objective:dispatch"),
                "provider_kind": .string("codex"),
                "permission_tier": .string("readonly"),
                "prompt": .string("检查边界"),
            ])
        )
        let model = model(for: dispatch, allSessions: mixedSessions)
        XCTAssertTrue(model.isHuman)
        XCTAssertEqual(model.authorName, "我")
        XCTAssertEqual(model.avatarLookup, "我")
        // Default objective refs are omitted from the heading.
        XCTAssertEqual(
            model.plainText,
            "派发给 评审 · Codex · 只读调研\n检查边界"
        )
        XCTAssertEqual(model.copyText, model.plainText)
        XCTAssertNil(model.dispatchModelTag)
        XCTAssertNil(model.dispatchEffortTag)
        XCTAssertFalse(model.canQuickForward)
    }

    func testDispatchModelTagFallsBackToRawModelWithoutCatalogMatch() {
        let body: JSONValue = .object([
            "run_id": .string("run_1"),
            "operation_id": .string("op_1"),
            "slot": .string("executor"),
            "objective_ref": .string("objective:review"),
            "model": .string("  unknown-model  "),
            "reasoning_effort": .string("turbo"),
            "provider_kind": .string("agy"),
        ])
        let dispatch = makeMessage(
            id: "msg_dispatch_unknown", authorID: "actor-executor",
            kind: PigeonMessageKind.commandDispatch, sessionID: "ses_exec",
            body: body
        )
        let withoutCatalog = model(
            for: dispatch, allSessions: mixedSessions, engineCatalog: [:]
        )
        XCTAssertEqual(withoutCatalog.dispatchModelTag, "unknown-model")
        XCTAssertEqual(withoutCatalog.dispatchEffortTag, "turbo")

        let withCatalog = model(for: dispatch, allSessions: mixedSessions)
        XCTAssertEqual(withCatalog.dispatchModelTag, "unknown-model")
        XCTAssertEqual(withCatalog.dispatchEffortTag, "turbo")

        let noModel = makeMessage(
            id: "msg_dispatch_no_model", authorID: "actor-executor",
            kind: PigeonMessageKind.commandDispatch, sessionID: "ses_exec",
            body: .object([
                "run_id": .string("run_1"),
                "operation_id": .string("op_1"),
                "slot": .string("executor"),
                "objective_ref": .string("objective:dispatch"),
            ])
        )
        let noModelDisplay = model(for: noModel, allSessions: mixedSessions)
        XCTAssertNil(noModelDisplay.dispatchModelTag)
        XCTAssertNil(noModelDisplay.dispatchEffortTag)
        XCTAssertEqual(noModelDisplay.plainText, "派发给 执行官")
    }

    func testDispatchModelTagResolvesLegacyProviderAliasLookup() {
        // "antigravity" aliases to catalog key "agy"; the model display name
        // resolves through the same lookup as the legacy store helper.
        let dispatch = makeMessage(
            id: "msg_dispatch_alias", authorID: "actor-executor",
            kind: PigeonMessageKind.commandDispatch, sessionID: "ses_exec",
            body: .object([
                "run_id": .string("run_1"),
                "operation_id": .string("op_1"),
                "slot": .string("executor"),
                "objective_ref": .string("objective:review"),
                "model": .string("gemini-pro-orchestrator"),
                "provider_kind": .string("antigravity"),
            ])
        )
        let model = model(for: dispatch, allSessions: mixedSessions)
        XCTAssertEqual(model.dispatchModelTag, "Orchestrator (Carbon)")
        XCTAssertNil(model.dispatchEffortTag)
    }

    // MARK: Report/progress/card semantics

    func testReportDoneArtifactsProgressAndFailureSemantics() {
        let done = makeMessage(
            id: "msg_done_artifacts", authorID: "actor-executor",
            kind: PigeonMessageKind.reportDone, sessionID: "ses_exec",
            body: .object([
                "kind": .string("done"),
                "outcome": .string("全部完成"),
                "artifact_ids": .array([
                    .string(" art_1 "), .string("art_1"), .string(""),
                    .string("art_2"), .string("  art_2  "),
                ]),
            ])
        )
        let doneModel = model(for: done, allSessions: mixedSessions)
        XCTAssertEqual(doneModel.reportDoneArtifactIDs, ["art_1", "art_2"])
        XCTAssertFalse(doneModel.isFailedReportDone)
        XCTAssertEqual(doneModel.statusBadgeLabel, "完成")
        XCTAssertEqual(doneModel.quickForwardBody, "全部完成")
        XCTAssertTrue(doneModel.canQuickForward)
        XCTAssertEqual(doneModel.copyText, "全部完成")
        XCTAssertEqual(doneModel.plainText, "已完成：全部完成")

        let failed = makeMessage(
            id: "msg_failed", authorID: "actor-executor",
            kind: PigeonMessageKind.reportDone, sessionID: "ses_exec",
            body: .object([
                "kind": .string("done"),
                "outcome": .string("执行失败：工具超时"),
                "artifact_ids": .array([]),
            ])
        )
        let failedModel = model(for: failed, allSessions: mixedSessions)
        XCTAssertTrue(failedModel.isFailedReportDone)
        XCTAssertEqual(failedModel.statusBadgeLabel, "失败")
        XCTAssertTrue(failedModel.reportDoneArtifactIDs.isEmpty)
        XCTAssertEqual(failedModel.quickForwardBody, "执行失败：工具超时")
        XCTAssertTrue(failedModel.canQuickForward)
        XCTAssertEqual(failedModel.copyText, "执行失败：工具超时")

        let emptyProgress = makeMessage(
            id: "msg_progress_empty", authorID: "actor-executor",
            kind: PigeonMessageKind.reportProgress, sessionID: "ses_exec",
            body: .object([
                "kind": .string("progress"),
                "phase": .string("执行"),
                "text": .string("   "),
            ])
        )
        let emptyProgressModel = model(for: emptyProgress, allSessions: mixedSessions)
        XCTAssertTrue(emptyProgressModel.isRunningProgress)
        XCTAssertEqual(emptyProgressModel.runningProgressText, "正在处理…")
        XCTAssertNil(emptyProgressModel.quickForwardBody)
        XCTAssertFalse(emptyProgressModel.canQuickForward)
        XCTAssertEqual(emptyProgressModel.statusBadgeLabel, "进度")
        XCTAssertFalse(emptyProgressModel.isWideCard)

        let trimmedProgress = makeMessage(
            id: "msg_progress_trimmed", authorID: "actor-executor",
            kind: PigeonMessageKind.reportProgress, sessionID: "ses_exec",
            body: .object([
                "kind": .string("progress"),
                "phase": .string("执行"),
                "text": .string("  编译中  "),
            ])
        )
        let trimmedModel = model(for: trimmedProgress, allSessions: mixedSessions)
        XCTAssertEqual(trimmedModel.runningProgressText, "编译中")
        XCTAssertEqual(trimmedModel.quickForwardBody, "编译中")
    }

    func testWideCardKindsAndArchivedCanWriteFlags() {
        let gate = makeMessage(
            id: "msg_gate_flags", authorID: "actor-executor",
            kind: PigeonMessageKind.gateCard, sessionID: "ses_exec",
            entityRef: "gate_1"
        )
        let artifact = makeMessage(
            id: "msg_artifact_flags", authorID: "actor-executor",
            kind: PigeonMessageKind.reportArtifact, sessionID: "ses_exec",
            entityRef: "art_1"
        )
        let done = mixedMessages.first { message in message.id == "msg_done" }!

        let gateModel = model(for: gate, allSessions: mixedSessions)
        let artifactModel = model(for: artifact, allSessions: mixedSessions)
        let doneModel = model(for: done, allSessions: mixedSessions)
        XCTAssertTrue(gateModel.isWideCard)
        XCTAssertTrue(artifactModel.isWideCard)
        XCTAssertFalse(doneModel.isWideCard)
        XCTAssertEqual(gateModel.statusBadgeLabel, "审批卡")
        XCTAssertEqual(artifactModel.statusBadgeLabel, "产物")

        let archivedModel = model(
            for: done, allSessions: mixedSessions,
            isArchivedMission: true, canWrite: false
        )
        XCTAssertTrue(archivedModel.isArchivedMission)
        XCTAssertFalse(archivedModel.canWrite)
        // canQuickForward stays a pure content predicate; the row disables the
        // control through canWrite/isArchivedMission, matching the legacy row.
        XCTAssertTrue(archivedModel.canQuickForward)
    }

    func testExternalSyncPrefixIsStrippedAndFlagged() {
        let external = makeMessage(
            id: "msg_external", authorID: "actor-executor",
            kind: PigeonMessageKind.reportDone, sessionID: "ses_exec",
            body: .object([
                "kind": .string("done"),
                "outcome": .string("【外部会话同步】\n外部结论"),
                "artifact_ids": .array([]),
            ])
        )
        let model = model(for: external, allSessions: mixedSessions)
        XCTAssertTrue(model.isExternalSync)
        XCTAssertEqual(model.renderedBody.text, "外部结论")
        XCTAssertEqual(model.renderedBody.isExternalSync, true)
        XCTAssertEqual(model.copyText, "【外部会话同步】\n外部结论")
        XCTAssertEqual(model.quickForwardBody, "【外部会话同步】\n外部结论")
    }

    func testDisplayModelIsAnEquatableImmutableValue() {
        let done = mixedMessages.first { message in message.id == "msg_done" }!
        let first = model(for: done, allSessions: mixedSessions)
        let second = model(for: done, allSessions: mixedSessions)
        XCTAssertEqual(first, second)
        XCTAssertEqual(first.id, done.id)
        XCTAssertEqual(first.message, done)

        let archived = model(
            for: done, allSessions: mixedSessions,
            isArchivedMission: true, canWrite: false
        )
        XCTAssertNotEqual(first, archived)
    }

    // MARK: Collapsed body presentation

    /// Deterministic long Markdown body with an exact character count so the
    /// expand-button title can be asserted verbatim. Forty lines of roughly 74
    /// characters are comfortably past both the line and character triggers
    /// and the minimum-savings gates.
    private func longMarkdownBody(
        totalCharacters: Int = 3000,
        lineCount: Int = 40
    ) -> String {
        let separatorCount = max(lineCount - 1, 0)
        let contentCharacters = totalCharacters - separatorCount
        let baseLength = contentCharacters / lineCount
        let remainder = contentCharacters % lineCount
        let filler = "性能验证正文"
        var lines: [String] = []
        for index in 0..<lineCount {
            let targetLength = baseLength + (index < remainder ? 1 : 0)
            var line = "第\(index + 1)段 "
            while line.count < targetLength {
                line += filler
            }
            lines.append(String(line.prefix(targetLength)))
        }
        let body = lines.joined(separator: "\n")
        XCTAssertEqual(body.count, totalCharacters)
        return body
    }

    private func longReportDoneMessage(
        id: String = "msg_long_report",
        outcome: String
    ) -> MessageView {
        makeMessage(
            id: id,
            authorID: "actor-executor",
            kind: PigeonMessageKind.reportDone,
            sessionID: "ses_exec",
            body: .object([
                "kind": .string("done"),
                "outcome": .string(outcome),
                "artifact_ids": .array([]),
            ])
        )
    }

    private func expectedExpandButtonTitle(totalCharacters: Int) -> String {
        String(
            format: "展开全文（约 %.1f 千字）",
            locale: Locale(identifier: "en_US_POSIX"),
            Double(totalCharacters) / 1000.0
        )
    }

    func testLongReportDoneCollapsesPreviewWhileCopyAndForwardStayFull() {
        let body = longMarkdownBody()
        let message = longReportDoneMessage(outcome: body)
        let collapsed = model(for: message, allSessions: mixedSessions)

        XCTAssertTrue(collapsed.isBodyCollapsible)
        XCTAssertTrue(collapsed.isBodyCollapsed)
        XCTAssertFalse(collapsed.isBodyExpanded)
        XCTAssertTrue(collapsed.bodyCollapse.isCollapsible)
        XCTAssertEqual(collapsed.displayBodyText, collapsed.bodyCollapse.previewText)
        XCTAssertNotEqual(collapsed.displayBodyText, body)
        XCTAssertLessThan(collapsed.displayBodyText.count, body.count)
        XCTAssertEqual(collapsed.bodyCollapse.totalCharacters, body.count)
        XCTAssertGreaterThan(collapsed.bodyCollapse.omittedCharacters, 0)
        XCTAssertGreaterThan(collapsed.bodyCollapse.omittedLines, 0)
        XCTAssertEqual(
            collapsed.bodyToggleTitle, collapsed.bodyCollapse.expandButtonTitle
        )
        XCTAssertEqual(
            collapsed.bodyToggleTitle,
            expectedExpandButtonTitle(totalCharacters: body.count)
        )
        XCTAssertTrue(collapsed.bodyToggleTitle.hasPrefix("展开全文（约 "))
        XCTAssertTrue(collapsed.bodyToggleTitle.hasSuffix(" 千字）"))

        // Copy, quick-forward, plain text and the Markdown source all keep the
        // complete original so collapsing is presentation-only.
        XCTAssertEqual(collapsed.renderedBody.text, body)
        XCTAssertEqual(collapsed.copyText, body)
        XCTAssertEqual(collapsed.quickForwardBody, body)
        XCTAssertEqual(collapsed.plainText, "已完成：" + body)
        XCTAssertTrue(collapsed.canCopyMessage)
        XCTAssertTrue(collapsed.canQuickForward)
    }

    func testLongReportDoneExpandedShowsFullBodyAndCollapseTitle() {
        let body = longMarkdownBody()
        let message = longReportDoneMessage(outcome: body)
        let collapsed = model(for: message, allSessions: mixedSessions)
        let expanded = model(
            for: message, allSessions: mixedSessions, isExpanded: true
        )

        XCTAssertTrue(expanded.isBodyCollapsible)
        XCTAssertTrue(expanded.isBodyExpanded)
        XCTAssertFalse(expanded.isBodyCollapsed)
        XCTAssertEqual(expanded.displayBodyText, body)
        XCTAssertEqual(expanded.displayBodyText, expanded.renderedBody.text)
        XCTAssertEqual(expanded.bodyToggleTitle, "收起")
        XCTAssertEqual(expanded.bodyCollapse.collapseButtonTitle, "收起")
        XCTAssertEqual(expanded.copyText, body)
        XCTAssertEqual(expanded.quickForwardBody, body)
        XCTAssertEqual(expanded.plainText, "已完成：" + body)
        // Expansion is part of model equality.
        XCTAssertNotEqual(expanded, collapsed)
        XCTAssertNotEqual(collapsed, expanded)
    }

    func testAnotherEligibleKindAlsoCollapsesAndExpands() {
        let body = longMarkdownBody()
        let message = makeMessage(
            id: "msg_long_unknown",
            authorID: "actor-executor",
            kind: PigeonMessageKind.reportUnknown,
            sessionID: "ses_exec",
            body: .object(["text": .string(body)])
        )
        let collapsed = model(for: message, allSessions: mixedSessions)
        XCTAssertEqual(collapsed.renderedBody.text, body)
        XCTAssertTrue(collapsed.isBodyCollapsible)
        XCTAssertTrue(collapsed.isBodyCollapsed)
        XCTAssertEqual(collapsed.displayBodyText, collapsed.bodyCollapse.previewText)
        XCTAssertEqual(collapsed.copyText, body)
        XCTAssertEqual(collapsed.plainText, body)

        let expanded = model(
            for: message, allSessions: mixedSessions, isExpanded: true
        )
        XCTAssertTrue(expanded.isBodyExpanded)
        XCTAssertFalse(expanded.isBodyCollapsed)
        XCTAssertEqual(expanded.displayBodyText, body)
        XCTAssertEqual(expanded.bodyToggleTitle, "收起")
        XCTAssertNotEqual(collapsed, expanded)
    }

    func testIneligibleKindsNeverCollapseEvenWithLongBodies() {
        let body = longMarkdownBody()
        let human = makeMessage(
            id: "msg_long_human", authorID: "device:mac",
            kind: PigeonMessageKind.chatHuman,
            body: .object(["text": .string(body)])
        )
        let gate = makeMessage(
            id: "msg_long_gate", authorID: "actor-executor",
            kind: PigeonMessageKind.gateCard, sessionID: "ses_exec",
            body: .object(["text": .string(body)]),
            entityRef: "gate_1"
        )
        let artifact = makeMessage(
            id: "msg_long_artifact", authorID: "actor-executor",
            kind: PigeonMessageKind.reportArtifact, sessionID: "ses_exec",
            body: .object([
                "kind": .string("artifact"),
                "text": .string(body),
            ]),
            entityRef: "art_1"
        )
        let dispatch = makeMessage(
            id: "msg_long_dispatch", authorID: "actor-executor",
            kind: PigeonMessageKind.commandDispatch, sessionID: "ses_exec",
            body: .object(["text": .string(body)])
        )
        let progress = makeMessage(
            id: "msg_long_progress", authorID: "actor-executor",
            kind: PigeonMessageKind.reportProgress, sessionID: "ses_exec",
            body: .object([
                "kind": .string("progress"),
                "phase": .string("执行"),
                "text": .string(body),
            ])
        )
        let cases: [(label: String, message: MessageView)] = [
            ("chat.human", human),
            ("gate.card", gate),
            ("report.artifact", artifact),
            ("command.dispatch", dispatch),
            ("report.progress", progress),
        ]
        for entry in cases {
            let collapsed = model(for: entry.message, allSessions: mixedSessions)
            XCTAssertFalse(collapsed.isBodyCollapsible, entry.label)
            XCTAssertFalse(collapsed.isBodyCollapsed, entry.label)
            XCTAssertFalse(collapsed.bodyCollapse.isCollapsible, entry.label)
            XCTAssertEqual(
                collapsed.displayBodyText, collapsed.renderedBody.text, entry.label
            )
            XCTAssertTrue(
                collapsed.renderedBody.text.contains("性能验证正文"), entry.label
            )
            XCTAssertEqual(
                collapsed.bodyCollapse.previewText,
                collapsed.renderedBody.text,
                entry.label
            )
            XCTAssertEqual(collapsed.bodyCollapse.omittedCharacters, 0, entry.label)
            XCTAssertEqual(collapsed.bodyCollapse.omittedLines, 0, entry.label)

            // Passing isExpanded for an ineligible kind never changes the model.
            let expanded = model(
                for: entry.message, allSessions: mixedSessions, isExpanded: true
            )
            XCTAssertFalse(expanded.isBodyExpanded, entry.label)
            XCTAssertEqual(expanded, collapsed, entry.label)
        }
    }

    func testExpandingOneRowDoesNotChangeAnotherRowsModel() {
        let body = longMarkdownBody()
        let first = longReportDoneMessage(id: "msg_long_first", outcome: body)
        let second = longReportDoneMessage(id: "msg_long_second", outcome: body)

        let firstCollapsed = model(for: first, allSessions: mixedSessions)
        let firstExpanded = model(
            for: first, allSessions: mixedSessions, isExpanded: true
        )
        let secondCollapsed = model(for: second, allSessions: mixedSessions)
        let secondAfterFirstExpanded = model(
            for: second, allSessions: mixedSessions
        )

        XCTAssertNotEqual(firstCollapsed, firstExpanded)
        XCTAssertEqual(secondCollapsed, secondAfterFirstExpanded)
        XCTAssertFalse(secondAfterFirstExpanded.isBodyExpanded)
        XCTAssertTrue(secondAfterFirstExpanded.isBodyCollapsed)
        XCTAssertEqual(
            secondAfterFirstExpanded.displayBodyText,
            secondCollapsed.displayBodyText
        )
        // The expanded first row still differs from the untouched second row.
        XCTAssertNotEqual(firstExpanded, secondCollapsed)
    }

    // MARK: MessageStreamProjection equivalence

    private func projectionMessage(
        id: String,
        kind: String,
        sessionID: String? = nil,
        authorID: String = "actor-executor",
        body: JSONValue = .object([:])
    ) -> MessageView {
        makeMessage(
            id: id,
            authorID: authorID,
            kind: kind,
            sessionID: sessionID,
            body: body
        )
    }

    private func progressBody(_ text: String) -> JSONValue {
        .object([
            "kind": .string("progress"),
            "phase": .string("执行"),
            "text": .string(text),
        ])
    }

    private func doneBody(_ outcome: String) -> JSONValue {
        .object([
            "kind": .string("done"),
            "outcome": .string(outcome),
            "artifact_ids": .array([]),
        ])
    }

    /// The array overload must keep `sessions.first(where:)` first-wins
    /// semantics when a session id appears twice in the input array.
    func testProjectionArrayOverloadUsesFirstDuplicateSessionForRoleLookup() {
        let sessions = [
            makeSession(id: "ses_dup", slot: "first-seat"),
            makeSession(id: "ses_dup", slot: "second-seat"),
        ]
        let messages = [
            projectionMessage(
                id: "msg_dup_progress",
                kind: PigeonMessageKind.reportProgress,
                sessionID: "ses_dup",
                body: progressBody("进行中")
            ),
            projectionMessage(
                id: "msg_dup_done",
                kind: PigeonMessageKind.reportDone,
                authorID: "first-seat",
                body: doneBody("完成")
            ),
        ]
        let visible = MessageStreamProjection.visibleMessages(
            from: messages, sessions: sessions
        )
        XCTAssertEqual(visible.map { message in message.id }, ["msg_dup_done"])
    }

    /// Regression for the page-level projection scope: the timeline's row
    /// index includes inactive sessions, but the projection must keep the
    /// legacy active-only scope. A progress row from an inactive session can
    /// share the active session's slot, yet legacy role pairing keyed it by
    /// `session:<id>` (because the inactive session was absent from the
    /// active list) and kept it visible.
    func testProjectionActiveScopedLookupKeepsHistoricalProgressFromInactiveSession() {
        let activeSession = makeSession(
            id: "ses_active", slot: "executor", active: true, state: "active", rev: 2
        )
        let inactiveSession = makeSession(
            id: "ses_inactive", slot: "executor", active: false, state: "idle", rev: 1
        )
        let messages = [
            projectionMessage(
                id: "msg_historical_progress",
                kind: PigeonMessageKind.reportProgress,
                sessionID: "ses_inactive",
                body: progressBody("旧会话仍在执行")
            ),
            projectionMessage(
                id: "msg_current_done",
                kind: PigeonMessageKind.reportDone,
                sessionID: "ses_active",
                body: doneBody("当前会话完成")
            ),
        ]

        // Legacy call shape: only active sessions of the mission.
        let legacyVisible = MessageStreamProjection.visibleMessages(
            from: messages, sessions: [activeSession]
        )
        XCTAssertEqual(
            legacyVisible.map { message in message.id },
            ["msg_historical_progress", "msg_current_done"]
        )

        // The same active-only scope through the first-wins dictionary
        // overload keeps the historical progress row visible.
        let activeScopedIndex = ["ses_active": activeSession]
        let activeScopedVisible = MessageStreamProjection.visibleMessages(
            from: messages, sessionsByID: activeScopedIndex
        )
        XCTAssertEqual(
            activeScopedVisible.map { message in message.id },
            ["msg_historical_progress", "msg_current_done"]
        )
        XCTAssertEqual(activeScopedVisible, legacyVisible)

        // Passing the all-sessions row index would pair the inactive
        // progress with the active done by slot and hide it; that is exactly
        // the parity change the page must avoid.
        let allSessionsIndex = [
            "ses_inactive": inactiveSession,
            "ses_active": activeSession,
        ]
        let allScopedVisible = MessageStreamProjection.visibleMessages(
            from: messages, sessionsByID: allSessionsIndex
        )
        XCTAssertEqual(allScopedVisible.map { message in message.id }, ["msg_current_done"])
        XCTAssertNotEqual(allScopedVisible, legacyVisible)
    }

    func testProjectionDictionaryOverloadMatchesLegacyArrayOverloadOnLargeHistory() {
        // 56 distinct sessions plus two duplicate-id entries: more than 50
        // sessions in total.
        var sessions: [SessionSnapshot] = []
        for index in 0..<56 {
            sessions.append(
                makeSession(
                    id: "ses_\(index)",
                    slot: "seat_\(index % 7)",
                    active: index % 2 == 0,
                    state: index % 2 == 0 ? "active" : "idle",
                    rev: Int64(index + 1)
                )
            )
        }
        sessions.append(makeSession(id: "ses_dup", slot: "dup-first", rev: 101))
        sessions.append(makeSession(id: "ses_dup", slot: "dup-second", rev: 102))

        var messages: [MessageView] = []
        // Dispatch body slot wins over the session lookup.
        messages.append(
            projectionMessage(
                id: "msg_dispatch_pair_progress",
                kind: PigeonMessageKind.reportProgress,
                sessionID: "ses_0",
                body: progressBody("派发中")
            )
        )
        messages.append(
            projectionMessage(
                id: "msg_dispatch_pair_done",
                kind: PigeonMessageKind.commandDispatch,
                sessionID: "ses_0",
                body: .object([
                    "run_id": .string("run_1"),
                    "operation_id": .string("op_1"),
                    "slot": .string("seat_0"),
                    "objective_ref": .string("objective:review"),
                ])
            )
        )
        // Duplicate session id: first-wins pairs the progress with dup-first,
        // so a dup-first done hides it while a dup-second done does not hide
        // the later progress message.
        messages.append(
            projectionMessage(
                id: "msg_dup_first_progress",
                kind: PigeonMessageKind.reportProgress,
                sessionID: "ses_dup",
                body: progressBody("首次槽位")
            )
        )
        messages.append(
            projectionMessage(
                id: "msg_dup_first_done",
                kind: PigeonMessageKind.reportDone,
                authorID: "dup-first",
                body: doneBody("首次槽位完成")
            )
        )
        messages.append(
            projectionMessage(
                id: "msg_dup_second_progress",
                kind: PigeonMessageKind.reportProgress,
                sessionID: "ses_dup",
                body: progressBody("仍应可见")
            )
        )
        messages.append(
            projectionMessage(
                id: "msg_dup_second_done",
                kind: PigeonMessageKind.reportDone,
                authorID: "dup-second",
                body: doneBody("第二槽位完成")
            )
        )
        // Session-id fallback when the referenced session is unknown.
        messages.append(
            projectionMessage(
                id: "msg_orphan_session_progress",
                kind: PigeonMessageKind.reportProgress,
                sessionID: "ses_ghost",
                authorID: "actor-fallback",
                body: progressBody("孤儿会话")
            )
        )
        messages.append(
            projectionMessage(
                id: "msg_orphan_session_done",
                kind: PigeonMessageKind.reportDone,
                sessionID: "ses_ghost",
                authorID: "actor-other",
                body: doneBody("孤儿完成")
            )
        )
        // Session lookup and author fallback agree on the same slot.
        messages.append(
            projectionMessage(
                id: "msg_session_role_progress",
                kind: PigeonMessageKind.reportProgress,
                sessionID: "ses_1",
                body: progressBody("会话角色")
            )
        )
        messages.append(
            projectionMessage(
                id: "msg_author_same_role_done",
                kind: PigeonMessageKind.reportDone,
                authorID: "seat_1",
                body: doneBody("同角色完成")
            )
        )
        // Author fallback pairing without any session id.
        messages.append(
            projectionMessage(
                id: "msg_author_progress",
                kind: PigeonMessageKind.reportProgress,
                authorID: "seat_2",
                body: progressBody("作者兜底")
            )
        )
        messages.append(
            projectionMessage(
                id: "msg_author_done",
                kind: PigeonMessageKind.reportDone,
                authorID: "seat_2",
                body: doneBody("作者兜底完成")
            )
        )
        // Blank author and no session yields no role key: always kept.
        messages.append(
            projectionMessage(
                id: "msg_nil_role_progress",
                kind: PigeonMessageKind.reportProgress,
                authorID: "   ",
                body: progressBody("无角色")
            )
        )
        messages.append(
            projectionMessage(
                id: "msg_plain_kept",
                kind: PigeonMessageKind.reportReady,
                sessionID: "ses_2",
                body: .object([
                    "kind": .string("ready"),
                    "pack_digest": .string("digest"),
                    "scope_ref": .string("scope"),
                    "next_ref": .string("next"),
                ])
            )
        )

        let patternKinds = [
            PigeonMessageKind.reportProgress,
            PigeonMessageKind.reportDone,
            PigeonMessageKind.reportReady,
            PigeonMessageKind.commandDispatch,
            PigeonMessageKind.chatHuman,
            PigeonMessageKind.reportUnknown,
        ]
        var index = 0
        while messages.count < 403 {
            let kind = patternKinds[index % patternKinds.count]
            let sessionID = index % 4 == 0 ? nil : "ses_\(index % 56)"
            let authorID = "actor_\(index % 13)"
            let body: JSONValue
            switch kind {
            case PigeonMessageKind.reportProgress:
                body = progressBody("进度 \(index)")
            case PigeonMessageKind.reportDone:
                body = doneBody("完成 \(index)")
            case PigeonMessageKind.reportReady:
                body = .object([
                    "kind": .string("ready"),
                    "pack_digest": .string("digest-\(index)"),
                    "scope_ref": .string("scope"),
                    "next_ref": .string("next"),
                ])
            case PigeonMessageKind.commandDispatch:
                body = .object([
                    "run_id": .string("run_\(index)"),
                    "operation_id": .string("op_\(index)"),
                    "slot": .string("seat_\(index % 7)"),
                    "objective_ref": .string("objective:dispatch"),
                ])
            default:
                body = .object(["text": .string("消息 \(index)")])
            }
            messages.append(
                projectionMessage(
                    id: "msg_gen_\(index)",
                    kind: kind,
                    sessionID: sessionID,
                    authorID: authorID,
                    body: body
                )
            )
            index += 1
        }
        XCTAssertEqual(messages.count, 403)
        XCTAssertGreaterThan(sessions.count, 50)

        let legacy = MessageStreamProjection.visibleMessages(
            from: messages, sessions: sessions
        )
        var firstWinsIndex: [String: SessionSnapshot] = [:]
        for session in sessions where firstWinsIndex[session.id] == nil {
            firstWinsIndex[session.id] = session
        }
        XCTAssertEqual(firstWinsIndex["ses_dup"]?.slot, "dup-first")
        let indexed = MessageStreamProjection.visibleMessages(
            from: messages, sessionsByID: firstWinsIndex
        )

        XCTAssertEqual(
            indexed.map { message in message.id },
            legacy.map { message in message.id }
        )
        XCTAssertEqual(indexed, legacy)
        XCTAssertLessThan(indexed.count, messages.count)

        let legacyIDs = Set(legacy.map { message in message.id })
        XCTAssertFalse(legacyIDs.contains("msg_dispatch_pair_progress"))
        XCTAssertTrue(legacyIDs.contains("msg_dispatch_pair_done"))
        XCTAssertFalse(legacyIDs.contains("msg_dup_first_progress"))
        XCTAssertTrue(legacyIDs.contains("msg_dup_first_done"))
        XCTAssertTrue(legacyIDs.contains("msg_dup_second_progress"))
        XCTAssertTrue(legacyIDs.contains("msg_dup_second_done"))
        XCTAssertFalse(legacyIDs.contains("msg_orphan_session_progress"))
        XCTAssertTrue(legacyIDs.contains("msg_orphan_session_done"))
        XCTAssertFalse(legacyIDs.contains("msg_session_role_progress"))
        XCTAssertTrue(legacyIDs.contains("msg_author_same_role_done"))
        XCTAssertFalse(legacyIDs.contains("msg_author_progress"))
        XCTAssertTrue(legacyIDs.contains("msg_author_done"))
        XCTAssertTrue(legacyIDs.contains("msg_nil_role_progress"))
        XCTAssertTrue(legacyIDs.contains("msg_plain_kept"))
    }
}
