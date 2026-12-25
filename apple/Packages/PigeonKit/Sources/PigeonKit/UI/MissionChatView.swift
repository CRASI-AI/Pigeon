import SwiftUI

struct MissionChatView: View {
    @ObservedObject var store: PigeonStore
    let missionID: String
    @State private var draft = ""
    @State private var confirmingKill = false

    private var mission: MissionSnapshot? {
        store.missions.first(where: { candidate in candidate.id == missionID })
    }

    private var messages: [MessageView] {
        store.messages(for: missionID)
    }

    var body: some View {
        if let mission {
            VStack(spacing: 0) {
                statusBar(mission)
                if let offline = store.offlineSummary {
                    OfflineBanner(text: offline)
                }
                StoppedBanner(store: store)
                Divider()
                messageArea
                Divider()
                composer(mission)
            }
            .navigationTitle(mission.title)
            #if os(iOS)
            .navigationBarTitleDisplayMode(.inline)
            #endif
            .alert("确认全局急停？", isPresented: $confirmingKill) {
                Button("取消", role: .cancel) {}
                Button("确认急停 Kill", role: .destructive) {
                    Task { await store.stop(reason: "client kill switch") }
                }
            } message: {
                Text("所有群立即停摆，epoch 递增，待拍板门作废。离线时不能急停，也不会缓存补发。")
            }
        } else {
            ContentUnavailableView("群不存在", systemImage: "bubble.left.and.exclamationmark.bubble.left")
        }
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
                        HStack(spacing: 4) {
                            Circle().fill(sessionColor(session)).frame(width: 6, height: 6)
                            Text(session.slot).font(.caption.weight(.semibold))
                            Text(sessionStateLabel(session.state))
                                .font(.caption2)
                                .foregroundStyle(.secondary)
                        }
                        .padding(.horizontal, 7)
                        .padding(.vertical, 3)
                        .background(Color.secondary.opacity(0.08), in: Capsule())
                    }
                }
            }
            Spacer(minLength: 4)
            Button {
                confirmingKill = true
            } label: {
                Label("Kill", systemImage: "hand.raised.fill")
                    .font(.caption.weight(.bold))
            }
            .buttonStyle(.borderedProminent)
            .tint(.red)
            .controlSize(.small)
            .disabled(store.connectionState != .online || store.isStopped || store.isStopping)
            .accessibilityLabel("全局急停 Kill")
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

    // MARK: Chat stream

    private var messageArea: some View {
        ScrollViewReader { proxy in
            ScrollView {
                LazyVStack(alignment: .leading, spacing: 10) {
                    if messages.isEmpty {
                        Text("还没有消息。可以在下方发送第一条，或等待 Harness 上报。")
                            .font(.callout)
                            .foregroundStyle(.secondary)
                            .padding(.vertical, 20)
                    }
                    ForEach(messages) { message in
                        MessageRow(store: store, message: message)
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

    // MARK: Unified composer

    private func composer(_ mission: MissionSnapshot) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            if let error = store.lastCommandErrorMessage, !error.isEmpty {
                ErrorLine(text: error)
            }
            if store.isStopped {
                Text("全局急停中：发送与审批按钮均已禁用。")
                    .font(.caption)
                    .foregroundStyle(.red)
            }
            HStack(alignment: .bottom, spacing: 8) {
                TextField("发消息到本群…（POST /v0/commands action=post）", text: $draft, axis: .vertical)
                    .textFieldStyle(.roundedBorder)
                    .lineLimit(1...4)
                    .disabled(!store.canWrite)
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
                .disabled(!store.canWrite || store.isPostingMessage
                          || draft.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
            }
            Text(store.canWrite
                 ? "将以当前 mission.rev \(mission.rev) 与唯一 msg_id 发送；以服务端回执与事件流为准。"
                 : (store.isStopped ? "停机中：输入与审批已禁用。" : "离线：输入与审批已禁用，不缓存补发。"))
                .font(.caption2)
                .foregroundStyle(.secondary)
        }
        .padding(12)
    }

    private func sendDraft() {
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

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack(spacing: 6) {
                Text(message.authorID)
                    .font(.caption.weight(.semibold))
                    .lineLimit(1)
                Text(MessagePresentation.kindLabel(message.kind))
                    .font(.caption2)
                    .foregroundStyle(.secondary)
                Spacer()
                Text(message.createdAt)
                    .font(.caption2)
                    .foregroundStyle(.tertiary)
                    .lineLimit(1)
            }
            messageContent
        }
        .padding(10)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Color.secondary.opacity(0.05), in: RoundedRectangle(cornerRadius: 10))
    }

    @ViewBuilder
    private var messageContent: some View {
        switch message.kind {
        case PigeonMessageKind.gateCard:
            GateCardView(store: store, message: message)
        case PigeonMessageKind.reportArtifact:
            ArtifactCardView(store: store, message: message)
        default:
            Text(MessagePresentation.fallbackText(for: message))
                .textSelection(.enabled)
                .frame(maxWidth: .infinity, alignment: .leading)
        }
    }
}
