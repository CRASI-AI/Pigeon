import SwiftUI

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

/// Global kill-switch banner. It states the current epoch and gates the rearm
/// action behind an explicit confirmation; the server still requires the
/// current epoch + control revision.
struct StoppedBanner: View {
    @ObservedObject var store: PigeonStore
    @State private var confirmingRearm = false

    var body: some View {
        if let control = store.control, control.stopped {
            HStack(alignment: .center, spacing: 12) {
                Image(systemName: "hand.raised.fill")
                    .foregroundStyle(.red)
                VStack(alignment: .leading, spacing: 2) {
                    Text("全局已急停 · epoch \(control.epoch)")
                        .font(.headline)
                    Text("所有群停摆；待拍板门已作废。恢复后不会重新打开旧门。")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                }
                Spacer(minLength: 8)
                Button("确认恢复 rearm") { confirmingRearm = true }
                    .buttonStyle(.borderedProminent)
                    .tint(.orange)
                    .disabled(!store.connectionState.isOnline || store.isRearming)
            }
            .padding(12)
            .background(Color.red.opacity(0.12), in: RoundedRectangle(cornerRadius: 10))
            .overlay(RoundedRectangle(cornerRadius: 10).stroke(Color.red.opacity(0.35)))
            .padding(.horizontal, 12)
            .padding(.vertical, 6)
            .alert("确认恢复 rearm？", isPresented: $confirmingRearm) {
                Button("取消", role: .cancel) {}
                Button("恢复运行（epoch \(control.epoch)）") {
                    Task { await store.rearm() }
                }
            } message: {
                Text("将携带当前 epoch \(control.epoch) 与 control.rev \(control.rev) 请求服务端解除全局停机。")
            }
        }
    }
}

struct OfflineBanner: View {
    let text: String

    var body: some View {
        HStack(spacing: 8) {
            Image(systemName: "wifi.slash")
            Text(text).font(.callout.weight(.semibold))
            Spacer()
            Text("写操作已禁用 · 不缓存补发")
                .font(.caption)
                .foregroundStyle(.secondary)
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
