import XCTest
@testable import PigeonKit

/// Deterministic state-machine and wiring tests for the Wave 7f-2 composer
/// isolation contract:
/// - an in-flight submission belongs to one pairing epoch and can never
///   settle, report an upload error or dispatch after the pairing moves on;
/// - a role submission checks the pairing epoch before every upload/command
///   and after every `await`, so a multi-image upload stops mid-batch;
/// - explicit draft intents (same-text quick-forward, context reset) always
///   advance the revision so pre-intent submissions cannot clear the draft;
/// - async image imports carry the origin mission, composer generation and
///   pairing epoch, so A -> B -> A late results never land in the composer.
/// None of these tests render SwiftUI.
@MainActor
final class ComposerIsolationTests: XCTestCase {
    // MARK: Fixtures

    private let firstImageID = UUID(uuidString: "11111111-1111-1111-1111-111111111111")!
    private let secondImageID = UUID(uuidString: "22222222-2222-2222-2222-222222222222")!

    private func makeImage(id: UUID, byte: UInt8) -> ComposerImageAttachment {
        ComposerImageAttachment(id: id, data: Data([byte]), mediaType: "image/jpeg")
    }

    private func roleIntent(
        submissionID: String = "sub-role",
        missionID: String = "mis_alpha",
        prompt: String = "检查回归",
        images: [ComposerImageAttachment] = [],
        draftRevision: Int = 1,
        imageRevision: Int = 0
    ) -> ComposerIntent {
        ComposerIntent.freezeRole(
            submissionID: submissionID,
            missionID: missionID,
            slot: "executor",
            providerKind: "codex",
            execution: ResolvedRoleExecution(
                model: "gpt-5",
                reasoningEffort: "high",
                permission: .workspace,
                sessionMode: .resume
            ),
            nativeSessionID: "ses_exec",
            prompt: prompt,
            images: images,
            draftRevision: draftRevision,
            imageRevision: imageRevision
        )
    }

    // MARK: Pairing epoch ownership of a submission token

    func testTokenPairingEpochDefaultsToZeroForExistingCallers() {
        let tracker = ComposerSubmissionTracker(currentMissionID: "mis_alpha")
        XCTAssertEqual(tracker.currentPairingEpoch, 0)

        let token = tracker.begin(submissionID: "sub-1", missionID: "mis_alpha")
        XCTAssertEqual(token.pairingEpoch, 0)
        XCTAssertEqual(
            ComposerSubmissionTracker.Token(submissionID: "sub-1", missionID: "mis_alpha"),
            token
        )
        XCTAssertTrue(tracker.isCurrent(token))
        XCTAssertTrue(tracker.settle(token))
    }

    func testAdvancingPairingEpochInvalidatesInFlightSubmissionAndAllowsNewEpoch() {
        let tracker = ComposerSubmissionTracker(
            currentMissionID: "mis_alpha", currentPairingEpoch: 0
        )
        let oldToken = tracker.begin(
            submissionID: "sub-1", missionID: "mis_alpha", pairingEpoch: 0
        )
        XCTAssertTrue(tracker.isCurrent(oldToken))

        tracker.updateCurrentPairingEpoch(1)
        XCTAssertEqual(tracker.currentPairingEpoch, 1)
        XCTAssertFalse(tracker.isCurrent(oldToken))
        XCTAssertFalse(tracker.settle(oldToken))
        XCTAssertNil(tracker.activeSubmissionID)
        XCTAssertNil(tracker.activeMissionID)
        XCTAssertNil(tracker.activePairingEpoch)

        let newToken = tracker.begin(
            submissionID: "sub-1", missionID: "mis_alpha", pairingEpoch: 1
        )
        XCTAssertEqual(newToken.pairingEpoch, 1)
        XCTAssertTrue(tracker.isCurrent(oldToken) == false)
        XCTAssertTrue(tracker.isCurrent(newToken))
        XCTAssertTrue(tracker.settle(newToken))
        XCTAssertFalse(tracker.isCurrent(newToken))
    }

