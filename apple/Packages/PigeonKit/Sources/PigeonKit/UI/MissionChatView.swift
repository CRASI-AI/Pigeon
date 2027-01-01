import SwiftUI
#if os(iOS)
import UIKit
#endif

private struct MissionSessionHistoryTarget: Identifiable, Equatable {
    let id: String
    let slot: String
    let provider: String
    let nativeRef: String
}

private struct ReportDoneArtifactTarget: Identifiable, Equatable {
    let id: String
}

private struct ImageAttachmentPreviewTarget: Identifiable, Equatable {
    let id: String
}

/// Page assembly for one mission chat: mission resolution, toolbar/alerts/
/// sheets, task/onChange wiring, mission management and forward/apply-bind/
/// sync orchestration. The shared composer `@State` lives here and is passed
/// as bindings to `MissionComposerView`; the header owns the status bar and
/// banners, and the timeline owns the windowed non-lazy message stream.
struct MissionChatView: View {
    @ObservedObject var store: PigeonStore
    let missionID: String
    let isEmbeddedInSidebar: Bool
    @Environment(\.dismiss) private var dismiss
    @Environment(\.scenePhase) private var scenePhase
    @State private var draft = ""
    /// Draft/image revisions bumped synchronously with every mutation so an
    /// in-flight submission can detect edits without waiting for SwiftUI's
    /// next render pass (`.onChange`) to run.
    @State private var revisions = ComposerRevisionState()
    @FocusState private var composerFocused: Bool
    @State private var confirmingKill = false
    @State private var confirmingArchive = false
    @State private var confirmingDelete = false
    @State private var showingRenameMission = false
    @State private var renameMissionTitle = ""
    @State private var showingBindSession = false
    @State private var showingWorkspaceBinding = false
    @State private var telemetryPopoverTarget: MissionSessionTelemetryTarget?
    @State private var historyTarget: MissionSessionHistoryTarget?
    @State private var workspaceFileRequest: WorkspaceFilePreviewRequest?
    @State private var selectedReportDoneArtifact: ReportDoneArtifactTarget?
    @State private var selectedImageAttachment: ImageAttachmentPreviewTarget?
    @State private var sessionFeedback: String?
    @State private var selectedTarget: ComposerTarget = .noteOnly
    @State private var composerSubmitting = false
    @State private var composerError: String?
    @State private var engineHint: String?
    @State private var didChooseTarget = false
    @State private var pendingImages: [PendingChatImage] = []
    @State private var submissionTracker: ComposerSubmissionTracker

    init(store: PigeonStore, missionID: String, isEmbeddedInSidebar: Bool = false) {
        self.store = store
        self.missionID = missionID
        self.isEmbeddedInSidebar = isEmbeddedInSidebar
        _submissionTracker = State(
            initialValue: ComposerSubmissionTracker(
                currentMissionID: missionID,
                currentPairingEpoch: store.pairingEpoch
            )
        )
    }

    private var mission: MissionSnapshot? {
        store.missions.first(where: { candidate in candidate.id == missionID })
    }

    private var missionExists: Bool {
        store.missions.contains(where: { candidate in candidate.id == missionID })
    }

    private var isArchived: Bool {
        mission?.state == "archived"
    }

    private var hasLoadedMessages: Bool {
        store.hasLoadedMessages(for: missionID)
    }

    /// Every session of this mission (including inactive ones, preserving the
    /// legacy per-row behavior for historical messages) indexed once for the
    /// entire timeline. Rows never filter sessions themselves.
    private var missionSessionsByID: [String: SessionSnapshot] {
        Dictionary(
            store.state.sessions
                .filter { session in session.missionID == missionID }
                .map { session in (session.id, session) },
            uniquingKeysWith: { _, latest in latest }
        )
    }

    /// Re-fetch per-session telemetry only when this mission's active session
    /// projection changes. Global high-water and other missions' events are
    /// deliberately excluded.
    private var missionTelemetryRefreshKey: String {
        MissionTelemetryRefreshKey.make(
            missionID: missionID,
            sessions: store.sessions(for: missionID)
        )
    }

