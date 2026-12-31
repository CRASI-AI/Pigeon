import SwiftUI
#if os(iOS)
import PhotosUI
import UIKit
#elseif os(macOS)
import AppKit
import UniformTypeIdentifiers
#endif

/// One local image attached to the composer before sending. It keeps the
/// platform image for rendering; `attachment` maps it to the pure send-time
/// payload.
struct PendingChatImage: Identifiable {
    let id = UUID()
    let data: Data
    let mediaType: String
    let image: PigeonPlatformImage
}

extension PendingChatImage {
    /// Pure send-time payload: drops the platform image used for rendering.
    var attachment: ComposerImageAttachment {
        ComposerImageAttachment(id: id, data: data, mediaType: mediaType)
    }
}

/// Owns the identity of the one composer submission allowed to write
/// `composerSubmitting` / `composerError` after an `await`. It is a reference
/// type so an in-flight task created at tap time observes a later mission
/// switch, pairing change or reset even though it captured the composer view
/// value from an earlier render.
final class ComposerSubmissionTracker {
    struct Token: Equatable, Sendable {
        let submissionID: String
        let missionID: String
        /// Pairing identity captured at tap time. A submission can only settle
        /// while the tracker's current and active pairing epochs still equal
        /// this value, so an unpair/re-pair mid-flight cannot let an old task
        /// touch the new pairing's composer state.
        let pairingEpoch: UInt64

        init(submissionID: String, missionID: String, pairingEpoch: UInt64 = 0) {
            self.submissionID = submissionID
            self.missionID = missionID
            self.pairingEpoch = pairingEpoch
        }
    }

    /// Identity of one asynchronous image-import batch (photo picker, file
    /// importer or drop). Captured when the selection starts; bytes that
    /// arrive after the composer moved to another mission, lifecycle
    /// generation or pairing are dropped instead of appended.
    struct ImportToken: Equatable, Sendable {
        let missionID: String
        let composerGeneration: UInt64
        let pairingEpoch: UInt64
    }

    private(set) var activeSubmissionID: String?
    private(set) var activeMissionID: String?
    private(set) var activePairingEpoch: UInt64?
    private(set) var currentMissionID: String
    private(set) var currentPairingEpoch: UInt64
    /// Bumped whenever the composer's context changes: mission switch,
    /// composer reset or pairing change. A -> B -> A therefore still produces
    /// a different generation, so a late import from the first visit to A
    /// cannot land in the reset composer.
    private(set) var composerGeneration: UInt64 = 0

    init(currentMissionID: String = "", currentPairingEpoch: UInt64 = 0) {
        self.currentMissionID = currentMissionID
        self.currentPairingEpoch = currentPairingEpoch
    }

    /// Records the mission the composer is showing now. A change invalidates
    /// any in-flight submission and pending import from the previous mission.
    func updateCurrentMission(_ missionID: String) {
        guard currentMissionID != missionID else { return }
        currentMissionID = missionID
        composerGeneration &+= 1
        invalidateActiveSubmission()
    }

    /// Tracks the pairing the composer belongs to now. A change invalidates
    /// any in-flight submission and pending import from the old pairing.
    func updateCurrentPairingEpoch(_ epoch: UInt64) {
        guard currentPairingEpoch != epoch else { return }
        currentPairingEpoch = epoch
        composerGeneration &+= 1
        invalidateActiveSubmission()
    }

    /// Marks a new submission as active and returns the token its async task
    /// must present before settling composer state.
    @discardableResult
    func begin(
        submissionID: String,
        missionID: String,
        pairingEpoch: UInt64 = 0
    ) -> Token {
        if currentMissionID != missionID || currentPairingEpoch != pairingEpoch {
            composerGeneration &+= 1
        }
        currentMissionID = missionID
        currentPairingEpoch = pairingEpoch
        activeSubmissionID = submissionID
        activeMissionID = missionID
        activePairingEpoch = pairingEpoch
        return Token(
            submissionID: submissionID,
            missionID: missionID,
            pairingEpoch: pairingEpoch
        )
    }

    /// Whether a completion for `token` is still allowed to clear
    /// `composerSubmitting` or set `composerError`: its submission must still
    /// be active, the composer must still be on the token's mission and both
    /// the active and current pairing epochs must equal the token's epoch.
    func isCurrent(_ token: Token) -> Bool {
        isCurrent(
            submissionID: token.submissionID,
            missionID: token.missionID,
            pairingEpoch: token.pairingEpoch
        )
    }

    func isCurrent(submissionID: String, missionID: String) -> Bool {
        isCurrent(
            submissionID: submissionID,
            missionID: missionID,
            pairingEpoch: currentPairingEpoch
        )
    }

    func isCurrent(
        submissionID: String,
        missionID: String,
        pairingEpoch: UInt64
    ) -> Bool {
        activeSubmissionID == submissionID
            && activeMissionID == missionID
            && currentMissionID == missionID
            && activePairingEpoch == pairingEpoch
            && currentPairingEpoch == pairingEpoch
    }

    /// One-shot settlement guard. Returns true only for the current
    /// submission on the current mission under the current pairing epoch and
    /// clears the active token; a stale completion returns false and never
    /// touches newer state.
    @discardableResult
    func settle(_ token: Token) -> Bool {
        guard isCurrent(token) else { return false }
        invalidateActiveSubmission()
        return true
    }

    /// Whether the composer is still showing `missionID`, for async work that
    /// is not tied to a submission token (photo/file imports).
    func isCurrentMission(_ missionID: String) -> Bool {
        currentMissionID == missionID
    }

    /// Captures the composer identity for one async image-import batch.
    func beginImport(missionID: String, pairingEpoch: UInt64) -> ImportToken {
        ImportToken(
            missionID: missionID,
            composerGeneration: composerGeneration,
            pairingEpoch: pairingEpoch
        )
    }

    /// Whether bytes from `token` may still land in the composer. A late
    /// result after A -> B -> A fails on generation even though the mission
    /// ID matches again; a pairing change fails on epoch; a reset fails on
    /// generation.
    func isCurrentImport(_ token: ImportToken) -> Bool {
        isCurrentImport(token, currentStorePairingEpoch: currentPairingEpoch)
    }

    /// Strict variant for the view: the store's live pairing epoch must also
    /// match the origin, so an import fails closed even before the tracker's
    /// asynchronous `.onChange` sync has run.
    func isCurrentImport(
        _ token: ImportToken,
        currentStorePairingEpoch: UInt64
    ) -> Bool {
        token.missionID == currentMissionID
            && token.composerGeneration == composerGeneration
            && token.pairingEpoch == currentPairingEpoch
            && currentPairingEpoch == currentStorePairingEpoch
    }

    /// Invalidates the active submission while staying on the current mission
    /// (composer reset). Stale tasks can no longer settle and pending image
    /// imports are dropped.
    func reset() {
        composerGeneration &+= 1
        invalidateActiveSubmission()
    }