    func testStaleEpochTokenCannotSettleEvenWhenIDsMatchActiveSubmission() {
        let tracker = ComposerSubmissionTracker(
            currentMissionID: "mis_alpha", currentPairingEpoch: 0
        )
        let oldToken = tracker.begin(
            submissionID: "sub-1", missionID: "mis_alpha", pairingEpoch: 0
        )
        tracker.updateCurrentPairingEpoch(1)
        let activeToken = tracker.begin(
            submissionID: "sub-1", missionID: "mis_alpha", pairingEpoch: 1
        )
        XCTAssertTrue(tracker.isCurrent(activeToken))

        // Same submissionID + missionID active under epoch 1: the token that
        // still carries epoch 0 must not be treated as current or settled.
        XCTAssertFalse(tracker.isCurrent(oldToken))
        XCTAssertFalse(tracker.settle(oldToken))
        XCTAssertTrue(tracker.isCurrent(activeToken))
        XCTAssertFalse(
            tracker.settle(
                ComposerSubmissionTracker.Token(
                    submissionID: "sub-1", missionID: "mis_alpha", pairingEpoch: 0
                )
            )
        )
        XCTAssertTrue(tracker.settle(activeToken))
    }

    func testUpdatingPairingEpochToSameValueKeepsSubmissionCurrent() {
        let tracker = ComposerSubmissionTracker(
            currentMissionID: "mis_alpha", currentPairingEpoch: 3
        )
        let token = tracker.begin(
            submissionID: "sub-1", missionID: "mis_alpha", pairingEpoch: 3
        )
        tracker.updateCurrentPairingEpoch(3)
        XCTAssertTrue(tracker.isCurrent(token))
        XCTAssertTrue(tracker.settle(token))
    }

    func testResetPreservesMissionAndPairingEpochWhileInvalidatingSubmission() {
        let tracker = ComposerSubmissionTracker(
            currentMissionID: "mis_alpha", currentPairingEpoch: 4
        )
        let token = tracker.begin(
            submissionID: "sub-1", missionID: "mis_alpha", pairingEpoch: 4
        )
        let generationBefore = tracker.composerGeneration

        tracker.reset()
        XCTAssertEqual(tracker.currentMissionID, "mis_alpha")
        XCTAssertEqual(tracker.currentPairingEpoch, 4)
        XCTAssertGreaterThan(tracker.composerGeneration, generationBefore)
        XCTAssertFalse(tracker.isCurrent(token))
        XCTAssertFalse(tracker.settle(token))

        let fresh = tracker.begin(
            submissionID: "sub-2", missionID: "mis_alpha", pairingEpoch: 4
        )
        XCTAssertTrue(tracker.isCurrent(fresh))
        XCTAssertTrue(tracker.settle(fresh))
    }

    // MARK: Deterministic role submission loop (pairing epoch mid-upload)

    func testMultiImageUploadStopsWhenPairingEpochChangesMidUpload() async {
        let intent = roleIntent(
            images: [
                makeImage(id: firstImageID, byte: 0x01),
                makeImage(id: secondImageID, byte: 0x02),
            ]
        )
        let tracker = ComposerSubmissionTracker(
            currentMissionID: "mis_alpha", currentPairingEpoch: 0
        )
        let token = tracker.begin(
            submissionID: intent.submissionID,
            missionID: intent.missionID,
            pairingEpoch: 0
        )
        var storeEpoch: UInt64 = 0
        var uploadCount = 0
        var dispatchCount = 0
        var uploadErrorReads = 0
        var uploadedIDs: [String] = []

        let outcome = await ComposerRoleSubmissionRunner.run(
            intent: intent,
            token: token,
            tracker: tracker,
            currentPairingEpoch: { storeEpoch },
            upload: { image in
                uploadCount += 1
                uploadedIDs.append(image.id.uuidString)
                if uploadCount == 1 {
                    // The pairing switches (unpair / re-pair) while the first
                    // upload is suspended.
                    storeEpoch = 1
                    tracker.updateCurrentPairingEpoch(1)
                }
                return "att-" + image.id.uuidString
            },
            uploadErrorMessage: {
                uploadErrorReads += 1
                return "图片上传失败"
            },
            dispatch: { plan in
                dispatchCount += 1
                return true
            }
        )

        XCTAssertEqual(outcome, .stale)
        XCTAssertEqual(uploadCount, 1)
        XCTAssertEqual(uploadedIDs, [firstImageID.uuidString])
        XCTAssertEqual(dispatchCount, 0)
        XCTAssertEqual(uploadErrorReads, 0)
        XCTAssertFalse(tracker.isCurrent(token))
        XCTAssertFalse(tracker.settle(token))
    }

