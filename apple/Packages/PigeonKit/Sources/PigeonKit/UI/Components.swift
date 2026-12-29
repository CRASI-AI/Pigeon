import SwiftUI
#if os(macOS)
import AppKit
#elseif os(iOS)
import UIKit
#endif

/// Cross-platform one-shot plain-text clipboard helper. Message and code
/// copying never parses or evaluates the copied content.
@MainActor
enum PigeonClipboard {
    static func copy(_ text: String) {
        #if os(macOS)
        let pasteboard = NSPasteboard.general
        pasteboard.clearContents()
        pasteboard.setString(text, forType: .string)
        #elseif os(iOS)
        UIPasteboard.general.string = text
        #endif
    }
}

/// Compact copy button that briefly confirms the copy without shifting the
/// surrounding action row. Both icon and title live in one explicit HStack.
struct PigeonCopyButton: View {
    let text: String
    var title: String = "复制"
    var copiedTitle: String = "已复制 ✓"
    var tint: Color = .secondary

    @State private var copied = false
    @State private var resetTask: Task<Void, Never>?

    init(
        text: String,
        title: String = "复制",
        copiedTitle: String = "已复制 ✓",
        tint: Color = .secondary
    ) {
        self.text = text
        self.title = title
        self.copiedTitle = copiedTitle
        self.tint = tint
    }

    var body: some View {
        Button {
            PigeonClipboard.copy(text)
            copied = true
            resetTask?.cancel()
            resetTask = Task { @MainActor in
                try? await Task.sleep(nanoseconds: 1_500_000_000)
                guard !Task.isCancelled else { return }
                copied = false
            }
        } label: {
            HStack(spacing: 3) {
                Image(systemName: copied ? "checkmark" : "doc.on.doc")
                    .font(.caption2.weight(.semibold))
                Text(copied ? copiedTitle : title)
                    .font(.caption2.weight(.semibold))
                    .lineLimit(1)
                    .fixedSize(horizontal: true, vertical: false)
            }
            .foregroundStyle(copied ? Color.green : tint)
            .padding(.horizontal, 8)
            .padding(.vertical, 4)
            .background(
                (copied ? Color.green : tint).opacity(copied ? 0.14 : 0.10),
                in: Capsule()
            )
            .overlay(
                Capsule().stroke(
                    (copied ? Color.green : tint).opacity(0.20),
                    lineWidth: 1
                )
            )
            .contentShape(Capsule())
        }
        .buttonStyle(.plain)
        .fixedSize(horizontal: true, vertical: false)
        .accessibilityLabel(copied ? "已复制" : title)
        .onDisappear { resetTask?.cancel() }
    }
}

struct StatusPill: View {
    let text: String
    let color: Color

    var body: some View {
        Text(text)
            .font(.caption.weight(.semibold))
            .padding(.horizontal, 8)
            .padding(.vertical, 3)
            .foregroundStyle(color)
            .background(color.opacity(0.14), in: Capsule())
    }
}

struct PendingGateBadge: View {
    let count: Int

    var body: some View {
        if count > 0 {
            StatusPill(text: "待拍板 \(count)", color: .orange)
        }
    }
}

struct StoppedBadge: View {
    var body: some View {
        StatusPill(text: "已急停", color: .red)
    }
}

extension RoleTone {
    var color: Color {
        switch self {
        case .indigo: return .indigo
        case .purple: return .purple
        case .orange: return .orange
        case .teal: return .teal
        case .blue: return .blue
        case .pink: return .pink
        case .green: return .green
        }
    }
}

/// Small role avatar used beside incoming messages and quota cards.
struct RoleAvatar: View {
    let slot: String
    var roles: [RoleProfile] = []

    var body: some View {
        Text(HumanPresentation.roleBadgeLetter(slot: slot, roles: roles))
            .font(.system(size: 12, weight: .bold, design: .rounded))
            .foregroundStyle(.white)
            .frame(width: 26, height: 26)
            .background(HumanPresentation.roleTone(slot: slot, roles: roles).color, in: Circle())
            .overlay(Circle().stroke(Color.white.opacity(0.22), lineWidth: 1))
            .accessibilityHidden(true)
    }
}

/// Global pause banner. The server still requires an explicit confirmation
/// before all groups can run again.
struct StoppedBanner: View {
    @ObservedObject var store: PigeonStore
    @State private var confirmingRearm = false

    var body: some View {
        if store.control?.stopped == true {
            HStack(alignment: .center, spacing: 12) {
                Image(systemName: "hand.raised.fill")
                    .foregroundStyle(.red)
                VStack(alignment: .leading, spacing: 2) {
                    Text("全局已急停")
                        .font(.headline)
                    Text("所有群已暂停；急停前未拍板的审批已自动作废。")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                }
                Spacer(minLength: 8)
                Button("恢复运行") { confirmingRearm = true }
                    .buttonStyle(.borderedProminent)
                    .tint(.orange)
                    .disabled(!store.connectionState.isOnline || store.isRearming)
            }
            .padding(12)
            .background(Color.red.opacity(0.12), in: RoundedRectangle(cornerRadius: 10))
            .overlay(RoundedRectangle(cornerRadius: 10).stroke(Color.red.opacity(0.35)))
            .padding(.horizontal, 12)
            .padding(.vertical, 6)
            .alert("恢复运行？", isPresented: $confirmingRearm) {
                Button("取消", role: .cancel) {}
                Button("恢复运行") {
                    Task { await store.rearm() }
                }
            } message: {
                Text("恢复后，所有群可以继续运行；之前作废的审批不会重新打开。")
            }
        }
    }
}

struct OfflineBanner: View {
    let text: String

    private var detail: String {
        let prefix = "离线 · "
        if text.hasPrefix(prefix) {
            return String(text.dropFirst(prefix.count))
        }
        return text
    }

    var body: some View {
        HStack(alignment: .center, spacing: 8) {
            Image(systemName: "wifi.slash")
            VStack(alignment: .leading, spacing: 1) {
                Text("离线中 · 暂不可发送或拍板")
                    .font(.callout.weight(.semibold))
                if !detail.isEmpty {
                    Text(detail)
                        .font(.caption2)
                        .foregroundStyle(.secondary)
                        .lineLimit(1)
                }
            }
            Spacer(minLength: 0)
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 6)
        .background(Color.orange.opacity(0.16))
    }
}

struct ConnectionLight: View {
    let state: PigeonConnectionState

    private var color: Color {
        switch state {
        case .online: return .green
        case .connecting: return .orange
        case .offline: return .orange
        case .revoked: return .red
        case .unpaired: return .gray
        }
    }

    var body: some View {
        Circle().fill(color).frame(width: 9, height: 9)
            .accessibilityLabel(state.isOnline ? "在线" : "离线")
    }
}

struct ErrorLine: View {
    let text: String?

    var body: some View {
        if let text, !text.isEmpty {
            Text(text)
                .font(.caption)
                .foregroundStyle(.red)
                .frame(maxWidth: .infinity, alignment: .leading)
        }
    }
}
