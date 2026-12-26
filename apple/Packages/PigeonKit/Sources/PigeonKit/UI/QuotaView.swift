import SwiftUI

/// Global read-only quota page. Each card shows the friendly seat name, the
/// short engine name, remaining window percentages and reset countdowns.
/// An unconfigured provider is shown honestly and never gets a fabricated bar.
struct QuotaView: View {
    @ObservedObject var store: PigeonStore

    var body: some View {
        ScrollView {
            LazyVStack(alignment: .leading, spacing: 14) {
                Text("下方是各席位最近一次读取的额度快照。百分比表示剩余额度，不是账户余额。")
                    .font(.caption)
                    .foregroundStyle(.secondary)
                if let quotaError = store.quotaError {
                    ErrorLine(text: quotaError)
                }
                if store.quotas.isEmpty {
                    Text("暂无额度快照。点击刷新或稍后重试。")
                        .foregroundStyle(.secondary)
                        .padding(.vertical, 20)
                }
                ForEach(store.quotas, id: \.slot) { quota in
                    QuotaSlotCard(quota: quota, roles: store.roles)
                }
            }
            .padding()
        }
        .navigationTitle("全局额度")
        .toolbar {
            ToolbarItem(placement: .primaryAction) {
                Button {
                    Task { await store.refreshQuotas() }
                } label: {
                    Label("刷新额度", systemImage: "arrow.clockwise")
                }
                .disabled(store.connectionState.needsPairing)
            }
        }
        .task { await store.refreshQuotas() }
        .refreshable { await store.refreshQuotas() }
    }
}

private struct QuotaSlotCard: View {
    let quota: QuotaSnapshot
    let roles: [RoleProfile]

    private var seatName: String {
        HumanPresentation.roleDisplayName(slot: quota.slot, roles: roles)
    }

    private var engineName: String {
        HumanPresentation.quotaProviderDisplayName(quota.provider)
    }

    private var friendlyNote: String? {
        HumanPresentation.friendlyQuotaNote(quota.note)
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack(alignment: .center, spacing: 10) {
                RoleAvatar(slot: quota.slot, roles: roles)
                VStack(alignment: .leading, spacing: 2) {
                    Text(seatName)
                        .font(.headline)
                    Text(engineName)
                        .font(.caption)
                        .foregroundStyle(.secondary)
                }
                Spacer(minLength: 6)
                StatusPill(
                    text: quota.statusLabel,
                    color: quota.status == "ok" ? .green : (quota.isUnconfigured ? .secondary : .orange)
                )
            }

            if quota.isUnconfigured {
                Text("暂未接入")
                    .font(.title3.weight(.semibold))
                    .foregroundStyle(.secondary)
            } else if quota.windows.isEmpty {
                Text("暂无额度窗口")
                    .font(.callout)
                    .foregroundStyle(.secondary)
            } else {
                ForEach(Array(quota.windows.enumerated()), id: \.offset) { _, window in
                    QuotaWindowRow(window: window)
                }
            }

            if let friendlyNote {
                Text(friendlyNote)
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    .fixedSize(horizontal: false, vertical: true)
            }

            if let sampledAt = quota.sampledAt, !sampledAt.isEmpty {
                Text("更新于 \(HumanPresentation.shortTimestamp(sampledAt))")
                    .font(.caption2)
                    .foregroundStyle(.tertiary)
            }
        }
        .padding(14)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Color.secondary.opacity(0.06), in: RoundedRectangle(cornerRadius: 12))
        .overlay(RoundedRectangle(cornerRadius: 12).stroke(Color.secondary.opacity(0.18)))
    }
}

private struct QuotaWindowRow: View {
    let window: QuotaWindow

    private var tint: Color {
        if window.remainingPercent < 20 { return .red }
        if window.remainingPercent < 50 { return .orange }
        return .green
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 4) {
            HStack(alignment: .firstTextBaseline, spacing: 8) {
                Text(HumanPresentation.windowDisplayName(name: window.name, group: window.group))
                    .font(.callout.weight(.semibold))
                    .fixedSize(horizontal: false, vertical: true)
                Spacer(minLength: 4)
                Text("剩余 \(QuotaPresentation.remainingPercentText(window.remainingPercent))")
                    .font(.callout.monospacedDigit())
                    .foregroundStyle(tint)
                    .fixedSize(horizontal: true, vertical: false)
            }
            ProgressView(value: QuotaPresentation.progressFraction(window.remainingPercent))
                .progressViewStyle(.linear)
                .tint(tint)
            TimelineView(.periodic(from: .now, by: 30)) { context in
                Text("重置倒计时：\(QuotaPresentation.resetCountdown(resetsAt: window.resetsAt, now: context.date))")
                    .font(.caption)
                    .foregroundStyle(.secondary)
            }
        }
    }
}