    private func invalidateActiveSubmission() {
        activeSubmissionID = nil
        activeMissionID = nil
        activePairingEpoch = nil
    }
}

/// Pure composer option helpers shared by the composer view and the page-level
/// `MissionChatView.effortOptions(for:modelID:)` test seam.
enum MissionComposerOptions {
    static func effortOptions(
        for role: RoleProfile,
        modelID: String?,
        catalog: [String: EngineCatalogEntry]
    ) -> [String] {
        guard let entry = EngineCatalogLookup.entry(for: role.providerKind, catalog: catalog),
              entry.supportsEffort else { return [] }
        let model = modelID.flatMap { selected in
            entry.models.first(where: { option in option.id == selected })
        }
        return EngineRegistry.effortOptions(
            provider: entry.provider,
            model: model,
            defaultEfforts: entry.defaultEfforts
        )
    }
}

/// Synchronous composer mutations shared by the page (reset/forward) and the
/// composer view. Every write bumps its revision in the same turn so an
/// in-flight submission cannot observe an edit through a stale revision.
enum ComposerDraftMutation {
    static func setDraft(
        _ newValue: String,
        draft: inout String,
        revisions: inout ComposerRevisionState
    ) {
        guard newValue != draft else { return }
        draft = newValue
        revisions.noteDraftChanged()
    }

    /// Explicit user intent (quick-forward / re-fill): always writes the value
    /// and always bumps the draft revision, even when the text is identical.
    /// Without the bump, an in-flight submission that froze the same text
    /// would still match the revision and clear the newly intended draft on
    /// success.
    static func replaceDraft(
        _ newValue: String,
        draft: inout String,
        revisions: inout ComposerRevisionState
    ) {
        draft = newValue
        revisions.noteDraftChanged()
    }

    /// Resets the composer's draft/image context atomically. The explicit
    /// draft entry advances the revision even when the draft was already
    /// empty, so a pre-reset submission can never claim the reset composer.
    static func resetContext(
        draft: inout String,
        pendingImages: inout [PendingChatImage],
        revisions: inout ComposerRevisionState,
        tracker: ComposerSubmissionTracker
    ) {
        replaceDraft("", draft: &draft, revisions: &revisions)
        clearImages(&pendingImages, revisions: &revisions)
        tracker.reset()
    }

    /// Clears pending images and always bumps the image revision, matching the
    /// composer's former `clearPendingImages` behavior.
    static func clearImages(
        _ pendingImages: inout [PendingChatImage],
        revisions: inout ComposerRevisionState
    ) {
        pendingImages = []
        revisions.noteImagesChanged()
    }
}

/// Deterministic orchestration of one role-targeted submission's async steps.
/// The view injects the real store calls; tests inject fakes and can move the
/// pairing epoch while an upload is suspended to prove the loop stops before
/// the next upload/dispatch and never reads an upload error for a stale epoch.
@MainActor
enum ComposerRoleSubmissionRunner {
    enum Outcome: Equatable {
        case sent
        case dispatchFailed
        case uploadFailed(String)
        case unavailable
        case stale
    }

    /// Live submission guard: the token must still carry the store's current
    /// pairing epoch and the tracker must still consider it active. The view
    /// calls this before starting a command and after every `await`.
    static func isLive(
        token: ComposerSubmissionTracker.Token,
        tracker: ComposerSubmissionTracker,
        currentPairingEpoch: UInt64
    ) -> Bool {
        token.pairingEpoch == currentPairingEpoch && tracker.isCurrent(token)
    }

    static func run(
        intent: ComposerIntent,
        token: ComposerSubmissionTracker.Token,
        tracker: ComposerSubmissionTracker,
        currentPairingEpoch: () -> UInt64,
        upload: (ComposerImageAttachment) async -> String?,
        uploadErrorMessage: () -> String,
        dispatch: (ComposerDispatchPlan) async -> Bool
    ) async -> Outcome {
        var attachmentIDs: [String] = []
        for image in intent.images {
            guard isLive(
                token: token,
                tracker: tracker,
                currentPairingEpoch: currentPairingEpoch()
            ) else { return .stale }
            let uploadedID = await upload(image)
            guard isLive(
                token: token,
                tracker: tracker,
                currentPairingEpoch: currentPairingEpoch()
            ) else { return .stale }
            guard let uploadedID else {
                // Epoch and token are still live, so this is a real upload
                // failure the user should see.
                return .uploadFailed(uploadErrorMessage())
            }
            attachmentIDs.append(uploadedID)
        }
        guard isLive(
            token: token,
            tracker: tracker,
            currentPairingEpoch: currentPairingEpoch()
        ) else { return .stale }
        guard let plan = intent.dispatchPlan(attachmentIDs: attachmentIDs) else {
            return .unavailable
        }
        let ok = await dispatch(plan)
        guard isLive(
            token: token,
            tracker: tracker,
            currentPairingEpoch: currentPairingEpoch()
        ) else { return .stale }
        return ok ? .sent : .dispatchFailed
    }
}

/// Unified message composer: target/permission/session-mode capsules, model and
/// effort menus, image input, and the Wave 7a-2 freeze-at-tap send path.
struct MissionComposerView: View {
    @ObservedObject var store: PigeonStore
    let missionID: String
    let isArchived: Bool
    let enabledRoles: [RoleProfile]
    let workspaceBinding: WorkspaceBinding?
    let sessions: [SessionSnapshot]
    let workspaceSessions: [WorkspaceSessionRef]
    let composerFocused: FocusState<Bool>.Binding
    @Binding var draft: String
    /// Draft/image revisions bumped synchronously with every mutation so an
    /// in-flight submission can detect edits without waiting for SwiftUI's
    /// next render pass (`.onChange`) to run.
    @Binding var revisions: ComposerRevisionState
    @Binding var pendingImages: [PendingChatImage]
    @Binding var selectedTarget: ComposerTarget
    @Binding var didChooseTarget: Bool
    @Binding var composerSubmitting: Bool
    @Binding var composerError: String?
    @Binding var engineHint: String?
    let submissionTracker: ComposerSubmissionTracker
    let onDismissKeyboard: () -> Void
    let onPresentBindSession: () -> Void
    let onPresentWorkspaceBinding: () -> Void

    #if os(iOS)
    @State private var selectedPhotoItems: [PhotosPickerItem] = []
    @State private var showingPhotoPicker = false
    #elseif os(macOS)
    @State private var showingImageFileImporter = false
    #endif
    /// Origin identity captured when the photo picker / file importer is
    /// presented. The async result may only land while the composer is still
    /// on that mission, generation and pairing.
    @State private var pendingPickerImportToken: ComposerSubmissionTracker.ImportToken?

