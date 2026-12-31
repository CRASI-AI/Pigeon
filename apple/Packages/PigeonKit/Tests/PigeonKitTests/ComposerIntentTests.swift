import Foundation
import XCTest
@testable import PigeonKit

// MARK: - Test doubles

/// Mirrors the mutable SwiftUI composer state and its synchronous revision
/// bumps. Every mutation goes through a setter that bumps the matching
/// revision immediately, exactly like `MissionChatView`'s `draftBinding`,
/// `updateDraft` and image mutation helpers. Freezing goes through the
/// production `ComposerIntent.freezeRole` / `freezeNote` factories at the
/// synchronous tap instant.
private final class LiveComposerState {
    var selectedTarget: ComposerTarget
    var selectedProviderKind: String?
    var selectedPermission: WorkspacePermissionTier
    var selectedModel: String?
    var selectedEffort: String?
    var selectedNativeSessionID: String?
    var draft: String
    var pendingImages: [ComposerImageAttachment]
    private(set) var revisions: ComposerRevisionState

    init(
        selectedTarget: ComposerTarget = .role(slot: "reviewer"),
        selectedProviderKind: String? = "codex",
        selectedPermission: WorkspacePermissionTier = .workspace,
        selectedModel: String? = "gpt-5",
        selectedEffort: String? = "high",
        selectedNativeSessionID: String? = "session-reviewer-1",
        draft: String = "",
        pendingImages: [ComposerImageAttachment] = [],
        revisions: ComposerRevisionState = ComposerRevisionState()
    ) {
        self.selectedTarget = selectedTarget
        self.selectedProviderKind = selectedProviderKind
        self.selectedPermission = selectedPermission
        self.selectedModel = selectedModel
        self.selectedEffort = selectedEffort
        self.selectedNativeSessionID = selectedNativeSessionID
        self.draft = draft
        self.pendingImages = pendingImages
        self.revisions = revisions
    }

    /// Switching seats mid-send also moves permission, provider, model,
    /// effort and session in the live composer.
    func selectRole(
        slot: String,
        providerKind: String?,
        permission: WorkspacePermissionTier,
        model: String?,
        effort: String?,
        nativeSessionID: String?
    ) {
        selectedTarget = .role(slot: slot)
        selectedProviderKind = providerKind
        selectedPermission = permission
        selectedModel = model
        selectedEffort = effort
        selectedNativeSessionID = nativeSessionID
    }

    /// Mirrors `MissionChatView.updateDraft` / the custom binding setter:
    /// bump the revision synchronously with the assignment, never on a later
    /// SwiftUI render pass.
    func setDraft(_ newValue: String) {
        guard newValue != draft else { return }
        draft = newValue
        revisions.noteDraftChanged()
    }

    func addImage(_ image: ComposerImageAttachment) {
        pendingImages.append(image)
        revisions.noteImagesChanged()
    }

    func removeImage(_ id: UUID) {
        let countBefore = pendingImages.count
        pendingImages.removeAll { item in item.id == id }
        guard pendingImages.count != countBefore else { return }
        revisions.noteImagesChanged()
    }

    func clearImages() {
        pendingImages = []
        revisions.noteImagesChanged()
    }

    func freezeRoleIntent(
        submissionID: String,
        prompt: String,
        missionID: String = "mis_alpha"
    ) -> ComposerIntent {
        let slot: String
        switch selectedTarget {
        case .role(let value):
            slot = value
        case .noteOnly:
            slot = ""
        }
        return ComposerIntent.freezeRole(
            submissionID: submissionID,
            missionID: missionID,
            slot: slot,
            providerKind: selectedProviderKind,
            execution: ResolvedRoleExecution(
                model: selectedModel ?? "",
                reasoningEffort: selectedEffort ?? "",
                permission: selectedPermission,
                sessionMode: .resume
            ),
            nativeSessionID: selectedNativeSessionID,
            prompt: prompt,
            images: pendingImages,
            draftRevision: revisions.draftRevision,
            imageRevision: revisions.imageRevision
        )
    }