    private var workspaceBinding: WorkspaceBinding? {
        guard let key = mission?.workspaceKey else { return nil }
        return store.workspaceBinding(for: key)
    }

    private var enabledRoles: [RoleProfile] {
        store.roles.filter { role in role.enabled }.sorted { lhs, rhs in
            if lhs.sortOrder != rhs.sortOrder { return lhs.sortOrder < rhs.sortOrder }
            return lhs.slot < rhs.slot
        }
    }

    private var composerContextKey: String {
        let bindingKey: String
        if let binding = workspaceBinding {
            bindingKey = "\(binding.workspaceKey)#\(binding.rev)#\(binding.defaultPermission)"
        } else {
            bindingKey = "none"
        }
        let roleKey = store.roles.map { role in
            "\(role.slot)#\(role.enabled)#\(role.providerKind ?? "")#\(role.defaultModel)#\(role.defaultReasoningEffort)#\(role.defaultPermission)#\(role.defaultSessionMode)#\(role.sortOrder)#\(role.displayName)"
        }.joined(separator: "|")
        let sessionKey = store.sessions(for: missionID).map { session in
            "\(session.slot)#\(session.active)#\(session.nativeRef ?? "")"
        }.joined(separator: "|")
        return "\(missionID)|\(bindingKey)|\(roleKey)|\(sessionKey)"
    }