    func testNilUploadAfterPairingChangeIsSilentAbortNotUploadError() async {
        let intent = roleIntent(images: [makeImage(id: firstImageID, byte: 0x01)])
        let tracker = ComposerSubmissionTracker(
            currentMissionID: "mis_alpha", currentPairingEpoch: 0
        )
        let token = tracker.begin(
            submissionID: intent.submissionID,
            missionID: intent.missionID,
            pairingEpoch: 0
        )
        var storeEpoch: UInt64 = 0
        var dispatchCount = 0
        var uploadErrorReads = 0

        let outcome = await ComposerRoleSubmissionRunner.run(
            intent: intent,
            token: token,
            tracker: tracker,
            currentPairingEpoch: { storeEpoch },
            upload: { image in
                // The old store call returns nil because the pairing moved.
                storeEpoch = 1
                tracker.updateCurrentPairingEpoch(1)
                return nil
            },
            uploadErrorMessage: {
                uploadErrorReads += 1
                return "图片上传失败"
            },
            dispatch: { plan in
                dispatchCount += 1
                return true
            }
        )

        XCTAssertEqual(outcome, .stale)
        XCTAssertEqual(dispatchCount, 0)
        XCTAssertEqual(uploadErrorReads, 0)
        XCTAssertFalse(tracker.settle(token))
    }

    func testGenuineUploadFailureWithStableEpochIsReportedAndSettled() async {
        let intent = roleIntent(
            images: [
                makeImage(id: firstImageID, byte: 0x01),
                makeImage(id: secondImageID, byte: 0x02),
            ]
        )
        let tracker = ComposerSubmissionTracker(
            currentMissionID: "mis_alpha", currentPairingEpoch: 2
        )
        let token = tracker.begin(
            submissionID: intent.submissionID,
            missionID: intent.missionID,
            pairingEpoch: 2
        )
        var uploadCount = 0
        var dispatchCount = 0
        var uploadErrorReads = 0

        let outcome = await ComposerRoleSubmissionRunner.run(
            intent: intent,
            token: token,
            tracker: tracker,
            currentPairingEpoch: { 2 },
            upload: { image in
                uploadCount += 1
                return nil
            },
            uploadErrorMessage: {
                uploadErrorReads += 1
                return "图片上传失败"
            },
            dispatch: { plan in
                dispatchCount += 1
                return true
            }
        )

        XCTAssertEqual(outcome, .uploadFailed("图片上传失败"))
        XCTAssertEqual(uploadCount, 1)
        XCTAssertEqual(dispatchCount, 0)
        XCTAssertEqual(uploadErrorReads, 1)
        // The epoch did not move, so the failure belongs to this submission
        // and the view may settle it and show the upload error.
        XCTAssertTrue(tracker.isCurrent(token))
        XCTAssertTrue(tracker.settle(token))
    }

    func testEpochChangeDuringSecondUploadPreventsDispatch() async {
        let intent = roleIntent(
            images: [
                makeImage(id: firstImageID, byte: 0x01),
                makeImage(id: secondImageID, byte: 0x02),
            ]
        )
        let tracker = ComposerSubmissionTracker(
            currentMissionID: "mis_alpha", currentPairingEpoch: 0
        )
        let token = tracker.begin(
            submissionID: intent.submissionID,
            missionID: intent.missionID,
            pairingEpoch: 0
        )
        var storeEpoch: UInt64 = 0
        var uploadCount = 0
        var dispatchCount = 0

        let outcome = await ComposerRoleSubmissionRunner.run(
            intent: intent,
            token: token,
            tracker: tracker,
            currentPairingEpoch: { storeEpoch },
            upload: { image in
                uploadCount += 1
                if uploadCount == 2 {
                    storeEpoch = 7
                    tracker.updateCurrentPairingEpoch(7)
                }
                return "att-" + image.id.uuidString
            },
            uploadErrorMessage: { "图片上传失败" },
            dispatch: { plan in
                dispatchCount += 1
                return true
            }
        )

        XCTAssertEqual(outcome, .stale)
        XCTAssertEqual(uploadCount, 2)
        XCTAssertEqual(dispatchCount, 0)
        XCTAssertFalse(tracker.isCurrent(token))
        XCTAssertFalse(tracker.settle(token))
    }

