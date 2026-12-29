import SwiftUI

/// "全局额度": one card per bound engine showing only the cloud subscription
/// quota windows returned by the Hub. Local context health and usage belong to
/// each mission's own active session and never appear on this global page.
struct QuotaView: View {
    @ObservedObject var store: PigeonStore

    private var slots: [String] {
        var seen = Set<String>()
        var ordered: [String] = []
        for quota in store.quotas where seen.insert(quota.slot).inserted {
            ordered.append(quota.slot)
        }
        let roleOrder = Dictionary(
            uniqueKeysWithValues: store.roles.map { role in (role.slot, role.sortOrder) }
        )
        return ordered.sorted { lhs, rhs in
            let left = roleOrder[lhs] ?? Int.max
            let right = roleOrder[rhs] ?? Int.max
            if left != right { return left < right }
            return lhs < rhs
        }
    }

    private var isEmpty: Bool {
        store.quotas.isEmpty
    }

    var body: some View {
        ScrollView {
            LazyVStack(alignment: .leading, spacing: 14) {
                Text("下方按角色展示各绑定引擎的云端订阅额度。百分比表示剩余额度，进度条与重置倒计时来自云端额度窗口。")
                    .font(.caption)
                    .foregroundStyle(.secondary)
                if let quotaError = store.quotaError {
                    ErrorLine(text: quotaError)
                }
                if isEmpty {
                    Text("暂无云端订阅额度快照。点击刷新或稍后重试。")
                        .foregroundStyle(.secondary)
                        .padding(.vertical, 20)
                }
                ForEach(slots, id: \.self) { slot in
                    QuotaSlotCard(
                        slot: slot,
                        quota: store.quotas.first { quota in quota.slot == slot },
                        roles: store.roles
                    )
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
                    Label("刷新全局额度", systemImage: "arrow.clockwise")
                }
                .disabled(store.connectionState.needsPairing)
            }
        }
        .task { await store.refreshQuotas() }
        .refreshable { await store.refreshQuotas() }
    }
}

private struct QuotaSlotCard: View {
    let slot: String
    let quota: QuotaSnapshot?
    let roles: [RoleProfile]

    private var seatName: String {
        HumanPresentation.roleDisplayName(slot: slot, roles: roles)
    }

    private var engineName: String {
        if let provider = quota?.provider, !provider.isEmpty {
            return HumanPresentation.quotaProviderDisplayName(provider)
        }
        return "未知引擎"
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack(alignment: .center, spacing: 10) {
                RoleAvatar(slot: slot, roles: roles)
                VStack(alignment: .leading, spacing: 2) {
                    Text(seatName)
                        .font(.headline)
                    Text(engineName)
                        .font(.caption)
                        .foregroundStyle(.secondary)
                }
                Spacer(minLength: 6)
                if let quota {
                    StatusPill(
                        text: quota.statusLabel,
                        color: quota.status == "ok" ? .green : (quota.isUnconfigured ? .secondary : .orange)
                    )
                }
            }

            cloudSection
        }
        .padding(14)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Color.secondary.opacity(0.06), in: RoundedRectangle(cornerRadius: 12))
        .overlay(RoundedRectangle(cornerRadius: 12).stroke(Color.secondary.opacity(0.18)))
    }

    // MARK: Cloud subscription quota

    @ViewBuilder
    private var cloudSection: some View {
        VStack(alignment: .leading, spacing: 8) {
            Text("云端订阅额度")
                .font(.caption.weight(.semibold))
                .foregroundStyle(.secondary)
            if let quota {
                if quota.isUnconfigured {
                    Text("云端订阅额度暂未开放")
                        .font(.callout.weight(.semibold))
                        .foregroundStyle(.secondary)
                } else {
                    if let balance = quota.balance {
                        HStack(alignment: .firstTextBaseline, spacing: 8) {
                            Text("官方余额")
                                .font(.callout.weight(.semibold))
                            Spacer(minLength: 8)
                            Text(HumanPresentation.quotaBalanceText(balance, currency: quota.currency))
                                .font(.callout.weight(.semibold).monospacedDigit())
                                .foregroundStyle(.primary)
                                .fixedSize(horizontal: true, vertical: false)
                        }
                        .padding(10)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .background(Color.secondary.opacity(0.08), in: RoundedRectangle(cornerRadius: 8))
                    }
                    if quota.windows.isEmpty {
                        if quota.balance == nil {
                            Text("暂未读取到云端额度窗口")
                                .font(.callout)
                                .foregroundStyle(.secondary)
                        }
                    } else {
                        ForEach(Array(quota.windows.enumerated()), id: \.offset) { _, window in
                            QuotaWindowRow(window: window)
                        }
                    }
                }
                if let friendlyNote = HumanPresentation.friendlyQuotaNote(quota.note) {
                    Text(friendlyNote)
                        .font(.caption)
                        .foregroundStyle(.secondary)
                        .fixedSize(horizontal: false, vertical: true)
                }
                if let sampledAt = quota.sampledAt, !sampledAt.isEmpty {
                    Text("云端更新于 \(HumanPresentation.shortTimestamp(sampledAt))")
                        .font(.caption2)
                        .foregroundStyle(.tertiary)
                }
            } else {
                Text("云端订阅额度暂未取得")
                    .font(.callout)
                    .foregroundStyle(.secondary)
            }
        }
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
