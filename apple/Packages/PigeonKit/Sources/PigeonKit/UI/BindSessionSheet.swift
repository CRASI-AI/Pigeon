import SwiftUI

private func canonicalBindEngine(_ raw: String?) -> String {
    let value = (raw ?? "").trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
    switch value {
    case "dsf", "dsh": return "dsh"
    case "m4", "mcode": return "mcode"
    case "antigravity": return "agy"
    default: return value
    }
}

private func bindEngineDisplayName(_ raw: String?) -> String {
    let value = (raw ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
    if value.isEmpty { return "未绑定引擎" }
    return HumanPresentation.quotaProviderDisplayName(value)
}

private func shortNativeSessionID(_ raw: String?) -> String {
    let value = (raw ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
    guard !value.isEmpty else { return "" }
    let withoutPrefix = value.hasPrefix("session-")
        ? String(value.dropFirst("session-".count)) : value
    return String(withoutPrefix.prefix(12))
}

/// Explicit, read-only session mounting sheet shared by macOS and iOS. It lets
/// any enabled seat observe a discovered native session's context usage and
/// compaction count without dispatching a task or touching the engine.
struct BindSessionSheet: View {
    @ObservedObject var store: PigeonStore
    let missionID: String
    @Environment(\.dismiss) private var dismiss

    @State private var selectedSlot = ""
    @State private var selectedSessionID: String?
    @State private var showingWorkspaceBinding = false
    @State private var didInitialize = false

    private var mission: MissionSnapshot? {
        store.missions.first { candidate in candidate.id == missionID }
    }

    private var workspaceKey: String {
        mission?.workspaceKey ?? ""
    }

    private var binding: WorkspaceBinding? {
        let key = workspaceKey
        guard !key.isEmpty else { return nil }
        return store.workspaceBinding(for: key)
    }

    private var enabledRoles: [RoleProfile] {
        store.roles.filter { role in role.enabled }.sorted { lhs, rhs in
            if lhs.sortOrder != rhs.sortOrder { return lhs.sortOrder < rhs.sortOrder }
            return lhs.slot < rhs.slot
        }
    }

    private var selectedRole: RoleProfile? {
        enabledRoles.first { role in role.slot == selectedSlot }
    }

    private var selectedEngine: String {
        canonicalBindEngine(selectedRole?.providerKind)
    }

    private var filteredSessions: [WorkspaceSessionRef] {
        guard binding != nil, !workspaceKey.isEmpty else { return [] }
        return store.workspaceSessions(for: workspaceKey).filter { ref in
            canonicalBindEngine(ref.provider) == selectedEngine
        }
    }

    private var isLoadingSessions: Bool {
        !workspaceKey.isEmpty && store.workspaceSessionsLoadingKey == workspaceKey
    }

    private var canSubmit: Bool {
        guard let mission, mission.state != "archived", binding != nil,
              selectedRole != nil, let selectedSessionID, !selectedSessionID.isEmpty,
              store.canWrite, !store.isBindingSession else {
            return false
        }
        return true
    }

    var body: some View {
        NavigationStack {
            Group {
                if let mission {
                    if binding == nil {
                        unboundContent(mission: mission)
                    } else {
                        formContent(mission: mission)
                    }
                } else {
                    ContentUnavailableView(
                        "群不存在", systemImage: "bubble.left.and.exclamationmark.bubble.left"
                    )
                }
            }
            .navigationTitle("关联已有会话")
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("关闭") { dismiss() }
                }
            }
        }
        #if os(macOS)
        .frame(minWidth: 620, minHeight: 560)
        #endif
        .sheet(isPresented: $showingWorkspaceBinding) {
            NavigationStack {
                WorkspaceBindingView(
                    store: store,
                    focusWorkspaceKey: workspaceKey,
                    showsDismissButton: true
                )
            }
        }
        .onAppear(perform: initializeSelection)
        .onChange(of: selectedSlot) { _, slot in
            selectedSessionID = nil
            guard !slot.isEmpty else { return }
            loadSessions()
        }
        .onChange(of: binding?.rev) { _, _ in
            guard binding != nil else { return }
            loadSessions()
        }
    }

    private func initializeSelection() {
        guard !didInitialize else { return }
        didInitialize = true
        if selectedSlot.isEmpty {
            if let associated = enabledRoles.first(where: { role in
                currentNativeRef(for: role.slot) != nil
            }) {
                selectedSlot = associated.slot
            } else if let first = enabledRoles.first {
                selectedSlot = first.slot
            }
        }
        if binding != nil { loadSessions() }
    }

    private func currentActiveSession(for slot: String) -> SessionSnapshot? {
        store.sessions(for: missionID).first { session in session.slot == slot }
    }

    private func currentNativeRef(for slot: String) -> String? {
        guard let raw = currentActiveSession(for: slot)?.nativeRef else { return nil }
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        return trimmed.isEmpty ? nil : trimmed
    }

    private func loadSessions() {
        let key = workspaceKey
        guard !key.isEmpty, store.workspaceBinding(for: key) != nil else { return }
        Task { await store.loadWorkspaceSessions(for: key, force: true) }
    }

    private func unboundContent(mission: MissionSnapshot) -> some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 14) {
                Label("当前群的工作区尚未绑定目录", systemImage: "folder.badge.questionmark")
                    .font(.headline)
                    .foregroundStyle(.orange)
                Text("群聊「\(mission.title)」使用工作区标签 \(mission.workspaceKey)。先绑定项目主目录，系统才能发现四家引擎在该目录下的已有会话。")
                    .font(.callout)
                    .foregroundStyle(.secondary)
                    .fixedSize(horizontal: false, vertical: true)
                Button {
                    showingWorkspaceBinding = true
                } label: {
                    Label("去绑定工作区", systemImage: "folder.badge.plus")
                }
                .buttonStyle(.borderedProminent)
                .disabled(!store.canWrite || store.isMutatingWorkspace)
                if let error = store.lastCommandErrorMessage, !error.isEmpty {
                    ErrorLine(text: error)
                }
            }
            .padding(20)
            .frame(maxWidth: .infinity, alignment: .leading)
        }
    }

    @ViewBuilder
    private func formContent(mission: MissionSnapshot) -> some View {
        Form {
            Section("当前群") {
                HStack(spacing: 8) {
                    Image(systemName: "bubble.left.and.bubble.right.fill")
                        .foregroundStyle(.blue)
                    VStack(alignment: .leading, spacing: 2) {
                        Text(mission.title).font(.headline)
                        Text(mission.workspaceKey)
                            .font(.caption.monospaced())
                            .foregroundStyle(.secondary)
                    }
                    Spacer(minLength: 8)
                    if mission.state == "archived" {
                        StatusPill(text: "已归档", color: .secondary)
                    }
                }
                if let binding {
                    VStack(alignment: .leading, spacing: 3) {
                        Text("当前绑定工作区目录")
                            .font(.caption2.weight(.semibold))
                            .foregroundStyle(.secondary)
                        Text(binding.primaryPath)
                            .font(.caption.monospaced())
                            .foregroundStyle(.primary)
                            .lineLimit(2)
                            .textSelection(.enabled)
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)
                }
                Button {
                    showingWorkspaceBinding = true
                } label: {
                    Label("修改工作区目录", systemImage: "folder.badge.gearshape")
                        .font(.caption.weight(.semibold))
                }
                .buttonStyle(.bordered)
                .controlSize(.small)
                .disabled(!store.canWrite || store.isMutatingWorkspace)
                Text("关联只读挂载：不会派发任务、启动任何外部进程或向目标引擎发送消息。")
                    .font(.caption)
                    .foregroundStyle(.secondary)
            }

            roleSection
            sessionSection
            submitSection
        }
    }

    @ViewBuilder
    private var roleSection: some View {
        Section {
            if enabledRoles.isEmpty {
                Text("还没有启用的角色。请先在角色管理中创建角色，再回来关联已有会话。")
                    .font(.callout)
                    .foregroundStyle(.secondary)
            }
            ForEach(enabledRoles) { role in
                Button {
                    selectedSlot = role.slot
                } label: {
                    HStack(alignment: .top, spacing: 10) {
                        RoleAvatar(slot: role.slot, roles: store.roles)
                        VStack(alignment: .leading, spacing: 3) {
                            HStack(spacing: 6) {
                                Text(HumanPresentation.roleDisplayName(slot: role.slot, roles: store.roles))
                                    .font(.callout.weight(.semibold))
                                Text(bindEngineDisplayName(role.providerKind))
                                    .font(.caption2.weight(.semibold))
                                    .foregroundStyle(.secondary)
                                    .padding(.horizontal, 6)
                                    .padding(.vertical, 2)
                                    .background(Color.secondary.opacity(0.10), in: Capsule())
                            }
                            if let ref = currentNativeRef(for: role.slot) {
                                Text("当前已关联：\(shortNativeSessionID(ref))")
                                    .font(.caption2.monospacedDigit())
                                    .foregroundStyle(.blue)
                            } else {
                                Text("尚未关联会话")
                                    .font(.caption2)
                                    .foregroundStyle(.secondary)
                            }
                        }
                        Spacer(minLength: 8)
                        if selectedSlot == role.slot {
                            Image(systemName: "checkmark.circle.fill")
                                .foregroundStyle(.green)
                        }
                    }
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
            }
        } header: {
            Text("角色席位")
        } footer: {
            Text("大脑、评审、执行官、测绘全部四个席位都可以关联已有会话来观察压缩次数与上下文健康度，不受任务执行器支持范围限制。")
        }
    }

    @ViewBuilder
    private var sessionSection: some View {
        Section {
            if let selectedRole {
                HStack(spacing: 8) {
                    VStack(alignment: .leading, spacing: 2) {
                        Text("\(HumanPresentation.roleDisplayName(slot: selectedRole.slot, roles: store.roles)) · \(bindEngineDisplayName(selectedRole.providerKind))")
                            .font(.caption.weight(.semibold))
                        if let current = currentNativeRef(for: selectedRole.slot) {
                            Text("当前已关联：\(shortNativeSessionID(current))")
                                .font(.caption2.monospacedDigit())
                                .foregroundStyle(.blue)
                        }
                    }
                    Spacer(minLength: 8)
                    Button {
                        loadSessions()
                    } label: {
                        Label("刷新列表", systemImage: "arrow.clockwise")
                            .font(.caption.weight(.semibold))
                    }
                    .buttonStyle(.bordered)
                    .controlSize(.small)
                    .disabled(isLoadingSessions)
                }
                if isLoadingSessions {
                    HStack(spacing: 8) {
                        ProgressView().controlSize(.small)
                        Text("正在读取该工作区下的已有会话…")
                            .font(.callout)
                            .foregroundStyle(.secondary)
                    }
                } else if canonicalBindEngine(selectedRole.providerKind).isEmpty {
                    Text("该席位尚未绑定引擎，暂时无法按引擎筛选已有会话。请先到角色管理绑定引擎。")
                        .font(.callout)
                        .foregroundStyle(.orange)
                } else if filteredSessions.isEmpty {
                    Text("该工作区下暂未发现与「\(bindEngineDisplayName(selectedRole.providerKind))」匹配的已有会话，可点击刷新列表重试。")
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
                                    HStack(spacing: 6) {
                                        Text(session.title.isEmpty ? "未命名会话" : session.title)
                                            .font(.callout.weight(.semibold))
                                            .lineLimit(1)
                                        Text(session.resumable ? "CLI · 可续接" : "桌面端 · 仅观察")
                                            .font(.caption2.weight(.semibold))
                                            .foregroundStyle(session.resumable ? Color.blue : Color.gray)
                                            .padding(.horizontal, 6)
                                            .padding(.vertical, 2)
                                            .background(
                                                (session.resumable ? Color.blue : Color.gray).opacity(0.12),
                                                in: Capsule()
                                            )
                                            .fixedSize(horizontal: true, vertical: false)
                                    }
                                    Text("短 ID \(session.shortRef.isEmpty ? shortNativeSessionID(session.sessionID) : session.shortRef) · \(HumanPresentation.shortTimestamp(session.updatedAt))")
                                        .font(.caption2.monospacedDigit())
                                        .foregroundStyle(.secondary)
                                    if !session.resumable {
                                        Text("可查看压缩次数与健康度；直接发消息时会自动改用可续接的 CLI 会话")
                                            .font(.caption2)
                                            .foregroundStyle(.secondary)
                                            .fixedSize(horizontal: false, vertical: true)
                                    }
                                    if let current = currentNativeRef(for: selectedRole.slot),
                                       current == session.sessionID {
                                        Text("当前已关联到此席位")
                                            .font(.caption2.weight(.semibold))
                                            .foregroundStyle(.blue)
                                    }
                                }
                                Spacer(minLength: 0)
                            }
                            .padding(.vertical, 2)
                            .contentShape(Rectangle())
                        }
                        .buttonStyle(.plain)
                    }
                }
                if let error = store.workspaceSessionsError, !error.isEmpty {
                    ErrorLine(text: error)
                }
            } else {
                Text("请先选择一个角色席位，再挑选要关联的已有会话。")
                    .font(.callout)
                    .foregroundStyle(.secondary)
            }
        } header: {
            Text("该工作区已有会话")
        } footer: {
            Text("只展示当前席位所绑定引擎在该工作区发现的会话；不读取或改写原始会话内容。")
        }
    }

    @ViewBuilder
    private var submitSection: some View {
        Section {
            Button {
                submit()
            } label: {
                HStack(spacing: 6) {
                    if store.isBindingSession {
                        ProgressView().controlSize(.small)
                    }
                    Label("关联到此席位", systemImage: "link")
                }
                .frame(maxWidth: .infinity)
            }
            .buttonStyle(.borderedProminent)
            .disabled(!canSubmit)
            if let selectedSessionID, !selectedSessionID.isEmpty {
                Text("将把 \(shortNativeSessionID(selectedSessionID)) 挂载到所选席位；原活跃会话会被停用，但不会被删除。")
                    .font(.caption)
                    .foregroundStyle(.secondary)
            } else {
                Text("选中一个已有会话后，才能关联到当前席位。")
                    .font(.caption)
                    .foregroundStyle(.secondary)
            }
            if let mission, mission.state == "archived" {
                Text("已归档的群只能查看，不能关联会话。")
                    .font(.caption)
                    .foregroundStyle(.orange)
            } else if !store.canWrite {
                Text("离线、急停中或尚未连接时不能修改关联；恢复在线后可重试。")
                    .font(.caption)
                    .foregroundStyle(.orange)
            }
            if let error = store.lastCommandErrorMessage, !error.isEmpty {
                ErrorLine(text: error)
            }
        }
    }

    private func submit() {
        guard canSubmit, let role = selectedRole, let nativeRef = selectedSessionID else { return }
        Task {
            let ok = await store.bindSession(
                missionID: missionID, slot: role.slot, nativeRef: nativeRef
            )
            if ok { dismiss() }
        }
    }
}
