import SwiftUI
#if os(iOS)
import UIKit
#endif

/// Read-only chronological history of one bound native session. The sheet is
/// shared by macOS and iOS; it never writes to provider stores and never logs
/// transcript content.
struct SessionHistorySheet: View {
    @ObservedObject var store: PigeonStore
    let missionID: String
    let slot: String
    let forwardRoles: [RoleProfile]
    let canForward: Bool
    let initialProvider: String
    let initialNativeRef: String
    let onForward: (RoleProfile, String) -> Void

    @Environment(\.dismiss) private var dismiss
    @State private var list: SessionHistoryList?
    @State private var currentLimit = 40
    @State private var loading = false
    @State private var errorMessage: String?
    @State private var scrollTarget: String?
    @State private var workspaceFileRequest: WorkspaceFilePreviewRequest?

    init(
        store: PigeonStore,
        missionID: String,
        slot: String,
        forwardRoles: [RoleProfile] = [],
        canForward: Bool = false,
        initialProvider: String = "",
        initialNativeRef: String = "",
        onForward: @escaping (RoleProfile, String) -> Void
    ) {
        self.store = store
        self.missionID = missionID
        self.slot = slot
        self.forwardRoles = forwardRoles
        self.canForward = canForward
        self.initialProvider = initialProvider
        self.initialNativeRef = initialNativeRef
        self.onForward = onForward
    }

    private var roleName: String {
        HumanPresentation.roleDisplayName(slot: slot, roles: store.roles)
    }

    private var engineName: String {
        let provider = list?.provider ?? initialProvider
        return HumanPresentation.quotaProviderDisplayName(provider)
    }

    private var nativeRefText: String {
        let raw = (list?.nativeRef.isEmpty == false ? list?.nativeRef : initialNativeRef) ?? ""
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        return trimmed.isEmpty ? "未绑定" : String(trimmed.prefix(12))
    }

    var body: some View {
        Group {
            #if os(macOS)
            VStack(spacing: 0) {
                MacSheetHeaderBar(title: "\(roleName) · 多轮记录", onClose: { dismiss() }) {
                    refreshButton
                }
                historyBody
            }
            #else
            NavigationStack {
                historyBody
                    .navigationTitle("\(roleName) · 多轮记录")
                    .navigationBarTitleDisplayMode(.inline)
                    .toolbar {
                        ToolbarItemGroup(placement: .topBarTrailing) {
                            refreshButton
                            SheetCloseButton(action: { dismiss() })
                        }
                    }
            }
            #endif
        }
        .task(id: "\(missionID)|\(slot)") {
            await reload(limit: 40)
        }
        .sheet(item: $workspaceFileRequest) { request in
            WorkspaceFilePreviewSheet(
                store: store,
                missionID: missionID,
                target: request.target,
                forwardRoles: forwardRoles,
                canForward: canForward,
                onForwardCode: { role, codeBody in
                    workspaceFileRequest = nil
                    forward(role, codeBody)
                }
            )
        }
    }

    private var historyBody: some View {
        VStack(spacing: 0) {
            infoBar
            Divider()
            content
        }
    }

    private var refreshButton: some View {
        Button {
            Task { await reload(limit: currentLimit) }
        } label: {
            Label("刷新", systemImage: "arrow.clockwise")
        }
        .disabled(loading)
        .accessibilityLabel("刷新多轮记录")
    }

    private var infoBar: some View {
        HStack(spacing: 8) {
            Label(engineName, systemImage: "cpu")
                .font(.caption.weight(.semibold))
                .lineLimit(1)
            Text("·")
                .font(.caption)
                .foregroundStyle(.tertiary)
            Text("原生会话 \(nativeRefText)")
                .font(.caption.monospaced())
                .foregroundStyle(.secondary)
                .lineLimit(1)
                .truncationMode(.middle)
            Spacer(minLength: 0)
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 8)
        .background(Color.secondary.opacity(0.04))
        .accessibilityElement(children: .combine)
    }