    var body: some View {
        composer
            .onChange(of: missionID) { _, _ in
                submissionTracker.updateCurrentMission(missionID)
                resetPickerPresentation()
            }
    }

    private func resetPickerPresentation() {
        pendingPickerImportToken = nil
        #if os(iOS)
        selectedPhotoItems = []
        showingPhotoPicker = false
        #elseif os(macOS)
        showingImageFileImporter = false
        #endif
    }

    // MARK: Derived composer state

    private var selectedRole: RoleProfile? {
        guard case .role(let slot) = selectedTarget else { return nil }
        return enabledRoles.first { role in role.slot == slot }
    }

    private var remainingImageSlots: Int {
        max(0, 4 - pendingImages.count)
    }

    private var workspaceDefaultPermission: WorkspacePermissionTier {
        WorkspacePermissionTier(
            rawValue: workspaceBinding?.defaultPermission ?? "readonly"
        ) ?? .readonly
    }

    private func resolvedExecution(for role: RoleProfile) -> ResolvedRoleExecution {
        store.resolvedRoleExecution(
            missionID: missionID,
            slot: role.slot,
            role: role,
            workspaceDefaultPermission: workspaceDefaultPermission
        )
    }

    /// Effective permission for the selected surface: mission-level override,
    /// then the role's system default, then the workspace default.
    private var selectedPermission: WorkspacePermissionTier {
        guard let role = selectedRole else { return workspaceDefaultPermission }
        return resolvedExecution(for: role).permission
    }

    private func catalogEntry(for role: RoleProfile) -> EngineCatalogEntry? {
        EngineCatalogLookup.entry(for: role.providerKind, catalog: store.engineCatalog)
    }

    private func modelOptions(for role: RoleProfile) -> [EngineModelOption] {
        guard let entry = catalogEntry(for: role), entry.supportsModel, !entry.models.isEmpty else {
            return []
        }
        return entry.models
    }

    private func selectedModelID(for slot: String, role: RoleProfile) -> String? {
        resolvedExecution(for: role).modelOrNil
    }

    private func effortOptions(for role: RoleProfile, modelID: String?) -> [String] {
        MissionComposerOptions.effortOptions(
            for: role, modelID: modelID, catalog: store.engineCatalog
        )
    }

    private func selectedEffort(for slot: String, role: RoleProfile) -> String? {
        resolvedExecution(for: role).reasoningEffortOrNil
    }

    private func chooseModel(_ modelID: String?, for slot: String) {
        store.setMissionRoleModel(missionID: missionID, slot: slot, model: modelID)
        guard let role = enabledRoles.first(where: { candidate in candidate.slot == slot })
            ?? store.roles.first(where: { candidate in candidate.slot == slot }) else { return }
        let savedEffort = store.missionRolePreference(
            missionID: missionID, slot: slot
        )?.normalized.reasoningEffort ?? ""
        guard !savedEffort.isEmpty else { return }
        let selectedModel = store.missionRolePreference(
            missionID: missionID, slot: slot
        )?.normalized.model
        let effectiveModel = (selectedModel?.isEmpty ?? true)
            ? role.defaultModelOrNil
            : selectedModel
        let supportedEfforts = effortOptions(for: role, modelID: effectiveModel)
        if supportedEfforts.isEmpty || !supportedEfforts.contains(savedEffort) {
            store.setMissionRoleReasoningEffort(
                missionID: missionID, slot: slot, reasoningEffort: nil
            )
        }
    }

    private func chooseEffort(_ effort: String?, for slot: String) {
        store.setMissionRoleReasoningEffort(
            missionID: missionID, slot: slot, reasoningEffort: effort
        )
    }

    private var canPasteImage: Bool {
        #if os(iOS)
        return UIPasteboard.general.hasImages
        #elseif os(macOS)
        let pasteboard = NSPasteboard.general
        return pasteboard.availableType(from: [.png, .tiff]) != nil ||
            pasteboard.canReadObject(forClasses: [NSImage.self], options: nil)
        #endif
    }

    private var canAddImages: Bool {
        !isArchived && store.canWrite && !isComposerBusy && remainingImageSlots > 0
    }

    private var trimmedDraft: String {
        draft.trimmingCharacters(in: .whitespacesAndNewlines)
    }

    /// Every programmatic draft assignment goes through here so the revision
    /// moves in the same turn as the text. The TextField binds through
    /// `draftBinding` for the same synchronous guarantee.
    private func updateDraft(_ newValue: String) {
        ComposerDraftMutation.setDraft(
            newValue, draft: &draft, revisions: &revisions
        )
    }

    private var draftBinding: Binding<String> {
        Binding(
            get: { draft },
            set: { newValue in
                updateDraft(newValue)
            }
        )
    }

    private var boundNativeRef: String? {
        guard let slot = selectedRole?.slot else { return nil }
        return boundNativeRef(for: slot)
    }

    private func boundNativeRef(for slot: String) -> String? {
        guard let raw = sessions.first(where: { session in
            session.slot == slot
        })?.nativeRef else { return nil }
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        return trimmed.isEmpty ? nil : trimmed
    }

    /// Whether the seat's mounted native conversation is known (from the
    /// workspace discovery cache) to be desktop-only and therefore not
    /// resumable through the CLI.
    private var boundSessionIsDesktopOnly: Bool {
        guard let slot = selectedRole?.slot else { return false }
        return boundSessionIsDesktopOnly(for: slot)
    }

    private func boundSessionIsDesktopOnly(for slot: String) -> Bool {
        guard let nativeRef = boundNativeRef(for: slot) else { return false }
        return workspaceSessions.contains { ref in
            ref.sessionID == nativeRef && !ref.resumable
        }
    }

    private var selectedSessionMode: RoleSessionMode {
        guard let role = selectedRole else { return .resume }
        return resolvedExecution(for: role).sessionMode
    }

    private var composerPrompt: String {
        if isArchived { return "已归档，仅可查看历史记录" }
        switch selectedTarget {
        case .noteOnly:
            return "发议题备忘（不唤醒 AI）… 输入 @大脑 可直接派发"
        case .role:
            guard let role = selectedRole else { return "发消息到当前议题…" }
            let roleName = HumanPresentation.roleDisplayName(slot: role.slot, roles: store.roles)
            if selectedPermission == .elevatedOnce {
                return "发给 @\(roleName)（单次提权，发送后先出红色审批卡）…"
            }
            let permission = shortPermissionLabel(selectedPermission)
            if resolvedExecution(for: role).sessionMode == .resume,
               let nativeRef = boundNativeRef(for: role.slot) {
                if boundSessionIsDesktopOnly {
                    return "发给 @\(roleName)（将自动新开 CLI 会话 · \(permission)）…"
                }
                let shortRef = ComposerRouting.shortSessionReference(nativeRef)
                return "发给 @\(roleName)（续接 \(shortRef) · \(permission)）…"
            }
            return "发给 @\(roleName)（新开会话 · \(permission)）…"
        }
    }