    /// Mirrors `MissionChatView.applyComposerCleanup(_:)`.
    func applyCleanup(_ decision: ComposerCleanupDecision) {
        if decision.clearDraft {
            setDraft("")
        }
        if decision.clearImages {
            clearImages()
        }
    }
}

/// One-shot suspension gate: lets a test hold an async "upload" open and
/// perform live UI mutations while the submission is suspended.
private actor SuspensionGate {
    private var isOpen = false
    private var entered = false
    private var waiters: [CheckedContinuation<Void, Never>] = []
    private var enteredWaiters: [CheckedContinuation<Void, Never>] = []

    func wait() async {
        entered = true
        for waiter in enteredWaiters {
            waiter.resume()
        }
        enteredWaiters.removeAll()
        if isOpen { return }
        await withCheckedContinuation { (continuation: CheckedContinuation<Void, Never>) in
            waiters.append(continuation)
        }
    }

    func waitUntilEntered() async {
        if entered { return }
        await withCheckedContinuation { (continuation: CheckedContinuation<Void, Never>) in
            enteredWaiters.append(continuation)
        }
    }

    func open() {
        isOpen = true
        for waiter in waiters {
            waiter.resume()
        }
        waiters.removeAll()
    }
}

private let firstImageID = UUID(uuidString: "11111111-1111-1111-1111-111111111111")!
private let secondImageID = UUID(uuidString: "22222222-2222-2222-2222-222222222222")!
private let thirdImageID = UUID(uuidString: "33333333-3333-3333-3333-333333333333")!

private func makeImage(id: UUID, byte: UInt8 = 0x01, mediaType: String = "image/jpeg") -> ComposerImageAttachment {
    ComposerImageAttachment(id: id, data: Data([byte]), mediaType: mediaType)
}

// MARK: - Frozen click-time snapshot