    func testEpochChangeDuringDispatchReturnsStaleAndBlocksSettlement() async {
        let intent = roleIntent(images: [makeImage(id: firstImageID, byte: 0x01)])
        let tracker = ComposerSubmissionTracker(
            currentMissionID: "mis_alpha", currentPairingEpoch: 0
        )
        let token = tracker.begin(
            submissionID: intent.submissionID,
            missionID: intent.missionID,
            pairingEpoch: 0
        )
        var storeEpoch: UInt64 = 0
        var dispatchCount = 0

        let outcome = await ComposerRoleSubmissionRunner.run(
            intent: intent,
            token: token,
            tracker: tracker,
            currentPairingEpoch: { storeEpoch },
            upload: { image in "att-" + image.id.uuidString },
            uploadErrorMessage: { "图片上传失败" },
            dispatch: { plan in
                dispatchCount += 1
                // Pairing moves while the command is in flight; its late
                // receipt must not settle or clean up the new pairing.
                storeEpoch = 3
                tracker.updateCurrentPairingEpoch(3)
                return true
            }
        )

        XCTAssertEqual(outcome, .stale)
        XCTAssertEqual(dispatchCount, 1)
        XCTAssertFalse(tracker.isCurrent(token))
        XCTAssertFalse(tracker.settle(token))
    }

    func testSuccessfulRoleSubmissionUploadsAllImagesThenDispatchesFrozenPlan() async {
        let firstImage = makeImage(id: firstImageID, byte: 0x0A)
        let secondImage = makeImage(id: secondImageID, byte: 0x0B)
        let intent = roleIntent(
            submissionID: "sub-role",
            missionID: "mis_alpha",
            prompt: "检查回归",
            images: [firstImage, secondImage],
            draftRevision: 3,
            imageRevision: 2
        )
        let tracker = ComposerSubmissionTracker(
            currentMissionID: "mis_alpha", currentPairingEpoch: 5
        )
        let token = tracker.begin(
            submissionID: intent.submissionID,
            missionID: intent.missionID,
            pairingEpoch: 5
        )
        var uploadedOrder: [String] = []
        var dispatchedPlan: ComposerDispatchPlan?

        let outcome = await ComposerRoleSubmissionRunner.run(
            intent: intent,
            token: token,
            tracker: tracker,
            currentPairingEpoch: { 5 },
            upload: { image in
                let attachmentID = "att-" + image.id.uuidString
                uploadedOrder.append(attachmentID)
                return attachmentID
            },
            uploadErrorMessage: { "图片上传失败" },
            dispatch: { plan in
                dispatchedPlan = plan
                return true
            }
        )

        XCTAssertEqual(outcome, .sent)
        XCTAssertEqual(
            uploadedOrder,
            ["att-" + firstImageID.uuidString, "att-" + secondImageID.uuidString]
        )
        XCTAssertEqual(dispatchedPlan?.submissionID, "sub-role")
        XCTAssertEqual(dispatchedPlan?.missionID, "mis_alpha")
        XCTAssertEqual(dispatchedPlan?.slot, "executor")
        XCTAssertEqual(dispatchedPlan?.providerKind, "codex")
        XCTAssertEqual(dispatchedPlan?.permission, .workspace)
        XCTAssertEqual(dispatchedPlan?.prompt, "检查回归")
        XCTAssertEqual(dispatchedPlan?.nativeSessionID, "ses_exec")
        XCTAssertEqual(dispatchedPlan?.model, "gpt-5")
        XCTAssertEqual(dispatchedPlan?.reasoningEffort, "high")
        XCTAssertEqual(dispatchedPlan?.attachmentIDs, uploadedOrder)

        XCTAssertTrue(tracker.isCurrent(token))
        XCTAssertTrue(tracker.settle(token))
        let decision = intent.cleanupDecision(
            succeeded: true,
            currentDraftRevision: 3,
            currentImageRevision: 2
        )
        XCTAssertTrue(decision.clearDraft)
        XCTAssertTrue(decision.clearImages)
    }

