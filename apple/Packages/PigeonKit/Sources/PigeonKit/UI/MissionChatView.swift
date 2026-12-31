import SwiftUI
#if os(iOS)
import PhotosUI
import UIKit
#elseif os(macOS)
import AppKit
import UniformTypeIdentifiers
#endif

private struct MissionSessionTelemetryTarget: Identifiable, Equatable {
    let id: String
}

private struct MissionSessionHistoryTarget: Identifiable, Equatable {
    let id: String
    let slot: String
    let provider: String
    let nativeRef: String
}

private struct ReportDoneArtifactTarget: Identifiable, Equatable {
    let id: String
}

private struct PendingChatImage: Identifiable {
    let id = UUID()
    let data: Data
    let mediaType: String
    let image: PigeonPlatformImage
}

private extension PendingChatImage {
    /// Pure send-time payload: drops the platform image used for rendering.
    var attachment: ComposerImageAttachment {
        ComposerImageAttachment(id: id, data: data, mediaType: mediaType)
    }
}

private struct ImageAttachmentPreviewTarget: Identifiable, Equatable {
    let id: String
}

/// Single observed snapshot of everything that can move the chat stream's
/// bottom edge. Collapsing the former separate `messages.count` and
/// `messages.last?.id` observations into one equatable value makes SwiftUI
/// deliver at most one change per layout frame.
struct MissionChatScrollTrigger: Equatable, Sendable {
    let missionID: String
    let hasLoadedMessages: Bool
    let messageCount: Int
    let lastMessageID: String?
}

struct MissionChatScrollPlan: Equatable, Sendable {
    let targetID: String
    let calibratesBottom: Bool
}

enum MissionChatScrollPlanner {
    static func plan(
        from previous: MissionChatScrollTrigger?,
        to current: MissionChatScrollTrigger
    ) -> MissionChatScrollPlan? {
        guard current.hasLoadedMessages,
              current.messageCount > 0,
              let targetID = current.lastMessageID else {
            return nil
        }
        guard let previous else {
            return MissionChatScrollPlan(targetID: targetID, calibratesBottom: true)
        }
        if previous.missionID != current.missionID {
            return MissionChatScrollPlan(targetID: targetID, calibratesBottom: true)
        }
        if !previous.hasLoadedMessages && current.hasLoadedMessages {
            return MissionChatScrollPlan(targetID: targetID, calibratesBottom: true)
        }
        if previous.lastMessageID != current.lastMessageID
            || previous.messageCount != current.messageCount {
            return MissionChatScrollPlan(targetID: targetID, calibratesBottom: false)
        }
        return nil
    }
}

struct MissionChatScrollTracker: Equatable, Sendable {
    private(set) var lastTrigger: MissionChatScrollTrigger?

    init(lastTrigger: MissionChatScrollTrigger? = nil) {
        self.lastTrigger = lastTrigger
    }

    mutating func consume(
        _ trigger: MissionChatScrollTrigger
    ) -> MissionChatScrollPlan? {
        let previous = lastTrigger
        guard previous != trigger else { return nil }
        lastTrigger = trigger
        return MissionChatScrollPlanner.plan(from: previous, to: trigger)
    }
}

/// Pure value window over the already-filtered chat stream. The newest
/// messages stay visible while older ones are revealed in fixed steps.
struct MissionChatWindowSlice: Equatable, Sendable {
    static let defaultLimit = 25
    static let step = 25

    let displayed: [MessageView]
    let hiddenCount: Int
    let nextExpandCount: Int

    init(messages: [MessageView], limit: Int) {
        let clampedLimit = max(0, limit)
        let displayed = clampedLimit > 0 ? Array(messages.suffix(clampedLimit)) : []
        self.displayed = displayed
        let hidden = max(0, messages.count - displayed.count)
        self.hiddenCount = hidden
        self.nextExpandCount = min(Self.step, hidden)
    }
}