    private var canSubmitComposer: Bool {
        guard !isArchived, store.canWrite, !composerSubmitting,
              !store.isPostingMessage, !store.isDispatchingTask else { return false }
        switch selectedTarget {
        case .noteOnly:
            return !trimmedDraft.isEmpty
        case .role(let slot):
            guard let role = enabledRoles.first(where: { role in role.slot == slot }),
                  ComposerRouting.isExecutionEngineReady(role.providerKind),
                  workspaceBinding != nil else { return false }
            return !trimmedDraft.isEmpty || !pendingImages.isEmpty
        }
    }

    private var showsUnboundWorkspaceHint: Bool {
        guard case .role = selectedTarget else { return false }
        return selectedRole != nil && workspaceBinding == nil
    }

    private var isComposerBusy: Bool {
        composerSubmitting || store.isPostingMessage || store.isDispatchingTask
    }

    private var composer: some View {
        VStack(alignment: .leading, spacing: 8) {
            if store.isStopped {
                composerNotice("全局急停中 · 暂不可发送或拍板", systemImage: "hand.raised.fill", tint: .red)
            } else if store.connectionState == .offline {
                composerNotice("离线中 · 暂不可发送或拍板", systemImage: "wifi.slash", tint: .orange)
            }
            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 6) {
                    targetCapsule(title: "仅备忘", target: .noteOnly)
                    ForEach(enabledRoles) { role in
                        targetCapsule(
                            title: "@\(HumanPresentation.roleDisplayName(slot: role.slot, roles: store.roles))",
                            target: .role(slot: role.slot),
                            role: role
                        )
                        if selectedTarget == .role(slot: role.slot), selectedRole != nil {
                            permissionCapsule
                            sessionModeCapsule
                            if showsModelMenu(for: role) {
                                modelMenu(for: role)
                            }
                            if showsEffortMenu(for: role) {
                                effortMenu(for: role)
                            }
                        }
                    }
                }
                .padding(.vertical, 1)
            }
            .frame(maxWidth: .infinity, alignment: .leading)

