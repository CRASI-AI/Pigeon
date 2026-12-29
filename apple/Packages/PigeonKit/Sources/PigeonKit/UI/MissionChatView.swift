import SwiftUI
#if os(iOS)
import UIKit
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

struct MissionChatView: View {
    @ObservedObject var store: PigeonStore
    let missionID: String
    @Environment(\.dismiss) private var dismiss
    @State private var draft = ""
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
    @State private var sessionFeedback: String?
    @State private var selectedTarget: ComposerTarget = .noteOnly
    @State private var composerSessionPreference: ComposerSessionPreference = .resumeBound
    @State private var selectedPermission: WorkspacePermissionTier = .readonly
    @State private var composerSubmitting = false
    @State private var composerError: String?
    @State private var engineHint: String?
    @State private var didChooseTarget = false
    @State private var appliedPermissionContext = ""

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
                        OfflineBanner(text: offline)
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
                    Text("所有群会立即暂停，尚未拍板的审批将自动作废，恢复后也不会重新打开。离线时不能急停。")
                }
                .alert("确认归档群聊？", isPresented: $confirmingArchive) {
                    Button("取消", role: .cancel) {}
                    Button("归档群聊") {
                        Task { await store.archiveMission(missionID: missionID) }
                    }
                } message: {
                    Text("归档后，该群的活动会话与未决审批将停止；历史记录仍可只读查看，之后也可以再删除。")
                }
                .alert("确认解散并删除群聊？", isPresented: $confirmingDelete) {
                    Button("取消", role: .cancel) {}
                    Button("解散并删除", role: .destructive) {
                        Task { await store.deleteMission(missionID: missionID) }
                    }
                } message: {
                    Text("将永久删除 Pigeon 中的群聊记录及独占产物副本，无法恢复。不会触碰代码仓库或原始 AI 会话文件。")
                }
                .alert("重命名群聊", isPresented: $showingRenameMission) {
                    TextField("群聊名称", text: $renameMissionTitle)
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
                    Text("新名称会立即显示在群顶栏和群聊列表中。")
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
                    NavigationStack {
                        WorkspaceBindingView(
                            store: store, focusWorkspaceKey: mission.workspaceKey,
                            showsDismissButton: true
                        )
                    }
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
                            ToolbarItem(placement: .confirmationAction) {
                                Button("完成") {
                                    telemetryPopoverTarget = nil
                                }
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
            } else {
                if store.state.control == nil {
                    ProgressView("正在加载群聊…")
                        .frame(maxWidth: .infinity, maxHeight: .infinity)
                } else {
                    ContentUnavailableView(
                        "群不存在",
                        systemImage: "bubble.left.and.exclamationmark.bubble.left"
                    )
                }
            }
        }
        .onChange(of: missionExists) { _, exists in
            if store.state.control != nil && !exists { dismissIfDeleted() }
        }
        .onChange(of: missionID) { _, _ in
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
        .onAppear {
            if store.state.control != nil && !missionExists { dismissIfDeleted() }
            synchronizeComposerContext()
        }
    }

    private func dismissIfDeleted() {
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
                Label("重命名群聊…", systemImage: "pencil")
            }
            .disabled(mission.state == "archived" || !store.canWrite || store.isMutatingMission)

            Divider()

            Button {
                dismissKeyboard()
                confirmingArchive = true
            } label: {
                Label("归档群聊", systemImage: "archivebox")
            }
            .disabled(mission.state == "archived" || !store.canWrite || store.isMutatingMission)

            Button(role: .destructive) {
                dismissKeyboard()
                confirmingDelete = true
            } label: {
                Label("解散并删除群聊", systemImage: "trash")
            }
            .disabled(!store.canWrite || store.isMutatingMission)
        } label: {
            Image(systemName: "ellipsis.circle")
        }
        .accessibilityLabel("群聊管理")
        .help("群聊管理")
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

    private var messageArea: some View {
        GeometryReader { geometry in
            let containerWidth = max(geometry.size.width - 24, 0)
            ScrollViewReader { proxy in
                ScrollView {
                    ZStack(alignment: .topLeading) {
                        #if os(iOS)
                        Color.clear
                            .frame(
                                maxWidth: .infinity,
                                minHeight: geometry.size.height,
                                alignment: .topLeading
                            )
                            .contentShape(Rectangle())
                            .onTapGesture { composerFocused = false }
                            .accessibilityHidden(true)
                        #endif
                        LazyVStack(alignment: .leading, spacing: 14) {
                            if messages.isEmpty {
                                Text("还没有消息。可以在下方发送第一条，或等待团队回复。")
                                    .font(.callout)
                                    .foregroundStyle(.secondary)
                                    .padding(.vertical, 20)
                            }
                            ForEach(messages) { message in
                                MessageRow(
                                    store: store,
                                    message: message,
                                    containerWidth: containerWidth,
                                    onForward: { role, text in
                                        forwardMessage(text, to: role)
                                    }
                                )
                                .id(message.id)
                            }
                        }
                        .padding(12)
                        .frame(maxWidth: .infinity, alignment: .leading)
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)
                }
                #if os(iOS)
                .scrollDismissesKeyboard(.interactively)
                #endif
                .onChange(of: messages.last?.id) { _, lastID in
                    guard let lastID else { return }
                    withAnimation(.easeOut(duration: 0.15)) {
                        proxy.scrollTo(lastID, anchor: .bottom)
                    }
                }
                .onAppear {
                    if let lastID = messages.last?.id {
                        proxy.scrollTo(lastID, anchor: .bottom)
                    }
                }
            }
        }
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

    private var trimmedDraft: String {
        draft.trimmingCharacters(in: .whitespacesAndNewlines)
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
        guard let nativeRef = boundNativeRef, let workspaceKey = mission?.workspaceKey else {
            return false
        }
        return store.workspaceSessions(for: workspaceKey).contains { ref in
            ref.sessionID == nativeRef && !ref.resumable
        }
    }

    private var willResumeBoundSession: Bool {
        composerSessionPreference == .resumeBound && boundNativeRef != nil && !boundSessionIsDesktopOnly
    }

    private var composerContextKey: String {
        let bindingKey: String
        if let binding = workspaceBinding {
            bindingKey = "\(binding.workspaceKey)#\(binding.rev)#\(binding.defaultPermission)"
        } else {
            bindingKey = "none"
        }
        let roleKey = store.roles.map { role in
            "\(role.slot)#\(role.enabled)#\(role.providerKind ?? "")#\(role.sortOrder)#\(role.displayName)"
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
            return "发群内备忘（不唤醒 AI）… 输入 @大脑 可直接派发"
        case .role:
            guard let role = selectedRole else { return "发消息到本群…" }
            let roleName = HumanPresentation.roleDisplayName(slot: role.slot, roles: store.roles)
            if selectedPermission == .elevatedOnce {
                return "发给 @\(roleName)（单次提权，发送后先出红色审批卡）…"
            }
            let permission = shortPermissionLabel(selectedPermission)
            if composerSessionPreference == .resumeBound,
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
              !store.isPostingMessage, !store.isDispatchingTask,
              !trimmedDraft.isEmpty else { return false }
        switch selectedTarget {
        case .noteOnly:
            return true
        case .role(let slot):
            guard let role = enabledRoles.first(where: { role in role.slot == slot }),
                  ComposerRouting.isExecutionEngineReady(role.providerKind),
                  workspaceBinding != nil else { return false }
            return true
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
            if let composerError, !composerError.isEmpty {
                ErrorLine(text: composerError)
            }
            if let error = store.lastCommandErrorMessage, !error.isEmpty {
                ErrorLine(text: error)
            }
            HStack(alignment: .bottom, spacing: 8) {
                TextField("", text: $draft, prompt: Text(composerPrompt), axis: .vertical)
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
    }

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
            helpText = "只发群内备忘，不唤醒 AI"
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
        return Menu {
            ForEach(WorkspacePermissionTier.allCases, id: \.self) { tier in
                Button {
                    selectedPermission = tier
                    composerError = nil
                } label: {
                    if selectedPermission == tier {
                        Label(tier.displayName, systemImage: "checkmark")
                    } else {
                        Text(tier.displayName)
                    }
                }
            }
        } label: {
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
        .menuIndicator(.hidden)
        .fixedSize(horizontal: true, vertical: false)
        .disabled(isArchived || !store.canWrite)
        .help(selectedPermission.explanation)
        .accessibilityLabel("权限档位 \(selectedPermission.displayName)")
    }

    private var sessionModeCapsule: some View {
        let desktopOnly = boundNativeRef != nil && boundSessionIsDesktopOnly
        let resuming = willResumeBoundSession
        let title: String
        if desktopOnly {
            title = "新开 CLI 会话"
        } else if resuming {
            title = "续接 \(ComposerRouting.shortSessionReference(boundNativeRef))"
        } else {
            title = "新开会话"
        }
        let tint: Color = resuming ? .blue : .secondary
        return Menu {
            if desktopOnly {
                Button {} label: {
                    Label("当前为桌面端只读会话", systemImage: "desktopcomputer")
                }
                .disabled(true)
                Button {} label: {
                    Label("发送时自动开启可续接的 CLI 会话", systemImage: "sparkles")
                }
                .disabled(true)
            } else {
                Button {
                    guard boundNativeRef != nil else { return }
                    composerSessionPreference = .resumeBound
                    composerError = nil
                } label: {
                    if resuming {
                        Label("续接当前已关联会话", systemImage: "checkmark")
                    } else {
                        Text("续接当前已关联会话")
                    }
                }
                .disabled(boundNativeRef == nil)
                Button {
                    composerSessionPreference = .newSession
                    composerError = nil
                } label: {
                    if composerSessionPreference == .newSession {
                        Label("本次新开干净会话", systemImage: "checkmark")
                    } else {
                        Text("本次新开干净会话")
                    }
                }
            }
            Divider()
            Button {
                composerSessionPreference = .resumeBound
                composerError = nil
                engineHint = nil
                dismissKeyboard()
                showingBindSession = true
            } label: {
                Label("切换 / 关联其他会话…", systemImage: "link.badge.plus")
            }
        } label: {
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
        .menuIndicator(.hidden)
        .fixedSize(horizontal: true, vertical: false)
        .disabled(isArchived || !store.canWrite)
        .help(desktopOnly
            ? "当前绑定的是桌面端只读会话；发送时会自动开启可续接的 CLI 会话"
            : (resuming ? "本次派发会续接当前角色已关联的原生会话" : "本次派发会新开一个干净会话"))
        .accessibilityLabel("会话模式 \(title)")
    }

    private var unboundWorkspaceHint: some View {
        HStack(spacing: 6) {
            Image(systemName: "folder.badge.questionmark")
            Text("当前群尚未绑定工作区，先绑定才能派发")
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
        draft = trimmed
    }

    /// Called after the bind sheet successfully detaches a role. The composer
    /// moves to that role, adopts the chosen permission tier, and explicitly
    /// asks for a fresh session; no dispatch happens until the user sends.
    private func applyPreparedNewSession(slot: String, permission: WorkspacePermissionTier) {
        composerSessionPreference = .newSession
        selectedPermission = permission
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
        composerSessionPreference = .resumeBound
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
            draft = ""
            composerError = nil
            engineHint = nil
            composerSubmitting = false
            composerSessionPreference = .resumeBound
            didChooseTarget = false
            appliedPermissionContext = ""
            sessionFeedback = nil
        }
        let binding = workspaceBinding
        let permissionContext =
            "\(missionID)|\(binding?.workspaceKey ?? "")|\(binding?.defaultPermission ?? "")"
        if appliedPermissionContext != permissionContext {
            selectedPermission = WorkspacePermissionTier(
                rawValue: binding?.defaultPermission ?? "readonly"
            ) ?? .readonly
            appliedPermissionContext = permissionContext
        }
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
        if submission.target != selectedTarget {
            selectedTarget = submission.target
            didChooseTarget = true
        }
        switch submission.target {
        case .noteOnly:
            guard store.canWrite, !composerSubmitting, !store.isPostingMessage else { return }
            composerSubmitting = true
            let text = submission.text
            Task {
                let ok = await store.postMessage(missionID: missionID, text: text)
                composerSubmitting = false
                if ok { draft = "" }
            }
        case .role(let slot):
            guard let role = enabledRoles.first(where: { candidate in candidate.slot == slot }),
                  ComposerRouting.isExecutionEngineReady(role.providerKind) else {
                composerError = ComposerRouting.engineNotReadyMentionMessage
                return
            }
            guard workspaceBinding != nil else {
                composerError = "当前群的工作区尚未绑定目录，请先点「去绑定」完成项目工作区绑定"
                return
            }
            guard store.canWrite, !composerSubmitting, !store.isDispatchingTask else { return }
            let nativeSessionID: String? = composerSessionPreference == .resumeBound
                ? boundNativeRef(for: slot)
                : nil
            let prompt = submission.text
            composerSubmitting = true
            Task {
                let ok = await store.dispatchTask(
                    missionID: missionID,
                    slot: role.slot,
                    providerKind: role.providerKind ?? "",
                    permission: selectedPermission,
                    prompt: prompt,
                    nativeSessionID: nativeSessionID
                )
                composerSubmitting = false
                if ok { draft = "" }
            }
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
    @State private var selectedReportDoneArtifact: ReportDoneArtifactTarget?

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
        Menu {
            ForEach(quickForwardRoles) { role in
                Button {
                    if let body = quickForwardBody {
                        onForward(role, body)
                    }
                } label: {
                    Label(
                        "@\(HumanPresentation.roleDisplayName(slot: role.slot, roles: store.roles))",
                        systemImage: "person.crop.circle"
                    )
                }
            }
        } label: {
            Label("转派给…", systemImage: "arrowshape.turn.up.right")
                .font(.caption2.weight(.semibold))
                .foregroundStyle(.secondary)
                .padding(.horizontal, 8)
                .padding(.vertical, 4)
                .background(Color.secondary.opacity(0.10), in: Capsule())
                .overlay(Capsule().stroke(Color.secondary.opacity(0.18), lineWidth: 1))
        }
        .menuIndicator(.hidden)
        .fixedSize(horizontal: true, vertical: false)
        .disabled(!store.canWrite || isArchivedMission)
        .help("把这条回复填入底部输入栏并选择转派角色，不会直接发送")
        .accessibilityLabel("转派给其他角色")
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
            Text(plainText)
                .textSelection(.enabled)
                .fixedSize(horizontal: false, vertical: true)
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
                }
            )
            .textSelection(.enabled)
        }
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
