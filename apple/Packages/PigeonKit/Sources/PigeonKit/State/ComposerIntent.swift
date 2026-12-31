import Foundation

/// One pending image captured at the tap instant. This is a pure value type
/// (no UIKit/AppKit image) so the sending intent can be built and tested
/// without a SwiftUI view. The UI keeps its own `PendingChatImage` for
/// rendering and maps it to this payload when freezing a submission.
struct ComposerImageAttachment: Equatable, Sendable, Identifiable {
    let id: UUID
    let data: Data
    let mediaType: String

    init(id: UUID = UUID(), data: Data, mediaType: String) {
        self.id = id
        self.data = data
        self.mediaType = mediaType
    }
}

/// Complete set of dispatch parameters for one role-targeted submission.
/// Every field is derived from a frozen `ComposerIntent`; nothing here can
/// observe the live composer after the tap.
struct ComposerDispatchPlan: Equatable, Sendable {
    let submissionID: String
    let missionID: String
    let slot: String
    let providerKind: String
    let permission: WorkspacePermissionTier
    let prompt: String
    let nativeSessionID: String?
    let model: String?
    let reasoningEffort: String?
    let attachmentIDs: [String]
}

/// What the composer should clear after a submission settles. Draft and
/// images are guarded independently by their own revision counters.
struct ComposerCleanupDecision: Equatable, Sendable {
    let clearDraft: Bool
    let clearImages: Bool

    static let keepAll = ComposerCleanupDecision(clearDraft: false, clearImages: false)
}

/// Synchronous revision counters for the composer's mutable content. The view
/// bumps these in the same turn as the mutation (binding setter / `setDraft` /
/// image helpers) instead of waiting for `.onChange(of:)` on the next SwiftUI
/// render pass. That closes the window where an upload continuation could
/// resume on the main actor before the render callback ran and read a stale
/// revision.
struct ComposerRevisionState: Equatable, Sendable {
    private(set) var draftRevision: Int
    private(set) var imageRevision: Int

    init(draftRevision: Int = 0, imageRevision: Int = 0) {
        self.draftRevision = draftRevision
        self.imageRevision = imageRevision
    }

    mutating func noteDraftChanged() {
        draftRevision += 1
    }

    mutating func noteImagesChanged() {
        imageRevision += 1
    }
}

/// Immutable click-time snapshot of one composer submission. The submit path
/// freezes every dispatch-relevant value synchronously when the user taps
/// send; all asynchronous work (per-image uploads, `postMessage`,
/// `dispatchTask`) may only read this value or its pure derivatives.
struct ComposerIntent: Equatable, Sendable {
    let submissionID: String
    let missionID: String
    let target: ComposerTarget
    let providerKind: String
    let permission: WorkspacePermissionTier
    let nativeSessionID: String?
    let model: String?
    let reasoningEffort: String?
    let prompt: String
    let images: [ComposerImageAttachment]
    let draftRevision: Int
    let imageRevision: Int

    init(
        submissionID: String = UUID().uuidString,
        missionID: String,
        target: ComposerTarget,
        providerKind: String = "",
        permission: WorkspacePermissionTier = .readonly,
        nativeSessionID: String? = nil,
        model: String? = nil,
        reasoningEffort: String? = nil,
        prompt: String,
        images: [ComposerImageAttachment] = [],
        draftRevision: Int,
        imageRevision: Int
    ) {
        self.submissionID = submissionID
        self.missionID = missionID
        self.target = target
        self.providerKind = providerKind
        self.permission = permission
        self.nativeSessionID = nativeSessionID
        self.model = model
        self.reasoningEffort = reasoningEffort
        self.prompt = prompt
        self.images = images
        self.draftRevision = draftRevision
        self.imageRevision = imageRevision
    }

    /// Freeze a role-targeted submission. Call this synchronously at tap time
    /// with the already-resolved execution for the effective seat; the
    /// resulting value is the only input the async upload/dispatch path needs.
    static func freezeRole(
        submissionID: String = UUID().uuidString,
        missionID: String,
        slot: String,
        providerKind: String?,
        execution: ResolvedRoleExecution,
        nativeSessionID: String?,
        prompt: String,
        images: [ComposerImageAttachment],
        draftRevision: Int,
        imageRevision: Int
    ) -> ComposerIntent {
        ComposerIntent(
            submissionID: submissionID,
            missionID: missionID,
            target: .role(slot: slot),
            providerKind: providerKind ?? "",
            permission: execution.permission,
            nativeSessionID: nativeSessionID,
            model: execution.modelOrNil,
            reasoningEffort: execution.reasoningEffortOrNil,
            prompt: prompt,
            images: images,
            draftRevision: draftRevision,
            imageRevision: imageRevision
        )
    }

    /// Freeze a group-note submission. Notes never dispatch or upload images;
    /// the snapshot still records the full composer state for guards and
    /// diagnostics.
    static func freezeNote(
        submissionID: String = UUID().uuidString,
        missionID: String,
        permission: WorkspacePermissionTier,
        prompt: String,
        images: [ComposerImageAttachment] = [],
        draftRevision: Int,
        imageRevision: Int
    ) -> ComposerIntent {
        ComposerIntent(
            submissionID: submissionID,
            missionID: missionID,
            target: .noteOnly,
            providerKind: "",
            permission: permission,
            nativeSessionID: nil,
            model: nil,
            reasoningEffort: nil,
            prompt: prompt,
            images: images,
            draftRevision: draftRevision,
            imageRevision: imageRevision
        )
    }

    /// Pure construction of the role dispatch parameters from the frozen
    /// intent plus the attachment IDs returned by the uploads. Returns `nil`
    /// for a group note, which goes through `postMessage` instead.
    func dispatchPlan(attachmentIDs: [String]) -> ComposerDispatchPlan? {
        guard case .role(let slot) = target else { return nil }
        return ComposerDispatchPlan(
            submissionID: submissionID,
            missionID: missionID,
            slot: slot,
            providerKind: providerKind,
            permission: permission,
            prompt: prompt,
            nativeSessionID: nativeSessionID,
            model: model,
            reasoningEffort: reasoningEffort,
            attachmentIDs: attachmentIDs
        )
    }

    /// Pure cleanup rule applied after a submission settles:
    /// - a failure never clears anything;
    /// - the draft is cleared only when it was not edited since the tap;
    /// - images are cleared only for a role dispatch whose pending image set
    ///   was not changed since the tap (`noteOnly` never touches images, which
    ///   preserves the existing behavior).
    func cleanupDecision(
        succeeded: Bool,
        currentDraftRevision: Int,
        currentImageRevision: Int
    ) -> ComposerCleanupDecision {
        guard succeeded else { return .keepAll }
        let clearDraft = currentDraftRevision == draftRevision
        switch target {
        case .noteOnly:
            return ComposerCleanupDecision(clearDraft: clearDraft, clearImages: false)
        case .role:
            return ComposerCleanupDecision(
                clearDraft: clearDraft,
                clearImages: currentImageRevision == imageRevision
            )
        }
    }
}
