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

private func bindEngineToolName(_ raw: String?) -> String {
    switch canonicalBindEngine(raw) {
    case "agy": return "Antigravity CLI"
    case "codex": return "Codex CLI"
    case "dsh": return "DSF (dsh)"
    case "mcode": return "MiniMax (mcode)"
    case "": return "未绑定引擎"
    default: return bindEngineDisplayName(raw)
    }
}

private func shortNativeSessionID(_ raw: String?) -> String {
    let value = (raw ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
    guard !value.isEmpty else { return "" }
    let withoutPrefix = value.hasPrefix("session-")
        ? String(value.dropFirst("session-".count)) : value
    return String(withoutPrefix.prefix(12))
}

private func compactPermissionName(_ tier: WorkspacePermissionTier) -> String {
    switch tier {
    case .readonly: return "只读"
    case .workspace: return "读写"
    case .elevatedOnce: return "单次提权"
    }
}

private enum BindSessionFeedback: Equatable {
    case bound
    case preparedNew

    var text: String {
        switch self {
        case .bound: return "已关联到此会话"
        case .preparedNew: return "已准备好新会话（发送首条消息即启动）"
        }
    }
}

/// Explicit session sheet shared by macOS and iOS. Any enabled role can click
/// an existing discovered session to mount it immediately, or prepare a fresh
/// session by detaching the role's current mount and selecting a permission
/// tier. The sheet never dispatches and never starts an external process.
struct BindSessionSheet: View {
    @ObservedObject var store: PigeonStore
    let missionID: String
    let onPreparedNewSession: ((String, WorkspacePermissionTier) -> Void)?
    let onBoundSession: ((String) -> Void)?
    @Environment(\.dismiss) private var dismiss

    @State private var selectedSlot = ""
    @State private var showingWorkspaceBinding = false
    @State private var didInitialize = false
    @State private var newSessionPermission: WorkspacePermissionTier = .readonly
    @State private var appliedDefaultPermission = ""
    @State private var pendingSessionID: String?
    @State private var pendingNewSession = false
    @State private var feedback: BindSessionFeedback?

    init(
        store: PigeonStore,
        missionID: String,
        onPreparedNewSession: ((String, WorkspacePermissionTier) -> Void)? = nil,
        onBoundSession: ((String) -> Void)? = nil
    ) {
        self.store = store
        self.missionID = missionID
        self.onPreparedNewSession = onPreparedNewSession
        self.onBoundSession = onBoundSession
    }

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

    private var sessionBusy: Bool {
        pendingSessionID != nil || pendingNewSession || store.isBindingSession
    }

    private var canPrepareNewSession: Bool {
        guard let mission, mission.state != "archived", binding != nil,
              selectedRole != nil, store.canWrite, !sessionBusy else {
            return false
        }
        return true
    }

    private var canBindSession: Bool {
        guard let mission, mission.state != "archived", binding != nil,
              selectedRole != nil, store.canWrite, !sessionBusy else {
            return false
        }
        return true
    }

    var body: some View {
        Group {
            #if os(macOS)
            VStack(spacing: 0) {
                MacSheetHeaderBar(title: "关联或新建会话", onClose: { dismiss() })
                sheetContent
            }
            #else
            NavigationStack {
                sheetContent
                    .navigationTitle("关联或新建会话")
                    .navigationBarTitleDisplayMode(.inline)
                    .toolbar {
                        ToolbarItem(placement: .topBarTrailing) {
                            SheetCloseButton(action: { dismiss() })
                        }
                    }
            }
            #endif
        }
        #if os(macOS)
        .frame(minWidth: 660, minHeight: 700)
        #endif
        .sheet(isPresented: $showingWorkspaceBinding) {
            #if os(iOS)
            NavigationStack {
                WorkspaceBindingView(
                    store: store,
                    focusWorkspaceKey: workspaceKey,
                    showsDismissButton: true,
                    onClose: { showingWorkspaceBinding = false }
                )
            }
            #else
            WorkspaceBindingView(
                store: store,
                focusWorkspaceKey: workspaceKey,
                showsDismissButton: true,
                onClose: { showingWorkspaceBinding = false }
            )
            #endif
        }
        .onAppear(perform: initializeSelection)
        .onChange(of: selectedSlot) { _, _ in
            feedback = nil
            guard !selectedSlot.isEmpty else { return }
            loadSessions()
        }
        .onChange(of: binding?.rev) { _, _ in
            guard binding != nil else { return }
            synchronizeDefaultPermission()
            loadSessions()
        }
        .onChange(of: binding?.defaultPermission) { _, _ in
            synchronizeDefaultPermission()
        }
    }

    private var sheetContent: some View {
        Group {
            if let mission {
                if binding == nil {
                    unboundContent(mission: mission)
                } else {
                    formContent(mission: mission)
                }
            } else {
                ContentUnavailableView(
                    "议题不存在", systemImage: "bubble.left.and.exclamationmark.bubble.left"
                )
            }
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
        synchronizeDefaultPermission()
        if binding != nil { loadSessions() }
    }

    private func synchronizeDefaultPermission() {
        let raw = binding?.defaultPermission ?? "readonly"
        guard appliedDefaultPermission != raw else { return }
        appliedDefaultPermission = raw
        let tier = WorkspacePermissionTier(rawValue: raw) ?? .readonly
        newSessionPermission = tier == .elevatedOnce ? .readonly : tier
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
                Label("当前议题的工作区尚未绑定目录", systemImage: "folder.badge.questionmark")
                    .font(.headline)
                    .foregroundStyle(.orange)
                Text("议题「\(mission.title)」使用工作区标签 \(mission.workspaceKey)。先绑定项目主目录，系统才能发现四家引擎在该目录下的已有会话。")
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
                    ErrorLine(text: error, onDismiss: { store.clearCommandError() })
                }
            }
            .padding(20)
            .frame(maxWidth: .infinity, alignment: .leading)
        }
    }

    @ViewBuilder
    private func formContent(mission: MissionSnapshot) -> some View {
        VStack(spacing: 0) {
            if let feedback {
                feedbackBanner(feedback)
            }
            if let error = store.lastCommandErrorMessage, !error.isEmpty {
                ErrorLine(text: error, onDismiss: { store.clearCommandError() })
                    .padding(.horizontal, 16)
                    .padding(.top, 8)
            }
            Form {
                Section("当前议题") {
                    HStack(spacing: 8) {
                        Image(systemName: "bubble.left.and.bubble.right.fill")
                            .foregroundStyle(.blue)
                        VStack(alignment: .leading, spacing: 1) {
                            Text(mission.title)
                                .font(.headline)
                                .lineLimit(1)
                            Text(mission.workspaceKey)
                                .font(.caption.monospaced())
                                .foregroundStyle(.secondary)
                                .lineLimit(1)
                        }
                        Spacer(minLength: 8)
                        if mission.state == "archived" {
                            StatusPill(text: "已归档", color: .secondary)
                        }
                    }
                    if let binding {
                        HStack(alignment: .center, spacing: 8) {
                            Image(systemName: "folder")
                                .foregroundStyle(.secondary)
                            Text(binding.primaryPath)
                                .font(.caption.monospaced())
                                .foregroundStyle(.primary)
                                .textSelection(.enabled)
                                .fixedSize(horizontal: false, vertical: true)
                                .frame(maxWidth: .infinity, alignment: .leading)
                            Button {
                                showingWorkspaceBinding = true
                            } label: {
                                HStack(spacing: 4) {
                                    Image(systemName: "folder.badge.gearshape")
                                    Text("修改工作区目录")
                                }
                                .font(.caption.weight(.semibold))
                                .lineLimit(1)
                                .fixedSize(horizontal: true, vertical: false)
                            }
                            .buttonStyle(.bordered)
                            .controlSize(.small)
                            .disabled(!store.canWrite || store.isMutatingWorkspace)
                        }
                    }
                }

                roleSection
                newSessionSection
                sessionSection
            }
            .formStyle(.grouped)
        }
    }

    @ViewBuilder
    private var roleSection: some View {
        Section {
            if enabledRoles.isEmpty {
                Text("还没有启用的角色。请先在角色管理中创建角色，再回来关联或新建会话。")
                    .font(.callout)
                    .foregroundStyle(.secondary)
                    .fixedSize(horizontal: false, vertical: true)
            } else {
                ScrollView(.horizontal, showsIndicators: false) {
                    HStack(spacing: 6) {
                        ForEach(enabledRoles) { role in
                            roleChooserButton(role)
                        }
                    }
                    .padding(.vertical, 1)
                }
            }
        } header: {
            Text("选择角色")
        } footer: {
            Text("所有启用角色都可以关联已有会话来观察压缩次数与上下文健康度，不受任务执行器支持范围限制。")
                .fixedSize(horizontal: false, vertical: true)
        }
    }

    private func roleChooserButton(_ role: RoleProfile) -> some View {
        let selected = selectedSlot == role.slot
        let linked = currentNativeRef(for: role.slot)
        let name = HumanPresentation.roleDisplayName(slot: role.slot, roles: store.roles)
        return Button {
            selectedSlot = role.slot
        } label: {
            HStack(spacing: 6) {
                RoleAvatar(slot: role.slot, roles: store.roles)
                Text(name)
                    .font(.callout.weight(.semibold))
                    .lineLimit(1)
                    .fixedSize(horizontal: true, vertical: false)
                if linked != nil {
                    Image(systemName: "link")
                        .font(.caption2.weight(.semibold))
                        .foregroundStyle(.blue)
                        .accessibilityHidden(true)
                }
                if selected {
                    Image(systemName: "checkmark.circle.fill")
                        .font(.caption)
                        .foregroundStyle(.green)
                        .accessibilityHidden(true)
                }
            }
            .padding(.horizontal, 8)
            .padding(.vertical, 5)
            .background(
                selected ? Color.accentColor.opacity(0.14) : Color.secondary.opacity(0.08),
                in: RoundedRectangle(cornerRadius: 9, style: .continuous)
            )
            .overlay(
                RoundedRectangle(cornerRadius: 9, style: .continuous)
                    .stroke(selected ? Color.accentColor.opacity(0.45) : Color.clear, lineWidth: 1)
            )
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityLabel(name)
        .accessibilityValue(selected ? "已选择" : (linked != nil ? "当前已关联会话" : "尚未关联会话"))
        .help("Harness 工具 · \(bindEngineToolName(role.providerKind))")
    }

    @ViewBuilder
    private var newSessionSection: some View {
        Section {
            if let selectedRole {
                VStack(alignment: .leading, spacing: 10) {
                    HStack(alignment: .center, spacing: 10) {
                        RoleAvatar(slot: selectedRole.slot, roles: store.roles)
                        VStack(alignment: .leading, spacing: 3) {
                            Text(HumanPresentation.roleDisplayName(slot: selectedRole.slot, roles: store.roles))
                                .font(.callout.weight(.semibold))
                                .lineLimit(1)
                            HStack(spacing: 5) {
                                Text("Harness 工具")
                                    .font(.caption2.weight(.semibold))
                                    .foregroundStyle(.secondary)
                                    .padding(.horizontal, 6)
                                    .padding(.vertical, 2)
                                    .background(Color.secondary.opacity(0.12), in: Capsule())
                                    .fixedSize(horizontal: true, vertical: false)
                                Text(bindEngineToolName(selectedRole.providerKind))
                                    .font(.caption)
                                    .foregroundStyle(.secondary)
                                    .lineLimit(1)
                                    .minimumScaleFactor(0.85)
                            }
                        }
                        Spacer(minLength: 0)
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)

                    Picker("新会话权限", selection: $newSessionPermission) {
                        ForEach(WorkspacePermissionTier.allCases, id: \.self) { tier in
                            Text(compactPermissionName(tier)).tag(tier)
                        }
                    }
                    .labelsHidden()
                    .pickerStyle(.segmented)
                    .frame(maxWidth: .infinity)
                    .disabled(sessionBusy || !store.canWrite)

                    Text(newSessionPermission.explanation)
                        .font(.caption2)
                        .foregroundStyle(.secondary)
                        .fixedSize(horizontal: false, vertical: true)

                    Button {
                        prepareNewSession(role: selectedRole)
                    } label: {
                        HStack(spacing: 6) {
                            if pendingNewSession {
                                ProgressView().controlSize(.small).tint(.white)
                            } else {
                                Image(systemName: "plus.bubble")
                            }
                            Text("开启新会话")
                        }
                        .font(.callout.weight(.semibold))
                        .foregroundStyle(.white)
                        .frame(maxWidth: .infinity)
                    }
                    .buttonStyle(.borderedProminent)
                    .disabled(!canPrepareNewSession)
                }
            } else {
                Text("请先选择一个角色，再开启新会话。")
                    .font(.callout)
                    .foregroundStyle(.secondary)
                    .fixedSize(horizontal: false, vertical: true)
            }
        } header: {
            Text("开启新会话")
        } footer: {
            Text("只会解除当前角色已挂载的活跃会话，不会删除会话或派发任务；在议题发送首条消息后按所选权限启动全新的原生会话。")
                .fixedSize(horizontal: false, vertical: true)
        }
    }

    @ViewBuilder
    private var sessionSection: some View {
        Section {
            if let selectedRole {
                HStack(spacing: 8) {
                    Text(HumanPresentation.roleDisplayName(slot: selectedRole.slot, roles: store.roles))
                        .font(.caption.weight(.semibold))
                    Text(bindEngineDisplayName(selectedRole.providerKind))
                        .font(.caption)
                        .foregroundStyle(.secondary)
                        .lineLimit(1)
                    if let current = currentNativeRef(for: selectedRole.slot) {
                        Text("已关联 \(shortNativeSessionID(current))")
                            .font(.caption2.monospacedDigit())
                            .foregroundStyle(.blue)
                            .lineLimit(1)
                    }
                    Spacer(minLength: 8)
                    Button {
                        loadSessions()
                    } label: {
                        HStack(spacing: 4) {
                            Image(systemName: "arrow.clockwise")
                            Text("刷新")
                        }
                        .font(.caption.weight(.semibold))
                        .lineLimit(1)
                        .fixedSize(horizontal: true, vertical: false)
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
                            .fixedSize(horizontal: false, vertical: true)
                    }
                } else if canonicalBindEngine(selectedRole.providerKind).isEmpty {
                    Text("该角色尚未绑定引擎，暂时无法按引擎筛选已有会话。请先到角色管理绑定引擎。")
                        .font(.callout)
                        .foregroundStyle(.orange)
                        .fixedSize(horizontal: false, vertical: true)
                } else if filteredSessions.isEmpty {
                    Text("该工作区下暂未发现与「\(bindEngineDisplayName(selectedRole.providerKind))」匹配的已有会话，可点击刷新列表重试。")
                        .font(.callout)
                        .foregroundStyle(.secondary)
                        .fixedSize(horizontal: false, vertical: true)
                } else {
                    ForEach(filteredSessions) { session in
                        sessionRow(session, role: selectedRole)
                    }
                }
                if let error = store.workspaceSessionsError, !error.isEmpty {
                    ErrorLine(text: error)
                }
                if let mission, mission.state == "archived" {
                    Text("已归档的议题只能查看，不能关联或新建会话。")
                        .font(.caption)
                        .foregroundStyle(.orange)
                        .fixedSize(horizontal: false, vertical: true)
                } else if !store.canWrite {
                    Text("离线、急停中或尚未连接时不能修改关联；恢复在线后可重试。")
                        .font(.caption)
                        .foregroundStyle(.orange)
                        .fixedSize(horizontal: false, vertical: true)
                }
            } else {
                Text("请先选择一个角色，再挑选要关联的已有会话。")
                    .font(.callout)
                    .foregroundStyle(.secondary)
                    .fixedSize(horizontal: false, vertical: true)
            }
        } header: {
            Text("该工作区已有会话")
        } footer: {
            Text("关联仅挂载已有会话，不会派发任务或启动任何外部进程。只展示当前角色所绑定引擎在该工作区发现的会话，不读取或改写原始会话内容；点击任一条即可立即关联。桌面端会话可查看压缩次数与健康度；直接发消息时会自动改用可续接的 CLI 会话。")
                .fixedSize(horizontal: false, vertical: true)
        }
    }

    private func sessionRow(_ session: WorkspaceSessionRef, role: RoleProfile) -> some View {
        let current = currentNativeRef(for: role.slot) == session.sessionID
        let pending = pendingSessionID == session.sessionID
        let tagColor: Color = session.resumable ? .blue : .gray
        let shortID = session.shortRef.isEmpty
            ? shortNativeSessionID(session.sessionID) : session.shortRef
        return Button {
            bind(session: session, role: role, alreadyCurrent: current)
        } label: {
            HStack(alignment: .center, spacing: 8) {
                VStack(alignment: .leading, spacing: 3) {
                    HStack(spacing: 6) {
                        Text(session.title.isEmpty ? "未命名会话" : session.title)
                            .font(.callout.weight(.semibold))
                            .lineLimit(1)
                            .truncationMode(.tail)
                            .layoutPriority(1)
                        Text(session.resumable ? "CLI · 可续接" : "桌面端 · 仅观察")
                            .font(.caption2.weight(.semibold))
                            .foregroundStyle(tagColor)
                            .padding(.horizontal, 6)
                            .padding(.vertical, 2)
                            .background(tagColor.opacity(0.12), in: Capsule())
                            .fixedSize(horizontal: true, vertical: false)
                        Spacer(minLength: 0)
                    }
                    HStack(spacing: 6) {
                        Text("短 ID \(shortID) · \(HumanPresentation.shortTimestamp(session.updatedAt))")
                            .font(.caption2.monospacedDigit())
                            .foregroundStyle(.secondary)
                            .lineLimit(1)
                        if current {
                            Label("已关联", systemImage: "checkmark.circle.fill")
                                .font(.caption2.weight(.semibold))
                                .foregroundStyle(.blue)
                                .fixedSize(horizontal: true, vertical: false)
                        }
                        Spacer(minLength: 0)
                    }
                }
                if pending {
                    ProgressView().controlSize(.small)
                }
            }
            .padding(.vertical, 2)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .disabled(!canBindSession || pending)
        .accessibilityLabel(session.title.isEmpty ? "未命名会话" : session.title)
        .accessibilityValue(current ? "当前已关联" : (session.resumable ? "CLI 可续接" : "桌面端仅观察"))
        .help(session.title.isEmpty ? "未命名会话" : session.title)
    }

    private func feedbackBanner(_ feedback: BindSessionFeedback) -> some View {
        HStack(spacing: 8) {
            Image(systemName: "checkmark.circle.fill")
            Text(feedback.text)
                .font(.callout.weight(.semibold))
                .fixedSize(horizontal: false, vertical: true)
            Spacer(minLength: 0)
        }
        .foregroundStyle(.green)
        .padding(.horizontal, 14)
        .padding(.vertical, 10)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Color.green.opacity(0.14))
        .overlay(alignment: .bottom) { Divider() }
        .accessibilityElement(children: .combine)
    }

    private func bind(session: WorkspaceSessionRef, role: RoleProfile, alreadyCurrent: Bool) {
        guard canBindSession, !alreadyCurrent, pendingSessionID == nil else { return }
        pendingSessionID = session.sessionID
        Task {
            let ok = await store.bindSession(
                missionID: missionID, slot: role.slot, nativeRef: session.sessionID
            )
            pendingSessionID = nil
            if ok {
                withAnimation(.easeInOut(duration: 0.15)) {
                    feedback = .bound
                }
                onBoundSession?(role.slot)
            }
        }
    }

    private func prepareNewSession(role: RoleProfile) {
        guard canPrepareNewSession else { return }
        pendingNewSession = true
        let permission = newSessionPermission
        Task {
            let ok = await store.unbindSession(missionID: missionID, slot: role.slot)
            pendingNewSession = false
            if ok {
                withAnimation(.easeInOut(duration: 0.15)) {
                    feedback = .preparedNew
                }
                onPreparedNewSession?(role.slot, permission)
            }
        }
    }
}
