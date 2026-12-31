import SwiftUI

/// Identifies the active-session telemetry popover target. Owned by
/// `MissionChatView` and bound into the header's session capsules.
struct MissionSessionTelemetryTarget: Identifiable, Equatable {
    let id: String
}

/// Single source of truth for context-health colors, shared by the header's
/// active-session capsules and the telemetry popover. Unknown tiers read as
/// secondary so an unrecognised value is never presented as healthy.
enum MissionTelemetryHealthColor {
    static func color(for tier: String) -> Color {
        switch tier {
        case TelemetryHealthTier.healthy.rawValue: return .green
        case TelemetryHealthTier.attention.rawValue: return .orange
        case TelemetryHealthTier.recommended.rawValue: return .red
        default: return .secondary
        }
    }
}

/// Lightweight content for one active seat capsule. All values are read from
/// the store at render time so the popover follows the latest telemetry.
struct MissionSessionContextPopover: View {
    @ObservedObject var store: PigeonStore
    let missionID: String
    let sessionID: String
    let onOpenHistory: () -> Void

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

    private var mountedNativeRef: String? {
        let raw = (session?.nativeRef ?? telemetry?.nativeRef ?? "")
            .trimmingCharacters(in: .whitespacesAndNewlines)
        return raw.isEmpty ? nil : raw
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            #if os(macOS)
            Text("当前会话上下文健康度")
                .font(.headline)
            #endif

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

            if mountedNativeRef != nil {
                Button {
                    onOpenHistory()
                } label: {
                    HStack(spacing: 6) {
                        Image(systemName: "clock.arrow.circlepath")
                        Text("查看多轮记录")
                    }
                    .font(.callout.weight(.semibold))
                    .frame(maxWidth: .infinity)
                    .padding(.vertical, 7)
                }
                .buttonStyle(.borderedProminent)
                .accessibilityLabel("查看多轮记录")
                .help("只读查看该角色已绑定原生会话的多轮历史")
            }

            if let telemetry, telemetry.isUsable {
                usableContent(telemetry)
            } else {
                unavailableContent(telemetry)
            }
        }
        .padding(16)
        #if os(macOS)
        .frame(minWidth: 300, idealWidth: 330, maxWidth: 380, alignment: .leading)
        #else
        .frame(maxWidth: .infinity, alignment: .leading)
        #endif
    }

    @ViewBuilder
    private func usableContent(_ telemetry: SessionTelemetry) -> some View {
        VStack(alignment: .leading, spacing: 10) {
            if telemetry.contextWindow > 0, telemetry.contextUsedPercent != nil {
                ProgressView(value: telemetry.contextFraction ?? 0)
                    .progressViewStyle(.linear)
                    .tint(MissionTelemetryHealthColor.color(for: telemetry.healthTier))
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
                    color: MissionTelemetryHealthColor.color(for: telemetry.healthTier)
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
}
