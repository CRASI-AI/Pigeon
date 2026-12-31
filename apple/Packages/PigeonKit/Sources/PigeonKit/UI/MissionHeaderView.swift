import SwiftUI

/// Persistent mission chrome: connection light, active-session capsules with
/// kill switch, session feedback, archived/offline banners and the global
/// stopped banner. One header per page observes the store; the timeline and
/// message rows never do.
struct MissionHeaderView: View {
    @ObservedObject var store: PigeonStore
    let mission: MissionSnapshot
    let sessionFeedback: String?
    @Binding var telemetryPopoverTarget: MissionSessionTelemetryTarget?
    let onRequestKill: () -> Void
    let onRequestBindSession: () -> Void
    let onDismissKeyboard: () -> Void
    let onOpenHistory: (String) -> Void
    let onRetry: () -> Void
    let onDismissFeedback: () -> Void

    private var isArchived: Bool {
        mission.state == "archived"
    }

    var body: some View {
        VStack(spacing: 0) {
            statusBar(mission)
            if let sessionFeedback {
                sessionFeedbackBanner(sessionFeedback)
            }
            if mission.state == "archived" {
                archivedBanner
            }
            if let offline = store.offlineSummary {
                OfflineBanner(
                    text: offline,
                    isReconnecting: store.connectionState == .connecting,
                    onRetry: onRetry
                )
            }
            StoppedBanner(store: store)
        }
    }

    // MARK: Thin persistent status bar

    private func statusBar(_ mission: MissionSnapshot) -> some View {
        let sessions = store.sessions(for: mission.id)
        return HStack(spacing: 8) {
            ConnectionLight(state: store.connectionState)
                .help(store.connectionLabel)
                .accessibilityLabel(store.connectionLabel)
            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 6) {
                    if sessions.isEmpty {
                        Button {
                            onDismissKeyboard()
                            onRequestBindSession()
                        } label: {
                            Text("+ 关联会话")
                                .font(.caption.weight(.semibold))
                                .lineLimit(1)
                                .fixedSize(horizontal: true, vertical: false)
                                .padding(.horizontal, 9)
                                .padding(.vertical, 4)
                                .foregroundStyle(
                                    store.connectionState == .online && !isArchived
                                        ? Color.blue : Color.secondary
                                )
                                .background(Color.blue.opacity(0.10), in: Capsule())
                        }
                        .buttonStyle(.plain)
                        .disabled(store.connectionState != .online || isArchived)
                        .accessibilityLabel("关联或新建会话")
                        .help("关联或新建会话")
                    } else {
                        ForEach(sessions) { session in
                            sessionTelemetryCapsule(session, missionID: mission.id)
                        }
                    }
                }
                .padding(.vertical, 1)
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            .layoutPriority(1)
            Button {
                onRequestKill()
            } label: {
                Label("急停", systemImage: "hand.raised.fill")
                    .font(.caption.weight(.bold))
                    .lineLimit(1)
                    .fixedSize(horizontal: true, vertical: false)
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

    private func sessionFeedbackBanner(_ text: String) -> some View {
        HStack(spacing: 8) {
            Image(systemName: "checkmark.circle.fill")
            Text(text)
                .font(.callout.weight(.semibold))
                .fixedSize(horizontal: false, vertical: true)
            Spacer(minLength: 0)
            Button {
                onDismissFeedback()
            } label: {
                Image(systemName: "xmark")
                    .font(.caption.weight(.bold))
            }
            .buttonStyle(.plain)
            .accessibilityLabel("关闭提示")
        }
        .foregroundStyle(.green)
        .padding(.horizontal, 12)
        .padding(.vertical, 8)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Color.green.opacity(0.12))
        .overlay(alignment: .bottom) { Divider() }
        .accessibilityElement(children: .combine)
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
    private func sessionTelemetryCapsule(
        _ session: SessionSnapshot,
        missionID: String
    ) -> some View {
        let tone = HumanPresentation.roleTone(slot: session.slot, roles: store.roles)
        let roleName = HumanPresentation.roleDisplayName(slot: session.slot, roles: store.roles)
        let telemetry = store.missionTelemetry(missionID: missionID, slot: session.slot)
        Button {
            onDismissKeyboard()
            telemetryPopoverTarget = MissionSessionTelemetryTarget(id: session.id)
        } label: {
            HStack(spacing: 4) {
                Circle().fill(sessionColor(session)).frame(width: 6, height: 6)
                Text(roleName)
                    .font(.caption.weight(.semibold))
                Text(sessionStateLabel(session.state))
                    .font(.caption2)
                    .foregroundStyle(.secondary)
                if let telemetry, telemetry.isUsable {
                    Circle()
                        .fill(MissionTelemetryHealthColor.color(for: telemetry.healthTier))
                        .frame(width: 5, height: 5)
                    Text(missionSessionCapsuleText(telemetry))
                        .font(.caption2.monospacedDigit())
                        .foregroundStyle(
                            MissionTelemetryHealthColor.color(for: telemetry.healthTier)
                        )
                        .lineLimit(1)
                        .fixedSize(horizontal: true, vertical: false)
                }
            }
            .padding(.horizontal, 7)
            .padding(.vertical, 3)
            .background(tone.color.opacity(0.10), in: Capsule())
            .contentShape(Capsule())
        }
        .buttonStyle(.plain)
        .fixedSize(horizontal: true, vertical: false)
        #if os(macOS)
        .popover(
            isPresented: telemetryPopoverBinding(for: session.id),
            attachmentAnchor: .rect(.bounds),
            arrowEdge: .bottom
        ) {
            MissionSessionContextPopover(
                store: store, missionID: missionID, sessionID: session.id,
                onOpenHistory: {
                    onOpenHistory(session.id)
                }
            )
        }
        #endif
        .accessibilityLabel("\(roleName) 当前会话上下文健康度")
        .help("点击查看 \(roleName) 当前会话上下文健康度")
    }

    private func telemetryPopoverBinding(for sessionID: String) -> Binding<Bool> {
        Binding(
            get: { telemetryPopoverTarget?.id == sessionID },
            set: { isPresented in
                if !isPresented, telemetryPopoverTarget?.id == sessionID {
                    telemetryPopoverTarget = nil
                }
            }
        )
    }

    /// Capsule text for one active mission session. Keeps the context
    /// occupancy (percent when a window is known, otherwise compact tokens)
    /// and always names the explicit compaction count, including 压0.
    private func missionSessionCapsuleText(_ telemetry: SessionTelemetry) -> String {
        guard telemetry.isUsable else { return "" }
        var parts: [String] = []
        if let percent = telemetry.contextUsedPercent {
            parts.append(HumanPresentation.contextPercentText(percent))
        } else if telemetry.contextUsedTokens > 0 {
            parts.append(HumanPresentation.compactTokenCount(telemetry.contextUsedTokens))
        }
        parts.append("压\(telemetry.compactionCount)")
        return parts.joined(separator: " · ")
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
}
