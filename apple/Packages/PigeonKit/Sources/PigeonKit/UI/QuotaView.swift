import SwiftUI

/// Global read-only quota page. It shows one card per seat with remaining
/// window percentages, a live reset countdown and the source; an
/// `unconfigured` provider says "暂未接入" and is never given a fabricated bar.
struct QuotaView: View {
    @ObservedObject var store: PigeonStore

    var body: some View {
        ScrollView {
            LazyVStack(alignment: .leading, spacing: 14) {
                Text("额度为各席位的只读缓存，不参与控制链路。窗口百分比表示剩余额度，不是账户余额。")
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
                    QuotaSlotCard(quota: quota)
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

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack(alignment: .firstTextBaseline, spacing: 8) {
                Text(quota.slot.isEmpty ? "未标注席位" : quota.slot)
                    .font(.headline)
                Text(quota.provider).font(.caption).foregroundStyle(.secondary)
                Spacer()
                StatusPill(
                    text: quota.statusLabel,
                    color: quota.status == "ok" ? .green : (quota.isUnconfigured ? .secondary : .orange)
                )
            }
            if quota.isUnconfigured {
                Text("暂未接入")
                    .font(.title3.weight(.semibold))
                    .foregroundStyle(.secondary)
                if let note = quota.note, !note.isEmpty {
                    Text(note).font(.caption).foregroundStyle(.secondary)
                }
            } else if quota.windows.isEmpty {
                Text("该来源未返回窗口数据").font(.callout).foregroundStyle(.secondary)
                if let note = quota.note, !note.isEmpty {
                    Text(note).font(.caption).foregroundStyle(.secondary)
                }
            } else {
                ForEach(Array(quota.windows.enumerated()), id: \.offset) { _, window in
                    QuotaWindowRow(window: window)
                }
                if let note = quota.note, !note.isEmpty {
                    Text(note).font(.caption).foregroundStyle(.secondary)
                }
            }
            HStack(spacing: 12) {
                Text("来源：\(quota.sourceLabel)")
                if let sampledAt = quota.sampledAt, !sampledAt.isEmpty {
                    Text("采样 \(sampledAt)")
                }
                if let expiresAt = quota.expiresAt, !expiresAt.isEmpty {
                    Text("快照过期 \(expiresAt)")
                }
            }
            .font(.caption2)
            .foregroundStyle(.tertiary)
        }
        .padding(12)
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
            HStack {
                Text(window.name).font(.callout.weight(.semibold))
                Spacer()
                Text("剩余 \(QuotaPresentation.remainingPercentText(window.remainingPercent))")
                    .font(.callout.monospacedDigit())
                    .foregroundStyle(tint)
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