final class ComposerIntentTests: XCTestCase {
    /// Requirement 1: while the image upload is suspended, switching role,
    /// permission, provider, model, effort, session, prompt and attachments
    /// must not change any dispatch parameter.
    func testSuspendedRoleUploadFreezesEveryDispatchParameterAgainstLiveUISwitch() async {
        let originalImage = makeImage(id: firstImageID, byte: 0x0A)
        let live = LiveComposerState(
            selectedTarget: .role(slot: "reviewer"),
            selectedProviderKind: "codex",
            selectedPermission: .workspace,
            selectedModel: "gpt-5",
            selectedEffort: "high",
            selectedNativeSessionID: "session-reviewer-1",
            draft: "@reviewer 修复登录回归",
            pendingImages: [originalImage],
            revisions: ComposerRevisionState(draftRevision: 4, imageRevision: 2)
        )

        // Synchronous tap instant: freeze every field before any await.
        let intent = live.freezeRoleIntent(
            submissionID: "sub-frozen",
            prompt: "@reviewer 修复登录回归"
        )
        XCTAssertEqual(intent.submissionID, "sub-frozen")
        XCTAssertEqual(intent.missionID, "mis_alpha")
        XCTAssertEqual(intent.target, .role(slot: "reviewer"))
        XCTAssertEqual(intent.providerKind, "codex")
        XCTAssertEqual(intent.permission, .workspace)
        XCTAssertEqual(intent.nativeSessionID, "session-reviewer-1")
        XCTAssertEqual(intent.model, "gpt-5")
        XCTAssertEqual(intent.reasoningEffort, "high")
        XCTAssertEqual(intent.prompt, "@reviewer 修复登录回归")
        XCTAssertEqual(intent.images, [originalImage])
        XCTAssertEqual(intent.draftRevision, 4)
        XCTAssertEqual(intent.imageRevision, 2)

        // The async submission path may only consume the frozen intent. It
        // suspends inside the document upload and then builds dispatch params
        // through the production `dispatchPlan(attachmentIDs:)`.
        let gate = SuspensionGate()
        let planTask = Task<ComposerDispatchPlan?, Never> {
            var attachmentIDs: [String] = []
            for image in intent.images {
                await gate.wait()
                attachmentIDs.append("att-" + image.id.uuidString)
            }
            return intent.dispatchPlan(attachmentIDs: attachmentIDs)
        }
        await gate.waitUntilEntered()

        // Live UI changes while the upload is in flight.
        live.selectRole(
            slot: "executor",
            providerKind: "dsh",
            permission: .readonly,
            model: "model-b",
            effort: "low",
            nativeSessionID: "session-executor-9"
        )
        live.setDraft("切换角色后的新草稿")
        live.removeImage(firstImageID)
        live.addImage(makeImage(id: secondImageID, byte: 0x0B, mediaType: "image/png"))

        await gate.open()
        let plan = await planTask.value

        let expectedPlan = ComposerDispatchPlan(
            submissionID: "sub-frozen",
            missionID: "mis_alpha",
            slot: "reviewer",
            providerKind: "codex",
            permission: .workspace,
            prompt: "@reviewer 修复登录回归",
            nativeSessionID: "session-reviewer-1",
            model: "gpt-5",
            reasoningEffort: "high",
            attachmentIDs: ["att-11111111-1111-1111-1111-111111111111"]
        )
        XCTAssertEqual(plan, expectedPlan)
        XCTAssertEqual(plan?.slot, "reviewer")
        XCTAssertEqual(plan?.providerKind, "codex")
        XCTAssertEqual(plan?.permission, .workspace)
        XCTAssertEqual(plan?.model, "gpt-5")
        XCTAssertEqual(plan?.reasoningEffort, "high")
        XCTAssertEqual(plan?.nativeSessionID, "session-reviewer-1")
        XCTAssertEqual(plan?.prompt, "@reviewer 修复登录回归")
        XCTAssertEqual(plan?.attachmentIDs, ["att-11111111-1111-1111-1111-111111111111"])

        // Guard against a vacuous test: the live composer really did move on.
        XCTAssertEqual(live.selectedTarget, .role(slot: "executor"))
        XCTAssertEqual(live.selectedPermission, .readonly)
        XCTAssertEqual(live.selectedProviderKind, "dsh")
        XCTAssertEqual(live.selectedModel, "model-b")
        XCTAssertEqual(live.selectedEffort, "low")
        XCTAssertEqual(live.selectedNativeSessionID, "session-executor-9")
        XCTAssertEqual(live.draft, "切换角色后的新草稿")
        XCTAssertEqual(live.pendingImages.map(\.id), [secondImageID])
        XCTAssertNotEqual(live.selectedTarget, intent.target)
        XCTAssertNotEqual(live.selectedPermission, intent.permission)
        XCTAssertNotEqual(live.selectedProviderKind, intent.providerKind)
        XCTAssertNotEqual(live.selectedModel, intent.model)
        XCTAssertNotEqual(live.selectedEffort, intent.reasoningEffort)
        XCTAssertNotEqual(live.selectedNativeSessionID, intent.nativeSessionID)
        XCTAssertNotEqual(live.draft, intent.prompt)
        XCTAssertNotEqual(live.revisions.draftRevision, intent.draftRevision)
        XCTAssertNotEqual(live.revisions.imageRevision, intent.imageRevision)
    }

    // MARK: - Success cleanup guards