    func testFailedDispatchReturnsDispatchFailedAndRemainsSettlable() async {
        let intent = roleIntent(images: [makeImage(id: firstImageID, byte: 0x01)])
        let tracker = ComposerSubmissionTracker(
            currentMissionID: "mis_alpha", currentPairingEpoch: 1
        )
        let token = tracker.begin(
            submissionID: intent.submissionID,
            missionID: intent.missionID,
            pairingEpoch: 1
        )

        let outcome = await ComposerRoleSubmissionRunner.run(
            intent: intent,
            token: token,
            tracker: tracker,
            currentPairingEpoch: { 1 },
            upload: { image in "att-" + image.id.uuidString },
            uploadErrorMessage: { "图片上传失败" },
            dispatch: { plan in false }
        )

        XCTAssertEqual(outcome, .dispatchFailed)
        XCTAssertTrue(tracker.isCurrent(token))
        XCTAssertTrue(tracker.settle(token))
        let decision = intent.cleanupDecision(
            succeeded: false,
            currentDraftRevision: 1,
            currentImageRevision: 0
        )
        XCTAssertFalse(decision.clearDraft)
        XCTAssertFalse(decision.clearImages)
    }

    func testRunnerNeverDispatchesForNoteIntent() async {
        let intent = ComposerIntent.freezeNote(
            submissionID: "sub-note",
            missionID: "mis_alpha",
            permission: .readonly,
            prompt: "只发备忘",
            images: [],
            draftRevision: 1,
            imageRevision: 0
        )
        let tracker = ComposerSubmissionTracker(
            currentMissionID: "mis_alpha", currentPairingEpoch: 0
        )
        let token = tracker.begin(
            submissionID: intent.submissionID,
            missionID: intent.missionID,
            pairingEpoch: 0
        )
        var uploadCount = 0
        var dispatchCount = 0

        let outcome = await ComposerRoleSubmissionRunner.run(
            intent: intent,
            token: token,
            tracker: tracker,
            currentPairingEpoch: { 0 },
            upload: { image in
                uploadCount += 1
                return "att-" + image.id.uuidString
            },
            uploadErrorMessage: { "图片上传失败" },
            dispatch: { plan in
                dispatchCount += 1
                return true
            }
        )

        XCTAssertEqual(outcome, .unavailable)
        XCTAssertEqual(uploadCount, 0)
        XCTAssertEqual(dispatchCount, 0)
        XCTAssertTrue(tracker.isCurrent(token))
        XCTAssertTrue(tracker.settle(token))
    }

    // MARK: Explicit draft intent revisions (P1-09)

    func testSameTextQuickForwardBumpsDraftRevisionAndSurvivesOldSubmissionCleanup() {
        var draft = ""
        var revisions = ComposerRevisionState()
        ComposerDraftMutation.setDraft(
            "同一段回复内容", draft: &draft, revisions: &revisions
        )
        XCTAssertEqual(revisions.draftRevision, 1)

        let oldIntent = roleIntent(
            submissionID: "sub-old",
            prompt: draft,
            images: [makeImage(id: firstImageID, byte: 0x01)],
            draftRevision: revisions.draftRevision,
            imageRevision: revisions.imageRevision
        )

        // Ordinary input keeps the same-text no-bump behavior.
        ComposerDraftMutation.setDraft(
            "同一段回复内容", draft: &draft, revisions: &revisions
        )
        XCTAssertEqual(revisions.draftRevision, 1)

        // Quick-forward of the very same text into another role is a new user
        // intent and must move the revision.
        ComposerDraftMutation.replaceDraft(
            "同一段回复内容", draft: &draft, revisions: &revisions
        )
        XCTAssertEqual(draft, "同一段回复内容")
        XCTAssertEqual(revisions.draftRevision, 2)

        let decision = oldIntent.cleanupDecision(
            succeeded: true,
            currentDraftRevision: revisions.draftRevision,
            currentImageRevision: revisions.imageRevision
        )
        XCTAssertFalse(decision.clearDraft)

        // Mirror applyComposerCleanup: the old success must leave the newly
        // intended draft in place.
        if decision.clearDraft {
            ComposerDraftMutation.setDraft("", draft: &draft, revisions: &revisions)
        }
        if decision.clearImages {
            revisions.noteImagesChanged()
        }
        XCTAssertEqual(draft, "同一段回复内容")
    }