private final class MissionChatScrollTargetBox {
    var targetID: String?
}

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
    @State private var sessionFeedback: String?
    @State private var selectedTarget: ComposerTarget = .noteOnly
    @State private var composerSubmitting = false
    @State private var composerError: String?
    @State private var engineHint: String?
    @State private var didChooseTarget = false
    @State private var pendingImages: [PendingChatImage] = []
    @State private var scrollTask: Task<Void, Never>?
    @State private var scrollTracker = MissionChatScrollTracker()
    @State private var scrollTargetBox = MissionChatScrollTargetBox()
    @State private var visibleMessageLimit = MissionChatWindowSlice.defaultLimit
    #if os(iOS)
    @State private var selectedPhotoItems: [PhotosPickerItem] = []
    @State private var showingPhotoPicker = false
    #elseif os(macOS)
    @State private var showingImageFileImporter = false
    #endif

    init(store: PigeonStore, missionID: String, isEmbeddedInSidebar: Bool = false) {
        self.store = store
        self.missionID = missionID
        self.isEmbeddedInSidebar = isEmbeddedInSidebar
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

    private var messages: [MessageView] {
        MessageStreamProjection.visibleMessages(
            from: store.messages(for: missionID),
            sessions: store.sessions(for: missionID)
        )
    }

    private var hasLoadedMessages: Bool {
        store.hasLoadedMessages(for: missionID)
    }

    /// Re-fetch per-session telemetry whenever the active session set changes
    /// (dispatch start, native_ref arrival, completion) and when entering the
    /// chat. The high-water mark moves on every event, which covers
    /// session.updated transitions before the session projection changes.
    private var missionTelemetryRefreshKey: String {
        let sessions = store.sessions(for: missionID).map { session in
            "\(session.id)#\(session.slot)#\(session.state)#\(session.rev)"
        }.joined(separator: "|")
        // Session native_ref arrival and task completion are delivered as
        // events; the high-water mark moves on every one of them, so it is
        // the authoritative trigger even when the session projection itself
        // has not changed yet.
        return missionID + "|" + sessions + "|" + String(store.state.highWater)
    }

    var body: some View {
        Group {
            if let mission {
                VStack(spacing: 0) {
                    statusBar(mission)
                    if let sessionFeedback {
                        sessionFeedbackBanner(sessionFeedback)
                    }
                    if mission.state == "archived" {
                        archivedBanner
                    }
                    if let offline = store.offlineSummary {
                        OfflineBanner(
                            text: offline,
                            isReconnecting: store.connectionState == .connecting,
                            onRetry: {
                                Task { await store.reconnectNow(resetTransport: true) }
                            }
                        )
                    }
                    StoppedBanner(store: store)
                    Divider()
                    messageArea
                    Divider()
                    composer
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
        }
        .onChange(of: missionID) { _, _ in
            visibleMessageLimit = MissionChatWindowSlice.defaultLimit
            synchronizeComposerContext(reset: true)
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

    private var archivedBanner: some View {
        HStack(spacing: 8) {
            Image(systemName: "archivebox")
            Text("已归档 · 历史记录仅供只读查看")
                .font(.callout.weight(.semibold))
            Spacer(minLength: 0)
        }
        .foregroundStyle(.secondary)
        .padding(.horizontal, 12)
        .padding(.vertical, 8)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Color.secondary.opacity(0.08))
        .accessibilityElement(children: .combine)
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

    // MARK: Thin persistent status bar

    private func statusBar(_ mission: MissionSnapshot) -> some View {
        let sessions = store.sessions(for: mission.id)
        return HStack(spacing: 8) {
            ConnectionLight(state: store.connectionState)
                .help(store.connectionLabel)
                .accessibilityLabel(store.connectionLabel)
            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 6) {
                    if sessions.isEmpty {
                        Button {
                            dismissKeyboard()
                            showingBindSession = true
                        } label: {
                            Text("+ 关联会话")
                                .font(.caption.weight(.semibold))
                                .lineLimit(1)
                                .fixedSize(horizontal: true, vertical: false)
                                .padding(.horizontal, 9)
                                .padding(.vertical, 4)
                                .foregroundStyle(
                                    store.connectionState == .online && !isArchived
                                        ? Color.blue : Color.secondary
                                )
                                .background(Color.blue.opacity(0.10), in: Capsule())
                        }
                        .buttonStyle(.plain)
                        .disabled(store.connectionState != .online || isArchived)
                        .accessibilityLabel("关联或新建会话")
                        .help("关联或新建会话")
                    } else {
                        ForEach(sessions) { session in
                            sessionTelemetryCapsule(session, missionID: mission.id)
                        }
                    }
                }
                .padding(.vertical, 1)
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            .layoutPriority(1)
            Button {
                confirmingKill = true
            } label: {
                Label("急停", systemImage: "hand.raised.fill")
                    .font(.caption.weight(.bold))
                    .lineLimit(1)
                    .fixedSize(horizontal: true, vertical: false)
            }
            .buttonStyle(.borderedProminent)
            .tint(.red)
            .controlSize(.small)
            .disabled(store.connectionState != .online || store.isStopped || store.isStopping)
            .accessibilityLabel("全局急停")
            .help("全局急停（需二次确认）")
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 6)
        .background(Color.secondary.opacity(0.04))
    }

    private func sessionFeedbackBanner(_ text: String) -> some View {
        HStack(spacing: 8) {
            Image(systemName: "checkmark.circle.fill")
            Text(text)
                .font(.callout.weight(.semibold))
                .fixedSize(horizontal: false, vertical: true)
            Spacer(minLength: 0)
            Button {
                sessionFeedback = nil
            } label: {
                Image(systemName: "xmark")
                    .font(.caption.weight(.bold))
            }
            .buttonStyle(.plain)
            .accessibilityLabel("关闭提示")
        }
        .foregroundStyle(.green)
        .padding(.horizontal, 12)
        .padding(.vertical, 8)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Color.green.opacity(0.12))
        .overlay(alignment: .bottom) { Divider() }
        .accessibilityElement(children: .combine)
    }

    @ViewBuilder
    private func sessionTelemetryCapsule(_ session: SessionSnapshot, missionID: String) -> some View {
        let tone = HumanPresentation.roleTone(slot: session.slot, roles: store.roles)
        let roleName = HumanPresentation.roleDisplayName(slot: session.slot, roles: store.roles)
        let telemetry = store.missionTelemetry(missionID: missionID, slot: session.slot)
        Button {
            dismissKeyboard()
            telemetryPopoverTarget = MissionSessionTelemetryTarget(id: session.id)
        } label: {
            HStack(spacing: 4) {
                Circle().fill(sessionColor(session)).frame(width: 6, height: 6)
                Text(roleName)
                    .font(.caption.weight(.semibold))
                Text(sessionStateLabel(session.state))
                    .font(.caption2)
                    .foregroundStyle(.secondary)
                if let telemetry, telemetry.isUsable {
                    Circle()
                        .fill(telemetryHealthColor(telemetry.healthTier))
                        .frame(width: 5, height: 5)
                    Text(missionSessionCapsuleText(telemetry))
                        .font(.caption2.monospacedDigit())
                        .foregroundStyle(telemetryHealthColor(telemetry.healthTier))
                        .lineLimit(1)
                        .fixedSize(horizontal: true, vertical: false)
                }
            }
            .padding(.horizontal, 7)
            .padding(.vertical, 3)
            .background(tone.color.opacity(0.10), in: Capsule())
            .contentShape(Capsule())
        }
        .buttonStyle(.plain)
        .fixedSize(horizontal: true, vertical: false)
        #if os(macOS)
        .popover(
            isPresented: telemetryPopoverBinding(for: session.id),
            attachmentAnchor: .rect(.bounds),
            arrowEdge: .bottom
        ) {
            MissionSessionContextPopover(
                store: store, missionID: missionID, sessionID: session.id,
                onOpenHistory: {
                    presentSessionHistory(sessionID: session.id)
                }
            )
        }
        #endif
        .accessibilityLabel("\(roleName) 当前会话上下文健康度")
        .help("点击查看 \(roleName) 当前会话上下文健康度")
    }

    private func telemetryPopoverBinding(for sessionID: String) -> Binding<Bool> {
        Binding(
            get: { telemetryPopoverTarget?.id == sessionID },
            set: { isPresented in
                if !isPresented, telemetryPopoverTarget?.id == sessionID {
                    telemetryPopoverTarget = nil
                }
            }
        )
    }

    /// Capsule text for one active mission session. Keeps the context
    /// occupancy (percent when a window is known, otherwise compact tokens)
    /// and always names the explicit compaction count, including 压0.
    private func missionSessionCapsuleText(_ telemetry: SessionTelemetry) -> String {
        guard telemetry.isUsable else { return "" }
        var parts: [String] = []
        if let percent = telemetry.contextUsedPercent {
            parts.append(HumanPresentation.contextPercentText(percent))
        } else if telemetry.contextUsedTokens > 0 {
            parts.append(HumanPresentation.compactTokenCount(telemetry.contextUsedTokens))
        }
        parts.append("压\(telemetry.compactionCount)")
        return parts.joined(separator: " · ")
    }

    private func sessionColor(_ session: SessionSnapshot) -> Color {
        switch session.state {
        case "active": return .green
        case "waiting_human": return .orange
        case "idle": return .blue
        default: return .gray
        }
    }

    private func sessionStateLabel(_ state: String) -> String {
        switch state {
        case "active": return "在线"
        case "waiting_human": return "待拍板"
        case "idle": return "空闲"
        default: return state
        }
    }

    private func telemetryHealthColor(_ tier: String) -> Color {
        switch tier {
        case TelemetryHealthTier.healthy.rawValue: return .green
        case TelemetryHealthTier.attention.rawValue: return .orange
        case TelemetryHealthTier.recommended.rawValue: return .red
        default: return .secondary
        }
    }

    // MARK: Chat stream

    private static let bottomAnchorID = "mission-chat-bottom-anchor"

    private var messageArea: some View {
        GeometryReader { geometry in
            let containerWidth = max(geometry.size.width - 24, 0)
            let visibleMessages = messages
            let slice = MissionChatWindowSlice(
                messages: visibleMessages,
                limit: visibleMessageLimit
            )
            let trigger = MissionChatScrollTrigger(
                missionID: missionID,
                hasLoadedMessages: hasLoadedMessages,
                messageCount: visibleMessages.count,
                lastMessageID: visibleMessages.last?.id
            )
            ScrollViewReader { proxy in
                ScrollView {
                    VStack(alignment: .leading, spacing: 14) {
                        if slice.hiddenCount > 0 {
                            Button {
                                cancelScrollTask()
                                visibleMessageLimit += MissionChatWindowSlice.step
                            } label: {
                                Text(
                                    "显示更早的 \(slice.nextExpandCount) 条消息（还有 \(slice.hiddenCount) 条）"
                                )
                                .font(.caption.weight(.semibold))
                                .padding(.horizontal, 10)
                                .padding(.vertical, 5)
                                .background(Color.secondary.opacity(0.10), in: Capsule())
                            }
                            .buttonStyle(.plain)
                            .frame(maxWidth: .infinity, alignment: .center)
                        }
                        if visibleMessages.isEmpty {
                            if hasLoadedMessages {
                                Text("还没有消息。可以在下方发送第一条，或等待团队回复。")
                                    .font(.callout)
                                    .foregroundStyle(.secondary)
                                    .padding(.vertical, 20)
                            } else {
                                ProgressView("正在加载消息…")
                                    .font(.callout)
                                    .foregroundStyle(.secondary)
                                    .padding(.vertical, 20)
                            }
                        }
                        ForEach(slice.displayed) { message in
                            MessageRow(
                                store: store,
                                message: message,
                                containerWidth: containerWidth,
                                onForward: { role, text in
                                    forwardMessage(text, to: role)
                                },
                                onOpenFileLink: { target in
                                    dismissKeyboard()
                                    workspaceFileRequest = WorkspaceFilePreviewRequest(
                                        target: target
                                    )
                                }
                            )
                            .id(message.id)
                        }
                        Color.clear
                            .frame(height: 1)
                            .id(Self.bottomAnchorID)
                    }
                    .padding(12)
                    .frame(maxWidth: .infinity, alignment: .leading)
                }
                .refreshable {
                    await store.refreshMissionMessages(missionID: missionID)
                }
                #if os(iOS)
                .scrollDismissesKeyboard(.interactively)
                .simultaneousGesture(
                    TapGesture().onEnded {
                        if composerFocused {
                            composerFocused = false
                        }
                    }
                )
                #endif
                .onChange(of: trigger) { _, newTrigger in
                    handleScrollTrigger(newTrigger, proxy: proxy)
                }
                .onAppear {
                    handleScrollTrigger(trigger, proxy: proxy)
                }
                .onDisappear {
                    cancelScrollTask()
                    scrollTracker = MissionChatScrollTracker()
                    scrollTargetBox.targetID = nil
                }
            }
        }
    }

    private func handleScrollTrigger(
        _ trigger: MissionChatScrollTrigger,
        proxy: ScrollViewProxy
    ) {
        var tracker = scrollTracker
        let plan = tracker.consume(trigger)
        scrollTracker = tracker
        guard let plan else {
            cancelScrollTask()
            return
        }
        scheduleScroll(plan, proxy: proxy)
    }

    private func scheduleScroll(
        _ plan: MissionChatScrollPlan,
        proxy: ScrollViewProxy
    ) {
        scrollTask?.cancel()
        scrollTargetBox.targetID = plan.targetID
        let planTargetID = plan.targetID
        scrollTask = Task { @MainActor in
            await Task.yield()
            guard !Task.isCancelled,
                  scrollTargetBox.targetID == planTargetID else { return }
            proxy.scrollTo(Self.bottomAnchorID, anchor: .bottom)
            // Initial loads, mission switches, and appended messages all get
            // one delayed, non-animated calibration after long Markdown and
            // images settle. The sentinel keeps huge messages out of the
            // anchor target path.
            try? await Task.sleep(nanoseconds: 120_000_000)
            guard !Task.isCancelled,
                  scrollTargetBox.targetID == planTargetID else { return }
            proxy.scrollTo(Self.bottomAnchorID, anchor: .bottom)
        }
    }

    private func cancelScrollTask() {
        scrollTask?.cancel()
        scrollTask = nil
    }

    // MARK: Unified composer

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
        store.engineCatalogEntry(for: role.providerKind)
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

    func effortOptions(for role: RoleProfile, modelID: String?) -> [String] {
        guard let entry = catalogEntry(for: role), entry.supportsEffort else { return [] }
        if let modelID,
           let model = entry.models.first(where: { option in option.id == modelID }) {
            if let efforts = model.efforts {
                return efforts
            }
            // The Go catalog struct carries an explicit empty slice for an
            // independent agy model, while its omitempty JSON tag drops that
            // key on the wire. Treat that nil as no reasoning choices too.
            if entry.provider.lowercased() == "agy", model.defaultEffort == nil {
                return []
            }
        }
        return entry.defaultEfforts ?? []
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
        guard newValue != draft else { return }
        draft = newValue
        revisions.noteDraftChanged()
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
        guard let raw = store.sessions(for: missionID).first(where: { session in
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
        guard let nativeRef = boundNativeRef(for: slot), let workspaceKey = mission?.workspaceKey else {
            return false
        }
        return store.workspaceSessions(for: workspaceKey).contains { ref in
            ref.sessionID == nativeRef && !ref.resumable
        }
    }

    private var selectedSessionMode: RoleSessionMode {
        guard let role = selectedRole else { return .resume }
        return resolvedExecution(for: role).sessionMode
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
                    .focused($composerFocused)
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
        #if os(iOS)
        showingPhotoPicker = true
        #elseif os(macOS)
        showingImageFileImporter = true
        #endif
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
        pendingImages = []
        revisions.noteImagesChanged()
        #if os(iOS)
        selectedPhotoItems = []
        showingPhotoPicker = false
        #elseif os(macOS)
        showingImageFileImporter = false
        #endif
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
        let batch = Array(items.prefix(remainingImageSlots))
        selectedPhotoItems = []
        Task { @MainActor in
            for item in batch {
                do {
                    if let data = try await item.loadTransferable(type: Data.self) {
                        appendPendingImage(data)
                    } else {
                        composerError = "无法读取所选图片"
                    }
                } catch {
                    composerError = "无法读取所选图片"
                }
            }
        }
    }
    #elseif os(macOS)
    private func loadImportedImageFiles(_ result: Result<[URL], Error>) {
        switch result {
        case .success(let urls):
            for url in urls.prefix(remainingImageSlots) {
                let scoped = url.startAccessingSecurityScopedResource()
                defer {
                    if scoped { url.stopAccessingSecurityScopedResource() }
                }
                do {
                    appendPendingImage(try Data(contentsOf: url))
                } catch {
                    composerError = "无法读取所选图片"
                }
            }
        case .failure(let error):
            composerError = "无法读取所选图片：\(error.localizedDescription)"
        }
    }

    private func handleDroppedImageProviders(_ providers: [NSItemProvider]) -> Bool {
        let batch = Array(providers.prefix(remainingImageSlots))
        guard !batch.isEmpty else { return false }
        for provider in batch {
            if provider.hasItemConformingToTypeIdentifier(UTType.image.identifier) {
                _ = provider.loadDataRepresentation(
                    forTypeIdentifier: UTType.image.identifier
                ) { data, _ in
                    guard let data else { return }
                    Task { @MainActor in appendPendingImage(data) }
                }
            } else if provider.hasItemConformingToTypeIdentifier(UTType.fileURL.identifier) {
                _ = provider.loadDataRepresentation(
                    forTypeIdentifier: UTType.fileURL.identifier
                ) { data, _ in
                    guard let data,
                          let url = URL(dataRepresentation: data, relativeTo: nil),
                          let imageData = try? Data(contentsOf: url) else { return }
                    Task { @MainActor in appendPendingImage(imageData) }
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
        if let role {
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
                dismissKeyboard()
                showingBindSession = true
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
                dismissKeyboard()
                showingWorkspaceBinding = true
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

    /// Fill the shared composer from one AI reply without touching the
    /// human's current session-mode or permission selection. Sending still
    /// requires the normal explicit tap so a forward can never auto-dispatch.
    private func forwardMessage(_ text: String, to role: RoleProfile) {
        let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty,
              ComposerRouting.isExecutionEngineReady(role.providerKind) else { return }
        selectTarget(.role(slot: role.slot), role: role)
        updateDraft(trimmed)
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

    private func synchronizeComposerContext(reset: Bool = false) {
        if reset {
            updateDraft("")
            clearPendingImages()
            composerError = nil
            engineHint = nil
            composerSubmitting = false
            didChooseTarget = false
            sessionFeedback = nil
        }
        let binding = workspaceBinding
        let fallback = ComposerRouting.defaultTarget(
            for: missionID,
            sessions: store.sessions(for: missionID),
            roles: store.roles,
            workspaceBinding: binding
        )
        if !didChooseTarget {
            selectedTarget = fallback
            return
        }
        guard case .role(let slot) = selectedTarget else { return }
        guard let role = enabledRoles.first(where: { candidate in candidate.slot == slot }),
              ComposerRouting.isExecutionEngineReady(role.providerKind) else {
            selectedTarget = fallback
            return
        }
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
            composerSubmitting = true
            Task {
                let ok = await store.postMessage(
                    missionID: intent.missionID,
                    text: intent.prompt
                )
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
            composerSubmitting = true
            Task {
                var attachmentIDs: [String] = []
                for image in intent.images {
                    guard let uploaded = await store.uploadAttachment(
                        missionID: intent.missionID,
                        mediaType: image.mediaType,
                        data: image.data
                    ) else {
                        composerSubmitting = false
                        composerError = store.lastCommandErrorMessage ?? "图片上传失败"
                        return
                    }
                    attachmentIDs.append(uploaded.id)
                }
                guard let plan = intent.dispatchPlan(attachmentIDs: attachmentIDs) else {
                    composerSubmitting = false
                    return
                }
                let ok = await store.dispatchTask(
                    missionID: plan.missionID,
                    slot: plan.slot,
                    providerKind: plan.providerKind,
                    permission: plan.permission,
                    prompt: plan.prompt,
                    nativeSessionID: plan.nativeSessionID,
                    model: plan.model,
                    reasoningEffort: plan.reasoningEffort,
                    attachmentIDs: plan.attachmentIDs
                )
                composerSubmitting = false
                applyComposerCleanup(
                    intent.cleanupDecision(
                        succeeded: ok,
                        currentDraftRevision: revisions.draftRevision,
                        currentImageRevision: revisions.imageRevision
                    )
                )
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

enum HandoffQuickForward {
    /// Enabled seats whose engine has a registered downlink executor, in the
    /// same display order used by the composer capsules.
    static func eligibleRoles(_ roles: [RoleProfile]) -> [RoleProfile] {
        roles.filter { role in
            role.enabled && ComposerRouting.isExecutionEngineReady(role.providerKind)
        }.sorted { lhs, rhs in
            if lhs.sortOrder != rhs.sortOrder { return lhs.sortOrder < rhs.sortOrder }
            if lhs.slot != rhs.slot { return lhs.slot < rhs.slot }
            return lhs.displayName < rhs.displayName
        }
    }

    /// The reply body that should become the next dispatch prompt. Progress
    /// uses its text, done uses its outcome; other kinds (including human
    /// messages and gate cards) are not quick-forward sources.
    static func bodyText(for message: MessageView) -> String? {
        let raw: String?
        switch message.kind {
        case PigeonMessageKind.reportDone:
            raw = message.reportDoneBody?.outcome
        case PigeonMessageKind.reportProgress:
            raw = message.reportProgressBody?.text
        default:
            raw = nil
        }
        guard let raw else { return nil }
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        return trimmed.isEmpty ? nil : trimmed
    }
}

enum ReportDoneArtifacts {
    static func normalizedIDs(for message: MessageView) -> [String] {
        guard message.kind == PigeonMessageKind.reportDone,
              let body = message.reportDoneBody else { return [] }
        var seen = Set<String>()
        var ids: [String] = []
        for rawID in body.artifactIDs {
            let id = rawID.trimmingCharacters(in: .whitespacesAndNewlines)
            guard !id.isEmpty, seen.insert(id).inserted else { continue }
            ids.append(id)
        }
        return ids
    }
}

enum MessageStreamProjection {
    static func visibleMessages(
        from messages: [MessageView],
        sessions: [SessionSnapshot]
    ) -> [MessageView] {
        var keep = Array(repeating: true, count: messages.count)
        var pendingProgress: [String: Int] = [:]
        for (index, message) in messages.enumerated() {
            guard let role = roleKey(for: message, sessions: sessions) else { continue }
            switch message.kind {
            case PigeonMessageKind.reportProgress:
                if let previous = pendingProgress[role] {
                    keep[previous] = false
                }
                pendingProgress[role] = index
            case PigeonMessageKind.reportDone, PigeonMessageKind.commandDispatch:
                if let previous = pendingProgress.removeValue(forKey: role) {
                    keep[previous] = false
                }
            default:
                break
            }
        }
        return messages.enumerated().compactMap { index, message in
            keep[index] ? message : nil
        }
    }

    private static func roleKey(
        for message: MessageView,
        sessions: [SessionSnapshot]
    ) -> String? {
        if message.kind == PigeonMessageKind.commandDispatch,
           let slot = normalized(
               message.body["slot"]?.stringValue ?? message.dispatchBody?.slot
           ) {
            return "slot:" + slot
        }
        if let sessionID = normalized(message.sessionID),
           let session = sessions.first(where: { session in session.id == sessionID }),
           let slot = normalized(session.slot) {
            return "slot:" + slot
        }
        if let sessionID = normalized(message.sessionID) {
            return "session:" + sessionID
        }
        if let author = normalized(message.authorID) {
            return "slot:" + author
        }
        return nil
    }

    private static func normalized(_ value: String?) -> String? {
        guard let trimmed = value?.trimmingCharacters(in: .whitespacesAndNewlines),
              !trimmed.isEmpty else { return nil }
        return trimmed
    }
}

private struct MessageRow: View {
    @ObservedObject var store: PigeonStore
    let message: MessageView
    let containerWidth: CGFloat
    let onForward: (RoleProfile, String) -> Void
    let onOpenFileLink: (WorkspaceFileLinkTarget) -> Void
    @State private var selectedReportDoneArtifact: ReportDoneArtifactTarget?
    @State private var selectedImageAttachment: ImageAttachmentPreviewTarget?

    private let avatarSize: CGFloat = 26
    private let avatarGap: CGFloat = 8

    private var author: (name: String, slot: String?, isHuman: Bool) {
        HumanPresentation.authorDisplay(
            for: message,
            sessions: store.state.sessions.filter { session in session.missionID == message.missionID },
            roles: store.roles
        )
    }

    private var renderedBody: PigeonRenderedMessageBody {
        MessagePresentation.renderedBody(for: message)
    }

    private var isExternalSync: Bool {
        renderedBody.isExternalSync
    }

    private var isRunningProgress: Bool {
        message.kind == PigeonMessageKind.reportProgress
    }

    private var runningProgressText: String {
        let raw = message.reportProgressBody?.text ?? renderedBody.text
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        return trimmed.isEmpty ? "正在处理…" : trimmed
    }

    private var isWideCard: Bool {
        message.kind == PigeonMessageKind.gateCard
            || message.kind == PigeonMessageKind.reportArtifact
    }

    private var reportDoneArtifactIDs: [String] {
        ReportDoneArtifacts.normalizedIDs(for: message)
    }

    private var maxContentWidth: CGFloat {
        let available = max(containerWidth, 0)
        if author.isHuman {
            return min(available * 0.78, 560)
        }
        let reservedForAvatar = avatarSize + avatarGap
        let ratio: CGFloat = isWideCard ? 0.88 : 0.82
        let cap: CGFloat = isWideCard ? 680 : 640
        return min(available * ratio, cap, max(available - reservedForAvatar, 0))
    }

    private var avatarLookup: String {
        author.slot ?? author.name
    }

    private var roleColor: Color {
        HumanPresentation.roleTone(slot: avatarLookup, roles: store.roles).color
    }

    private var dispatchModelTag: String? {
        guard let raw = message.dispatchBody?.model?
            .trimmingCharacters(in: .whitespacesAndNewlines), !raw.isEmpty else { return nil }
        if let provider = message.dispatchDisplayDetails?.providerKind,
           let option = store.engineCatalogEntry(for: provider)?
            .models.first(where: { candidate in candidate.id == raw }) {
            return option.displayName
        }
        return raw
    }

    private var dispatchEffortTag: String? {
        guard let raw = message.dispatchBody?.reasoningEffort?
            .trimmingCharacters(in: .whitespacesAndNewlines), !raw.isEmpty else { return nil }
        return HumanPresentation.reasoningEffortDisplayName(raw)
    }

    @ViewBuilder
    private var dispatchMetaTags: some View {
        if let dispatchModelTag {
            Text("· \(dispatchModelTag)")
                .font(.caption2)
                .foregroundStyle(.secondary)
                .lineLimit(1)
        }
        if let dispatchEffortTag {
            Text("· \(dispatchEffortTag)")
                .font(.caption2)
                .foregroundStyle(.secondary)
                .lineLimit(1)
        }
    }

    var body: some View {
        Group {
            if isRunningProgress {
                HStack(alignment: .center, spacing: avatarGap) {
                    RoleAvatar(slot: avatarLookup, roles: store.roles)
                    HStack(spacing: 7) {
                        ProgressView()
                            .controlSize(.small)
                        Text(author.name)
                            .font(.caption.weight(.semibold))
                        Text("·")
                            .foregroundStyle(.secondary)
                        Text(runningProgressText)
                            .font(.callout)
                            .foregroundStyle(.secondary)
                            .lineLimit(2)
                            .fixedSize(horizontal: false, vertical: true)
                    }
                    .padding(.horizontal, 12)
                    .padding(.vertical, 8)
                    .background(
                        roleColor.opacity(0.07),
                        in: RoundedRectangle(cornerRadius: 12, style: .continuous)
                    )
                    .overlay(
                        RoundedRectangle(cornerRadius: 12, style: .continuous)
                            .stroke(roleColor.opacity(0.18), lineWidth: 1)
                    )
                    .frame(maxWidth: maxContentWidth, alignment: .leading)
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                .accessibilityElement(children: .combine)
                .accessibilityLabel("\(author.name) · \(runningProgressText)")
            } else if author.isHuman {
                VStack(alignment: .trailing, spacing: 5) {
                    header
                    bubbleSurface
                }
                .frame(width: maxContentWidth, alignment: .trailing)
                .frame(maxWidth: .infinity, alignment: .trailing)
            } else {
                HStack(alignment: .top, spacing: avatarGap) {
                    RoleAvatar(slot: avatarLookup, roles: store.roles)
                    VStack(alignment: .leading, spacing: 5) {
                        header
                        bubbleSurface
                    }
                    .frame(width: maxContentWidth, alignment: .leading)
                }
                .frame(maxWidth: .infinity, alignment: .leading)
            }
        }
        .sheet(item: $selectedReportDoneArtifact) { target in
            ArtifactPreviewSheet(
                store: store,
                artifactID: target.id,
                metadata: nil,
                forwardRoles: quickForwardRoles,
                canForward: store.canWrite && !isArchivedMission,
                onForwardCode: { role, codeBody in
                    onForward(role, codeBody)
                }
            )
        }
        .sheet(item: $selectedImageAttachment) { target in
            PigeonImagePreviewSheet(store: store, artifactID: target.id)
                #if os(iOS)
                .presentationDetents([.large])
                #endif
        }
    }

    private func shortArtifactReference(_ artifactID: String) -> String {
        guard artifactID.count > 24 else { return artifactID }
        return "\(artifactID.prefix(12))…\(artifactID.suffix(8))"
    }

    private var reportDoneArtifactSection: some View {
        VStack(alignment: .leading, spacing: 6) {
            Divider()
            HStack(spacing: 5) {
                Image(systemName: "doc.text")
                Text("只读产物")
                    .font(.caption.weight(.bold))
                Spacer(minLength: 0)
            }
            .foregroundStyle(.blue)
            ForEach(Array(reportDoneArtifactIDs.enumerated()), id: \.offset) { index, artifactID in
                Button {
                    selectedReportDoneArtifact = ReportDoneArtifactTarget(id: artifactID)
                } label: {
                    HStack(spacing: 8) {
                        Image(systemName: "doc.text")
                            .foregroundStyle(.blue)
                        VStack(alignment: .leading, spacing: 1) {
                            Text(
                                reportDoneArtifactIDs.count > 1
                                    ? "只读产物卡 \(index + 1)"
                                    : "只读产物卡"
                            )
                            .font(.callout.weight(.semibold))
                            Text(shortArtifactReference(artifactID))
                                .font(.caption2.monospaced())
                                .foregroundStyle(.secondary)
                                .lineLimit(1)
                                .truncationMode(.middle)
                        }
                        Spacer(minLength: 4)
                        Text("只读")
                            .font(.caption2.weight(.semibold))
                            .foregroundStyle(.secondary)
                        Image(systemName: "chevron.right")
                            .font(.caption2.weight(.semibold))
                            .foregroundStyle(.tertiary)
                    }
                    .padding(.horizontal, 9)
                    .padding(.vertical, 7)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .background(
                        Color.blue.opacity(0.08),
                        in: RoundedRectangle(cornerRadius: 9, style: .continuous)
                    )
                    .overlay(
                        RoundedRectangle(cornerRadius: 9, style: .continuous)
                            .stroke(Color.blue.opacity(0.24), lineWidth: 1)
                    )
                    .contentShape(RoundedRectangle(cornerRadius: 9, style: .continuous))
                }
                .buttonStyle(.plain)
                .accessibilityLabel(
                    reportDoneArtifactIDs.count > 1
                        ? "查看只读产物卡 \(index + 1)"
                        : "查看只读产物卡"
                )
                .help("打开只读产物预览")
            }
        }
    }

    private var header: some View {
        HStack(spacing: 6) {
            if author.isHuman {
                Text(author.name)
                    .font(.caption.weight(.semibold))
                if isExternalSync {
                    externalSyncBadge
                }
                Text(HumanPresentation.shortTimestamp(message.createdAt))
                    .font(.caption2)
                    .foregroundStyle(.secondary)
                    .lineLimit(1)
                dispatchMetaTags
            } else {
                Text(author.name)
                    .font(.caption.weight(.semibold))
                    .lineLimit(1)
                Text(MessagePresentation.statusBadgeLabel(for: message))
                    .font(.caption2.weight(.semibold))
                    .foregroundStyle(messageBadgeColor)
                    .padding(.horizontal, 6)
                    .padding(.vertical, 2)
                    .background(messageBadgeColor.opacity(0.12), in: Capsule())
                if isExternalSync {
                    externalSyncBadge
                }
                Text(HumanPresentation.shortTimestamp(message.createdAt))
                    .font(.caption2)
                    .foregroundStyle(.secondary)
                    .lineLimit(1)
                dispatchMetaTags
            }
        }
        .frame(maxWidth: .infinity, alignment: author.isHuman ? .trailing : .leading)
    }

    private var externalSyncBadge: some View {
        Text("外部同步")
            .font(.caption2.weight(.semibold))
            .foregroundStyle(Color.blue)
            .padding(.horizontal, 6)
            .padding(.vertical, 2)
            .background(Color.blue.opacity(0.12), in: Capsule())
            .fixedSize(horizontal: true, vertical: false)
    }

    private var messageBadgeColor: Color {
        MessagePresentation.isFailedReportDone(message) ? .orange : roleColor
    }

    @ViewBuilder
    private var bubbleSurface: some View {
        if isWideCard {
            messageContent
                .frame(maxWidth: .infinity, alignment: .leading)
        } else {
            VStack(alignment: .leading, spacing: 6) {
                messageContent
                if canQuickForward || canCopyMessage {
                    messageActionRow
                }
            }
            .padding(.horizontal, 12)
            .padding(.vertical, 9)
            .background(bubbleColor, in: RoundedRectangle(cornerRadius: 14, style: .continuous))
            .overlay(
                RoundedRectangle(cornerRadius: 14, style: .continuous)
                    .stroke(bubbleStroke, lineWidth: 1)
            )
        }
    }

    private var bubbleColor: Color {
        author.isHuman ? Color.accentColor.opacity(0.14) : roleColor.opacity(0.08)
    }

    private var bubbleStroke: Color {
        author.isHuman ? Color.accentColor.opacity(0.28) : roleColor.opacity(0.20)
    }

    private var quickForwardRoles: [RoleProfile] {
        HandoffQuickForward.eligibleRoles(store.roles)
    }

    private var quickForwardBody: String? {
        guard !author.isHuman else { return nil }
        return HandoffQuickForward.bodyText(for: message)
    }

    private var canQuickForward: Bool {
        quickForwardBody != nil && !quickForwardRoles.isEmpty
    }

    private var copyText: String {
        if message.kind == PigeonMessageKind.commandDispatch {
            return plainText
        }
        return MessagePresentation.rawBodyText(for: message)
    }

    private var canCopyMessage: Bool {
        !copyText.isEmpty
    }

    private var isArchivedMission: Bool {
        store.missions.first(where: { mission in mission.id == message.missionID })?.state == "archived"
    }

    private var messageActionRow: some View {
        HStack(spacing: 8) {
            Spacer(minLength: 0)
            if canCopyMessage {
                PigeonCopyButton(text: copyText)
            }
            if canQuickForward {
                quickForwardControl
            }
        }
    }

    private var quickForwardControl: some View {
        let choices = quickForwardRoles.map { role in
            PigeonMenuChoice(
                title: "@\(HumanPresentation.roleDisplayName(slot: role.slot, roles: store.roles))",
                systemImage: "person.crop.circle"
            ) {
                if let body = quickForwardBody {
                    onForward(role, body)
                }
            }
        }
        return PigeonCapsuleMenu(
            choices: choices,
            menuAccessibilityLabel: "转派给其他角色",
            helpText: "把这条回复填入底部输入栏并选择转派角色，不会直接发送"
        ) {
            Label("转派给…", systemImage: "arrowshape.turn.up.right")
                .font(.caption2.weight(.semibold))
                .foregroundStyle(.secondary)
                .padding(.horizontal, 8)
                .padding(.vertical, 4)
                .background(Color.secondary.opacity(0.10), in: Capsule())
                .overlay(Capsule().stroke(Color.secondary.opacity(0.18), lineWidth: 1))
        }
        .disabled(!store.canWrite || isArchivedMission)
    }

    @ViewBuilder
    private var messageContent: some View {
        switch message.kind {
        case PigeonMessageKind.gateCard:
            if store.gate(for: message)?.kind == "handoff" {
                HandoffDispatchGateCardView(store: store, message: message)
            } else if store.gate(for: message)?.kind == "risk" {
                ElevatedRiskGateCardView(store: store, message: message)
            } else {
                GateCardView(store: store, message: message)
            }
        case PigeonMessageKind.reportArtifact:
            ArtifactCardView(
                store: store,
                message: message,
                forwardRoles: quickForwardRoles,
                canForward: store.canWrite && !isArchivedMission,
                onForwardCode: { role, codeBody in
                    onForward(role, codeBody)
                }
            )
        default:
            if message.kind == PigeonMessageKind.reportDone, !reportDoneArtifactIDs.isEmpty {
                VStack(alignment: .leading, spacing: 10) {
                    messageBody
                    reportDoneArtifactSection
                }
            } else {
                messageBody
            }
        }
    }

    @ViewBuilder
    private var messageBody: some View {
        if message.kind == PigeonMessageKind.commandDispatch {
            VStack(alignment: .leading, spacing: 8) {
                Text(plainText)
                    .textSelection(.enabled)
                    .fixedSize(horizontal: false, vertical: true)
                if !message.dispatchAttachmentIDs.isEmpty {
                    dispatchAttachmentGrid
                }
            }
        } else if author.isHuman {
            Text(renderedBody.text)
                .textSelection(.enabled)
                .fixedSize(horizontal: false, vertical: true)
        } else {
            MarkdownMessageView(
                renderedBody.text,
                roleDisplayName: { slot in
                    HumanPresentation.roleDisplayName(slot: slot, roles: store.roles)
                },
                forwardRoles: quickForwardRoles,
                canForward: store.canWrite && !isArchivedMission,
                onForwardCode: { role, codeBody in
                    onForward(role, codeBody)
                },
                onOpenFileLink: onOpenFileLink
            )
            .textSelection(.enabled)
        }
    }

    private var dispatchAttachmentGrid: some View {
        let ids = message.dispatchAttachmentIDs
        return LazyVGrid(
            columns: [
                GridItem(.adaptive(minimum: 82, maximum: 82), spacing: 6, alignment: .leading)
            ],
            alignment: .leading,
            spacing: 6
        ) {
            ForEach(Array(ids.enumerated()), id: \.offset) { _, artifactID in
                Button {
                    selectedImageAttachment = ImageAttachmentPreviewTarget(id: artifactID)
                } label: {
                    PigeonArtifactImage(store: store, artifactID: artifactID)
                        .frame(width: 82, height: 82)
                        .clipShape(RoundedRectangle(cornerRadius: 9, style: .continuous))
                        .overlay(
                            RoundedRectangle(cornerRadius: 9, style: .continuous)
                                .stroke(Color.secondary.opacity(0.25), lineWidth: 1)
                        )
                }
                .buttonStyle(.plain)
                .accessibilityLabel("查看附图")
            }
        }
        .frame(maxWidth: 260, alignment: .leading)
    }

    private var plainText: String {
        if message.kind == PigeonMessageKind.commandDispatch,
           let dispatch = message.dispatchBody {
            let slot = HumanPresentation.roleDisplayName(slot: dispatch.slot, roles: store.roles)
            let details = message.dispatchDisplayDetails
            var lines: [String] = []
            let engine = details?.providerKind.map { kind in
                HumanPresentation.quotaProviderDisplayName(kind)
            }
            let permission = details?.permissionTier.map { tier in
                HumanPresentation.workspacePermissionDisplayName(tier)
            }
            let tags = [
                engine,
                permission,
                MessagePresentation.dispatchObjectiveLabel(dispatch.objectiveRef),
            ].compactMap { value in value }
            let heading = tags.isEmpty ? "" : " · " + tags.joined(separator: " · ")
            lines.append(
                "派发给 \(slot)" + heading
            )
            if let nativeID = details?.nativeSessionID, !nativeID.isEmpty {
                lines.append("续接会话 · \(String(nativeID.prefix(12)))")
            }
            if let prompt = details?.prompt, !prompt.isEmpty {
                lines.append(prompt)
            }
            return lines.joined(separator: "\n")
        }
        return MessagePresentation.fallbackText(for: message)
    }
}

/// Lightweight tap target for one active seat capsule. All values are read
/// from the store at render time so the popover follows the latest telemetry.
private struct MissionSessionContextPopover: View {
    @ObservedObject var store: PigeonStore
    let missionID: String
    let sessionID: String
    let onOpenHistory: () -> Void

    private var session: SessionSnapshot? {
        store.state.sessions.first { candidate in candidate.id == sessionID }
    }

    private var telemetry: SessionTelemetry? {
        guard let session else { return nil }
        return store.missionTelemetry(missionID: missionID, slot: session.slot)
    }

    private var slot: String {
        session?.slot ?? telemetry?.slot ?? ""
    }

    private var roleName: String {
        guard !slot.isEmpty else { return "未知角色" }
        return HumanPresentation.roleDisplayName(slot: slot, roles: store.roles)
    }

    private var engineName: String {
        if let provider = telemetry?.provider, !provider.isEmpty {
            return HumanPresentation.quotaProviderDisplayName(provider)
        }
        if let role = store.roles.first(where: { candidate in candidate.slot == slot }),
           let kind = role.providerKind, !kind.isEmpty {
            return HumanPresentation.quotaProviderDisplayName(kind)
        }
        return "未知引擎"
    }

    private var shortSessionID: String {
        let raw = telemetry?.sessionID ?? session?.id ?? sessionID
        return String(raw.prefix(12))
    }

    private var mountedNativeRef: String? {
        let raw = (session?.nativeRef ?? telemetry?.nativeRef ?? "")
            .trimmingCharacters(in: .whitespacesAndNewlines)
        return raw.isEmpty ? nil : raw
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            #if os(macOS)
            Text("当前会话上下文健康度")
                .font(.headline)
            #endif

            HStack(spacing: 8) {
                if !slot.isEmpty {
                    RoleAvatar(slot: slot, roles: store.roles)
                }
                VStack(alignment: .leading, spacing: 2) {
                    Text(roleName)
                        .font(.callout.weight(.semibold))
                    Text(engineName)
                        .font(.caption)
                        .foregroundStyle(.secondary)
                }
                Spacer(minLength: 0)
            }

            Text("当前会话 \(shortSessionID)")
                .font(.caption.monospaced())
                .foregroundStyle(.secondary)
                .textSelection(.enabled)

            if mountedNativeRef != nil {
                Button {
                    onOpenHistory()
                } label: {
                    HStack(spacing: 6) {
                        Image(systemName: "clock.arrow.circlepath")
                        Text("查看多轮记录")
                    }
                    .font(.callout.weight(.semibold))
                    .frame(maxWidth: .infinity)
                    .padding(.vertical, 7)
                }
                .buttonStyle(.borderedProminent)
                .accessibilityLabel("查看多轮记录")
                .help("只读查看该角色已绑定原生会话的多轮历史")
            }

            if let telemetry, telemetry.isUsable {
                usableContent(telemetry)
            } else {
                unavailableContent(telemetry)
            }
        }
        .padding(16)
        #if os(macOS)
        .frame(minWidth: 300, idealWidth: 330, maxWidth: 380, alignment: .leading)
        #else
        .frame(maxWidth: .infinity, alignment: .leading)
        #endif
    }

    @ViewBuilder
    private func usableContent(_ telemetry: SessionTelemetry) -> some View {
        VStack(alignment: .leading, spacing: 10) {
            if telemetry.contextWindow > 0, telemetry.contextUsedPercent != nil {
                ProgressView(value: telemetry.contextFraction ?? 0)
                    .progressViewStyle(.linear)
                    .tint(healthColor(telemetry.healthTier))
            }

            Text("上下文占用：\(HumanPresentation.contextUsageSummary(for: telemetry))")
                .font(.callout.monospacedDigit())
                .fixedSize(horizontal: false, vertical: true)

            Text("Token 用量：\(HumanPresentation.tokenUsageSummary(for: telemetry))")
                .font(.caption.monospacedDigit())
                .foregroundStyle(.secondary)
                .fixedSize(horizontal: false, vertical: true)

            Text("显式压缩 \(telemetry.compactionCount) 次")
                .font(.callout.weight(.semibold))

            if let at = telemetry.lastCompactedAt, !at.isEmpty {
                Text("最近压缩：\(HumanPresentation.shortTimestamp(at))")
                    .font(.caption)
                    .foregroundStyle(.secondary)
            } else {
                Text("最近压缩：暂无记录")
                    .font(.caption)
                    .foregroundStyle(.secondary)
            }

            Divider()

            HStack(spacing: 6) {
                Text("上下文健康度")
                    .font(.caption)
                    .foregroundStyle(.secondary)
                StatusPill(
                    text: HumanPresentation.contextHealthLabel(telemetry.healthTier),
                    color: healthColor(telemetry.healthTier)
                )
                Spacer(minLength: 0)
            }

            Text(healthReminder(telemetry))
                .font(.caption)
                .foregroundStyle(.secondary)
                .fixedSize(horizontal: false, vertical: true)

            Text("仅提醒：不会自动切换或重启当前会话。")
                .font(.caption2)
                .foregroundStyle(.tertiary)

            if let sampledAt = telemetry.sampledAt, !sampledAt.isEmpty {
                Text("本地更新于 \(HumanPresentation.shortTimestamp(sampledAt))")
                    .font(.caption2)
                    .foregroundStyle(.tertiary)
            }
            if let note = telemetry.note, !note.isEmpty {
                Text(note)
                    .font(.caption2)
                    .foregroundStyle(.tertiary)
                    .fixedSize(horizontal: false, vertical: true)
            }
            if let nativeRef = telemetry.nativeRef, !nativeRef.isEmpty {
                Text("原生会话 \(nativeRef)")
                    .font(.caption2.monospaced())
                    .foregroundStyle(.tertiary)
                    .textSelection(.enabled)
            }
        }
    }

    @ViewBuilder
    private func unavailableContent(_ telemetry: SessionTelemetry?) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            Text("暂未采集到该会话的本地上下文日志")
                .font(.callout.weight(.semibold))
            if let note = telemetry?.note, !note.isEmpty {
                Text(note)
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    .fixedSize(horizontal: false, vertical: true)
            }
            Text("该会话尚未产出本地会话引用，或本地日志暂不可读。这里不会用其他会话或全局数据代替。")
                .font(.caption)
                .foregroundStyle(.secondary)
                .fixedSize(horizontal: false, vertical: true)
        }
    }

    private func healthReminder(_ telemetry: SessionTelemetry) -> String {
        if let reason = telemetry.healthReason, !reason.isEmpty { return reason }
        return HumanPresentation.contextHealthExplanation(telemetry.healthTier)
    }

    private func healthColor(_ tier: String) -> Color {
        switch tier {
        case TelemetryHealthTier.healthy.rawValue: return .green
        case TelemetryHealthTier.attention.rawValue: return .orange
        case TelemetryHealthTier.recommended.rawValue: return .red
        default: return .secondary
        }
    }
}