    /// Requirement 2a: a draft edited while waiting survives a successful send.
    /// Images did not change, so the sent images are still cleared.
    func testSuccessKeepsDraftEditedWhileWaiting() {
        let image = makeImage(id: firstImageID)
        let live = LiveComposerState(
            draft: "要发送的内容",
            pendingImages: [image],
            revisions: ComposerRevisionState(draftRevision: 3, imageRevision: 1)
        )
        let intent = live.freezeRoleIntent(submissionID: "sub-draft", prompt: "要发送的内容")

        live.setDraft("等待时写的新草稿")
        // The revision is already bumped synchronously, before any SwiftUI
        // render / `.onChange` callback could run.
        XCTAssertEqual(live.revisions.draftRevision, intent.draftRevision + 1)

        let decision = intent.cleanupDecision(
            succeeded: true,
            currentDraftRevision: live.revisions.draftRevision,
            currentImageRevision: live.revisions.imageRevision
        )
        XCTAssertFalse(decision.clearDraft)
        XCTAssertTrue(decision.clearImages)

        live.applyCleanup(decision)
        XCTAssertEqual(live.draft, "等待时写的新草稿")
        XCTAssertTrue(live.pendingImages.isEmpty)
    }

    /// Requirement 2b: an image added while waiting survives a successful send.
    /// The draft did not change, so the sent draft is still cleared.
    func testSuccessKeepsImagesAddedWhileWaiting() {
        let original = makeImage(id: firstImageID)
        let added = makeImage(id: secondImageID, byte: 0x0B, mediaType: "image/png")
        let live = LiveComposerState(
            draft: "要发送的内容",
            pendingImages: [original],
            revisions: ComposerRevisionState(draftRevision: 3, imageRevision: 1)
        )
        let intent = live.freezeRoleIntent(submissionID: "sub-image", prompt: "要发送的内容")

        live.addImage(added)
        XCTAssertEqual(live.revisions.imageRevision, intent.imageRevision + 1)

        let decision = intent.cleanupDecision(
            succeeded: true,
            currentDraftRevision: live.revisions.draftRevision,
            currentImageRevision: live.revisions.imageRevision
        )
        XCTAssertTrue(decision.clearDraft)
        XCTAssertFalse(decision.clearImages)

        live.applyCleanup(decision)
        XCTAssertEqual(live.draft, "")
        XCTAssertEqual(live.pendingImages, [original, added])
    }

    /// Requirement 2c: when both the draft and the images changed while
    /// waiting, neither the new draft nor the new image set is cleared.
    func testSuccessKeepsBothWhenDraftAndImagesChangeWhileWaiting() {
        let original = makeImage(id: firstImageID)
        let added = makeImage(id: secondImageID, byte: 0x0B, mediaType: "image/png")
        let live = LiveComposerState(
            draft: "要发送的内容",
            pendingImages: [original],
            revisions: ComposerRevisionState(draftRevision: 3, imageRevision: 1)
        )
        let intent = live.freezeRoleIntent(submissionID: "sub-both", prompt: "要发送的内容")

        live.setDraft("等待时的新草稿")
        live.addImage(added)
        XCTAssertEqual(live.revisions.draftRevision, intent.draftRevision + 1)
        XCTAssertEqual(live.revisions.imageRevision, intent.imageRevision + 1)

        let decision = intent.cleanupDecision(
            succeeded: true,
            currentDraftRevision: live.revisions.draftRevision,
            currentImageRevision: live.revisions.imageRevision
        )
        XCTAssertFalse(decision.clearDraft)
        XCTAssertFalse(decision.clearImages)

        live.applyCleanup(decision)
        XCTAssertEqual(live.draft, "等待时的新草稿")
        XCTAssertEqual(live.pendingImages, [original, added])
    }

