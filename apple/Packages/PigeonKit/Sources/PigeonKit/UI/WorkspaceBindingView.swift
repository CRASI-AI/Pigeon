import SwiftUI

private struct WorkspaceEditorContext: Identifiable {
    let id = UUID()
    let existing: WorkspaceBinding?
    let initialWorkspaceKey: String?
}

/// Human-friendly project workspace binding manager. It is reachable from the
/// macOS global sidebar, the iOS/macOS chat menu and the dispatch panel's
/// "go bind" action. No push payload or public card ever contains these paths.
struct WorkspaceBindingView: View {
    @ObservedObject var store: PigeonStore
    let focusWorkspaceKey: String?
    let showsDismissButton: Bool
    @Environment(\.dismiss) private var dismiss

    @State private var editorContext: WorkspaceEditorContext?
    @State private var deleteTarget: WorkspaceBinding?

    init(store: PigeonStore, focusWorkspaceKey: String? = nil, showsDismissButton: Bool = false) {
        self.store = store
        self.focusWorkspaceKey = focusWorkspaceKey
        self.showsDismissButton = showsDismissButton
    }

    var body: some View {
        ScrollView {
            LazyVStack(alignment: .leading, spacing: 14) {
                header
                if let notice = writeBlockedNotice {
                    Label(notice, systemImage: "info.circle")
                        .font(.callout)
                        .foregroundStyle(.orange)
                        .padding(10)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .background(Color.orange.opacity(0.10), in: RoundedRectangle(cornerRadius: 10))
                }
                if let error = store.lastCommandErrorMessage, !error.isEmpty {
                    ErrorLine(text: error)
                }
                if store.workspaceBindings.isEmpty {
                    emptyState
                } else {
                    ForEach(store.workspaceBindings) { binding in
                        bindingCard(binding)
                    }
                }
            }
            .padding()
        }
        .navigationTitle("项目工作区绑定")
        .toolbar {
            if showsDismissButton {
                ToolbarItem(placement: .cancellationAction) {
                    Button("完成") { dismiss() }
                }
            }
            ToolbarItem(placement: .primaryAction) {
                Button {
                    editorContext = WorkspaceEditorContext(existing: nil, initialWorkspaceKey: focusWorkspaceKey)
                } label: {
                    Label("新建绑定", systemImage: "plus")
                }
                .disabled(!store.canWrite || store.isMutatingWorkspace)
            }
        }
        .sheet(item: $editorContext) { context in
            WorkspaceEditorSheet(
                store: store, existing: context.existing,
                initialWorkspaceKey: context.initialWorkspaceKey
            )
        }
        .confirmationDialog(
            "删除这个工作区绑定？",
            isPresented: Binding(
                get: { deleteTarget != nil },
                set: { presented in if !presented { deleteTarget = nil } }
            ),
            titleVisibility: .visible,
            presenting: deleteTarget
        ) { binding in
            Button("删除「\(binding.workspaceKey)」", role: .destructive) {
                deleteTarget = nil
                Task { _ = await store.deleteWorkspace(workspaceKey: binding.workspaceKey, expectedRev: binding.rev) }
            }
            Button("取消", role: .cancel) { deleteTarget = nil }
        } message: { _ in
            Text("只删除 Pigeon 中的目录绑定，不会触碰项目文件或原始 AI 会话。")
        }
        .onAppear(perform: openFocusedBindingIfNeeded)
        #if os(macOS)
        .frame(
            minWidth: showsDismissButton ? 580 : nil,
            minHeight: showsDismissButton ? 480 : nil
        )
        #endif
    }

    private var header: some View {
        HStack(alignment: .top, spacing: 12) {
            VStack(alignment: .leading, spacing: 4) {
                Text("让派发任务找到正确的项目目录")
                    .font(.title3.weight(.semibold))
                Text("路径只保存在本机 Pigeon 服务并仅在已配对设备上可见，不会进入锁屏推送。")
                    .font(.callout)
                    .foregroundStyle(.secondary)
            }
            Spacer(minLength: 12)
            Button {
                editorContext = WorkspaceEditorContext(existing: nil, initialWorkspaceKey: focusWorkspaceKey)
            } label: {
                Label("新建绑定", systemImage: "plus")
            }
            .buttonStyle(.borderedProminent)
            .disabled(!store.canWrite || store.isMutatingWorkspace)
        }
    }