    func testContextResetAlwaysBumpsRevisionsAndBlocksOldSubmissionCleanup() {
        // An image-only role submission freezes an already-empty draft at
        // revision 0. A reset must still advance the draft revision so the
        // pre-reset submission can never claim the reset composer.
        var draft = ""
        var revisions = ComposerRevisionState()
        var images: [PendingChatImage] = []
        let tracker = ComposerSubmissionTracker(
            currentMissionID: "mis_alpha", currentPairingEpoch: 0
        )
        let oldIntent = roleIntent(
            submissionID: "sub-image-only",
            prompt: "",
            images: [makeImage(id: firstImageID, byte: 0x01)],
            draftRevision: revisions.draftRevision,
            imageRevision: revisions.imageRevision
        )
        let token = tracker.begin(
            submissionID: oldIntent.submissionID,
            missionID: "mis_alpha",
            pairingEpoch: 0
        )

        ComposerDraftMutation.resetContext(
            draft: &draft,
            pendingImages: &images,
            revisions: &revisions,
            tracker: tracker
        )

        XCTAssertEqual(draft, "")
        XCTAssertEqual(revisions.draftRevision, 1)
        XCTAssertEqual(revisions.imageRevision, 1)
        XCTAssertFalse(tracker.isCurrent(token))
        let decision = oldIntent.cleanupDecision(
            succeeded: true,
            currentDraftRevision: revisions.draftRevision,
            currentImageRevision: revisions.imageRevision
        )
        XCTAssertFalse(decision.clearDraft)
        XCTAssertFalse(decision.clearImages)

        // A later quick-forward whose text matches the pre-reset draft still
        // bumps and survives the old submission's cleanup decision.
        ComposerDraftMutation.replaceDraft(
            "", draft: &draft, revisions: &revisions
        )
        XCTAssertEqual(revisions.draftRevision, 2)
        let followUp = oldIntent.cleanupDecision(
            succeeded: true,
            currentDraftRevision: revisions.draftRevision,
            currentImageRevision: revisions.imageRevision
        )
        XCTAssertFalse(followUp.clearDraft)
        XCTAssertFalse(followUp.clearImages)
    }

    func testPostResetSameTextDraftSurvivesPreResetSubmissionCleanup() {
        var draft = ""
        var revisions = ComposerRevisionState()
        var images: [PendingChatImage] = []
        ComposerDraftMutation.setDraft(
            "同一段回复内容", draft: &draft, revisions: &revisions
        )
        let oldIntent = roleIntent(
            submissionID: "sub-old",
            prompt: draft,
            images: [makeImage(id: firstImageID, byte: 0x01)],
            draftRevision: revisions.draftRevision,
            imageRevision: revisions.imageRevision
        )
        let tracker = ComposerSubmissionTracker(
            currentMissionID: "mis_alpha", currentPairingEpoch: 0
        )
        let token = tracker.begin(
            submissionID: oldIntent.submissionID,
            missionID: "mis_alpha",
            pairingEpoch: 0
        )

        // Mission switch / composer reset clears the old context.
        ComposerDraftMutation.resetContext(
            draft: &draft,
            pendingImages: &images,
            revisions: &revisions,
            tracker: tracker
        )
        XCTAssertEqual(draft, "")
        XCTAssertFalse(tracker.isCurrent(token))

        // The new context enters the exact same text (quick-forward or typing).
        ComposerDraftMutation.replaceDraft(
            "同一段回复内容", draft: &draft, revisions: &revisions
        )
        XCTAssertEqual(revisions.draftRevision, 3)

        // The old submission cannot settle any more, and its cleanup decision
        // must leave the new same-text draft (and its images) untouched.
        XCTAssertFalse(tracker.settle(token))
        let decision = oldIntent.cleanupDecision(
            succeeded: true,
            currentDraftRevision: revisions.draftRevision,
            currentImageRevision: revisions.imageRevision
        )
        XCTAssertFalse(decision.clearDraft)
        XCTAssertFalse(decision.clearImages)
        if decision.clearDraft {
            ComposerDraftMutation.setDraft("", draft: &draft, revisions: &revisions)
        }
        XCTAssertEqual(draft, "同一段回复内容")
    }

    // MARK: Async image import generations (P1-09)