    /// Requirement 3: a failed send keeps the original draft and images.
    func testFailureKeepsDraftAndPendingImages() {
        let image = makeImage(id: firstImageID)
        let live = LiveComposerState(
            draft: "原消息",
            pendingImages: [image],
            revisions: ComposerRevisionState(draftRevision: 3, imageRevision: 1)
        )
        let intent = live.freezeRoleIntent(submissionID: "sub-fail", prompt: "原消息")

        let decision = intent.cleanupDecision(
            succeeded: false,
            currentDraftRevision: live.revisions.draftRevision,
            currentImageRevision: live.revisions.imageRevision
        )
        XCTAssertEqual(decision, ComposerCleanupDecision.keepAll)
        live.applyCleanup(decision)
        XCTAssertEqual(live.draft, "原消息")
        XCTAssertEqual(live.pendingImages, [image])
        XCTAssertEqual(live.revisions, ComposerRevisionState(draftRevision: 3, imageRevision: 1))

        // A failure after a concurrent edit also keeps whatever the user typed.
        live.setDraft("失败期间编辑的新草稿")
        let editedDecision = intent.cleanupDecision(
            succeeded: false,
            currentDraftRevision: live.revisions.draftRevision,
            currentImageRevision: live.revisions.imageRevision
        )
        XCTAssertEqual(editedDecision, ComposerCleanupDecision.keepAll)
        live.applyCleanup(editedDecision)
        XCTAssertEqual(live.draft, "失败期间编辑的新草稿")
        XCTAssertEqual(live.pendingImages, [image])
    }

    /// Requirement 4: with no concurrent changes a successful send clears the
    /// sent draft and images and advances both revisions.
    func testPlainSuccessClearsSentDraftAndImages() {
        let image = makeImage(id: firstImageID)
        let live = LiveComposerState(
            draft: "要发送的内容",
            pendingImages: [image],
            revisions: ComposerRevisionState(draftRevision: 3, imageRevision: 1)
        )
        let intent = live.freezeRoleIntent(submissionID: "sub-plain", prompt: "要发送的内容")

        let decision = intent.cleanupDecision(
            succeeded: true,
            currentDraftRevision: live.revisions.draftRevision,
            currentImageRevision: live.revisions.imageRevision
        )
        XCTAssertEqual(decision, ComposerCleanupDecision(clearDraft: true, clearImages: true))

        live.applyCleanup(decision)
        XCTAssertEqual(live.draft, "")
        XCTAssertTrue(live.pendingImages.isEmpty)
        XCTAssertEqual(live.revisions, ComposerRevisionState(draftRevision: 4, imageRevision: 2))
    }

    /// Recommended extra: removing an image while waiting bumps
    /// imageRevision, so the remaining pending images are not cleared.
    func testRemovingImageWhileWaitingKeepsRemainingPendingImages() {
        let removed = makeImage(id: firstImageID)
        let remaining = makeImage(id: secondImageID, byte: 0x0B)
        let live = LiveComposerState(
            draft: "要发送的内容",
            pendingImages: [removed, remaining],
            revisions: ComposerRevisionState(draftRevision: 3, imageRevision: 1)
        )
        let intent = live.freezeRoleIntent(submissionID: "sub-remove", prompt: "要发送的内容")

        live.removeImage(firstImageID)

        let decision = intent.cleanupDecision(
            succeeded: true,
            currentDraftRevision: live.revisions.draftRevision,
            currentImageRevision: live.revisions.imageRevision
        )
        XCTAssertTrue(decision.clearDraft)
        XCTAssertFalse(decision.clearImages)

        live.applyCleanup(decision)
        XCTAssertEqual(live.draft, "")
        XCTAssertEqual(live.pendingImages, [remaining])
    }

    /// Recommended extra: replacing an image while waiting bumps
    /// imageRevision, so the replacement is not cleared.
    func testReplacingImageWhileWaitingKeepsReplacementImage() {
        let original = makeImage(id: firstImageID)
        let replacement = makeImage(id: thirdImageID, byte: 0x0C, mediaType: "image/png")
        let live = LiveComposerState(
            draft: "要发送的内容",
            pendingImages: [original],
            revisions: ComposerRevisionState(draftRevision: 3, imageRevision: 1)
        )
        let intent = live.freezeRoleIntent(submissionID: "sub-replace", prompt: "要发送的内容")

        live.removeImage(firstImageID)
        live.addImage(replacement)

        let decision = intent.cleanupDecision(
            succeeded: true,
            currentDraftRevision: live.revisions.draftRevision,
            currentImageRevision: live.revisions.imageRevision
        )
        XCTAssertTrue(decision.clearDraft)
        XCTAssertFalse(decision.clearImages)

        live.applyCleanup(decision)
        XCTAssertEqual(live.draft, "")
        XCTAssertEqual(live.pendingImages, [replacement])
    }