    private var writeBlockedNotice: String? {
        if store.isStopped { return "全局急停中：工作区绑定只能查看，恢复运行后才能修改。" }
        switch store.connectionState {
        case .online: return nil
        case .connecting: return "正在连接中：连接在线后才能修改工作区绑定。"
        case .offline: return "离线中：工作区绑定只能查看，恢复连接后才能修改。"
        case .unpaired, .revoked: return "尚未连接：配对成功后才能修改工作区绑定。"
        }
    }

    private var emptyState: some View {
        VStack(alignment: .leading, spacing: 8) {
            Label("还没有项目工作区绑定", systemImage: "folder.badge.plus")
                .font(.headline)
            Text("先给群聊里的工作区标签绑定主目录，就可以派发任务并发现已有会话。")
                .font(.callout)
                .foregroundStyle(.secondary)
        }
        .padding(20)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Color.secondary.opacity(0.06), in: RoundedRectangle(cornerRadius: 12))
        .overlay(RoundedRectangle(cornerRadius: 12).stroke(Color.secondary.opacity(0.18)))
    }

    private func bindingCard(_ binding: WorkspaceBinding) -> some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack(alignment: .firstTextBaseline, spacing: 8) {
                Image(systemName: "folder.fill")
                    .foregroundStyle(.blue)
                Text(binding.workspaceKey)
                    .font(.headline)
                    .textSelection(.enabled)
                Spacer(minLength: 8)
                Text(HumanPresentation.workspacePermissionDisplayName(binding.defaultPermission))
                    .font(.caption.weight(.semibold))
                    .padding(.horizontal, 8)
                    .padding(.vertical, 3)
                    .background(Color.blue.opacity(0.12), in: Capsule())
                Text("rev \(binding.rev)")
                    .font(.caption2.monospacedDigit())
                    .foregroundStyle(.secondary)
            }
            labeledPath("主目录", binding.primaryPath)
            if !binding.extraPaths.isEmpty {
                labeledPath("附加目录", binding.extraPaths.joined(separator: "\n"))
            }
            if let project = binding.providerHints["agy"], !project.isEmpty {
                HStack(spacing: 4) {
                    Text("Antigravity 项目")
                        .font(.caption.weight(.semibold))
                        .foregroundStyle(.secondary)
                    Text(project)
                        .font(.caption)
                        .textSelection(.enabled)
                }
            }
            HStack {
                Button {
                    editorContext = WorkspaceEditorContext(
                        existing: binding, initialWorkspaceKey: binding.workspaceKey
                    )
                } label: {
                    Label("编辑", systemImage: "slider.horizontal.3")
                }
                .buttonStyle(.bordered)
                .disabled(!store.canWrite || store.isMutatingWorkspace)
                Spacer()
                Button(role: .destructive) {
                    deleteTarget = binding
                } label: {
                    Label("删除", systemImage: "trash")
                }
                .buttonStyle(.bordered)
                .disabled(!store.canWrite || store.isMutatingWorkspace)
            }
        }
        .padding(14)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Color.secondary.opacity(0.05), in: RoundedRectangle(cornerRadius: 12))
        .overlay(RoundedRectangle(cornerRadius: 12).stroke(Color.secondary.opacity(0.16)))
    }

    private func labeledPath(_ label: String, _ value: String) -> some View {
        VStack(alignment: .leading, spacing: 2) {
            Text(label)
                .font(.caption.weight(.semibold))
                .foregroundStyle(.secondary)
            Text(value)
                .font(.caption.monospaced())
                .textSelection(.enabled)
                .fixedSize(horizontal: false, vertical: true)
        }
    }

    private func openFocusedBindingIfNeeded() {
        guard let key = focusWorkspaceKey?.trimmingCharacters(in: .whitespacesAndNewlines), !key.isEmpty else { return }
        guard store.workspaceBinding(for: key) == nil else { return }
        guard editorContext == nil else { return }
        editorContext = WorkspaceEditorContext(existing: nil, initialWorkspaceKey: key)
    }
}

private struct WorkspaceEditorSheet: View {
    @ObservedObject var store: PigeonStore
    let existing: WorkspaceBinding?
    @Environment(\.dismiss) private var dismiss

    @State private var workspaceKey: String
    @State private var primaryPath: String
    @State private var extraPathsText: String
    @State private var antigravityProject: String
    @State private var defaultPermission: WorkspacePermissionTier
    @State private var submitting = false