    func testImportTokenIsInvalidatedByMissionRoundTripAtoBtoA() {
        let tracker = ComposerSubmissionTracker(
            currentMissionID: "mis_alpha", currentPairingEpoch: 0
        )
        let token = tracker.beginImport(missionID: "mis_alpha", pairingEpoch: 0)
        XCTAssertTrue(tracker.isCurrentImport(token))
        let generationBefore = tracker.composerGeneration

        tracker.updateCurrentMission("mis_beta")
        XCTAssertFalse(tracker.isCurrentImport(token))
        XCTAssertFalse(tracker.isCurrentImport(token, currentStorePairingEpoch: 0))
        tracker.updateCurrentMission("mis_alpha")

        // Back on A: the mission matches again, but the composer generation
        // and reset state moved on, so the late batch still cannot land.
        XCTAssertTrue(tracker.isCurrentMission("mis_alpha"))
        XCTAssertGreaterThan(tracker.composerGeneration, generationBefore)
        XCTAssertFalse(tracker.isCurrentImport(token))
        XCTAssertFalse(tracker.isCurrentImport(token, currentStorePairingEpoch: 0))

        let fresh = tracker.beginImport(missionID: "mis_alpha", pairingEpoch: 0)
        XCTAssertNotEqual(fresh.composerGeneration, token.composerGeneration)
        XCTAssertTrue(tracker.isCurrentImport(fresh))
    }

    func testImportTokenIsInvalidatedByPairingChangeAndFailsClosedOnStoreMismatch() {
        let tracker = ComposerSubmissionTracker(
            currentMissionID: "mis_alpha", currentPairingEpoch: 0
        )
        let token = tracker.beginImport(missionID: "mis_alpha", pairingEpoch: 0)
        XCTAssertTrue(tracker.isCurrentImport(token, currentStorePairingEpoch: 0))

        // The store epoch advanced while the tracker has not been synced yet:
        // the landing guard must fail closed.
        XCTAssertFalse(tracker.isCurrentImport(token, currentStorePairingEpoch: 1))

        tracker.updateCurrentPairingEpoch(1)
        XCTAssertEqual(tracker.currentPairingEpoch, 1)
        XCTAssertFalse(tracker.isCurrentImport(token))
        XCTAssertFalse(tracker.isCurrentImport(token, currentStorePairingEpoch: 1))

        let fresh = tracker.beginImport(missionID: "mis_alpha", pairingEpoch: 1)
        XCTAssertTrue(tracker.isCurrentImport(fresh))
        XCTAssertTrue(tracker.isCurrentImport(fresh, currentStorePairingEpoch: 1))
        XCTAssertFalse(tracker.isCurrentImport(fresh, currentStorePairingEpoch: 2))
    }

    func testImportTokenIsInvalidatedByResetAndRemainsStableWithoutChanges() {
        let tracker = ComposerSubmissionTracker(
            currentMissionID: "mis_alpha", currentPairingEpoch: 2
        )
        let token = tracker.beginImport(missionID: "mis_alpha", pairingEpoch: 2)

        // Syncing the same mission/epoch is a no-op and must not invalidate
        // an import that is legitimately in flight.
        tracker.updateCurrentMission("mis_alpha")
        tracker.updateCurrentPairingEpoch(2)
        XCTAssertTrue(tracker.isCurrentImport(token))
        XCTAssertTrue(tracker.isCurrentImport(token, currentStorePairingEpoch: 2))

        tracker.reset()
        XCTAssertFalse(tracker.isCurrentImport(token))
        XCTAssertEqual(tracker.currentMissionID, "mis_alpha")
        XCTAssertEqual(tracker.currentPairingEpoch, 2)

        let fresh = tracker.beginImport(missionID: "mis_alpha", pairingEpoch: 2)
        XCTAssertTrue(tracker.isCurrentImport(fresh))
        tracker.updateCurrentMission("mis_beta")
        XCTAssertFalse(tracker.isCurrentImport(fresh))
    }

    // MARK: SwiftUI wiring source guards

