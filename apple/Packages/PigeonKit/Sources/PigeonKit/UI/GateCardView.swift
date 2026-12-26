import SwiftUI

/// A frozen gate card embedded in the chat stream. It renders only fields
/// returned by the server; the client never computes or predicts a decision.
/// After a gate is closed the final conclusion stays visible and both actions
/// are hard-disabled.
struct GateCardView: View {
    @ObservedObject var store: PigeonStore
    let message: MessageView
    @State private var selectedOption: String?
    @State private var replyText = ""
    @State private var seeded = false

    private var liveGate: GateSnapshot? {
        store.gate(for: message)
    }

    var body: some View {
        if let gate = liveGate {
            VStack(alignment: .leading, spacing: 10) {
                HStack(spacing: 8) {
                    Image(systemName: "checkmark.shield.fill")
                        .foregroundStyle(gate.isPending ? .orange : .secondary)
                    Text(gate.kindDisplayName)
                        .font(.caption.weight(.bold))
                    Spacer()
                    StatusPill(
                        text: gate.stateDisplayName,
                        color: gate.isPending ? .orange : (gate.state == "approved" ? .green : .secondary)
                    )
                }

                Text(gate.question?.isEmpty == false ? (gate.question ?? "") : "这项审批暂未提供说明")
                    .font(.body.weight(.semibold))
                    .fixedSize(horizontal: false, vertical: true)

                if let reason = gate.reason, !reason.isEmpty {
                    Text("原因：\(reason)").font(.callout).foregroundStyle(.secondary)
                }
                if let proposalRef = gate.proposalRef, !proposalRef.isEmpty {
                    Text("相关提案：\(proposalRef)").font(.caption).monospaced().foregroundStyle(.secondary)
                }

                if let options = gate.options, !options.isEmpty {
                    VStack(alignment: .leading, spacing: 6) {
                        ForEach(options, id: \.self) { option in
                            Button {
                                if gate.isPending { selectedOption = option }
                            } label: {
                                HStack(spacing: 8) {
                                    Image(systemName: selectedOption == option ? "largecircle.fill.circle" : "circle")
                                        .foregroundStyle(selectedOption == option ? .orange : .secondary)
                                    Text(option).multilineTextAlignment(.leading)
                                    Spacer(minLength: 0)
                                }
                                .contentShape(Rectangle())
                            }
                            .buttonStyle(.plain)
                            .disabled(!gate.isPending)
                        }
                    }
                }

                if gate.isPending {
                    TextField("补充回复（可选）", text: $replyText)
                        .textFieldStyle(.roundedBorder)
                        .disabled(!store.canWrite || store.pendingDecisionGateIDs.contains(gate.gateID))
                }

                HStack(spacing: 10) {
                    Button("批准") { submit(.approve, gate: gate) }
                        .buttonStyle(.borderedProminent)
                        .tint(.green)
                        .disabled(!actionable(gate) || store.pendingDecisionGateIDs.contains(gate.gateID))
                    Button("拒绝") { submit(.reject, gate: gate) }
                        .buttonStyle(.borderedProminent)
                        .tint(.red)
                        .disabled(!actionable(gate) || store.pendingDecisionGateIDs.contains(gate.gateID))
                    if store.pendingDecisionGateIDs.contains(gate.gateID) {
                        ProgressView().controlSize(.small)
                    }
                    Spacer()
                    if gate.isPending, !store.canWrite {
                        Text(store.isStopped ? "已急停，不可审批" : "离线，不可审批")
                            .font(.caption)
                            .foregroundStyle(.secondary)
                    }
                }

                if let conclusion = gate.outcomeText, !conclusion.isEmpty {
                    Text("最终结论：\(conclusion)")
                        .font(.callout.weight(.medium))
                        .foregroundStyle(.primary)
                        .padding(8)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .background(Color.secondary.opacity(0.08), in: RoundedRectangle(cornerRadius: 6))
                }
            }
            .padding(12)
            .background(Color.orange.opacity(gate.isPending ? 0.08 : 0.03), in: RoundedRectangle(cornerRadius: 12))
            .overlay(RoundedRectangle(cornerRadius: 12).stroke(Color.orange.opacity(0.3)))
            .onAppear { seed(from: gate) }
            .onChange(of: gate.state) { _, _ in seed(from: gate) }
            .frame(maxWidth: .infinity, alignment: .leading)
        } else {
            Text("审批信息暂不可用")
                .font(.caption)
                .foregroundStyle(.secondary)
                .frame(maxWidth: .infinity, alignment: .leading)
        }
    }

    private func actionable(_ gate: GateSnapshot) -> Bool {
        gate.isPending && store.canWrite
    }

    private func seed(from gate: GateSnapshot) {
        guard !seeded else { return }
        if !gate.selectedOption.isEmpty { selectedOption = gate.selectedOption }
        if !gate.replyText.isEmpty { replyText = gate.replyText }
        seeded = true
    }

    private func submit(_ decision: GateDecision, gate: GateSnapshot) {
        Task {
            _ = await store.decide(
                gateID: gate.gateID, decision: decision,
                replyText: replyText, selectedOption: selectedOption
            )
        }
    }
}