    @ViewBuilder
    private var content: some View {
        if loading, list == nil {
            VStack(spacing: 10) {
                ProgressView()
                Text("正在读取多轮记录…")
                    .font(.callout)
                    .foregroundStyle(.secondary)
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        } else if let errorMessage, list == nil {
            VStack(spacing: 10) {
                Image(systemName: "exclamationmark.triangle")
                    .font(.title2)
                    .foregroundStyle(.orange)
                Text(errorMessage)
                    .font(.callout)
                    .multilineTextAlignment(.center)
                    .fixedSize(horizontal: false, vertical: true)
                Button("重试") {
                    Task { await reload(limit: currentLimit) }
                }
                .buttonStyle(.borderedProminent)
            }
            .padding(24)
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        } else if let list, list.items.isEmpty {
            VStack(spacing: 10) {
                Image(systemName: "clock.arrow.circlepath")
                    .font(.title2)
                    .foregroundStyle(.secondary)
                Text("暂无可查看的多轮记录")
                    .font(.callout.weight(.semibold))
                Text(list.note ?? "该角色尚未产出可读取的本地会话记录。")
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    .multilineTextAlignment(.center)
                    .fixedSize(horizontal: false, vertical: true)
                if !list.generatedAt.isEmpty {
                    Text("读取于 \(HumanPresentation.shortTimestamp(list.generatedAt))")
                        .font(.caption2)
                        .foregroundStyle(.tertiary)
                }
            }
            .padding(24)
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        } else {
            GeometryReader { geometry in
                let containerWidth = max(geometry.size.width - 24, 0)
                ScrollViewReader { proxy in
                    ScrollView {
                        LazyVStack(alignment: .leading, spacing: 14) {
                            if let list, list.hasMore, currentLimit < 100 {
                                Button {
                                    Task { await loadEarlier() }
                                } label: {
                                    HStack(spacing: 5) {
                                        Image(systemName: "clock.arrow.circlepath")
                                        Text("加载更早记录")
                                    }
                                    .font(.caption.weight(.semibold))
                                }
                                .buttonStyle(.bordered)
                                .controlSize(.small)
                                .disabled(loading)
                                .frame(maxWidth: .infinity)
                                .accessibilityLabel("加载更早的多轮记录")
                            }
                            if let note = list?.note, !note.isEmpty {
                                Text(note)
                                    .font(.caption)
                                    .foregroundStyle(.secondary)
                                    .frame(maxWidth: .infinity, alignment: .leading)
                            }
                            ForEach(list?.items ?? []) { item in
                                SessionHistoryRow(
                                    store: store,
                                    item: item,
                                    slot: slot,
                                    containerWidth: containerWidth,
                                    forwardRoles: forwardRoles,
                                    canForward: canForward,
                                    onForward: { role, text in
                                        forward(role, text)
                                    },
                                    onOpenFileLink: { target in
                                        dismissKeyboard()
                                        workspaceFileRequest = WorkspaceFilePreviewRequest(
                                            target: target
                                        )
                                    }
                                )
                                .id(item.id)
                            }
                        }
                        .padding(12)
                        .frame(maxWidth: .infinity, alignment: .leading)
                    }
                    .overlay(alignment: .top) {
                        if loading, list != nil {
                            ProgressView()
                                .controlSize(.small)
                                .padding(6)
                                .background(.regularMaterial, in: Capsule())
                        }
                    }
                    .onChange(of: scrollTarget) { _, target in
                        guard let target else { return }
                        Task { @MainActor in
                            try? await Task.sleep(nanoseconds: 60_000_000)
                            withAnimation(.easeOut(duration: 0.18)) {
                                proxy.scrollTo(target, anchor: .bottom)
                            }
                        }
                    }
                }
            }
        }
    }

    @MainActor
    private func reload(limit: Int) async {
        let bounded = max(1, min(limit, 100))
        loading = true
        errorMessage = nil
        let result = await store.loadSessionHistory(
            missionID: missionID, slot: slot, limit: bounded
        )
        loading = false
        if let result {
            list = result
            currentLimit = bounded
            if let lastID = result.items.last?.id {
                scrollTarget = lastID
            }
        } else {
            errorMessage = store.sessionHistoryError ?? "暂时无法读取多轮记录"
        }
    }

    @MainActor
    private func loadEarlier() async {
        let next = min(currentLimit + 40, 100)
        guard next > currentLimit else { return }
        await reload(limit: next)
    }

    private func forward(_ role: RoleProfile, _ text: String) {
        guard canForward else { return }
        let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return }
        dismiss()
        onForward(role, text)
    }

    private func dismissKeyboard() {
        #if os(iOS)
        UIApplication.shared.sendAction(
            #selector(UIResponder.resignFirstResponder), to: nil, from: nil, for: nil
        )
        #endif
    }
}

private struct SessionHistoryRow: View {
    @ObservedObject var store: PigeonStore
    let item: SessionHistoryItem
    let slot: String
    let containerWidth: CGFloat
    let forwardRoles: [RoleProfile]
    let canForward: Bool
    let onForward: (RoleProfile, String) -> Void
    let onOpenFileLink: (WorkspaceFileLinkTarget) -> Void

    private let avatarSize: CGFloat = 26
    private let avatarGap: CGFloat = 8

    private var roleName: String {
        HumanPresentation.roleDisplayName(slot: slot, roles: store.roles)
    }

    private var roleColor: Color {
        HumanPresentation.roleTone(slot: slot, roles: store.roles).color
    }