            if showsUnboundWorkspaceHint {
                unboundWorkspaceHint
            }
            if let engineHint {
                Label(engineHint, systemImage: "info.circle")
                    .font(.caption)
                    .foregroundStyle(.orange)
                    .lineLimit(2)
                    .fixedSize(horizontal: false, vertical: true)
            }
            if let message = composerError, !message.isEmpty {
                ErrorLine(text: message, onDismiss: { composerError = nil })
            }
            if let error = store.lastCommandErrorMessage, !error.isEmpty {
                ErrorLine(text: error, onDismiss: { store.clearCommandError() })
            }
            if !pendingImages.isEmpty {
                pendingImageStrip
            }
            HStack(alignment: .bottom, spacing: 8) {
                imageInputControl
                TextField("", text: draftBinding, prompt: Text(composerPrompt), axis: .vertical)
                    .textFieldStyle(.roundedBorder)
                    .lineLimit(1...4)
                    .focused(composerFocused)
                    .disabled(!store.canWrite || isArchived)
                    .onSubmit { sendComposer() }
                Button {
                    sendComposer()
                } label: {
                    if isComposerBusy {
                        ProgressView().controlSize(.small)
                    } else {
                        Text("发送").font(.caption.weight(.semibold))
                    }
                }
                .buttonStyle(.borderedProminent)
                .disabled(!canSubmitComposer)
            }
        }
        .padding(12)
        .onChange(of: draft) { _, _ in
            composerError = nil
        }
        #if os(iOS)
        .photosPicker(
            isPresented: $showingPhotoPicker,
            selection: $selectedPhotoItems,
            maxSelectionCount: max(1, remainingImageSlots),
            matching: .images
        )
        .onChange(of: selectedPhotoItems) { _, items in
            loadPickedPhotoItems(items)
        }
        #elseif os(macOS)
        .fileImporter(
            isPresented: $showingImageFileImporter,
            allowedContentTypes: [.image],
            allowsMultipleSelection: true
        ) { result in
            loadImportedImageFiles(result)
        }
        .onDrop(of: [UTType.image], isTargeted: nil) { providers in
            handleDroppedImageProviders(providers)
        }
        #endif
    }

    private func showsModelMenu(for role: RoleProfile) -> Bool {
        !modelOptions(for: role).isEmpty
    }

    private func showsEffortMenu(for role: RoleProfile) -> Bool {
        let modelID = selectedModelID(for: role.slot, role: role)
        return !effortOptions(for: role, modelID: modelID).isEmpty
    }

    private func modelMenu(for role: RoleProfile) -> some View {
        let options = modelOptions(for: role)
        let selectedID = selectedModelID(for: role.slot, role: role)
        let preferenceModel = store.missionRolePreference(
            missionID: missionID, slot: role.slot
        )?.normalized.model ?? ""
        let hasOverride = !preferenceModel.isEmpty
        let selectedName: String
        if let selectedID {
            selectedName = options.first(where: { option in option.id == selectedID })?.displayName
                ?? selectedID
        } else {
            selectedName = "默认模型"
        }
        let defaultTitle: String
        if let roleDefault = role.defaultModelOrNil {
            let display = options.first(where: { option in option.id == roleDefault })?.displayName
                ?? roleDefault
            defaultTitle = "跟随角色默认（\(display)）"
        } else {
            defaultTitle = "跟随引擎默认"
        }
        var choices: [PigeonMenuChoice] = [
            PigeonMenuChoice(title: defaultTitle, isSelected: !hasOverride) {
                chooseModel(nil, for: role.slot)
            }
        ]
        for (index, option) in options.enumerated() {
            choices.append(
                PigeonMenuChoice(
                    title: option.displayName,
                    isSelected: hasOverride && preferenceModel == option.id,
                    showsSeparatorBefore: index == 0
                ) {
                    chooseModel(option.id, for: role.slot)
                }
            )
        }
        if hasOverride, !options.contains(where: { option in option.id == preferenceModel }) {
            choices.append(
                PigeonMenuChoice(
                    title: "\(preferenceModel)（当前值）",
                    isSelected: true,
                    showsSeparatorBefore: true
                ) {
                    chooseModel(preferenceModel, for: role.slot)
                }
            )
        }
        return PigeonCapsuleMenu(choices: choices, menuAccessibilityLabel: "模型选择") {
            HStack(spacing: 4) {
                Image(systemName: "cpu")
                Text("模型 · \(selectedName)")
                    .lineLimit(1)
                    .fixedSize(horizontal: true, vertical: false)
                Image(systemName: "chevron.down")
                    .font(.caption2.weight(.bold))
            }
            .font(.caption.weight(.semibold))
            .foregroundStyle(Color.accentColor)
            .padding(.horizontal, 9)
            .padding(.vertical, 5)
            .background(Color.accentColor.opacity(0.10), in: Capsule())
            .overlay(
                Capsule().stroke(Color.accentColor.opacity(0.24), lineWidth: 1)
            )
            .fixedSize(horizontal: true, vertical: false)
        }
    }

    private func effortMenu(for role: RoleProfile) -> some View {
        let modelID = selectedModelID(for: role.slot, role: role)
        let options = effortOptions(for: role, modelID: modelID)
        let selected = selectedEffort(for: role.slot, role: role)
        let preferenceEffort = store.missionRolePreference(
            missionID: missionID, slot: role.slot
        )?.normalized.reasoningEffort ?? ""
        let hasOverride = !preferenceEffort.isEmpty
        let selectedLabel = selected.map { effort in
            HumanPresentation.reasoningEffortDisplayName(effort)
        } ?? "默认推理"
        let defaultTitle: String
        if let roleDefault = role.defaultReasoningEffortOrNil {
            defaultTitle = "跟随角色默认（\(HumanPresentation.reasoningEffortDisplayName(roleDefault))）"
        } else {
            defaultTitle = "跟随引擎默认"
        }
        var choices: [PigeonMenuChoice] = [
            PigeonMenuChoice(title: defaultTitle, isSelected: !hasOverride) {
                chooseEffort(nil, for: role.slot)
            }
        ]
        for (index, option) in options.enumerated() {
            choices.append(
                PigeonMenuChoice(
                    title: HumanPresentation.reasoningEffortDisplayName(option),
                    isSelected: hasOverride && preferenceEffort == option,
                    showsSeparatorBefore: index == 0
                ) {
                    chooseEffort(option, for: role.slot)
                }
            )
        }
        if hasOverride, !options.contains(preferenceEffort) {
            choices.append(
                PigeonMenuChoice(
                    title: "\(HumanPresentation.reasoningEffortDisplayName(preferenceEffort))（当前值）",
                    isSelected: true,
                    showsSeparatorBefore: true
                ) {
                    chooseEffort(preferenceEffort, for: role.slot)
                }
            )
        }
        return PigeonCapsuleMenu(choices: choices, menuAccessibilityLabel: "推理强度选择") {
            HStack(spacing: 4) {
                Image(systemName: "slider.horizontal.3")
                Text("推理 · \(selectedLabel)")
                    .lineLimit(1)
                    .fixedSize(horizontal: true, vertical: false)
                Image(systemName: "chevron.down")
                    .font(.caption2.weight(.bold))
            }
            .font(.caption.weight(.semibold))
            .foregroundStyle(Color.indigo)
            .padding(.horizontal, 9)
            .padding(.vertical, 5)
            .background(Color.indigo.opacity(0.10), in: Capsule())
            .overlay(
                Capsule().stroke(Color.indigo.opacity(0.24), lineWidth: 1)
            )
            .fixedSize(horizontal: true, vertical: false)
        }
    }

    private var imageInputLabel: some View {
        HStack(spacing: 4) {
            Image(systemName: "photo.badge.plus")
            Text("图片")
                .lineLimit(1)
                .fixedSize(horizontal: true, vertical: false)
        }
        .font(.caption.weight(.semibold))
        .foregroundStyle(canAddImages ? Color.accentColor : Color.secondary)
        .padding(.horizontal, 8)
        .padding(.vertical, 6)
        .background(
            (canAddImages ? Color.accentColor : Color.secondary).opacity(0.10),
            in: Capsule()
        )
        .overlay(
            Capsule().stroke(
                (canAddImages ? Color.accentColor : Color.secondary).opacity(0.24),
                lineWidth: 1
            )
        )
        .fixedSize(horizontal: true, vertical: false)
    }

    private var imageInputControl: some View {
        #if os(iOS)
        let pickerTitle = "从照片选择"
        #else
        let pickerTitle = "选择图片文件"
        #endif
        var choices: [PigeonMenuChoice] = [
            PigeonMenuChoice(title: pickerTitle, systemImage: "photo.on.rectangle") {
                beginImageSelection()
            }
        ]
        if canPasteImage {
            choices.append(
                PigeonMenuChoice(title: "粘贴图片", systemImage: "doc.on.clipboard") {
                    pasteImageFromClipboard()
                }
            )
        }
        return PigeonCapsuleMenu(choices: choices, menuAccessibilityLabel: "添加图片") {
            imageInputLabel
        }
        .disabled(!canAddImages)
    }

    private var pendingImageStrip: some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(alignment: .center, spacing: 8) {
                ForEach(pendingImages) { item in
                    ZStack(alignment: .topTrailing) {
                        Image(pigeonImage: item.image)
                            .resizable()
                            .scaledToFill()
                            .frame(width: 62, height: 62)
                            .clipShape(RoundedRectangle(cornerRadius: 9, style: .continuous))
                            .overlay(
                                RoundedRectangle(cornerRadius: 9, style: .continuous)
                                    .stroke(Color.secondary.opacity(0.25), lineWidth: 1)
                            )
                        Button {
                            removePendingImage(item.id)
                        } label: {
                            HStack(spacing: 0) {
                                Image(systemName: "xmark")
                                    .font(.caption2.weight(.bold))
                                    .foregroundStyle(.white)
                            }
                            .frame(width: 18, height: 18)
                            .background(Color.red, in: Circle())
                        }
                        .buttonStyle(.plain)
                        .disabled(isComposerBusy)
                        .offset(x: 4, y: -4)
                        .accessibilityLabel("移除图片")
                    }
                    .padding(.top, 4)
                    .padding(.trailing, 4)
                }
                Text("\(pendingImages.count)/4")
                    .font(.caption2.weight(.semibold))
                    .foregroundStyle(.secondary)
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
    }

    private func beginImageSelection() {
        pendingPickerImportToken = submissionTracker.beginImport(
            missionID: missionID,
            pairingEpoch: store.pairingEpoch
        )
        #if os(iOS)
        showingPhotoPicker = true
        #elseif os(macOS)
        showingImageFileImporter = true
        #endif
    }

    /// Landing guard for an async image-import batch. Besides the tracker's
    /// mission/generation/epoch checks, the live store pairing epoch must
    /// still equal the origin epoch, so a stale batch fails closed even before
    /// the page-level `.onChange(of: store.pairingEpoch)` sync runs.
    private func isCurrentImport(_ token: ComposerSubmissionTracker.ImportToken) -> Bool {
        submissionTracker.isCurrentImport(
            token, currentStorePairingEpoch: store.pairingEpoch
        )
    }

    private func appendPendingImage(_ raw: Data) {
        guard pendingImages.count < 4 else {
            composerError = "单条消息最多附带 4 张图片"
            return
        }
        guard let prepared = preparePigeonImageForUpload(raw) else {
            composerError = "无法读取或压缩这张图片"
            return
        }
        pendingImages.append(
            PendingChatImage(data: prepared.data, mediaType: "image/jpeg", image: prepared.image)
        )
        revisions.noteImagesChanged()
        composerError = nil
    }

    private func removePendingImage(_ id: UUID) {
        let countBefore = pendingImages.count
        pendingImages.removeAll { item in item.id == id }
        guard pendingImages.count != countBefore else { return }
        revisions.noteImagesChanged()
    }

    private func clearPendingImages() {
        ComposerDraftMutation.clearImages(&pendingImages, revisions: &revisions)
        resetPickerPresentation()
    }

    private func pasteImageFromClipboard() {
        #if os(iOS)
        guard let image = UIPasteboard.general.image,
              let data = image.jpegData(compressionQuality: 0.95) else {
            composerError = "剪贴板中没有可粘贴的图片"
            return
        }
        appendPendingImage(data)
        #elseif os(macOS)
        let pasteboard = NSPasteboard.general
        if let data = pasteboard.data(forType: .png) ?? pasteboard.data(forType: .tiff) {
            appendPendingImage(data)
            return
        }
        if let types = pasteboard.types {
            for type in types {
                if let data = pasteboard.data(forType: type),
                   let image = NSImage(data: data),
                   let tiff = image.tiffRepresentation {
                    appendPendingImage(tiff)
                    return
                }
            }
        }
        composerError = "剪贴板中没有可粘贴的图片"
        #endif
    }

    #if os(iOS)
    private func loadPickedPhotoItems(_ items: [PhotosPickerItem]) {
        guard !items.isEmpty else { return }
        guard let importToken = pendingPickerImportToken else { return }
        let batch = Array(items.prefix(remainingImageSlots))
        selectedPhotoItems = []
        Task { @MainActor in
            for item in batch {
                guard isCurrentImport(importToken) else { return }
                do {
                    if let data = try await item.loadTransferable(type: Data.self) {
                        guard isCurrentImport(importToken) else { return }
                        appendPendingImage(data)
                    } else {
                        guard isCurrentImport(importToken) else { return }
                        composerError = "无法读取所选图片"
                    }
                } catch {
                    guard isCurrentImport(importToken) else { return }
                    composerError = "无法读取所选图片"
                }
            }
        }
    }
    #elseif os(macOS)
    private func loadImportedImageFiles(_ result: Result<[URL], Error>) {
        guard let importToken = pendingPickerImportToken else { return }
        switch result {
        case .success(let urls):
            for url in urls.prefix(remainingImageSlots) {
                guard isCurrentImport(importToken) else { return }
                let scoped = url.startAccessingSecurityScopedResource()
                defer {
                    if scoped { url.stopAccessingSecurityScopedResource() }
                }
                do {
                    let data = try Data(contentsOf: url)
                    guard isCurrentImport(importToken) else { return }
                    appendPendingImage(data)
                } catch {
                    guard isCurrentImport(importToken) else { return }
                    composerError = "无法读取所选图片"
                }
            }
        case .failure(let error):
            guard isCurrentImport(importToken) else { return }
            composerError = "无法读取所选图片：\(error.localizedDescription)"
        }
    }

    private func handleDroppedImageProviders(_ providers: [NSItemProvider]) -> Bool {
        let batch = Array(providers.prefix(remainingImageSlots))
        guard !batch.isEmpty else { return false }
        let importToken = submissionTracker.beginImport(
            missionID: missionID,
            pairingEpoch: store.pairingEpoch
        )
        for provider in batch {
            if provider.hasItemConformingToTypeIdentifier(UTType.image.identifier) {
                _ = provider.loadDataRepresentation(
                    forTypeIdentifier: UTType.image.identifier
                ) { data, _ in
                    guard let data else { return }
                    Task { @MainActor in
                        guard isCurrentImport(importToken) else { return }
                        appendPendingImage(data)
                    }
                }
            } else if provider.hasItemConformingToTypeIdentifier(UTType.fileURL.identifier) {
                _ = provider.loadDataRepresentation(
                    forTypeIdentifier: UTType.fileURL.identifier
                ) { data, _ in
                    guard let data,
                          let url = URL(dataRepresentation: data, relativeTo: nil),
                          let imageData = try? Data(contentsOf: url) else { return }
                    Task { @MainActor in
                        guard isCurrentImport(importToken) else { return }
                        appendPendingImage(imageData)
                    }
                }
            }
        }
        return true
    }
    #endif

    private func targetCapsule(
        title: String,
        target: ComposerTarget,
        role: RoleProfile? = nil
    ) -> some View {
        let selected = selectedTarget == target
        let ready: Bool
        let tone: Color
        if let role {
            ready = ComposerRouting.isExecutionEngineReady(role.providerKind)
            tone = HumanPresentation.roleTone(slot: role.slot, roles: store.roles).color
        } else {
            ready = true
            tone = .accentColor
        }
        let foreground: Color
        if selected {
            foreground = ready ? tone : .secondary
        } else if role == nil {
            foreground = .secondary
        } else {
            foreground = ready ? .primary : .secondary
        }
        let helpText: String
        if role != nil {
            helpText = ready
                ? "发送给 \(title)"
                : ComposerRouting.engineNotReadyCapsuleHint
        } else {
            helpText = "只发议题备忘，不唤醒 AI"
        }
        return Button {
            selectTarget(target, role: role)
        } label: {
            Text(title)
                .font(.caption.weight(.semibold))
                .padding(.horizontal, 9)
                .padding(.vertical, 5)
                .foregroundStyle(foreground)
                .background(
                    tone.opacity(selected ? 0.18 : (ready ? 0.06 : 0.05)),
                    in: Capsule()
                )
                .overlay(
                    Capsule().stroke(
                        tone.opacity(selected ? 0.68 : 0.18),
                        lineWidth: selected ? 1.2 : 1
                    )
                )
                .opacity(ready ? 1 : 0.62)
        }
        .buttonStyle(.plain)
        .fixedSize(horizontal: true, vertical: false)
        .disabled(isArchived || !store.canWrite)
        .help(helpText)
        .accessibilityLabel(title)
        .accessibilityValue(selected ? "已选中" : (ready ? "" : ComposerRouting.engineNotReadyCapsuleHint))
    }

    private var permissionCapsule: some View {
        let title = shortPermissionLabel(selectedPermission)
        let elevated = selectedPermission == .elevatedOnce
        let slot: String? = {
            if case .role(let slot) = selectedTarget { return slot }
            return nil
        }()
        let preference = slot.flatMap { slot in
            store.missionRolePreference(missionID: missionID, slot: slot)
        }
        let overridePermission = WorkspacePermissionTier(
            rawValue: preference?.normalized.permission ?? ""
        )
        let role = selectedRole
        let defaultTitle: String
        if let roleDefault = role?.defaultPermissionTier {
            defaultTitle = "跟随角色默认（\(roleDefault.displayName)）"
        } else {
            defaultTitle = "跟随工作区默认（\(workspaceDefaultPermission.displayName)）"
        }
        var choices: [PigeonMenuChoice] = [
            PigeonMenuChoice(title: defaultTitle, isSelected: overridePermission == nil) {
                if let slot {
                    store.setMissionRolePermission(
                        missionID: missionID, slot: slot, permission: nil
                    )
                }
                composerError = nil
            }
        ]
        for (index, tier) in WorkspacePermissionTier.allCases.enumerated() {
            choices.append(
                PigeonMenuChoice(
                    title: tier.displayName,
                    isSelected: overridePermission == tier,
                    showsSeparatorBefore: index == 0
                ) {
                    if let slot {
                        store.setMissionRolePermission(
                            missionID: missionID, slot: slot, permission: tier
                        )
                    }
                    composerError = nil
                }
            )
        }
        return PigeonCapsuleMenu(
            choices: choices,
            menuAccessibilityLabel: "权限档位 \(selectedPermission.displayName)",
            helpText: selectedPermission.explanation
        ) {
            HStack(spacing: 3) {
                Text(title)
                Image(systemName: "chevron.down")
                    .font(.system(size: 8, weight: .bold))
            }
            .font(.caption.weight(.semibold))
            .padding(.horizontal, 9)
            .padding(.vertical, 5)
            .foregroundStyle(elevated ? Color.red : Color.primary)
            .background(
                (elevated ? Color.red : Color.secondary).opacity(elevated ? 0.12 : 0.08),
                in: Capsule()
            )
            .overlay(
                Capsule().stroke(
                    (elevated ? Color.red : Color.secondary).opacity(elevated ? 0.45 : 0.18),
                    lineWidth: 1
                )
            )
        }
        .disabled(isArchived || !store.canWrite)
    }

    private var sessionModeCapsule: some View {
        let role = selectedRole
        let slot = role?.slot ?? ""
        let desktopOnly = boundNativeRef != nil && boundSessionIsDesktopOnly
        let resolvedMode = selectedSessionMode
        let resuming = resolvedMode == .resume && boundNativeRef != nil && !desktopOnly
        let title: String
        if desktopOnly {
            title = "新开 CLI 会话"
        } else if resuming {
            title = "续接 \(ComposerRouting.shortSessionReference(boundNativeRef))"
        } else {
            title = "新开会话"
        }
        let tint: Color = resuming ? .blue : .secondary
        let preferenceMode = role.map { selected in
            store.missionRolePreference(missionID: missionID, slot: selected.slot)?
                .normalized.sessionMode ?? ""
        } ?? ""
        let hasOverride = !preferenceMode.isEmpty
        let roleDefaultLabel = role?.defaultSessionModeValue?.displayName
            ?? RoleSessionMode.resume.displayName
        var choices: [PigeonMenuChoice] = []
        if desktopOnly {
            choices.append(
                PigeonMenuChoice(
                    title: "当前为桌面端只读会话，发送时自动开启可续接的 CLI 会话",
                    systemImage: "desktopcomputer",
                    isEnabled: false
                ) {}
            )
        } else {
            choices.append(
                PigeonMenuChoice(
                    title: "跟随角色默认（\(roleDefaultLabel)）",
                    isSelected: !hasOverride
                ) {
                    guard !slot.isEmpty else { return }
                    store.setMissionRoleSessionMode(
                        missionID: missionID, slot: slot, sessionMode: nil
                    )
                    composerError = nil
                }
            )
            choices.append(
                PigeonMenuChoice(
                    title: "续接当前已关联会话",
                    isSelected: preferenceMode == RoleSessionMode.resume.rawValue,
                    isEnabled: boundNativeRef != nil,
                    showsSeparatorBefore: true
                ) {
                    guard boundNativeRef != nil, !slot.isEmpty else { return }
                    store.setMissionRoleSessionMode(
                        missionID: missionID, slot: slot, sessionMode: .resume
                    )
                    composerError = nil
                }
            )
            choices.append(
                PigeonMenuChoice(
                    title: "新开干净会话",
                    isSelected: preferenceMode == RoleSessionMode.new.rawValue
                ) {
                    guard !slot.isEmpty else { return }
                    store.setMissionRoleSessionMode(
                        missionID: missionID, slot: slot, sessionMode: .new
                    )
                    composerError = nil
                }
            )
        }
        choices.append(
            PigeonMenuChoice(
                title: "切换 / 关联其他会话…",
                systemImage: "link.badge.plus",
                showsSeparatorBefore: true
            ) {
                composerError = nil
                engineHint = nil
                onDismissKeyboard()
                onPresentBindSession()
            }
        )
        return PigeonCapsuleMenu(
            choices: choices,
            menuAccessibilityLabel: "会话模式 \(title)",
            helpText: desktopOnly
                ? "当前为桌面端只读会话，发送时自动开启可续接的 CLI 会话"
                : (resuming ? "本次派发会续接当前角色已关联的原生会话" : "本次派发会新开一个干净会话")
        ) {
            HStack(spacing: 3) {
                Text(title)
                Image(systemName: "chevron.down")
                    .font(.system(size: 8, weight: .bold))
            }
            .font(.caption.weight(.semibold))
            .padding(.horizontal, 9)
            .padding(.vertical, 5)
            .foregroundStyle(resuming ? Color.blue : Color.primary)
            .background(tint.opacity(0.10), in: Capsule())
            .overlay(Capsule().stroke(tint.opacity(0.25), lineWidth: 1))
        }
        .disabled(isArchived || !store.canWrite)
    }

    private var unboundWorkspaceHint: some View {
        HStack(spacing: 6) {
            Image(systemName: "folder.badge.questionmark")
            Text("当前议题尚未绑定工作区，先绑定才能派发")
                .font(.caption)
                .foregroundStyle(.orange)
                .lineLimit(1)
            Spacer(minLength: 4)
            Button("去绑定") {
                onDismissKeyboard()
                onPresentWorkspaceBinding()
            }
            .buttonStyle(.bordered)
            .controlSize(.small)
            .tint(.orange)
            .disabled(!store.canWrite || store.isMutatingWorkspace)
        }
    }

    private func shortPermissionLabel(_ tier: WorkspacePermissionTier) -> String {
        switch tier {
        case .readonly: return "只读"
        case .workspace: return "读写"
        case .elevatedOnce: return "单次提权"
        }
    }

    private func selectTarget(_ target: ComposerTarget, role: RoleProfile?) {
        if let role, !ComposerRouting.isExecutionEngineReady(role.providerKind) {
            engineHint = ComposerRouting.engineNotReadyCapsuleHint
            return
        }
        selectedTarget = target
        didChooseTarget = true
        engineHint = nil
        composerError = nil
    }

    private func composerNotice(_ text: String, systemImage: String, tint: Color) -> some View {
        Label(text, systemImage: systemImage)
            .font(.caption.weight(.semibold))
            .foregroundStyle(tint)
            .padding(.horizontal, 10)
            .padding(.vertical, 6)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(tint.opacity(0.10), in: RoundedRectangle(cornerRadius: 8))
            .overlay(
                RoundedRectangle(cornerRadius: 8)
                    .stroke(tint.opacity(0.24), lineWidth: 1)
            )
    }

    /// Live guard for the note-only send path, shared with the role runner:
    /// the token must still carry the store's pairing epoch and remain the
    /// tracker's active submission.
    private func isLiveSubmission(_ token: ComposerSubmissionTracker.Token) -> Bool {
        ComposerRoleSubmissionRunner.isLive(
            token: token,
            tracker: submissionTracker,
            currentPairingEpoch: store.pairingEpoch
        )
    }

    private func sendComposer() {
        guard !isArchived else { return }
        composerError = nil
        engineHint = nil
        let submission: ComposerSubmission
        if trimmedDraft.isEmpty {
            guard !pendingImages.isEmpty, case .role = selectedTarget else {
                composerError = ComposerRoutingError.emptyText.message
                return
            }
            submission = ComposerSubmission(target: selectedTarget, text: "")
        } else {
            do {
                submission = try ComposerRouting.resolveSubmission(
                    rawText: draft,
                    selectedTarget: selectedTarget,
                    roles: store.roles
                )
            } catch let error as ComposerRoutingError {
                composerError = error.message
                return
            } catch {
                composerError = error.localizedDescription
                return
            }
        }
        if submission.target != selectedTarget {
            selectedTarget = submission.target
            didChooseTarget = true
        }
        switch submission.target {
        case .noteOnly:
            guard store.canWrite, !composerSubmitting, !store.isPostingMessage else { return }
            // Freeze the note synchronously at tap time. The async path below
            // reads only the intent.
            let intent = ComposerIntent.freezeNote(
                missionID: missionID,
                permission: workspaceDefaultPermission,
                prompt: submission.text,
                images: pendingImages.map(\.attachment),
                draftRevision: revisions.draftRevision,
                imageRevision: revisions.imageRevision
            )
            let token = submissionTracker.begin(
                submissionID: intent.submissionID,
                missionID: missionID,
                pairingEpoch: store.pairingEpoch
            )
            composerSubmitting = true
            Task {
                guard isLiveSubmission(token) else { return }
                let ok = await store.postMessage(
                    missionID: intent.missionID,
                    text: intent.prompt,
                    expectedPairingEpoch: token.pairingEpoch
                )
                // A pairing change or a reset invalidates the token: the old
                // task exits silently and never writes submitting/error or
                // cleans up the new context.
                guard isLiveSubmission(token) else { return }
                guard submissionTracker.settle(token) else { return }
                composerSubmitting = false
                applyComposerCleanup(
                    intent.cleanupDecision(
                        succeeded: ok,
                        currentDraftRevision: revisions.draftRevision,
                        currentImageRevision: revisions.imageRevision
                    )
                )
            }
        case .role(let slot):
            guard let role = enabledRoles.first(where: { candidate in candidate.slot == slot }),
                  ComposerRouting.isExecutionEngineReady(role.providerKind) else {
                composerError = ComposerRouting.engineNotReadyMentionMessage
                return
            }
            guard workspaceBinding != nil else {
                composerError = "当前议题的工作区尚未绑定目录，请先点「去绑定」完成项目工作区绑定"
                return
            }
            guard store.canWrite, !composerSubmitting, !store.isDispatchingTask else { return }
            // Freeze every dispatch-relevant value synchronously, before the
            // first `await`. Switching seat/permission/model/effort/session,
            // or editing the draft/images while an attachment uploads, must
            // never leak into this submission.
            let execution = resolvedExecution(for: role)
            let nativeSessionID: String? = execution.sessionMode == .resume
                && !boundSessionIsDesktopOnly(for: slot)
                ? boundNativeRef(for: slot)
                : nil
            let intent = ComposerIntent.freezeRole(
                missionID: missionID,
                slot: slot,
                providerKind: role.providerKind,
                execution: execution,
                nativeSessionID: nativeSessionID,
                prompt: submission.text,
                images: pendingImages.map(\.attachment),
                draftRevision: revisions.draftRevision,
                imageRevision: revisions.imageRevision
            )
            let token = submissionTracker.begin(
                submissionID: intent.submissionID,
                missionID: missionID,
                pairingEpoch: store.pairingEpoch
            )
            composerSubmitting = true
            Task {
                let outcome = await ComposerRoleSubmissionRunner.run(
                    intent: intent,
                    token: token,
                    tracker: submissionTracker,
                    currentPairingEpoch: { store.pairingEpoch },
                    upload: { image in
                        guard let uploaded = await store.uploadAttachment(
                            missionID: intent.missionID,
                            mediaType: image.mediaType,
                            data: image.data,
                            expectedPairingEpoch: token.pairingEpoch
                        ) else { return nil }
                        return uploaded.id
                    },
                    uploadErrorMessage: {
                        store.lastCommandErrorMessage ?? "图片上传失败"
                    },
                    dispatch: { plan in
                        await store.dispatchTask(
                            missionID: plan.missionID,
                            slot: plan.slot,
                            providerKind: plan.providerKind,
                            permission: plan.permission,
                            prompt: plan.prompt,
                            nativeSessionID: plan.nativeSessionID,
                            model: plan.model,
                            reasoningEffort: plan.reasoningEffort,
                            attachmentIDs: plan.attachmentIDs,
                            expectedPairingEpoch: token.pairingEpoch
                        )
                    }
                )
                // A pairing change or a reset invalidates the token: the old
                // task exits silently and never writes submitting/error or
                // cleans up the new context.
                guard outcome != .stale else { return }
                guard submissionTracker.settle(token) else { return }
                composerSubmitting = false
                switch outcome {
                case .uploadFailed(let message):
                    composerError = message
                case .sent, .dispatchFailed:
                    applyComposerCleanup(
                        intent.cleanupDecision(
                            succeeded: outcome == .sent,
                            currentDraftRevision: revisions.draftRevision,
                            currentImageRevision: revisions.imageRevision
                        )
                    )
                case .unavailable, .stale:
                    break
                }
            }
        }
    }

    /// Applies the pure cleanup decision from a settled submission. Draft and
    /// images are cleared independently and only when their own revision still
    /// matches the tap-time snapshot.
    private func applyComposerCleanup(_ decision: ComposerCleanupDecision) {
        if decision.clearDraft {
            updateDraft("")
        }
        if decision.clearImages {
            clearPendingImages()
        }
    }
}