    var body: some View {
        Group {
            if let mission {
                let sessionsByID = missionSessionsByID
                // The projection keeps its legacy scope: only the mission's
                // ACTIVE sessions, in `sessions(for:)` order. The array
                // overload builds the first-wins lookup once (O(M)) and then
                // projects the history in O(N+M), without reusing the
                // all-sessions row index (which would change historical
                // progress/done role pairing for inactive sessions).
                let projectedMessages = MessageStreamProjection.visibleMessages(
                    from: store.messages(for: missionID),
                    sessions: store.sessions(for: missionID)
                )
                VStack(spacing: 0) {
                    MissionHeaderView(
                        store: store,
                        mission: mission,
                        sessionFeedback: sessionFeedback,
                        telemetryPopoverTarget: $telemetryPopoverTarget,
                        onRequestKill: { confirmingKill = true },
                        onRequestBindSession: { showingBindSession = true },
                        onDismissKeyboard: { dismissKeyboard() },
                        onOpenHistory: { sessionID in
                            presentSessionHistory(sessionID: sessionID)
                        },
                        onRetry: {
                            Task { await store.reconnectNow(resetTransport: true) }
                        },
                        onDismissFeedback: { sessionFeedback = nil }
                    )
                    Divider()
                    MissionTimelineView(
                        missionID: missionID,
                        messages: projectedMessages,
                        hasLoadedMessages: hasLoadedMessages,
                        sessionsByID: sessionsByID,
                        roles: store.roles,
                        engineCatalog: store.engineCatalog,
                        isArchivedMission: mission.state == "archived",
                        canWrite: store.canWrite,
                        isComposerFocused: composerFocused,
                        onDismissKeyboard: { dismissKeyboard() },
                        onForward: { role, text in
                            forwardMessage(text, to: role)
                        },
                        onOpenFileLink: { target in
                            dismissKeyboard()
                            workspaceFileRequest = WorkspaceFilePreviewRequest(target: target)
                        },
                        onOpenArtifact: { artifactID in
                            selectedReportDoneArtifact = ReportDoneArtifactTarget(id: artifactID)
                        },
                        onOpenImage: { artifactID in
                            selectedImageAttachment = ImageAttachmentPreviewTarget(id: artifactID)
                        },
                        onOpenCard: { message in
                            cardView(for: message)
                        },
                        attachmentImage: { artifactID in
                            AnyView(
                                PigeonArtifactImage(store: store, artifactID: artifactID)
                            )
                        },
                        onRefresh: {
                            await store.refreshMissionMessages(missionID: missionID)
                        }
                    )
                    .equatable()
                    Divider()
                    MissionComposerView(
                        store: store,
                        missionID: missionID,
                        isArchived: mission.state == "archived",
                        enabledRoles: enabledRoles,
                        workspaceBinding: workspaceBinding,
                        sessions: store.sessions(for: missionID),
                        workspaceSessions: store.workspaceSessions(for: mission.workspaceKey),
                        composerFocused: $composerFocused,
                        draft: $draft,
                        revisions: $revisions,
                        pendingImages: $pendingImages,
                        selectedTarget: $selectedTarget,
                        didChooseTarget: $didChooseTarget,
                        composerSubmitting: $composerSubmitting,
                        composerError: $composerError,
                        engineHint: $engineHint,
                        submissionTracker: submissionTracker,
                        onDismissKeyboard: { dismissKeyboard() },
                        onPresentBindSession: { showingBindSession = true },
                        onPresentWorkspaceBinding: { showingWorkspaceBinding = true }
                    )
                }
                .navigationTitle(mission.title)
                #if os(iOS)
                .navigationBarTitleDisplayMode(.inline)
                .toolbar(.hidden, for: .tabBar)
                #endif
                .toolbar {
                    ToolbarItemGroup(placement: .primaryAction) {
                        Button {
                            dismissKeyboard()
                            showingBindSession = true
                        } label: {
                            Image(systemName: "link.badge.plus")
                        }
                        .disabled(mission.state == "archived" || store.connectionState != .online)
                        .accessibilityLabel("关联或新建会话")
                        .help("关联或新建会话")
                        missionManagementMenu(mission)
                    }
                    #if os(iOS)
                    ToolbarItemGroup(placement: .keyboard) {
                        Spacer()
                        if composerFocused {
                            Button {
                                composerFocused = false
                            } label: {
                                Label("收起键盘", systemImage: "keyboard.chevron.compact.down")
                                    .labelStyle(.titleAndIcon)
                            }
                        }
                    }
                    #endif
                }
                .alert("确认全局急停？", isPresented: $confirmingKill) {
                    Button("取消", role: .cancel) {}
                    Button("确认急停", role: .destructive) {
                        Task { await store.stop(reason: "client kill switch") }
                    }
                } message: {
                    Text("所有议题会立即暂停，尚未拍板的审批将自动作废，恢复后也不会重新打开。离线时不能急停。")
                }
                .alert("确认归档议题？", isPresented: $confirmingArchive) {
                    Button("取消", role: .cancel) {}
                    Button("归档议题") {
                        Task { await store.archiveMission(missionID: missionID) }
                    }
                } message: {
                    Text("归档后，该议题的活动会话与未决审批将停止；历史记录仍可只读查看，之后也可以再删除。")
                }
                .alert("确认删除议题？", isPresented: $confirmingDelete) {
                    Button("取消", role: .cancel) {}
                    Button("删除议题", role: .destructive) {
                        Task { await store.deleteMission(missionID: missionID) }
                    }
                } message: {
                    Text("将永久删除 Pigeon 中的议题记录及独占产物副本，无法恢复。不会触碰代码仓库或原始 AI 会话文件。")
                }
                .alert("重命名议题", isPresented: $showingRenameMission) {
                    TextField("议题名称", text: $renameMissionTitle)
                    Button("取消", role: .cancel) {}
                    Button("保存") {
                        let title = renameMissionTitle.trimmingCharacters(in: .whitespacesAndNewlines)
                        guard !title.isEmpty else { return }
                        Task {
                            await store.renameMission(
                                missionID: missionID, title: title, expectedRev: mission.rev
                            )
                        }
                    }
                    .disabled(renameMissionTitle.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
                } message: {
                    Text("新名称会立即显示在议题顶栏和议题列表中。")
                }
                .sheet(isPresented: $showingBindSession) {
                    BindSessionSheet(
                        store: store,
                        missionID: missionID,
                        onPreparedNewSession: { slot, permission in
                            applyPreparedNewSession(slot: slot, permission: permission)
                        },
                        onBoundSession: { slot in
                            applyBoundSession(slot: slot)
                        }
                    )
                }
                .sheet(isPresented: $showingWorkspaceBinding) {
                    #if os(iOS)
                    NavigationStack {
                        WorkspaceBindingView(
                            store: store, focusWorkspaceKey: mission.workspaceKey,
                            showsDismissButton: true,
                            onClose: { showingWorkspaceBinding = false }
                        )
                    }
                    #else
                    WorkspaceBindingView(
                        store: store, focusWorkspaceKey: mission.workspaceKey,
                        showsDismissButton: true,
                        onClose: { showingWorkspaceBinding = false }
                    )
                    #endif
                }
                .sheet(item: $historyTarget) { target in
                    SessionHistorySheet(
                        store: store,
                        missionID: missionID,
                        slot: target.slot,
                        forwardRoles: HandoffQuickForward.eligibleRoles(store.roles),
                        canForward: store.canWrite && !isArchived,
                        initialProvider: target.provider,
                        initialNativeRef: target.nativeRef,
                        onForward: { role, text in
                            historyTarget = nil
                            forwardMessage(text, to: role)
                        }
                    )
                }
                .sheet(item: $workspaceFileRequest) { request in
                    WorkspaceFilePreviewSheet(
                        store: store,
                        missionID: missionID,
                        target: request.target,
                        forwardRoles: HandoffQuickForward.eligibleRoles(store.roles),
                        canForward: store.canWrite && !isArchived,
                        onForwardCode: { role, codeBody in
                            workspaceFileRequest = nil
                            forwardMessage(codeBody, to: role)
                        }
                    )
                }
                .sheet(item: $selectedReportDoneArtifact) { target in
                    ArtifactPreviewSheet(
                        store: store,
                        artifactID: target.id,
                        metadata: nil,
                        forwardRoles: HandoffQuickForward.eligibleRoles(store.roles),
                        canForward: store.canWrite && !isArchived,
                        onForwardCode: { role, codeBody in
                            forwardMessage(codeBody, to: role)
                        }
                    )
                }
                .sheet(item: $selectedImageAttachment) { target in
                    PigeonImagePreviewSheet(store: store, artifactID: target.id)
                        #if os(iOS)
                        .presentationDetents([.large])
                        #endif
                }
                #if os(iOS)
                .sheet(item: $telemetryPopoverTarget) { target in
                    NavigationStack {
                        ScrollView {
                            MissionSessionContextPopover(
                                store: store, missionID: missionID, sessionID: target.id,
                                onOpenHistory: {
                                    presentSessionHistory(sessionID: target.id)
                                }
                            )
                        }
                        .navigationTitle("当前会话上下文健康度")
                        .navigationBarTitleDisplayMode(.inline)
                        .toolbar {
                            ToolbarItem(placement: .topBarTrailing) {
                                SheetCloseButton(action: { telemetryPopoverTarget = nil })
                            }
                        }
                    }
                    .presentationDetents([.medium, .large])
                    .presentationDragIndicator(.visible)
                }
                #endif
                .task(id: missionTelemetryRefreshKey) {
                    await store.refreshMissionTelemetry(missionID: mission.id)
                }
                .task(id: mission.workspaceKey) {
                    guard store.workspaceBinding(for: mission.workspaceKey) != nil else { return }
                    await store.loadWorkspaceSessions(for: mission.workspaceKey)
                }
                .task {
                    await store.loadEngineCatalog()
                }
            } else {
                if store.state.control == nil {
                    ProgressView("正在加载议题…")
                        .frame(maxWidth: .infinity, maxHeight: .infinity)
                } else {
                    ContentUnavailableView(
                        "议题不存在",
                        systemImage: "bubble.left.and.exclamationmark.bubble.left"
                    )
                }
            }
        }
        .task(id: missionID) {
            await store.ensureMessagesLoaded(missionID: missionID)
        }
        .onChange(of: scenePhase) { _, phase in
            guard phase == .active,
                  store.connectionState == .online || store.connectionState == .connecting else {
                return
            }
            Task { await store.refreshMissionMessages(missionID: missionID) }
        }
        .onChange(of: missionExists) { _, exists in
            if store.state.control != nil && !exists { dismissIfDeleted() }
            if !exists {
                // Page-level preview targets replace the former per-row state;
                // drop them when the rows disappear.
                if selectedReportDoneArtifact != nil {
                    selectedReportDoneArtifact = nil
                }
                if selectedImageAttachment != nil {
                    selectedImageAttachment = nil
                }
            }
        }
        .onChange(of: missionID) { _, newMissionID in
            if selectedReportDoneArtifact != nil {
                selectedReportDoneArtifact = nil
            }
            if selectedImageAttachment != nil {
                selectedImageAttachment = nil
            }
            submissionTracker.updateCurrentMission(newMissionID)
            synchronizeComposerContext(reset: true)
        }
        .onChange(of: store.pairingEpoch) { _, _ in
            synchronizePairingEpoch()
        }
        .onChange(of: composerContextKey) { _, _ in
            synchronizeComposerContext()
        }
        .onChange(of: showingBindSession) { _, presented in
            if presented { dismissKeyboard() }
        }
        .onChange(of: showingWorkspaceBinding) { _, presented in
            if presented { dismissKeyboard() }
        }
        .onChange(of: telemetryPopoverTarget) { _, target in
            if target != nil { dismissKeyboard() }
        }
        .onChange(of: historyTarget) { _, target in
            if target != nil { dismissKeyboard() }
        }
        .onChange(of: workspaceFileRequest) { _, target in
            if target != nil { dismissKeyboard() }
        }
        .onAppear {
            submissionTracker.updateCurrentMission(missionID)
            synchronizePairingEpoch()
            if store.state.control != nil && !missionExists { dismissIfDeleted() }
            synchronizeComposerContext()
        }
    }

    private func dismissIfDeleted() {
        guard !isEmbeddedInSidebar else { return }
        #if os(iOS)
        dismiss()
        #endif
    }

    /// Lower the composer as first responder before any sheet or menu opens,
    /// so the iOS keyboard cannot linger above the presented UI.
    private func dismissKeyboard() {
        composerFocused = false
        #if os(iOS)
        UIApplication.shared.sendAction(
            #selector(UIResponder.resignFirstResponder), to: nil, from: nil, for: nil
        )
        #endif
    }

    /// Close the health popover/sheet first, then present the read-only history
    /// sheet. The short delay gives SwiftUI a clean transition on iOS, where
    /// two sheets cannot dismiss and present in the same run loop turn.
    private func presentSessionHistory(sessionID: String) {
        dismissKeyboard()
        guard let session = store.state.sessions.first(where: { candidate in
            candidate.id == sessionID
        }) else { return }
        let telemetry = store.missionTelemetry(missionID: missionID, slot: session.slot)
        let roleProvider = store.roles.first(where: { role in
            role.slot == session.slot
        })?.providerKind ?? ""
        let provider = roleProvider.isEmpty ? (telemetry?.provider ?? "") : roleProvider
        let nativeRef = (session.nativeRef ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        let target = MissionSessionHistoryTarget(
            id: "\(missionID)|\(sessionID)|\(nativeRef)",
            slot: session.slot,
            provider: provider,
            nativeRef: nativeRef
        )
        telemetryPopoverTarget = nil
        Task { @MainActor in
            try? await Task.sleep(nanoseconds: 180_000_000)
            historyTarget = target
        }
    }

    @ViewBuilder
    private func missionManagementMenu(_ mission: MissionSnapshot) -> some View {
        Menu {
            Button {
                dismissKeyboard()
                showingBindSession = true
            } label: {
                Label("关联或新建会话", systemImage: "link.badge.plus")
            }
            .disabled(mission.state == "archived" || store.connectionState != .online)

            Button {
                dismissKeyboard()
                Task { await store.refreshMissionTelemetry(missionID: mission.id) }
            } label: {
                Label("刷新会话健康度", systemImage: "arrow.clockwise")
            }

            Button {
                dismissKeyboard()
                Task { @MainActor in
                    await syncExternalSessions()
                }
            } label: {
                Label("同步各角色最新进展", systemImage: "arrow.triangle.2.circlepath")
            }
            .disabled(
                mission.state == "archived" || !store.canWrite ||
                store.isSyncingExternalSessions
            )

            Button {
                dismissKeyboard()
                renameMissionTitle = mission.title
                showingRenameMission = true
            } label: {
                Label("重命名议题…", systemImage: "pencil")
            }
            .disabled(mission.state == "archived" || !store.canWrite || store.isMutatingMission)

            Divider()

            Button {
                dismissKeyboard()
                confirmingArchive = true
            } label: {
                Label("归档议题", systemImage: "archivebox")
            }
            .disabled(mission.state == "archived" || !store.canWrite || store.isMutatingMission)

            Button(role: .destructive) {
                dismissKeyboard()
                confirmingDelete = true
            } label: {
                Label("删除议题", systemImage: "trash")
            }
            .disabled(!store.canWrite || store.isMutatingMission)
        } label: {
            Image(systemName: "ellipsis.circle")
        }
        .accessibilityLabel("议题管理")
        .help("议题管理")
    }

    /// Store-backed card content for gate and artifact rows, injected into the
    /// timeline/row so the row itself never observes the store.
    private func cardView(for message: MessageView) -> AnyView {
        if message.kind == PigeonMessageKind.gateCard {
            if store.gate(for: message)?.kind == "handoff" {
                return AnyView(HandoffDispatchGateCardView(store: store, message: message))
            }
            if store.gate(for: message)?.kind == "risk" {
                return AnyView(ElevatedRiskGateCardView(store: store, message: message))
            }
            return AnyView(GateCardView(store: store, message: message))
        }
        if message.kind == PigeonMessageKind.reportArtifact {
            return AnyView(
                ArtifactCardView(
                    store: store,
                    message: message,
                    forwardRoles: HandoffQuickForward.eligibleRoles(store.roles),
                    canForward: store.canWrite && !isArchived,
                    onForwardCode: { role, codeBody in
                        forwardMessage(codeBody, to: role)
                    }
                )
            )
        }
        return AnyView(EmptyView())
    }

    /// Pure effort-option lookup for one role/model, kept as a test seam used
    /// by `WorkspaceDispatchTests`. The composer delegates to the same helper.
    func effortOptions(for role: RoleProfile, modelID: String?) -> [String] {
        MissionComposerOptions.effortOptions(
            for: role,
            modelID: modelID,
            catalog: store.engineCatalog
        )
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

    /// Fill the shared composer from one AI reply without touching the
    /// human's current session-mode or permission selection. Sending still
    /// requires the normal explicit tap so a forward can never auto-dispatch.
    private func forwardMessage(_ text: String, to role: RoleProfile) {
        let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty,
              ComposerRouting.isExecutionEngineReady(role.providerKind) else { return }
        selectTarget(.role(slot: role.slot), role: role)
        // Forwarding the same text into another seat is a new intent: always
        // bump the draft revision so an older in-flight submission on the
        // previous seat cannot clear what was just forwarded.
        ComposerDraftMutation.replaceDraft(trimmed, draft: &draft, revisions: &revisions)
    }

    /// Called after the bind sheet successfully detaches a role. The composer
    /// moves to that role, adopts the chosen permission tier, and explicitly
    /// asks for a fresh session; no dispatch happens until the user sends.
    private func applyPreparedNewSession(slot: String, permission: WorkspacePermissionTier) {
        store.setMissionRoleSessionMode(missionID: missionID, slot: slot, sessionMode: .new)
        store.setMissionRolePermission(
            missionID: missionID, slot: slot, permission: permission
        )
        if let role = enabledRoles.first(where: { candidate in candidate.slot == slot }),
           ComposerRouting.isExecutionEngineReady(role.providerKind) {
            selectedTarget = .role(slot: slot)
            didChooseTarget = true
        }
        engineHint = nil
        composerError = nil
        sessionFeedback = "已准备好新会话（发送首条消息即启动）"
    }

    /// Called after a discovered session mounts successfully. The composer
    /// follows the fresh mount and the top health capsule is refreshed.
    @MainActor
    private func syncExternalSessions() async {
        sessionFeedback = nil
        guard let synced = await store.syncExternalSessions(missionID: missionID) else {
            if let error = store.lastCommandErrorMessage, !error.isEmpty {
                sessionFeedback = "同步失败：\(error)"
            } else {
                sessionFeedback = "当前无法同步最新进展"
            }
            return
        }
        if synced > 0 {
            sessionFeedback = "已同步 \(synced) 条各角色最新进展"
        } else {
            sessionFeedback = "各角色已是最新进展"
        }
    }

    private func applyBoundSession(slot: String) {
        store.setMissionRoleSessionMode(missionID: missionID, slot: slot, sessionMode: .resume)
        if let role = enabledRoles.first(where: { candidate in candidate.slot == slot }),
           ComposerRouting.isExecutionEngineReady(role.providerKind) {
            selectedTarget = .role(slot: slot)
            didChooseTarget = true
        }
        engineHint = nil
        composerError = nil
        sessionFeedback = "已关联到此会话"
        Task { await store.refreshMissionTelemetry(missionID: missionID) }
    }

    /// Keeps the tracker's pairing identity aligned with the store, called on
    /// appear and from `.onChange(of: store.pairingEpoch)`. When the pairing
    /// actually moves (unpair, revocation or re-pairing), any submission from
    /// the old pairing is invalidated so its late completion can never settle,
    /// report an upload error or clean up this composer, and `composerSubmitting`
    /// is released so the new pairing is usable while the old task is still
    /// suspended. Draft, images and target are kept so a re-pair that leaves
    /// this page mounted does not discard user content; the target is
    /// re-validated against the new pairing's roles below.
    private func synchronizePairingEpoch() {
        guard submissionTracker.currentPairingEpoch != store.pairingEpoch else { return }
        submissionTracker.updateCurrentPairingEpoch(store.pairingEpoch)
        if composerSubmitting { composerSubmitting = false }
        if composerError != nil { composerError = nil }
        if engineHint != nil { engineHint = nil }
        synchronizeComposerContext()
    }

    private func synchronizeComposerContext(reset: Bool = false) {
        if reset {
            ComposerDraftMutation.resetContext(
                draft: &draft,
                pendingImages: &pendingImages,
                revisions: &revisions,
                tracker: submissionTracker
            )
            if composerError != nil { composerError = nil }
            if engineHint != nil { engineHint = nil }
            if composerSubmitting { composerSubmitting = false }
            if didChooseTarget { didChooseTarget = false }
            if sessionFeedback != nil { sessionFeedback = nil }
        }
        let binding = workspaceBinding
        let fallback = ComposerRouting.defaultTarget(
            for: missionID,
            sessions: store.sessions(for: missionID),
            roles: store.roles,
            workspaceBinding: binding
        )
        if !didChooseTarget {
            if selectedTarget != fallback {
                selectedTarget = fallback
            }
            return
        }
        guard case .role(let slot) = selectedTarget else { return }
        guard let role = enabledRoles.first(where: { candidate in candidate.slot == slot }),
              ComposerRouting.isExecutionEngineReady(role.providerKind) else {
            if selectedTarget != fallback {
                selectedTarget = fallback
            }
            return
        }
    }
}
