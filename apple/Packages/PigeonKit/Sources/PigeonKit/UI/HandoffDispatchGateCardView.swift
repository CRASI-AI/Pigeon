import SwiftUI

/// Presentation-only decoding for a cross-role dispatch proposal. The wire
/// format first shipped these values inside the existing `question`, `reason`
/// and `proposal_ref` gate fields; optional dedicated fields are preferred
/// when a newer Hub provides them. Old gate cards keep decoding unchanged.
enum HandoffDispatchPresentation {
    private static let metadataPrefix = "handoff_dispatch|"

    private static func nonEmpty(_ value: String?) -> String? {
        guard let value else { return nil }
        let trimmed = value.trimmingCharacters(in: .whitespacesAndNewlines)
        return trimmed.isEmpty ? nil : trimmed
    }

    static func metadataFields(from raw: String?) -> [String: String] {
        guard let raw, raw.hasPrefix(metadataPrefix) else { return [:] }
        var fields: [String: String] = [:]
        for part in raw.split(separator: "|", omittingEmptySubsequences: true) {
            let pair = part.split(separator: "=", maxSplits: 1, omittingEmptySubsequences: false)
            guard pair.count == 2 else { continue }
            let key = String(pair[0])
            let value = String(pair[1])
            fields[key] = value == "-" ? "" : value
        }
        return fields
    }

    private static func field(_ name: String, in gate: GateSnapshot) -> String? {
        nonEmpty(metadataFields(from: gate.proposalRef)[name])
    }

    static func targetSlot(for gate: GateSnapshot) -> String {
        nonEmpty(gate.targetSlot) ?? field("target_slot", in: gate) ?? ""
    }

    static func targetProvider(for gate: GateSnapshot) -> String {
        nonEmpty(gate.targetProvider) ?? field("target_provider", in: gate) ?? ""
    }

    static func sessionMode(for gate: GateSnapshot) -> String {
        nonEmpty(gate.sessionMode) ?? field("session_mode", in: gate) ?? "resume"
    }

    static func permissionTier(for gate: GateSnapshot) -> String {
        nonEmpty(gate.permissionTier) ?? field("permission_tier", in: gate) ?? "readonly"
    }

    static func sourceSlot(for gate: GateSnapshot) -> String {
        nonEmpty(gate.sourceSlot) ?? field("source_slot", in: gate) ?? ""
    }

    static func nativeRef(for gate: GateSnapshot) -> String {
        nonEmpty(gate.nativeRef) ?? field("native_ref", in: gate) ?? ""
    }

    static func taskSummary(for gate: GateSnapshot) -> String {
        nonEmpty(gate.taskSummary) ?? nonEmpty(gate.question) ?? "跨角色派发提案"
    }

    static func fullPrompt(for gate: GateSnapshot) -> String {
        nonEmpty(gate.promptPreview) ?? gate.reason ?? ""
    }

    static func targetLabel(slot: String, provider: String, roles: [RoleProfile]) -> String {
        let slotName = nonEmpty(slot).map { value in
            HumanPresentation.roleDisplayName(slot: value, roles: roles)
        } ?? "未知角色"
        guard let provider = nonEmpty(provider) else { return slotName }
        return "\(slotName) · \(HumanPresentation.quotaProviderDisplayName(provider))"
    }

    static func sessionModeLabel(_ mode: String) -> String {
        switch mode.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() {
        case "new": return "新开干净会话"
        case "resume", "": return "续接当前会话"
        default: return mode
        }
    }

    static func permissionLabel(_ tier: String) -> String {
        switch tier.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() {
        case "readonly", "": return "只读"
        case "workspace": return "工作区读写"
        case "elevated_once": return "单次提权"
        default: return tier
        }
    }

    static func permissionIsElevated(_ tier: String) -> Bool {
        tier.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() == "elevated_once"
    }

    static func permissionIsWritable(_ tier: String) -> Bool {
        let value = tier.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        return value == "workspace" || value == "elevated_once"
    }
}

/// Blue/indigo cross-role dispatch proposal card. It never predicts a
/// decision: the human reviews the full prompt and approves once, which turns
/// the gate into a consumed, independently tracked dispatch operation.
struct HandoffDispatchGateCardView: View {
    @ObservedObject var store: PigeonStore
    let message: MessageView
    @State private var promptExpanded = false

    private var gate: GateSnapshot? { store.gate(for: message) }