    /// Recommended extra: `noteOnly` keeps its old behavior of only clearing a
    /// guarded draft and never touching pending images.
    func testNoteOnlySuccessClearsOnlyGuardedDraftAndNeverTouchesImages() {
        let image = makeImage(id: firstImageID)
        let intent = ComposerIntent.freezeNote(
            submissionID: "sub-note",
            missionID: "mis_alpha",
            permission: .workspace,
            prompt: "发议题备忘",
            images: [image],
            draftRevision: 2,
            imageRevision: 1
        )

        let untouched = LiveComposerState(
            selectedTarget: .noteOnly,
            draft: "发议题备忘",
            pendingImages: [image],
            revisions: ComposerRevisionState(draftRevision: 2, imageRevision: 1)
        )
        let untouchedDecision = intent.cleanupDecision(
            succeeded: true,
            currentDraftRevision: untouched.revisions.draftRevision,
            currentImageRevision: untouched.revisions.imageRevision
        )
        XCTAssertTrue(untouchedDecision.clearDraft)
        XCTAssertFalse(untouchedDecision.clearImages)
        untouched.applyCleanup(untouchedDecision)
        XCTAssertEqual(untouched.draft, "")
        XCTAssertEqual(untouched.pendingImages, [image])

        let edited = LiveComposerState(
            selectedTarget: .noteOnly,
            draft: "发议题备忘",
            pendingImages: [image],
            revisions: ComposerRevisionState(draftRevision: 2, imageRevision: 1)
        )
        edited.setDraft("等待时写的新草稿")
        let editedDecision = intent.cleanupDecision(
            succeeded: true,
            currentDraftRevision: edited.revisions.draftRevision,
            currentImageRevision: edited.revisions.imageRevision
        )
        XCTAssertFalse(editedDecision.clearDraft)
        XCTAssertFalse(editedDecision.clearImages)
        edited.applyCleanup(editedDecision)
        XCTAssertEqual(edited.draft, "等待时写的新草稿")
        XCTAssertEqual(edited.pendingImages, [image])

        // A failed note keeps everything too.
        XCTAssertEqual(
            intent.cleanupDecision(
                succeeded: false,
                currentDraftRevision: 2,
                currentImageRevision: 1
            ),
            ComposerCleanupDecision.keepAll
        )
        XCTAssertNil(intent.dispatchPlan(attachmentIDs: ["att-never"]))
    }

    // MARK: - Pure factory / plan / revision helpers