    private var timestampText: String? {
        guard let createdAt = item.createdAt, !createdAt.isEmpty else { return nil }
        return HumanPresentation.shortTimestamp(createdAt)
    }

    private var maxBubbleWidth: CGFloat {
        let available = max(containerWidth, 0)
        if item.isUser {
            return min(available * 0.78, 560)
        }
        let reserved = avatarSize + avatarGap
        return min(available * 0.86, 640, max(available - reserved, 0))
    }

    var body: some View {
        if item.isUser {
            userRow
        } else {
            assistantRow
        }
    }

    private var userRow: some View {
        VStack(alignment: .trailing, spacing: 5) {
            HStack(spacing: 6) {
                Text("我")
                    .font(.caption.weight(.semibold))
                if let timestampText {
                    Text(timestampText)
                        .font(.caption2)
                        .foregroundStyle(.secondary)
                        .lineLimit(1)
                }
            }
            VStack(alignment: .leading, spacing: 6) {
                Text(item.content)
                    .font(.callout)
                    .textSelection(.enabled)
                    .fixedSize(horizontal: false, vertical: true)
                if item.truncated {
                    truncatedNote
                }
                HStack(spacing: 8) {
                    Spacer(minLength: 0)
                    PigeonCopyButton(text: item.content)
                }
            }
            .padding(.horizontal, 12)
            .padding(.vertical, 9)
            .background(
                Color.orange.opacity(0.14),
                in: RoundedRectangle(cornerRadius: 14, style: .continuous)
            )
            .overlay(
                RoundedRectangle(cornerRadius: 14, style: .continuous)
                    .stroke(Color.orange.opacity(0.28), lineWidth: 1)
            )
        }
        .frame(width: maxBubbleWidth, alignment: .trailing)
        .frame(maxWidth: .infinity, alignment: .trailing)
    }

    private var assistantRow: some View {
        HStack(alignment: .top, spacing: avatarGap) {
            RoleAvatar(slot: slot, roles: store.roles)
            VStack(alignment: .leading, spacing: 5) {
                HStack(spacing: 6) {
                    Text(roleName)
                        .font(.caption.weight(.semibold))
                        .lineLimit(1)
                    if let timestampText {
                        Text(timestampText)
                            .font(.caption2)
                            .foregroundStyle(.secondary)
                            .lineLimit(1)
                    }
                }
                VStack(alignment: .leading, spacing: 6) {
                    MarkdownMessageView(
                        item.content,
                        roleDisplayName: { candidate in
                            HumanPresentation.roleDisplayName(
                                slot: candidate, roles: store.roles
                            )
                        },
                        forwardRoles: forwardRoles,
                        canForward: canForward,
                        onForwardCode: { role, code in
                            onForward(role, code)
                        },
                        onOpenFileLink: onOpenFileLink
                    )
                    .textSelection(.enabled)
                    if item.truncated {
                        truncatedNote
                    }
                    HStack(spacing: 8) {
                        PigeonCopyButton(text: item.content)
                        if canForward, !forwardRoles.isEmpty {
                            quickForwardMenu
                        }
                        Spacer(minLength: 0)
                    }
                }
                .padding(.horizontal, 12)
                .padding(.vertical, 9)
                .background(
                    roleColor.opacity(0.08),
                    in: RoundedRectangle(cornerRadius: 14, style: .continuous)
                )
                .overlay(
                    RoundedRectangle(cornerRadius: 14, style: .continuous)
                        .stroke(roleColor.opacity(0.20), lineWidth: 1)
                )
            }
            .frame(width: maxBubbleWidth, alignment: .leading)
            Spacer(minLength: 0)
        }
        .frame(maxWidth: .infinity, alignment: .leading)
    }

    private var truncatedNote: some View {
        Label("单条内容较长，此处显示前 16 KB", systemImage: "info.circle")
            .font(.caption2)
            .foregroundStyle(.secondary)
            .fixedSize(horizontal: false, vertical: true)
    }

    private var quickForwardMenu: some View {
        Menu {
            ForEach(forwardRoles) { role in
                Button {
                    onForward(role, item.content)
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
                .lineLimit(1)
                .fixedSize(horizontal: true, vertical: false)
                .foregroundStyle(.secondary)
                .padding(.horizontal, 8)
                .padding(.vertical, 4)
                .background(Color.secondary.opacity(0.10), in: Capsule())
                .overlay(
                    Capsule().stroke(Color.secondary.opacity(0.18), lineWidth: 1)
                )
        }
        .menuIndicator(.hidden)
        .fixedSize(horizontal: true, vertical: false)
        .disabled(!canForward)
        .help("把这条助手回复填入底部输入栏并选择转派角色，不会直接发送")
        .accessibilityLabel("转派这条助手回复给其他角色")
    }
}
