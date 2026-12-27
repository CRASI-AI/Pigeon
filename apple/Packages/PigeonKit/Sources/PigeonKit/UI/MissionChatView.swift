import SwiftUI

private struct MissionSessionTelemetryTarget: Identifiable, Equatable {
    let id: String
}

struct MissionChatView: View {
    @ObservedObject var store: PigeonStore
    let missionID: String
    @Environment(\.dismiss) private var dismiss
    @State private var draft = ""
    @State private var confirmingKill = false
    @State private var confirmingArchive = false
    @State private var confirmingDelete = false
    @State private var showingDispatchSheet = false
    @State private var showingWorkspaceBinding = false
    @State private var telemetryPopoverTarget: MissionSessionTelemetryTarget?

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
        store.messages(for: missionID)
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
                    ToolbarItem(placement: .primaryAction) {
                        missionManagementMenu(mission)
                    }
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
                .sheet(isPresented: $showingDispatchSheet) {
                    DispatchSheet(store: store, missionID: missionID)
                }
                .sheet(isPresented: $showingWorkspaceBinding) {
                    NavigationStack {
                        WorkspaceBindingView(store: store, focusWorkspaceKey: mission.workspaceKey)
                    }
                }
                .task(id: missionTelemetryRefreshKey) {
                    await store.refreshMissionTelemetry(missionID: mission.id)
                }
            } else {
                ContentUnavailableView("群不存在", systemImage: "bubble.left.and.exclamationmark.bubble.left")
            }
        }
        .onChange(of: missionExists) { _, exists in
            if !exists { dismissIfDeleted() }
        }
        .onAppear {
            if !missionExists { dismissIfDeleted() }
        }
    }

    private func dismissIfDeleted() {
        #if os(iOS)
        dismiss()
        #endif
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
                showingWorkspaceBinding = true
            } label: {
                Label("工作区绑定", systemImage: "folder.badge.gearshape")
            }

            Button {
                confirmingArchive = true
            } label: {
                Label("归档群聊", systemImage: "archivebox")
            }
            .disabled(mission.state == "archived" || !store.canWrite || store.isMutatingMission)

            Button(role: .destructive) {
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
        HStack(spacing: 10) {
            ConnectionLight(state: store.connectionState)
            Text(store.connectionLabel)
                .font(.caption.weight(.semibold))
                .lineLimit(1)
            Divider().frame(height: 16)
            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 6) {
                    let sessions = store.sessions(for: mission.id)
                    if sessions.isEmpty {
                        Text("暂无活动席位")
                            .font(.caption)
                            .foregroundStyle(.secondary)
                    }
                    ForEach(sessions) { session in
                        sessionTelemetryCapsule(session, missionID: mission.id)
                    }
                }
            }
            Spacer(minLength: 4)
            Button {
                Task { await store.refreshMissionTelemetry(missionID: mission.id) }
            } label: {
                Image(systemName: "arrow.clockwise")
                    .font(.caption.weight(.semibold))
            }
            .buttonStyle(.borderless)
            .help("刷新当前群聊会话遥测")
            .accessibilityLabel("刷新当前群聊会话遥测")
            Button {
                confirmingKill = true
            } label: {
                Label("急停", systemImage: "hand.raised.fill")
                    .font(.caption.weight(.bold))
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

    @ViewBuilder
    private func sessionTelemetryCapsule(_ session: SessionSnapshot, missionID: String) -> some View {
        let tone = HumanPresentation.roleTone(slot: session.slot, roles: store.roles)
        let roleName = HumanPresentation.roleDisplayName(slot: session.slot, roles: store.roles)
        let telemetry = store.missionTelemetry(missionID: missionID, slot: session.slot)
        Button {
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
        .popover(
            isPresented: telemetryPopoverBinding(for: session.id),
            attachmentAnchor: .rect(.bounds),
            arrowEdge: .bottom
        ) {
            MissionSessionContextPopover(
                store: store, missionID: missionID, sessionID: session.id
            )
            .presentationCompactAdaptation(.popover)
        }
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
                                containerWidth: containerWidth
                            )
                            .id(message.id)
                        }
                    }
                    .padding(12)
                    .frame(maxWidth: .infinity, alignment: .leading)
                }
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

    private var composer: some View {
        VStack(alignment: .leading, spacing: 8) {
            if let error = store.lastCommandErrorMessage, !error.isEmpty {
                ErrorLine(text: error)
            }
            if store.isStopped {
                composerNotice("全局急停中 · 暂不可发送或拍板", systemImage: "hand.raised.fill", tint: .red)
            } else if store.connectionState == .offline {
                composerNotice("离线中 · 暂不可发送或拍板", systemImage: "wifi.slash", tint: .orange)
            }
            HStack(alignment: .bottom, spacing: 8) {
                Button {
                    showingDispatchSheet = true
                } label: {
                    Label("派发任务", systemImage: "paperplane.fill")
                        .font(.caption.weight(.semibold))
                }
                .buttonStyle(.bordered)
                .disabled(!store.canWrite || isArchived)
                .help("选择执行角色、会话、权限档位并派发任务")
                TextField(isArchived ? "已归档，仅可查看历史记录" : "发消息到本群…", text: $draft, axis: .vertical)
                    .textFieldStyle(.roundedBorder)
                    .lineLimit(1...4)
                    .disabled(!store.canWrite || isArchived)
                    .onSubmit { sendDraft() }
                Button {
                    sendDraft()
                } label: {
                    if store.isPostingMessage {
                        ProgressView().controlSize(.small)
                    } else {
                        Text("发送")
                    }
                }
                .buttonStyle(.borderedProminent)
                .disabled(!store.canWrite || isArchived || store.isPostingMessage
                          || draft.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
            }
        }
        .padding(12)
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

    private func sendDraft() {
        guard !isArchived else { return }
        let text = draft.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !text.isEmpty else { return }
        Task {
            let ok = await store.postMessage(missionID: missionID, text: text)
            if ok { draft = "" }
        }
    }
}

private struct MessageRow: View {
    @ObservedObject var store: PigeonStore
    let message: MessageView
    let containerWidth: CGFloat

    private let avatarSize: CGFloat = 26
    private let avatarGap: CGFloat = 8

    private var author: (name: String, slot: String?, isHuman: Bool) {
        HumanPresentation.authorDisplay(
            for: message,
            sessions: store.state.sessions.filter { session in session.missionID == message.missionID },
            roles: store.roles
        )
    }

    private var isWideCard: Bool {
        message.kind == PigeonMessageKind.gateCard
            || message.kind == PigeonMessageKind.reportArtifact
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
        if author.isHuman {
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

    private var header: some View {
        HStack(spacing: 6) {
            if author.isHuman {
                Text(author.name)
                    .font(.caption.weight(.semibold))
                Text(HumanPresentation.shortTimestamp(message.createdAt))
                    .font(.caption2)
                    .foregroundStyle(.secondary)
                    .lineLimit(1)
            } else {
                Text(author.name)
                    .font(.caption.weight(.semibold))
                    .lineLimit(1)
                Text(MessagePresentation.kindLabel(message.kind))
                    .font(.caption2.weight(.semibold))
                    .foregroundStyle(roleColor)
                    .padding(.horizontal, 6)
                    .padding(.vertical, 2)
                    .background(roleColor.opacity(0.12), in: Capsule())
                Text(HumanPresentation.shortTimestamp(message.createdAt))
                    .font(.caption2)
                    .foregroundStyle(.secondary)
                    .lineLimit(1)
            }
        }
        .frame(maxWidth: .infinity, alignment: author.isHuman ? .trailing : .leading)
    }

    @ViewBuilder
    private var bubbleSurface: some View {
        if isWideCard {
            messageContent
                .frame(maxWidth: .infinity, alignment: .leading)
        } else {
            messageContent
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

    @ViewBuilder
    private var messageContent: some View {
        switch message.kind {
        case PigeonMessageKind.gateCard:
            if store.gate(for: message)?.kind == "risk" {
                ElevatedRiskGateCardView(store: store, message: message)
            } else {
                GateCardView(store: store, message: message)
            }
        case PigeonMessageKind.reportArtifact:
            ArtifactCardView(store: store, message: message)
        default:
            Text(plainText)
                .textSelection(.enabled)
                .fixedSize(horizontal: false, vertical: true)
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
            let heading = [engine, permission].compactMap { value in value }.joined(separator: " · ")
            lines.append(
                "派发给 \(slot)" + (heading.isEmpty ? "" : " · \(heading)") +
                    " · \(dispatch.objectiveRef)"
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

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            Text("当前会话上下文健康度")
                .font(.headline)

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

            if let telemetry, telemetry.isUsable {
                usableContent(telemetry)
            } else {
                unavailableContent(telemetry)
            }
        }
        .padding(16)
        .frame(minWidth: 300, idealWidth: 330, maxWidth: 380, alignment: .leading)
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
