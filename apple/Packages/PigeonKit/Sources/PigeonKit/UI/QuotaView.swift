import SwiftUI

/// "额度与用量": one role card combines the cloud subscription quota with
/// read-only local context health and usage. Health is a hint only; this page
/// never switches or restarts a session automatically.
struct QuotaView: View {
    @ObservedObject var store: PigeonStore

    private var slots: [String] {
        var seen = Set<String>()
        var ordered: [String] = []
        for quota in store.quotas where seen.insert(quota.slot).inserted {
            ordered.append(quota.slot)
        }
        for item in store.telemetry where seen.insert(item.slot).inserted {
            ordered.append(item.slot)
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
        store.quotas.isEmpty && store.telemetry.isEmpty
    }

    var body: some View {
        ScrollView {
            LazyVStack(alignment: .leading, spacing: 14) {
                Text("下方按席位汇总云端订阅额度与本地上下文健康度。额度百分比表示剩余额度；上下文健康度只是只读提醒，不会自动切换会话。")
                    .font(.caption)
                    .foregroundStyle(.secondary)
                if let quotaError = store.quotaError {
                    ErrorLine(text: quotaError)
                }
                if let telemetryError = store.telemetryError {
                    ErrorLine(text: telemetryError)
                }
                if isEmpty {
                    Text("暂无额度与用量快照。点击刷新或稍后重试。")
                        .foregroundStyle(.secondary)
                        .padding(.vertical, 20)
                }
                ForEach(slots, id: \.self) { slot in
                    QuotaSlotCard(
                        slot: slot,
                        quota: store.quotas.first { quota in quota.slot == slot },
                        telemetry: store.telemetry(for: slot),
                        roles: store.roles
                    )
                }
            }
            .padding()
        }
        .navigationTitle("额度与用量")
        .toolbar {
            ToolbarItem(placement: .primaryAction) {
                Button {
                    Task { await refreshAll() }
                } label: {
                    Label("刷新额度与用量", systemImage: "arrow.clockwise")
                }
                .disabled(store.connectionState.needsPairing)
            }
        }
        .task { await refreshAll() }
        .refreshable { await refreshAll() }
    }

    private func refreshAll() async {
        async let quotas: Void = store.refreshQuotas()
        async let telemetry: Void = store.refreshTelemetry()
        _ = await (quotas, telemetry)
    }
}

private struct QuotaSlotCard: View {
    let slot: String
    let quota: QuotaSnapshot?
    let telemetry: SessionTelemetry?
    let roles: [RoleProfile]

    private var seatName: String {
        HumanPresentation.roleDisplayName(slot: slot, roles: roles)
    }

    private var engineName: String {
        if let provider = quota?.provider, !provider.isEmpty {
            return HumanPresentation.quotaProviderDisplayName(provider)
        }
        if let provider = telemetry?.provider, !provider.isEmpty {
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
            Divider()
            localSection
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
                } else if quota.windows.isEmpty {
                    Text("暂未读取到云端额度窗口")
                        .font(.callout)
                        .foregroundStyle(.secondary)
                } else {
                    ForEach(Array(quota.windows.enumerated()), id: \.offset) { _, window in
                        QuotaWindowRow(window: window)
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

    // MARK: Local context health and usage

    @ViewBuilder
    private var localSection: some View {
        VStack(alignment: .leading, spacing: 8) {
            Text("本地上下文与用量")
                .font(.caption.weight(.semibold))
                .foregroundStyle(.secondary)
            if let telemetry {
                localContent(telemetry)
            } else {
                Text("本地上下文与用量暂未采集")
                    .font(.callout)
                    .foregroundStyle(.secondary)
            }
        }
    }

    @ViewBuilder
    private func localContent(_ telemetry: SessionTelemetry) -> some View {
        if telemetry.isUsable {
            HStack(alignment: .center, spacing: 6) {
                Text("上下文健康度")
                    .font(.caption)
                    .foregroundStyle(.secondary)
                StatusPill(
                    text: HumanPresentation.contextHealthLabel(telemetry.healthTier),
                    color: healthColor(telemetry.healthTier)
                )
                Spacer(minLength: 4)
                if telemetry.status == "stale" {
                    Text("缓存")
                        .font(.caption2)
                        .foregroundStyle(.secondary)
                }
            }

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

            Text(HumanPresentation.compactionSummary(for: telemetry))
                .font(.callout)
                .fixedSize(horizontal: false, vertical: true)

            Text(healthExplanation(telemetry))
                .font(.caption)
                .foregroundStyle(.secondary)
                .fixedSize(horizontal: false, vertical: true)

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
        } else if telemetry.isUnconfigured {
            Text("本地上下文与用量暂未采集")
                .font(.callout)
                .foregroundStyle(.secondary)
        } else {
            Text("本地上下文遥测暂不可用")
                .font(.callout)
                .foregroundStyle(.secondary)
            if let note = telemetry.note, !note.isEmpty {
                Text(note)
                    .font(.caption)
                    .foregroundStyle(.tertiary)
                    .fixedSize(horizontal: false, vertical: true)
            }
        }
    }

    private func healthExplanation(_ telemetry: SessionTelemetry) -> String {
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