    init(store: PigeonStore, existing: WorkspaceBinding?, initialWorkspaceKey: String?) {
        self.store = store
        self.existing = existing
        _workspaceKey = State(initialValue: existing?.workspaceKey ?? initialWorkspaceKey ?? "")
        _primaryPath = State(initialValue: existing?.primaryPath ?? "")
        _extraPathsText = State(initialValue: (existing?.extraPaths ?? []).joined(separator: "\n"))
        _antigravityProject = State(initialValue: existing?.providerHints["agy"] ?? "")
        let stored = existing?.defaultPermission ?? "readonly"
        _defaultPermission = State(
            initialValue: WorkspacePermissionTier(rawValue: stored) == .workspace ? .workspace : .readonly
        )
    }

    private var trimmedKey: String { workspaceKey.trimmingCharacters(in: .whitespacesAndNewlines) }
    private var trimmedPrimary: String { primaryPath.trimmingCharacters(in: .whitespacesAndNewlines) }
    private var canSubmit: Bool {
        !trimmedKey.isEmpty && !trimmedPrimary.isEmpty && !submitting &&
            store.canWrite && !store.isMutatingWorkspace
    }

    var body: some View {
        NavigationStack {
            Form {
                Section("项目标签") {
                    TextField("标签", text: $workspaceKey, prompt: Text("例如 repo:my-project"))
                        .autocorrectionDisabled()
                        #if os(iOS)
                        .textInputAutocapitalization(.never)
                        #endif
                        .disabled(existing != nil)
                    Text("群聊通过这个标签找到项目目录；已有绑定不能改名。")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                        .fixedSize(horizontal: false, vertical: true)
                }
                Section("目录") {
                    TextField("主目录", text: $primaryPath, prompt: Text("项目主目录的绝对路径"))
                        .font(.callout.monospaced())
                        .autocorrectionDisabled()
                    TextField(
                        "附加目录", text: $extraPathsText,
                        prompt: Text("可选，多个目录用逗号或换行分隔"), axis: .vertical
                    )
                    .font(.callout.monospaced())
                    .lineLimit(2...5)
                    .autocorrectionDisabled()
                }
                Section("高级（可选，通常留空）") {
                    TextField(
                        "Antigravity 项目名", text: $antigravityProject,
                        prompt: Text("仅在明确知道原生 Project ID 时填写")
                    )
                    .autocorrectionDisabled()
                    Text("通常只需填写主目录路径，系统会自动匹配四家会话；仅当明确知道原生 Project ID 时再填写。")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                        .fixedSize(horizontal: false, vertical: true)
                }
                Section("默认权限档位") {
                    Picker("默认权限", selection: $defaultPermission) {
                        Text(WorkspacePermissionTier.readonly.displayName)
                            .tag(WorkspacePermissionTier.readonly)
                        Text(WorkspacePermissionTier.workspace.displayName)
                            .tag(WorkspacePermissionTier.workspace)
                    }
                    .pickerStyle(.segmented)
                    Text("派发面板会以此作为初始档位；单次提权永远需要逐次审批。")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                        .fixedSize(horizontal: false, vertical: true)
                }
                if let error = store.lastCommandErrorMessage, !error.isEmpty {
                    Section {
                        ErrorLine(text: error)
                    }
                }
                Section {
                    Button {
                        save()
                    } label: {
                        HStack(spacing: 6) {
                            if submitting || store.isMutatingWorkspace {
                                ProgressView().controlSize(.small)
                            }
                            Text(existing == nil ? "保存工作区绑定" : "保存修改")
                        }
                        .frame(maxWidth: .infinity)
                    }
                    .buttonStyle(.borderedProminent)
                    .disabled(!canSubmit)
                }
            }
            .formStyle(.grouped)
            .navigationTitle(existing == nil ? "新建工作区绑定" : "编辑工作区绑定")
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("取消") { dismiss() }
                }
            }
            #if os(macOS)
            .frame(minWidth: 520, minHeight: 480)
            #endif
        }
    }

    private func save() {
        guard canSubmit else { return }
        let parts = extraPathsText.components(separatedBy: CharacterSet(charactersIn: ",\n"))
            .map { part in part.trimmingCharacters(in: .whitespacesAndNewlines) }
            .filter { part in !part.isEmpty }
        var hints = existing?.providerHints ?? [:]
        let project = antigravityProject.trimmingCharacters(in: .whitespacesAndNewlines)
        if project.isEmpty {
            hints.removeValue(forKey: "agy")
        } else {
            hints["agy"] = project
        }
        submitting = true
        Task {
            let ok = await store.upsertWorkspace(
                workspaceKey: trimmedKey,
                primaryPath: trimmedPrimary,
                extraPaths: parts,
                providerHints: hints,
                defaultPermission: defaultPermission
            )
            submitting = false
            if ok { dismiss() }
        }
    }
}
