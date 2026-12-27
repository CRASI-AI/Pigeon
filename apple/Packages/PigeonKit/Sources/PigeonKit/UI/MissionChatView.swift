import SwiftUI

struct MissionChatView: View {
    @ObservedObject var store: PigeonStore
    let missionID: String
    @Environment(\.dismiss) private var dismiss
    @State private var draft = ""
    @State private var confirmingKill = false
    @State private var confirmingArchive = false
    @State private var confirmingDelete = false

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
                        let tone = HumanPresentation.roleTone(slot: session.slot, roles: store.roles)
                        let telemetry = store.telemetry(for: session.slot)
                        let capsule = telemetry.flatMap { item in
                            HumanPresentation.telemetryCapsuleText(for: item)
                        }
                        HStack(spacing: 4) {
                            Circle().fill(sessionColor(session)).frame(width: 6, height: 6)
                            Text(HumanPresentation.roleDisplayName(slot: session.slot, roles: store.roles))
                                .font(.caption.weight(.semibold))
                            Text(sessionStateLabel(session.state))
                                .font(.caption2)
                                .foregroundStyle(.secondary)
                            if let telemetry, telemetry.isUsable {
                                Circle()
                                    .fill(telemetryHealthColor(telemetry.healthTier))
                                    .frame(width: 5, height: 5)
                                if let capsule {
                                    Text(capsule)
                                        .font(.caption2.monospacedDigit())
                                        .foregroundStyle(telemetryHealthColor(telemetry.healthTier))
                                        .lineLimit(1)
                                        .fixedSize(horizontal: true, vertical: false)
                                }
                            }
                        }
                        .padding(.horizontal, 7)
                        .padding(.vertical, 3)
                        .background(tone.color.opacity(0.10), in: Capsule())
                        .fixedSize(horizontal: true, vertical: false)
                    }
                }
            }
            Spacer(minLength: 4)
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
            GateCardView(store: store, message: message)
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
            return "派发给 \(slot) · \(dispatch.objectiveRef)"
        }
        return MessagePresentation.fallbackText(for: message)
    }
}