    var body: some View {
        if let gate {
            let targetSlot = HandoffDispatchPresentation.targetSlot(for: gate)
            let targetProvider = HandoffDispatchPresentation.targetProvider(for: gate)
            let sessionMode = HandoffDispatchPresentation.sessionMode(for: gate)
            let permissionTier = HandoffDispatchPresentation.permissionTier(for: gate)
            let summary = HandoffDispatchPresentation.taskSummary(for: gate)
            let prompt = HandoffDispatchPresentation.fullPrompt(for: gate)
            let nativeRef = HandoffDispatchPresentation.nativeRef(for: gate)
            let sourceSlot = HandoffDispatchPresentation.sourceSlot(for: gate)

            VStack(alignment: .leading, spacing: 11) {
                HStack(spacing: 8) {
                    Image(systemName: "arrow.triangle.branch")
                        .foregroundStyle(Color.indigo)
                    Text("跨角色派发提案")
                        .font(.caption.weight(.bold))
                        .foregroundStyle(Color.indigo)
                    Spacer(minLength: 0)
                    StatusPill(
                        text: gate.stateDisplayName,
                        color: gate.isPending ? .indigo : .secondary
                    )
                }

                HStack(alignment: .firstTextBaseline, spacing: 8) {
                    Image(systemName: "person.2.fill")
                        .foregroundStyle(Color.indigo)
                    Text("目标角色")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                    Text(HandoffDispatchPresentation.targetLabel(
                        slot: targetSlot, provider: targetProvider, roles: store.roles
                    ))
                    .font(.callout.weight(.semibold))
                    .fixedSize(horizontal: false, vertical: true)
                    Spacer(minLength: 0)
                }

                HStack(spacing: 6) {
                    infoBadge(
                        icon: sessionMode.lowercased() == "new" ? "sparkles" : "clock.arrow.circlepath",
                        text: HandoffDispatchPresentation.sessionModeLabel(sessionMode),
                        tint: .indigo
                    )
                    infoBadge(
                        icon: permissionTint(permissionTier) == .red
                            ? "exclamationmark.shield.fill"
                            : "lock.open.fill",
                        text: HandoffDispatchPresentation.permissionLabel(permissionTier),
                        tint: permissionTint(permissionTier)
                    )
                    Spacer(minLength: 0)
                }

                if !sourceSlot.isEmpty {
                    Text("来源角色：\(HumanPresentation.roleDisplayName(slot: sourceSlot, roles: store.roles))")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                }
                if sessionMode.lowercased() != "new", !nativeRef.isEmpty, nativeRef != "new" {
                    Text("续接会话引用：\(nativeRef)")
                        .font(.caption2.monospaced())
                        .foregroundStyle(.secondary)
                        .textSelection(.enabled)
                }

                Text(summary)
                    .font(.body.weight(.semibold))
                    .fixedSize(horizontal: false, vertical: true)
                Text("批准后会新建一次独立执行；拒绝或全局急停则永不执行。")
                    .font(.caption)
                    .foregroundStyle(.secondary)

                if !prompt.isEmpty {
                    DisclosureGroup(isExpanded: $promptExpanded) {
                        ScrollView {
                            Text(prompt)
                                .font(.callout)
                                .textSelection(.enabled)
                                .fixedSize(horizontal: false, vertical: true)
                                .frame(maxWidth: .infinity, alignment: .leading)
                                .padding(9)
                                .background(
                                    Color.indigo.opacity(0.07),
                                    in: RoundedRectangle(cornerRadius: 8)
                                )
                        }
                        .frame(maxHeight: 280)
                        .padding(.top, 4)
                    } label: {
                        HStack(spacing: 6) {
                            Label("完整提示词预览", systemImage: "doc.text")
                            Spacer(minLength: 0)
                            Text("\(prompt.count) 字")
                                .font(.caption2)
                                .foregroundStyle(.secondary)
                        }
                        .font(.caption.weight(.semibold))
                        .foregroundStyle(Color.indigo)
                    }
                }

                if gate.isPending {
                    HStack(spacing: 10) {
                        Button("批准并派发") { submit(.approve, gate: gate) }
                            .buttonStyle(.borderedProminent)
                            .tint(.indigo)
                            .disabled(!actionable(gate))
                        Button("拒绝") { submit(.reject, gate: gate) }
                            .buttonStyle(.bordered)
                            .tint(.red)
                            .disabled(!actionable(gate))
                        if store.pendingDecisionGateIDs.contains(gate.gateID) {
                            ProgressView().controlSize(.small)
                        }
                        Spacer(minLength: 0)
                        if !store.canWrite {
                            Text(store.isStopped ? "已急停，不可审批" : "离线，不可审批")
                                .font(.caption)
                                .foregroundStyle(.secondary)
                        }
                    }
                } else if let conclusion = gate.outcomeText, !conclusion.isEmpty {
                    Text("最终结论：\(conclusion)")
                        .font(.callout.weight(.medium))
                        .fixedSize(horizontal: false, vertical: true)
                        .padding(8)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .background(Color.indigo.opacity(0.07), in: RoundedRectangle(cornerRadius: 6))
                }
            }
            .padding(12)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(
                Color.indigo.opacity(gate.isPending ? 0.08 : 0.04),
                in: RoundedRectangle(cornerRadius: 12)
            )
            .overlay(
                RoundedRectangle(cornerRadius: 12)
                    .stroke(Color.indigo.opacity(gate.isPending ? 0.40 : 0.22), lineWidth: 1.1)
            )
        } else {
            Text("审批信息暂不可用")
                .font(.caption)
                .foregroundStyle(.secondary)
        }
    }

    private func permissionTint(_ tier: String) -> Color {
        if HandoffDispatchPresentation.permissionIsElevated(tier) { return .red }
        if HandoffDispatchPresentation.permissionIsWritable(tier) { return .orange }
        return .indigo
    }

    private func infoBadge(icon: String, text: String, tint: Color) -> some View {
        Label(text, systemImage: icon)
            .font(.caption.weight(.semibold))
            .padding(.horizontal, 8)
            .padding(.vertical, 4)
            .foregroundStyle(tint)
            .background(tint.opacity(0.10), in: Capsule())
            .overlay(Capsule().stroke(tint.opacity(0.30), lineWidth: 1))
            .fixedSize(horizontal: true, vertical: false)
    }

    private func actionable(_ gate: GateSnapshot) -> Bool {
        gate.isPending && store.canWrite && !store.pendingDecisionGateIDs.contains(gate.gateID)
    }

    private func submit(_ decision: GateDecision, gate: GateSnapshot) {
        Task {
            _ = await store.decide(
                gateID: gate.gateID, decision: decision,
                replyText: "", selectedOption: nil
            )
        }
    }
}
