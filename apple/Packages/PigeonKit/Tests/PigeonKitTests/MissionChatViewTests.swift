import XCTest
@testable import PigeonKit

final class MissionChatViewTests: XCTestCase {
    // MARK: Fixtures

    private func session(
        id: String,
        missionID: String = "mis_alpha",
        slot: String = "executor",
        active: Bool = true,
        state: String = "active",
        rev: Int64 = 1,
        nativeRef: String? = nil,
        generation: Int64 = 1,
        actorID: String = "actor-executor",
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
            actorID: actorID,
            state: state,
            runID: runID,
            activeTurnID: activeTurnID,
            rev: rev,
            updatedAt: updatedAt,
            nativeRef: nativeRef
        )
    }

    private func key(
        _ sessions: [SessionSnapshot],
        missionID: String = "mis_alpha"
    ) -> String {
        MissionTelemetryRefreshKey.make(missionID: missionID, sessions: sessions)
    }

    // MARK: Scoped telemetry refresh key

    func testTelemetryRefreshKeyIgnoresOtherMissionsAndHighWater() {
        let current = session(id: "ses_1", state: "active", rev: 3, nativeRef: "ref-a")
        let base = key([current])

        let otherMissionLow = session(
            id: "ses_beta", missionID: "mis_beta", state: "idle", rev: 1,
            nativeRef: "other-low"
        )
        let otherMissionHigh = session(
            id: "ses_beta", missionID: "mis_beta", state: "active", rev: 99,
            nativeRef: "other-high"
        )

        // Events/revs on another mission never move this mission's key.
        XCTAssertEqual(key([current, otherMissionLow]), base)
        XCTAssertEqual(key([otherMissionHigh, current]), base)
        XCTAssertEqual(key([current, otherMissionLow, otherMissionHigh]), base)

        // The key is built only from the allowed active-session fields; there
        // is no high-water input or literal anywhere in it.
        XCTAssertEqual(base, "mis_alpha|ses_1\u{1F}3\u{1F}active\u{1F}ref-a")
        XCTAssertFalse(base.contains("highWater"))
        XCTAssertFalse(base.contains("high_water"))
        XCTAssertFalse(base.contains("42"))
    }

    func testTelemetryRefreshKeyChangesWhenCurrentMissionActiveSessionChanges() {
        let baseSession = session(id: "ses_1", state: "active", rev: 3, nativeRef: "ref-a")
        let base = key([baseSession])

        XCTAssertNotEqual(
            key([session(id: "ses_1", state: "active", rev: 4, nativeRef: "ref-a")]),
            base
        )
        XCTAssertNotEqual(
            key([session(id: "ses_1", state: "waiting_human", rev: 3, nativeRef: "ref-a")]),
            base
        )
        XCTAssertNotEqual(
            key([session(id: "ses_1", state: "active", rev: 3, nativeRef: "ref-b")]),
            base
        )
        XCTAssertNotEqual(
            key([session(id: "ses_1", state: "active", rev: 3, nativeRef: nil)]),
            base
        )
        XCTAssertNotEqual(key([]), base)

        // Adding/removing another active session of this mission changes it.
        let second = session(
            id: "ses_2", slot: "reviewer", state: "idle", rev: 1, nativeRef: nil
        )
        XCTAssertNotEqual(key([baseSession, second]), base)
        XCTAssertEqual(key([second, baseSession]), key([baseSession, second]))
        XCTAssertNotEqual(
            key([baseSession, session(id: "ses_2", slot: "reviewer", state: "idle", rev: 2)]),
            key([baseSession, second])
        )
    }

    func testTelemetryRefreshKeyIgnoresInactiveSessionsAndUnrelatedFields() {
        let active = session(
            id: "ses_1", slot: "executor", active: true, state: "active",
            rev: 3, nativeRef: "ref-a"
        )
        let base = key([active])

        let inactive = session(
            id: "ses_inactive", slot: "reviewer", active: false, state: "idle",
            rev: 9, nativeRef: "ref-old"
        )
        XCTAssertEqual(key([active, inactive]), base)
        XCTAssertEqual(
            key([session(
                id: "ses_inactive", slot: "reviewer", active: false,
                state: "waiting_human", rev: 100, nativeRef: "ref-other"
            )]),
            key([])
        )

        // Slot, timestamps, generation, actor/run/turn ids are not part of the
        // key: changing them on an active session keeps it stable.
        let mutatedUnrelatedFields = session(
            id: "ses_1", slot: "reviewer", active: true, state: "active",
            rev: 3, nativeRef: "ref-a", generation: 42,
            actorID: "actor-other", runID: "run_x", activeTurnID: "turn_x",
            updatedAt: "2030-01-01T00:00:00Z"
        )
        XCTAssertEqual(key([mutatedUnrelatedFields]), base)
    }

    func testTelemetryRefreshKeyIgnoresOtherMissionSessionsWithSameIdentifier() {
        let alpha = session(id: "ses_1", state: "active", rev: 3, nativeRef: "ref-a")
        let betaSameID = session(
            id: "ses_1", missionID: "mis_beta", state: "waiting_human",
            rev: 99, nativeRef: "other"
        )
        XCTAssertEqual(
            key([alpha, betaSameID], missionID: "mis_alpha"),
            key([alpha], missionID: "mis_alpha")
        )
        XCTAssertEqual(
            key([alpha, betaSameID], missionID: "mis_beta"),
            key([betaSameID], missionID: "mis_beta")
        )
        XCTAssertNotEqual(
            key([alpha], missionID: "mis_alpha"),
            key([betaSameID], missionID: "mis_beta")
        )
    }

    func testTelemetryRefreshKeyIsDeterministicAcrossInputOrdering() {
        let sessions = [
            session(id: "ses_c", slot: "reviewer", state: "idle", rev: 2),
            session(id: "ses_a", slot: "executor", state: "active", rev: 1),
            session(id: "ses_b", slot: "orchestrator", state: "waiting_human", rev: 3),
        ]
        let forward = key(sessions)
        let reversed = key(Array(sessions.reversed()))
        let shuffled = key([sessions[1], sessions[2], sessions[0]])
        XCTAssertEqual(forward, reversed)
        XCTAssertEqual(forward, shuffled)
    }

    // MARK: Composer submission guard

    private struct SimulatedComposerState: Equatable {
        var submitting = false
        var error: String?
    }

    /// Mirrors the composer's async completion path: only a settled current
    /// submission may clear `composerSubmitting` or write `composerError`.
    @discardableResult
    private func completeSubmission(
        tracker: ComposerSubmissionTracker,
        token: ComposerSubmissionTracker.Token,
        state: inout SimulatedComposerState,
        succeeded: Bool,
        errorMessage: String? = nil
    ) -> Bool {
        guard tracker.settle(token) else { return false }
        state.submitting = false
        if !succeeded {
            state.error = errorMessage
        }
        return true
    }

    func testCurrentSubmissionCanSettleAndClearSubmitting() {
        let tracker = ComposerSubmissionTracker(currentMissionID: "mis_alpha")
        let token = tracker.begin(submissionID: "sub-1", missionID: "mis_alpha")
        XCTAssertTrue(tracker.isCurrent(token))
        XCTAssertEqual(tracker.activeSubmissionID, "sub-1")
        XCTAssertEqual(tracker.activeMissionID, "mis_alpha")

        var state = SimulatedComposerState(submitting: true, error: nil)
        XCTAssertTrue(
            completeSubmission(
                tracker: tracker, token: token, state: &state, succeeded: true
            )
        )
        XCTAssertFalse(state.submitting)
        XCTAssertNil(state.error)
        XCTAssertFalse(tracker.isCurrent(token))
        XCTAssertFalse(tracker.settle(token))
        XCTAssertNil(tracker.activeSubmissionID)
        XCTAssertNil(tracker.activeMissionID)
    }

    func testCurrentSubmissionFailureCanClearSubmittingAndSetError() {
        let tracker = ComposerSubmissionTracker(currentMissionID: "mis_alpha")
        let token = tracker.begin(submissionID: "sub-1", missionID: "mis_alpha")
        var state = SimulatedComposerState(submitting: true, error: nil)

        XCTAssertTrue(
            completeSubmission(
                tracker: tracker, token: token, state: &state,
                succeeded: false, errorMessage: "图片上传失败"
            )
        )
        XCTAssertFalse(state.submitting)
        XCTAssertEqual(state.error, "图片上传失败")
        XCTAssertFalse(tracker.isCurrent(token))
    }

    func testStaleSubmissionCannotClearNewerSubmissionOrSetError() {
        let tracker = ComposerSubmissionTracker(currentMissionID: "mis_alpha")
        let staleToken = tracker.begin(submissionID: "sub-old", missionID: "mis_alpha")
        let currentToken = tracker.begin(submissionID: "sub-new", missionID: "mis_alpha")

        var state = SimulatedComposerState(submitting: true, error: nil)
        XCTAssertFalse(tracker.isCurrent(staleToken))
        XCTAssertFalse(
            completeSubmission(
                tracker: tracker, token: staleToken, state: &state,
                succeeded: false, errorMessage: "旧错误"
            )
        )
        // The newer submission still owns submitting/error state.
        XCTAssertTrue(state.submitting)
        XCTAssertNil(state.error)

        XCTAssertTrue(tracker.isCurrent(currentToken))
        XCTAssertTrue(
            completeSubmission(
                tracker: tracker, token: currentToken, state: &state, succeeded: true
            )
        )
        XCTAssertFalse(state.submitting)
        XCTAssertNil(state.error)
    }

    func testMissionMismatchBlocksSettlementUntilNewMissionSubmission() {
        let tracker = ComposerSubmissionTracker(currentMissionID: "mis_alpha")
        let oldToken = tracker.begin(submissionID: "sub-1", missionID: "mis_alpha")
        var state = SimulatedComposerState(submitting: true, error: nil)

        tracker.updateCurrentMission("mis_beta")
        XCTAssertFalse(tracker.isCurrent(oldToken))
        XCTAssertFalse(
            tracker.isCurrent(submissionID: "sub-1", missionID: "mis_alpha")
        )
        XCTAssertFalse(
            completeSubmission(
                tracker: tracker, token: oldToken, state: &state,
                succeeded: false, errorMessage: "stale"
            )
        )
        XCTAssertTrue(state.submitting)
        XCTAssertNil(state.error)

        let newToken = tracker.begin(submissionID: "sub-2", missionID: "mis_beta")
        XCTAssertTrue(tracker.isCurrent(newToken))
        XCTAssertFalse(tracker.isCurrent(oldToken))
        XCTAssertTrue(
            completeSubmission(
                tracker: tracker, token: newToken, state: &state, succeeded: true
            )
        )
        XCTAssertFalse(state.submitting)
        XCTAssertNil(state.error)
    }

    func testSubmissionIDOnMismatchedMissionCannotSettle() {
        let tracker = ComposerSubmissionTracker(currentMissionID: "mis_alpha")
        _ = tracker.begin(submissionID: "sub-1", missionID: "mis_alpha")
        XCTAssertFalse(tracker.isCurrent(submissionID: "sub-1", missionID: "mis_beta"))
        XCTAssertFalse(
            tracker.settle(
                ComposerSubmissionTracker.Token(
                    submissionID: "sub-1", missionID: "mis_beta"
                )
            )
        )
        // The real submission is still current and can settle.
        XCTAssertTrue(tracker.isCurrent(submissionID: "sub-1", missionID: "mis_alpha"))
        XCTAssertTrue(
            tracker.settle(
                ComposerSubmissionTracker.Token(
                    submissionID: "sub-1", missionID: "mis_alpha"
                )
            )
        )
    }

    func testResetInvalidatesInFlightSubmissionButKeepsCurrentMission() {
        let tracker = ComposerSubmissionTracker(currentMissionID: "mis_alpha")
        let token = tracker.begin(submissionID: "sub-1", missionID: "mis_alpha")
        var state = SimulatedComposerState(submitting: true, error: nil)

        tracker.reset()
        XCTAssertFalse(tracker.isCurrent(token))
        XCTAssertNil(tracker.activeSubmissionID)
        XCTAssertNil(tracker.activeMissionID)
        XCTAssertEqual(tracker.currentMissionID, "mis_alpha")
        XCTAssertFalse(
            completeSubmission(
                tracker: tracker, token: token, state: &state,
                succeeded: false, errorMessage: "stale"
            )
        )
        XCTAssertTrue(state.submitting)
        XCTAssertNil(state.error)

        // A fresh submission on the same mission can still settle.
        let fresh = tracker.begin(submissionID: "sub-2", missionID: "mis_alpha")
        XCTAssertTrue(tracker.isCurrent(fresh))
        XCTAssertTrue(
            completeSubmission(
                tracker: tracker, token: fresh, state: &state, succeeded: true
            )
        )
        XCTAssertFalse(state.submitting)
    }

    func testIsCurrentMissionTracksMissionSwitches() {
        let tracker = ComposerSubmissionTracker(currentMissionID: "mis_alpha")
        XCTAssertTrue(tracker.isCurrentMission("mis_alpha"))
        XCTAssertFalse(tracker.isCurrentMission("mis_beta"))
        tracker.updateCurrentMission("mis_beta")
        XCTAssertFalse(tracker.isCurrentMission("mis_alpha"))
        XCTAssertTrue(tracker.isCurrentMission("mis_beta"))
        XCTAssertEqual(tracker.currentMissionID, "mis_beta")
    }

    // MARK: Synchronous composer revision bumps

    func testComposerDraftMutationBumpsRevisionsInTheSameTurn() {
        var draft = ""
        var revisions = ComposerRevisionState()
        ComposerDraftMutation.setDraft("hello", draft: &draft, revisions: &revisions)
        XCTAssertEqual(draft, "hello")
        XCTAssertEqual(revisions.draftRevision, 1)
        XCTAssertEqual(revisions.imageRevision, 0)

        // Setting the same text does not bump; a real edit does.
        ComposerDraftMutation.setDraft("hello", draft: &draft, revisions: &revisions)
        XCTAssertEqual(revisions.draftRevision, 1)
        ComposerDraftMutation.setDraft("", draft: &draft, revisions: &revisions)
        XCTAssertEqual(draft, "")
        XCTAssertEqual(revisions.draftRevision, 2)

        var images: [PendingChatImage] = []
        ComposerDraftMutation.clearImages(&images, revisions: &revisions)
        XCTAssertTrue(images.isEmpty)
        XCTAssertEqual(revisions.imageRevision, 1)
        // Clearing images always bumps, matching the former clearPendingImages.
        ComposerDraftMutation.clearImages(&images, revisions: &revisions)
        XCTAssertEqual(revisions.imageRevision, 2)
        XCTAssertEqual(revisions.draftRevision, 2)
    }

    // MARK: Composer options

    func testComposerEffortOptionsResolveAliasAndCapabilities() {
        let catalog: [String: EngineCatalogEntry] = [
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
                        id: "gemini-pro-orchestrator-neon",
                        displayName: "Orchestrator (Neon)",
                        efforts: []
                    ),
                    EngineModelOption(
                        id: "gemini-pro-orchestrator",
                        displayName: "Orchestrator (Carbon)"
                    ),
                ]
            ),
            "dsh": EngineCatalogEntry(
                provider: "dsh",
                supportsModel: false,
                supportsEffort: false,
                supportsImages: true
            ),
        ]
        let aliasRole = RoleProfile(
            slot: "executor", displayName: "执行官", providerKind: "antigravity"
        )
        XCTAssertEqual(
            MissionComposerOptions.effortOptions(
                for: aliasRole, modelID: "gemini-4-neon", catalog: catalog
            ),
            ["low", "medium", "high", "xhigh"]
        )
        XCTAssertEqual(
            MissionComposerOptions.effortOptions(
                for: aliasRole, modelID: nil, catalog: catalog
            ),
            ["none", "low", "medium", "high", "xhigh", "max"]
        )
        XCTAssertEqual(
            MissionComposerOptions.effortOptions(
                for: aliasRole, modelID: "gemini-pro-orchestrator-neon",
                catalog: catalog
            ),
            []
        )
        // agy models without a default effort yield no choices (registry rule).
        XCTAssertEqual(
            MissionComposerOptions.effortOptions(
                for: aliasRole, modelID: "gemini-pro-orchestrator", catalog: catalog
            ),
            []
        )

        let noEffortRole = RoleProfile(
            slot: "mapper", displayName: "测绘", providerKind: "dsh"
        )
        XCTAssertEqual(
            MissionComposerOptions.effortOptions(
                for: noEffortRole, modelID: nil, catalog: catalog
            ),
            []
        )
        let unknownRole = RoleProfile(
            slot: "ghost", displayName: "幽灵", providerKind: "unknown-engine"
        )
        XCTAssertEqual(
            MissionComposerOptions.effortOptions(
                for: unknownRole, modelID: nil, catalog: catalog
            ),
            []
        )
        XCTAssertEqual(
            MissionComposerOptions.effortOptions(
                for: aliasRole, modelID: nil, catalog: [:]
            ),
            []
        )
    }

    // MARK: Wave red-line constants

    func testTimelineSentinelAndWindowConstants() {
        XCTAssertEqual(MissionTimelineView.bottomAnchorID, "mission-chat-bottom-anchor")
        XCTAssertEqual(MissionChatWindowSlice.defaultLimit, 25)
        XCTAssertEqual(MissionChatWindowSlice.step, 25)
    }

    func testTimelineIsNonLazyAndRowHasNoStoreObservation() throws {
        let packageRoot = URL(fileURLWithPath: #filePath)
            .deletingLastPathComponent() // PigeonKitTests
            .deletingLastPathComponent() // Tests
            .deletingLastPathComponent() // PigeonKit
        let uiDirectory = packageRoot
            .appendingPathComponent("Sources/PigeonKit/UI", isDirectory: true)

        let timeline = try String(
            contentsOf: uiDirectory.appendingPathComponent("MissionTimelineView.swift"),
            encoding: .utf8
        )
        XCTAssertFalse(timeline.contains("LazyVStack"))
        XCTAssertTrue(timeline.contains("VStack(alignment: .leading, spacing: 14)"))
        XCTAssertTrue(timeline.contains("mission-chat-bottom-anchor"))
        XCTAssertTrue(timeline.contains("MissionChatWindowSlice"))
        XCTAssertFalse(timeline.contains("highWater"))

        let row = try String(
            contentsOf: uiDirectory.appendingPathComponent("MessageRowView.swift"),
            encoding: .utf8
        )
        XCTAssertFalse(row.contains("PigeonStore"))
        XCTAssertFalse(row.contains("@ObservedObject"))
        XCTAssertFalse(row.contains("LazyVStack"))

        let page = try String(
            contentsOf: uiDirectory.appendingPathComponent("MissionChatView.swift"),
            encoding: .utf8
        )
        XCTAssertFalse(page.contains("highWater"))
    }
}