    private func source(_ relativePath: String) throws -> String {
        let packageRoot = URL(fileURLWithPath: #filePath)
            .deletingLastPathComponent() // PigeonKitTests
            .deletingLastPathComponent() // Tests
            .deletingLastPathComponent() // PigeonKit
        return try String(
            contentsOf: packageRoot.appendingPathComponent(relativePath),
            encoding: .utf8
        )
    }

    private func sourceSnippet(_ source: String, startingAt marker: String) -> String {
        guard let start = source.range(of: marker) else { return "" }
        let rest = source[start.lowerBound...]
        var endIndex = rest.endIndex
        for terminator in ["\n    private func ", "\n    #elseif ", "\n    #endif"] {
            if let range = rest.range(of: terminator), range.lowerBound < endIndex {
                endIndex = range.lowerBound
            }
        }
        return String(rest[..<endIndex])
    }

    private func occurrences(of needle: String, in haystack: String) -> Int {
        haystack.components(separatedBy: needle).count - 1
    }

    func testComposerSendPathPassesExpectedPairingEpochToEveryStoreCall() throws {
        let composer = try source("Sources/PigeonKit/UI/MissionComposerView.swift")
        // uploadAttachment, postMessage and dispatchTask each pin the pairing
        // epoch captured by the submission token.
        XCTAssertEqual(
            occurrences(of: "expectedPairingEpoch: token.pairingEpoch", in: composer),
            3
        )
        // Both note-only and role send paths begin their token at the store's
        // current pairing epoch.
        XCTAssertGreaterThanOrEqual(
            occurrences(of: "pairingEpoch: store.pairingEpoch", in: composer), 2
        )
    }

    func testComposerSendPathUsesSharedRunnerAndLiveGuard() throws {
        let composer = try source("Sources/PigeonKit/UI/MissionComposerView.swift")
        XCTAssertTrue(composer.contains("ComposerRoleSubmissionRunner.run("))
        XCTAssertTrue(composer.contains("ComposerRoleSubmissionRunner.isLive("))
        XCTAssertTrue(composer.contains("missionID: intent.missionID"))
    }

    func testChatViewSyncsStorePairingEpochAndTreatsSameTextForwardAsNewIntent() throws {
        let chat = try source("Sources/PigeonKit/UI/MissionChatView.swift")
        XCTAssertTrue(chat.contains(".onChange(of: store.pairingEpoch)"))
        // onAppear and the pairing-change handler both route through the
        // pairing-sync helper, which advances the tracker epoch only when the
        // store's epoch actually moved.
        XCTAssertEqual(occurrences(of: "synchronizePairingEpoch()", in: chat), 3)
        XCTAssertTrue(
            chat.contains("submissionTracker.updateCurrentPairingEpoch(store.pairingEpoch)")
        )
        XCTAssertTrue(
            chat.contains(
                "guard submissionTracker.currentPairingEpoch != store.pairingEpoch else { return }"
            )
        )
        // Pairing change invalidates the old submission and clears submitting.
        XCTAssertTrue(chat.contains("synchronizePairingEpoch()"))
        XCTAssertTrue(chat.contains("composerSubmitting = false"))
        // Quick-forward re-fills the same text through the explicit intent
        // entry; context reset clears through the explicit reset helper.
        XCTAssertTrue(
            chat.contains(
                "ComposerDraftMutation.replaceDraft(trimmed, draft: &draft, revisions: &revisions)"
            )
        )
        XCTAssertTrue(chat.contains("ComposerDraftMutation.resetContext("))
    }

    func testAsyncImageImportsValidateOriginMissionGenerationAndEpochBeforeLanding() throws {
        let composer = try source("Sources/PigeonKit/UI/MissionComposerView.swift")
        // Picker batches capture their token when the picker is presented and
        // the drop handler captures one at drop time.
        XCTAssertTrue(
            composer.contains("pendingPickerImportToken = submissionTracker.beginImport(")
        )
        XCTAssertTrue(composer.contains("let importToken = submissionTracker.beginImport("))
        // The landing guard compares the origin pairing epoch with the live
        // store epoch in addition to the tracker's generation/mission checks.
        XCTAssertTrue(composer.contains("submissionTracker.isCurrentImport("))
        XCTAssertTrue(composer.contains("currentStorePairingEpoch: store.pairingEpoch"))

        let picker = sourceSnippet(composer, startingAt: "private func loadPickedPhotoItems")
        XCTAssertEqual(
            occurrences(of: "guard isCurrentImport(importToken) else { return }", in: picker),
            4
        )
        XCTAssertTrue(picker.contains("try await item.loadTransferable(type: Data.self)"))

        let files = sourceSnippet(composer, startingAt: "private func loadImportedImageFiles")
        XCTAssertEqual(
            occurrences(of: "guard isCurrentImport(importToken) else { return }", in: files),
            4
        )
        XCTAssertTrue(files.contains("Data(contentsOf: url)"))

        let drop = sourceSnippet(composer, startingAt: "private func handleDroppedImageProviders")
        XCTAssertEqual(
            occurrences(of: "guard isCurrentImport(importToken) else { return }", in: drop),
            2
        )
        XCTAssertTrue(drop.contains("loadDataRepresentation("))
    }
}