    func testFreezeFactoriesCaptureEveryIntentFieldForBothTargets() {
        let image = makeImage(id: firstImageID)
        let note = ComposerIntent.freezeNote(
            submissionID: "sub-note-freeze",
            missionID: "mis_alpha",
            permission: .readonly,
            prompt: "备忘内容",
            images: [image],
            draftRevision: 5,
            imageRevision: 2
        )
        XCTAssertEqual(note.submissionID, "sub-note-freeze")
        XCTAssertEqual(note.missionID, "mis_alpha")
        XCTAssertEqual(note.target, .noteOnly)
        XCTAssertEqual(note.providerKind, "")
        XCTAssertEqual(note.permission, .readonly)
        XCTAssertNil(note.nativeSessionID)
        XCTAssertNil(note.model)
        XCTAssertNil(note.reasoningEffort)
        XCTAssertEqual(note.prompt, "备忘内容")
        XCTAssertEqual(note.images, [image])
        XCTAssertEqual(note.draftRevision, 5)
        XCTAssertEqual(note.imageRevision, 2)
        XCTAssertNil(note.dispatchPlan(attachmentIDs: ["att-1"]))

        let role = ComposerIntent.freezeRole(
            submissionID: "sub-role-freeze",
            missionID: "mis_alpha",
            slot: "reviewer",
            providerKind: "codex",
            execution: ResolvedRoleExecution(
                model: "gpt-5",
                reasoningEffort: "high",
                permission: .elevatedOnce,
                sessionMode: .resume
            ),
            nativeSessionID: "session-123",
            prompt: "请评审这份方案",
            images: [image],
            draftRevision: 7,
            imageRevision: 3
        )
        XCTAssertEqual(role.submissionID, "sub-role-freeze")
        XCTAssertEqual(role.missionID, "mis_alpha")
        XCTAssertEqual(role.target, .role(slot: "reviewer"))
        XCTAssertEqual(role.providerKind, "codex")
        XCTAssertEqual(role.permission, .elevatedOnce)
        XCTAssertEqual(role.nativeSessionID, "session-123")
        XCTAssertEqual(role.model, "gpt-5")
        XCTAssertEqual(role.reasoningEffort, "high")
        XCTAssertEqual(role.prompt, "请评审这份方案")
        XCTAssertEqual(role.images, [image])
        XCTAssertEqual(role.draftRevision, 7)
        XCTAssertEqual(role.imageRevision, 3)
        XCTAssertEqual(
            role.dispatchPlan(attachmentIDs: ["att-a", "att-b"]),
            ComposerDispatchPlan(
                submissionID: "sub-role-freeze",
                missionID: "mis_alpha",
                slot: "reviewer",
                providerKind: "codex",
                permission: .elevatedOnce,
                prompt: "请评审这份方案",
                nativeSessionID: "session-123",
                model: "gpt-5",
                reasoningEffort: "high",
                attachmentIDs: ["att-a", "att-b"]
            )
        )
    }

    func testFreezeRoleNormalizesMissingProviderAndEmptyExecutionFields() {
        let role = ComposerIntent.freezeRole(
            submissionID: "sub-orchestrator",
            missionID: "mis_alpha",
            slot: "orchestrator",
            providerKind: nil,
            execution: ResolvedRoleExecution(
                model: "",
                reasoningEffort: "",
                permission: .readonly,
                sessionMode: .new
            ),
            nativeSessionID: nil,
            prompt: "新开一轮",
            images: [],
            draftRevision: 1,
            imageRevision: 0
        )
        XCTAssertEqual(role.providerKind, "")
        XCTAssertNil(role.model)
        XCTAssertNil(role.reasoningEffort)
        XCTAssertNil(role.nativeSessionID)
        XCTAssertEqual(
            role.dispatchPlan(attachmentIDs: []),
            ComposerDispatchPlan(
                submissionID: "sub-orchestrator",
                missionID: "mis_alpha",
                slot: "orchestrator",
                providerKind: "",
                permission: .readonly,
                prompt: "新开一轮",
                nativeSessionID: nil,
                model: nil,
                reasoningEffort: nil,
                attachmentIDs: []
            )
        )
    }

    /// Revision bumps are synchronous and independent, so a draft edit is
    /// observable even if SwiftUI has not run `.onChange` yet.
    func testRevisionStateBumpsSynchronouslyAndIndependently() {
        var revisions = ComposerRevisionState()
        XCTAssertEqual(revisions, ComposerRevisionState(draftRevision: 0, imageRevision: 0))

        revisions.noteDraftChanged()
        revisions.noteDraftChanged()
        XCTAssertEqual(revisions.draftRevision, 2)
        XCTAssertEqual(revisions.imageRevision, 0)

        revisions.noteImagesChanged()
        XCTAssertEqual(revisions.draftRevision, 2)
        XCTAssertEqual(revisions.imageRevision, 1)

        var restored = ComposerRevisionState(draftRevision: 3, imageRevision: 1)
        restored.noteDraftChanged()
        XCTAssertEqual(restored.draftRevision, 4)
        XCTAssertEqual(restored.imageRevision, 1)
    }
}
