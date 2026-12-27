import SwiftUI

private enum DispatchSessionMode: String, CaseIterable, Identifiable {
    case new
    case resume

    var id: String { rawValue }
    var title: String {
        switch self {
        case .new: return "新开干净会话"
        case .resume: return "续接该工作区已有会话"
        }
    }
}

private func canonicalDispatchEngine(_ raw: String?) -> String {
    let value = (raw ?? "").trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
    switch value {
    case "dsf", "dsh": return "dsh"
    case "m4", "mcode": return "mcode"
    case "antigravity": return "agy"
    default: return value
    }
}

private func dispatchEngineReady(_ raw: String?) -> Bool {
    let engine = canonicalDispatchEngine(raw)
    return engine == "codex" || engine == "agy"
}

private func dispatchEngineDisplayName(_ raw: String?) -> String {
    let value = (raw ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
    if value.isEmpty { return "未绑定引擎" }
    return HumanPresentation.quotaProviderDisplayName(value)
}

/// Task dispatch panel shared by macOS and iOS. It opens from the composer's
/// paper-plane button, closes immediately after a successful submission, and
/// leaves progress, approval cards and final answers in the group chat stream.
struct DispatchSheet: View {
    @ObservedObject var store: PigeonStore
    let missionID: String
    @Environment(\.dismiss) private var dismiss

    @State private var selectedSlot = ""
    @State private var sessionMode: DispatchSessionMode = .new
    @State private var selectedSessionID: String?
    @State private var selectedPermission: WorkspacePermissionTier = .readonly
    @State private var prompt = ""
    @State private var submitting = false
    @State private var didInitialize = false
    @State private var showingBindingEditor = false

    private var mission: MissionSnapshot? {
        store.missions.first { candidate in candidate.id == missionID }
    }

    private var binding: WorkspaceBinding? {
        guard let key = mission?.workspaceKey else { return nil }
        return store.workspaceBinding(for: key)
    }

    private var enabledRoles: [RoleProfile] {
        store.roles.filter { role in role.enabled }
    }

    private var selectedRole: RoleProfile? {
        enabledRoles.first { role in role.slot == selectedSlot }
    }

    private var selectedEngine: String {
        canonicalDispatchEngine(selectedRole?.providerKind)
    }

    private var filteredSessions: [WorkspaceSessionRef] {
        guard let key = mission?.workspaceKey else { return [] }
        return store.workspaceSessions(for: key).filter { ref in
            canonicalDispatchEngine(ref.provider) == selectedEngine
        }
    }

    private var trimmedPrompt: String {
        prompt.trimmingCharacters(in: .whitespacesAndNewlines)
    }

    private var canSubmit: Bool {
        guard let mission, mission.state != "archived", binding != nil,
              let role = selectedRole, role.enabled, dispatchEngineReady(role.providerKind),
              store.canWrite, !store.isDispatchingTask, !submitting, !trimmedPrompt.isEmpty else {
            return false
        }
        if sessionMode == .resume {
            guard let selectedSessionID, !selectedSessionID.isEmpty else { return false }
        }
        return true
    }

    var body: some View {
        NavigationStack {
            Group {
                if let mission {
                    formContent(mission: mission)
                } else {
                    ContentUnavailableView(
                        "群不存在", systemImage: "bubble.left.and.exclamationmark.bubble.left"
                    )
                }
            }
            .navigationTitle("派发任务")
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("关闭") { dismiss() }
                }
            }
        }
        .onAppear(perform: initializeSelection)
        .onChange(of: sessionMode) { _, mode in
            if mode == .resume { loadSessions() }
        }
        .onChange(of: selectedSlot) { _, _ in
            if let selectedSessionID,
               !filteredSessions.contains(where: { session in session.sessionID == selectedSessionID }) {
                self.selectedSessionID = nil
            }
            if sessionMode == .resume { loadSessions() }
        }
        .sheet(isPresented: $showingBindingEditor) {
            NavigationStack {
                WorkspaceBindingView(store: store, focusWorkspaceKey: mission?.workspaceKey)
            }
        }
    }

    @ViewBuilder
    private func formContent(mission: MissionSnapshot) -> some View {
        Form {
            bindingSection
            roleSection
            sessionSection
            permissionSection
            promptSection
            if let error = store.lastCommandErrorMessage, !error.isEmpty {
                Section {
                    ErrorLine(text: error)
                }
            }
            submitSection
        }
    }

    @ViewBuilder
    private var bindingSection: some View {
        if let binding {
            Section("项目工作区") {
                HStack(spacing: 8) {
                    Image(systemName: "folder.fill").foregroundStyle(.blue)
                    VStack(alignment: .leading, spacing: 2) {
                        Text(binding.workspaceKey).font(.headline)
                        Text(binding.primaryPath)
                            .font(.caption.monospaced())
                            .foregroundStyle(.secondary)
                            .lineLimit(2)
                    }
                    Spacer(minLength: 8)
                    Text(HumanPresentation.workspacePermissionDisplayName(binding.defaultPermission))
                        .font(.caption.weight(.semibold))
                        .foregroundStyle(.secondary)
                }
                if binding.extraPaths.count > 0 {
                    Text("附加目录 \(binding.extraPaths.count) 个")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                }
            }
        } else {
            Section {
                VStack(alignment: .leading, spacing: 10) {
                    Label("当前群的工作区尚未绑定目录", systemImage: "folder.badge.questionmark")
                        .font(.headline)
                        .foregroundStyle(.orange)
                    Text("绑定项目主目录后，才能选择执行器、发现已有会话并派发任务。")
                        .font(.callout)
                        .foregroundStyle(.secondary)
                    Button {
                        showingBindingEditor = true
                    } label: {
                        Label("去绑定工作区", systemImage: "folder.badge.plus")
                    }
                    .buttonStyle(.borderedProminent)
                    .disabled(!store.canWrite || store.isMutatingWorkspace)
                }
            }
        }
    }

    @ViewBuilder
    private var roleSection: some View {
        Section("执行角色") {
            if enabledRoles.isEmpty {
                Text("还没有启用的角色，请先到角色管理创建一个。")
                    .font(.callout)
                    .foregroundStyle(.secondary)
            }
            ForEach(enabledRoles) { role in
                let ready = dispatchEngineReady(role.providerKind)
                Button {
                    selectedSlot = role.slot
                } label: {
                    HStack(alignment: .top, spacing: 10) {
                        RoleAvatar(slot: role.slot, roles: store.roles)
                        VStack(alignment: .leading, spacing: 2) {
                            Text(HumanPresentation.roleDisplayName(slot: role.slot, roles: store.roles))
                                .font(.callout.weight(.semibold))
                            Text(dispatchEngineDisplayName(role.providerKind))
                                .font(.caption)
                                .foregroundStyle(.secondary)
                            if !ready {
                                Text(readyHint(role.providerKind))
                                    .font(.caption2.weight(.semibold))
                                    .foregroundStyle(.orange)
                            }
                        }
                        Spacer(minLength: 8)
                        if ready, selectedSlot == role.slot {
                            Image(systemName: "checkmark.circle.fill")
                                .foregroundStyle(.green)
                        }
                    }
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .disabled(!ready)
                .opacity(ready ? 1 : 0.48)
            }
        }
    }

    private func readyHint(_ providerKind: String?) -> String {
        switch canonicalDispatchEngine(providerKind) {
        case "dsh", "mcode": return "Wave 4b-2 即将支持"
        case "": return "请先为角色绑定引擎"
        default: return "暂不支持直接派发"
        }
    }

    @ViewBuilder
    private var sessionSection: some View {
        Section("会话模式") {
            Picker("会话模式", selection: $sessionMode) {
                ForEach(DispatchSessionMode.allCases) { mode in
                    Text(mode.title).tag(mode)
                }
            }
            .pickerStyle(.segmented)
            if sessionMode == .resume {
                if dispatchEngineReady(selectedRole?.providerKind) == false || selectedRole == nil {
                    Text("请先选择一个可直接派发的执行角色。")
                        .font(.callout)
                        .foregroundStyle(.secondary)
                } else if store.workspaceSessionsLoadingKey == mission?.workspaceKey {
                    HStack(spacing: 8) {
                        ProgressView().controlSize(.small)
                        Text("正在读取该工作区的已有会话…")
                            .font(.callout)
                            .foregroundStyle(.secondary)
                    }
                } else if filteredSessions.isEmpty {
                    Text("暂无该工作区与所选引擎匹配的已有会话，可改用「新开干净会话」。")
                        .font(.callout)
                        .foregroundStyle(.secondary)
                } else {
                    ForEach(filteredSessions) { session in
                        Button {
                            selectedSessionID = session.sessionID
                        } label: {
                            HStack(alignment: .top, spacing: 8) {
                                Image(systemName: selectedSessionID == session.sessionID
                                      ? "largecircle.fill.circle" : "circle")
                                    .foregroundStyle(selectedSessionID == session.sessionID ? .blue : .secondary)
                                VStack(alignment: .leading, spacing: 2) {
                                    Text(session.title).font(.callout.weight(.semibold)).lineLimit(1)
                                    Text("短 ID \(session.shortRef) · \(HumanPresentation.shortTimestamp(session.updatedAt))")
                                        .font(.caption2.monospacedDigit())
                                        .foregroundStyle(.secondary)
                                }
                                Spacer(minLength: 0)
                            }
                            .contentShape(Rectangle())
                        }
                        .buttonStyle(.plain)
                    }
                    Text("续接会交给所选引擎继续已有会话，不会复制或改写原始会话文件。")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                }
                if let error = store.workspaceSessionsError, !error.isEmpty {
                    ErrorLine(text: error)
                }
            }
        }
    }

    private var permissionSection: some View {
        Section("权限档位") {
            Picker("权限档位", selection: $selectedPermission) {
                ForEach(WorkspacePermissionTier.allCases, id: \.self) { tier in
                    Text(tier.displayName).tag(tier)
                }
            }
            Text(selectedPermission.explanation)
                .font(.caption)
                .foregroundStyle(selectedPermission == .elevatedOnce ? .orange : .secondary)
        }
    }

    private var promptSection: some View {
        Section("任务指令") {
            TextField(
                "任务指令", text: $prompt,
                prompt: Text("说明希望执行器完成什么，越具体越好…"), axis: .vertical
            )
            .lineLimit(3...8)
        }
    }

    private var submitSection: some View {
        Section {
            Button {
                submit()
            } label: {
                HStack(spacing: 6) {
                    if submitting || store.isDispatchingTask {
                        ProgressView().controlSize(.small)
                    }
                    Label("派发任务", systemImage: "paperplane.fill")
                }
                .frame(maxWidth: .infinity)
            }
            .buttonStyle(.borderedProminent)
            .disabled(!canSubmit)
            if binding == nil {
                Text("先完成项目工作区绑定，才能提交派发。")
                    .font(.caption)
                    .foregroundStyle(.orange)
            } else if selectedRole == nil || !dispatchEngineReady(selectedRole?.providerKind) {
                Text("当前没有可直接派发的角色。DSF 与 MiniMax 将在 Wave 4b-2 接入执行器。")
                    .font(.caption)
                    .foregroundStyle(.orange)
            } else if selectedPermission == .elevatedOnce {
                Text("提交后会先在群聊中出现红色审批卡；批准前不会执行。")
                    .font(.caption)
                    .foregroundStyle(.orange)
            }
        }
    }

    private func initializeSelection() {
        guard !didInitialize else { return }
        didInitialize = true
        if let firstReady = enabledRoles.first(where: { role in dispatchEngineReady(role.providerKind) }) {
            selectedSlot = firstReady.slot
        } else if let first = enabledRoles.first {
            selectedSlot = first.slot
        }
        if binding?.defaultPermission == "workspace" {
            selectedPermission = .workspace
        } else {
            selectedPermission = .readonly
        }
        if sessionMode == .resume { loadSessions() }
    }

    private func loadSessions() {
        guard let key = mission?.workspaceKey, !key.isEmpty else { return }
        Task { await store.loadWorkspaceSessions(for: key, force: true) }
    }

    private func submit() {
        guard canSubmit, let mission, let role = selectedRole, binding != nil else { return }
        submitting = true
        Task {
            let ok = await store.dispatchTask(
                missionID: mission.id,
                slot: role.slot,
                providerKind: role.providerKind ?? "",
                permission: selectedPermission,
                prompt: trimmedPrompt,
                nativeSessionID: sessionMode == .resume ? selectedSessionID : nil
            )
            submitting = false
            if ok { dismiss() }
        }
    }
}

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
