import SwiftUI

/// Dedicated red risk card for one-shot elevated dispatch. Regular question,
/// plan and scope gates continue to use the shared GateCardView.
struct ElevatedRiskGateCardView: View {
    @ObservedObject var store: PigeonStore
    let message: MessageView
    @State private var replyText = ""
    @State private var seeded = false

    private var gate: GateSnapshot? { store.gate(for: message) }

    var body: some View {
        if let gate {
            VStack(alignment: .leading, spacing: 10) {
                HStack(spacing: 8) {
                    Image(systemName: "exclamationmark.shield.fill")
                        .foregroundStyle(.red)
                    Text("风险 · 单次提权")
                        .font(.caption.weight(.bold))
                        .foregroundStyle(.red)
                    Spacer()
                    StatusPill(
                        text: gate.stateDisplayName,
                        color: gate.isPending ? .red : .secondary
                    )
                }
                Text(gate.question?.isEmpty == false ? (gate.question ?? "") : "批准这一次提权任务？")
                    .font(.body.weight(.semibold))
                    .fixedSize(horizontal: false, vertical: true)
                if let reason = gate.reason, !reason.isEmpty {
                    Text(reason)
                        .font(.callout)
                        .foregroundStyle(.secondary)
                        .fixedSize(horizontal: false, vertical: true)
                }
                if let proposal = gate.proposalRef, !proposal.isEmpty {
                    Text("任务记录：\(proposal)")
                        .font(.caption.monospaced())
                        .foregroundStyle(.secondary)
                }
                if gate.isPending {
                    TextField("补充回复（可选）", text: $replyText)
                        .textFieldStyle(.roundedBorder)
                        .disabled(!store.canWrite || store.pendingDecisionGateIDs.contains(gate.gateID))
                }
                HStack(spacing: 10) {
                    Button("批准本次提权") { submit(.approve, gate: gate) }
                        .buttonStyle(.borderedProminent)
                        .tint(.red)
                        .disabled(!actionable(gate))
                    Button("拒绝") { submit(.reject, gate: gate) }
                        .buttonStyle(.bordered)
                        .disabled(!actionable(gate))
                    if store.pendingDecisionGateIDs.contains(gate.gateID) {
                        ProgressView().controlSize(.small)
                    }
                    Spacer(minLength: 0)
                }
                if let conclusion = gate.outcomeText, !conclusion.isEmpty {
                    Text("最终结论：\(conclusion)")
                        .font(.callout.weight(.medium))
                        .padding(8)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .background(Color.red.opacity(0.07), in: RoundedRectangle(cornerRadius: 6))
                }
            }
            .padding(12)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(Color.red.opacity(gate.isPending ? 0.09 : 0.04), in: RoundedRectangle(cornerRadius: 12))
            .overlay(RoundedRectangle(cornerRadius: 12).stroke(Color.red.opacity(0.45), lineWidth: 1.2))
            .onAppear { seed(from: gate) }
            .onChange(of: gate.state) { _, _ in seed(from: gate) }
        } else {
            Text("审批信息暂不可用")
                .font(.caption)
                .foregroundStyle(.secondary)
        }
    }

    private func actionable(_ gate: GateSnapshot) -> Bool {
        gate.isPending && store.canWrite && !store.pendingDecisionGateIDs.contains(gate.gateID)
    }

    private func seed(from gate: GateSnapshot) {
        guard !seeded else { return }
        replyText = gate.replyText
        seeded = true
    }

    private func submit(_ decision: GateDecision, gate: GateSnapshot) {
        Task {
            _ = await store.decide(
                gateID: gate.gateID, decision: decision,
                replyText: replyText, selectedOption: gate.selectedOption.isEmpty ? nil : gate.selectedOption
            )
        }
    }
}

struct DispatchDisplayDetails: Sendable {
    let providerKind: String?
    let permissionTier: String?
    let prompt: String?
    let nativeSessionID: String?
}

extension MessageView {
    var dispatchDisplayDetails: DispatchDisplayDetails? {
        guard kind == PigeonMessageKind.commandDispatch else { return nil }
        return DispatchDisplayDetails(
            providerKind: body["provider_kind"]?.stringValue,
            permissionTier: body["permission_tier"]?.stringValue,
            prompt: body["prompt"]?.stringValue,
            nativeSessionID: body["native_session_id"]?.stringValue
        )
    }
}
