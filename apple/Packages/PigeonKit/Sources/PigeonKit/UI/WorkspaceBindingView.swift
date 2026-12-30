import Combine
import SwiftUI
#if os(macOS)
import UniformTypeIdentifiers
#endif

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
    let onClose: (() -> Void)?
    @Environment(\.dismiss) private var dismiss

    @State private var editorContext: WorkspaceEditorContext?
    @State private var deleteTarget: WorkspaceBinding?

    init(
        store: PigeonStore,
        focusWorkspaceKey: String? = nil,
        showsDismissButton: Bool = false,
        onClose: (() -> Void)? = nil
    ) {
        self.store = store
        self.focusWorkspaceKey = focusWorkspaceKey
        self.showsDismissButton = showsDismissButton
        self.onClose = onClose
    }

    var body: some View {
        Group {
            #if os(macOS)
            if showsDismissButton {
                VStack(spacing: 0) {
                    MacSheetHeaderBar(title: "项目工作区绑定", onClose: { closeSheet() }) {
                        newBindingToolbarButton
                    }
                    listContent
                }
            } else {
                listContent
                    .navigationTitle("项目工作区绑定")
                    .toolbar {
                        ToolbarItem(placement: .primaryAction) {
                            newBindingToolbarButton
                        }
                    }
            }
            #else
            listContent
                .navigationTitle("项目工作区绑定")
                .navigationBarTitleDisplayMode(.inline)
                .toolbar {
                    ToolbarItemGroup(placement: .topBarTrailing) {
                        newBindingToolbarButton
                        if showsDismissButton {
                            SheetCloseButton(action: { closeSheet() })
                        }
                    }
                }
            #endif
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

    private var listContent: some View {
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
                    ErrorLine(text: error, onDismiss: { store.clearCommandError() })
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
    }

    private var newBindingToolbarButton: some View {
        Button {
            editorContext = WorkspaceEditorContext(existing: nil, initialWorkspaceKey: focusWorkspaceKey)
        } label: {
            Label("新建绑定", systemImage: "plus")
        }
        .disabled(!store.canWrite || store.isMutatingWorkspace)
    }

    private func closeSheet() {
        if let onClose {
            onClose()
        } else {
            dismiss()
        }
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
            Text("先给议题里的工作区标签绑定主目录，就可以派发任务并发现已有会话。")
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

private struct WorkspaceAutoSaveDraft: Equatable {
    let workspaceKey: String
    let primaryPath: String
    let extraPaths: [String]
    let providerHints: [String: String]
    let defaultPermission: String
}

@MainActor
private final class WorkspaceAutoSaveQueue: ObservableObject {
    enum Status: Equatable {
        case idle
        case saving
        case saved
        case failed(String)
    }

    @Published private(set) var status: Status = .idle

    private let store: PigeonStore
    private var lastSaved: WorkspaceAutoSaveDraft
    private var pending: WorkspaceAutoSaveDraft?
    private var inFlight = false

    init(store: PigeonStore, initialSaved: WorkspaceAutoSaveDraft) {
        self.store = store
        self.lastSaved = initialSaved
    }

    func enqueue(_ draft: WorkspaceAutoSaveDraft) {
        pending = draft
        startNextIfNeeded()
    }

    private func startNextIfNeeded() {
        guard !inFlight, let draft = pending else { return }
        pending = nil
        guard draft != lastSaved else { return }
        guard store.canWrite else {
            status = .failed("当前离线或急停中，无法自动保存工作区绑定。")
            return
        }
        inFlight = true
        status = .saving
        Task { @MainActor in
            let ok = await self.store.upsertWorkspace(
                workspaceKey: draft.workspaceKey,
                primaryPath: draft.primaryPath,
                extraPaths: draft.extraPaths,
                providerHints: draft.providerHints,
                defaultPermission: WorkspacePermissionTier(
                    rawValue: draft.defaultPermission
                ) ?? .readonly
            )
            self.inFlight = false
            if ok {
                self.lastSaved = draft
                self.status = .saved
                self.startNextIfNeeded()
            } else {
                self.status = .failed(self.store.lastCommandErrorMessage ?? "保存失败，请稍后再试。")
            }
        }
    }
}

private struct WorkspaceEditorSheet: View {
    private enum Field: Hashable {
        case workspaceKey
        case primaryPath
        case extraPaths
        case antigravityProject
    }

    @ObservedObject var store: PigeonStore
    let existing: WorkspaceBinding?
    @Environment(\.dismiss) private var dismiss

    @State private var workspaceKey: String
    @State private var primaryPath: String
    @State private var extraPathsText: String
    @State private var antigravityProject: String
    @State private var defaultPermission: WorkspacePermissionTier
    @State private var submitting = false
    @State private var selectedDiscoveredPath: String?
    @State private var localValidationMessage: String?
    @State private var debounceTask: Task<Void, Never>?
    @StateObject private var autoSave: WorkspaceAutoSaveQueue
    #if os(macOS)
    @State private var pickingPrimaryFolder = false
    @State private var pickingExtraFolders = false
    #endif
    @FocusState private var focusedField: Field?

    init(store: PigeonStore, existing: WorkspaceBinding?, initialWorkspaceKey: String?) {
        self.store = store
        self.existing = existing
        let initialKey = existing?.workspaceKey ?? initialWorkspaceKey ?? ""
        let stored = existing?.defaultPermission ?? "readonly"
        let initialPermission = WorkspacePermissionTier(rawValue: stored) == .workspace
            ? WorkspacePermissionTier.workspace : WorkspacePermissionTier.readonly
        _workspaceKey = State(initialValue: initialKey)
        _primaryPath = State(initialValue: existing?.primaryPath ?? "")
        _extraPathsText = State(initialValue: (existing?.extraPaths ?? []).joined(separator: "\n"))
        _antigravityProject = State(initialValue: existing?.providerHints["agy"] ?? "")
        _defaultPermission = State(initialValue: initialPermission)
        _autoSave = StateObject(
            wrappedValue: WorkspaceAutoSaveQueue(
                store: store,
                initialSaved: WorkspaceAutoSaveDraft(
                    workspaceKey: initialKey.trimmingCharacters(in: .whitespacesAndNewlines),
                    primaryPath: (existing?.primaryPath ?? "")
                        .trimmingCharacters(in: .whitespacesAndNewlines),
                    extraPaths: existing?.extraPaths ?? [],
                    providerHints: existing?.providerHints ?? [:],
                    defaultPermission: initialPermission.rawValue
                )
            )
        )
    }

    private var trimmedKey: String { workspaceKey.trimmingCharacters(in: .whitespacesAndNewlines) }
    private var trimmedPrimary: String { primaryPath.trimmingCharacters(in: .whitespacesAndNewlines) }
    private var canSubmit: Bool {
        !trimmedKey.isEmpty && !trimmedPrimary.isEmpty && !submitting &&
            store.canWrite && !store.isMutatingWorkspace
    }

    var body: some View {
        Group {
            #if os(macOS)
            VStack(spacing: 0) {
                MacSheetHeaderBar(
                    title: existing == nil ? "新建工作区绑定" : "编辑工作区绑定",
                    onClose: {
                        flushWorkspaceAutoSave()
                        dismiss()
                    }
                )
                workspaceForm
            }
            .frame(minWidth: 520, minHeight: 480)
            #else
            NavigationStack {
                workspaceForm
                    .navigationTitle(existing == nil ? "新建工作区绑定" : "编辑工作区绑定")
                    .navigationBarTitleDisplayMode(.inline)
                    .toolbar {
                        ToolbarItem(placement: .topBarTrailing) {
                            SheetCloseButton(action: {
                                flushWorkspaceAutoSave()
                                dismiss()
                            })
                        }
                    }
            }
            #endif
        }
    }

    private var workspaceForm: some View {
        Form {
                if existing == nil {
                    discoveredProjectSection
                }
                Section {
                    VStack(alignment: .leading, spacing: 6) {
                        fieldCaption("项目标签")
                        TextField("", text: $workspaceKey, prompt: Text("例如 repo:my-project"))
                            .focused($focusedField, equals: .workspaceKey)
                            .autocorrectionDisabled()
                            #if os(iOS)
                            .textInputAutocapitalization(.never)
                            .keyboardType(.asciiCapable)
                            .submitLabel(.next)
                            .onSubmit { focusedField = .primaryPath }
                            #endif
                            .disabled(existing != nil)
                        Text("议题通过这个标签找到项目目录；已有绑定不能改名。")
                            .font(.caption)
                            .foregroundStyle(.secondary)
                            .fixedSize(horizontal: false, vertical: true)
                    }
                }
                Section {
                    VStack(alignment: .leading, spacing: 6) {
                        fieldCaption("主目录（必填）")
                        HStack(spacing: 8) {
                            TextField("", text: $primaryPath, prompt: Text("例如 /Projects/MyProject"))
                                .font(.callout.monospaced())
                                .focused($focusedField, equals: .primaryPath)
                                .autocorrectionDisabled()
                                #if os(iOS)
                                .textInputAutocapitalization(.never)
                                .keyboardType(.asciiCapable)
                                .submitLabel(.next)
                                .onSubmit { focusedField = .extraPaths }
                                #endif
                            #if os(macOS)
                            Button {
                                pickingPrimaryFolder = true
                            } label: {
                                HStack(spacing: 4) {
                                    Image(systemName: "plus")
                                    Text("选择文件夹")
                                }
                            }
                            .buttonStyle(.bordered)
                            .controlSize(.small)
                            .accessibilityLabel("选择主目录文件夹")
                            #endif
                        }
                    }
                    VStack(alignment: .leading, spacing: 6) {
                        HStack(spacing: 8) {
                            fieldCaption("附加目录（可选，留空即可）")
                            Spacer(minLength: 8)
                            #if os(macOS)
                            Button {
                                pickingExtraFolders = true
                            } label: {
                                HStack(spacing: 4) {
                                    Image(systemName: "plus")
                                    Text("添加文件夹")
                                }
                            }
                            .buttonStyle(.bordered)
                            .controlSize(.small)
                            .accessibilityLabel("添加附加目录文件夹")
                            #endif
                        }
                        TextField(
                            "", text: $extraPathsText,
                            prompt: Text("可选，多个目录用逗号或换行分隔"), axis: .vertical
                        )
                        .font(.callout.monospaced())
                        .lineLimit(2...5)
                        .focused($focusedField, equals: .extraPaths)
                        .autocorrectionDisabled()
                        #if os(iOS)
                        .textInputAutocapitalization(.never)
                        .keyboardType(.asciiCapable)
                        #endif
                    }
                } header: {
                    Text("目录")
                } footer: {
                    Text("需要同时访问多个目录时填写，每行一个或用逗号分隔；单目录项目留空即可")
                        .fixedSize(horizontal: false, vertical: true)
                }
                Section("高级（可选，通常留空）") {
                    VStack(alignment: .leading, spacing: 6) {
                        fieldCaption("Antigravity 项目名")
                        TextField(
                            "", text: $antigravityProject,
                            prompt: Text("仅在明确知道原生 Project ID 时填写")
                        )
                        .focused($focusedField, equals: .antigravityProject)
                        .autocorrectionDisabled()
                        #if os(iOS)
                        .textInputAutocapitalization(.never)
                        .keyboardType(.asciiCapable)
                        #endif
                    }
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
                if existing != nil, let hint = existingSaveHint {
                    Section {
                        HStack(spacing: 6) {
                            switch hint {
                            case .error(let message):
                                Text(message)
                                    .font(.caption)
                                    .foregroundStyle(.red)
                            case .saving:
                                ProgressView().controlSize(.small)
                                Text("同步中…")
                                    .font(.caption)
                                    .foregroundStyle(.secondary)
                            case .saved:
                                Image(systemName: "checkmark.circle.fill")
                                    .font(.caption)
                                    .foregroundStyle(.green)
                                Text("已保存")
                                    .font(.caption)
                                    .foregroundStyle(.secondary)
                            }
                            Spacer(minLength: 0)
                        }
                    }
                }
                if let error = store.lastCommandErrorMessage, !error.isEmpty {
                    Section {
                        ErrorLine(text: error, onDismiss: { store.clearCommandError() })
                    }
                }
                if existing == nil {
                    Section {
                        Button {
                            save()
                        } label: {
                            HStack(spacing: 6) {
                                if submitting || store.isMutatingWorkspace {
                                    ProgressView().controlSize(.small)
                                }
                                Text("添加工作区")
                                    .frame(maxWidth: .infinity)
                            }
                        }
                        .buttonStyle(.borderedProminent)
                        .disabled(!canSubmit)
                    }
                }
            }
            .formStyle(.grouped)
            #if os(macOS)
            .fileImporter(
                isPresented: $pickingPrimaryFolder,
                allowedContentTypes: [.folder]
            ) { result in
                if case .success(let url) = result {
                    primaryPath = url.path(percentEncoded: false)
                    selectedDiscoveredPath = nil
                }
            }
            .fileImporter(
                isPresented: $pickingExtraFolders,
                allowedContentTypes: [.folder],
                allowsMultipleSelection: true
            ) { result in
                if case .success(let urls) = result {
                    appendExtraPaths(urls)
                }
            }
            #endif
            #if os(iOS)
            .scrollDismissesKeyboard(.interactively)
            .toolbar {
                ToolbarItemGroup(placement: .keyboard) {
                    Spacer()
                    Button {
                        focusedField = nil
                    } label: {
                        Label("收起键盘", systemImage: "keyboard.chevron.compact.down")
                    }
                }
            }
            #endif
            .task {
                if existing == nil {
                    await store.loadDiscoveredProjects(force: true)
                }
            }
            .onChange(of: primaryPath) { _, newValue in
                clearDiscoverySelectionIfEdited(path: newValue)
            }
            .onChange(of: workspaceKey) { _, newValue in
                clearDiscoverySelectionIfEdited(key: newValue)
            }
            .onChange(of: primaryPath) { _, _ in
                handleWorkspaceTextChange()
            }
            .onChange(of: extraPathsText) { _, _ in
                handleWorkspaceTextChange()
            }
            .onChange(of: antigravityProject) { _, _ in
                handleWorkspaceTextChange()
            }
            .onChange(of: defaultPermission) { _, _ in
                handleWorkspaceImmediateChange()
            }
            .onDisappear { flushWorkspaceAutoSave() }
    }

    private var discoveredProjectSection: some View {
        Section {
            if store.discoveredProjectsLoading && store.discoveredProjects.isEmpty {
                HStack(spacing: 8) {
                    ProgressView().controlSize(.small)
                    Text("正在扫描已有项目…")
                        .font(.callout)
                        .foregroundStyle(.secondary)
                }
            } else if let error = store.discoveredProjectsError, store.discoveredProjects.isEmpty {
                Text("暂时无法读取已有项目：\(error)")
                    .font(.caption)
                    .foregroundStyle(.orange)
            } else if store.discoveredProjects.isEmpty {
                Text("没有发现可直接使用的已有项目，可在下方手动填写。")
                    .font(.callout)
                    .foregroundStyle(.secondary)
            } else {
                VStack(alignment: .leading, spacing: 8) {
                    ForEach(store.discoveredProjects) { project in
                        discoveredProjectRow(project)
                    }
                }
            }
            HStack(spacing: 8) {
                Button {
                    Task { await store.loadDiscoveredProjects(force: true) }
                } label: {
                    HStack(spacing: 4) {
                        if store.discoveredProjectsLoading {
                            ProgressView().controlSize(.small)
                        } else {
                            Image(systemName: "arrow.clockwise")
                        }
                        Text("刷新")
                    }
                }
                .buttonStyle(.bordered)
                .controlSize(.small)
                .disabled(store.discoveredProjectsLoading)
                Spacer(minLength: 8)
                Button {
                    startManualEntry()
                } label: {
                    HStack(spacing: 4) {
                        Image(systemName: "square.and.pencil")
                        Text("手动新建")
                    }
                }
                .buttonStyle(.bordered)
                .controlSize(.small)
            }
        } header: {
            Text("从已有项目 / 工作区选择")
        } footer: {
            Text("点选未绑定项目会自动填入标签与主目录，填入后仍可继续手动修改；「手动新建」会清空这些输入。")
                .fixedSize(horizontal: false, vertical: true)
        }
    }

    @ViewBuilder
    private func discoveredProjectRow(_ project: DiscoveredProject) -> some View {
        let selected = selectedDiscoveredPath == project.primaryPath
        let content = VStack(alignment: .leading, spacing: 4) {
            HStack(alignment: .firstTextBaseline, spacing: 6) {
                Text(project.displayName)
                    .font(.callout.weight(.semibold))
                    .lineLimit(1)
                if project.alreadyBound {
                    Text("已绑定")
                        .font(.caption2.weight(.semibold))
                        .foregroundStyle(.secondary)
                        .padding(.horizontal, 6)
                        .padding(.vertical, 2)
                        .background(Color.secondary.opacity(0.14), in: Capsule())
                } else if selected {
                    Text("已选择")
                        .font(.caption2.weight(.semibold))
                        .foregroundStyle(Color.accentColor)
                        .padding(.horizontal, 6)
                        .padding(.vertical, 2)
                        .background(Color.accentColor.opacity(0.14), in: Capsule())
                }
                Spacer(minLength: 0)
            }
            Text(project.primaryPath)
                .font(.caption.monospaced())
                .foregroundStyle(.secondary)
                .lineLimit(2)
                .truncationMode(.middle)
                .textSelection(.enabled)
            HStack(spacing: 4) {
                ForEach(project.providerLabels, id: \.self) { label in
                    Text(label)
                        .font(.caption2.weight(.medium))
                        .padding(.horizontal, 6)
                        .padding(.vertical, 2)
                        .background(Color.secondary.opacity(0.12), in: Capsule())
                }
                if project.alreadyBound, let key = project.boundWorkspaceKey, !key.isEmpty {
                    Text("→ \(key)")
                        .font(.caption2)
                        .foregroundStyle(.secondary)
                        .lineLimit(1)
                }
            }
        }
        .padding(10)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(
            (selected && !project.alreadyBound)
                ? Color.accentColor.opacity(0.08)
                : Color.secondary.opacity(0.06),
            in: RoundedRectangle(cornerRadius: 10)
        )
        .overlay(
            RoundedRectangle(cornerRadius: 10).stroke(
                (selected && !project.alreadyBound)
                    ? Color.accentColor.opacity(0.35)
                    : Color.secondary.opacity(0.14)
            )
        )
        .contentShape(Rectangle())

        if project.alreadyBound {
            content.opacity(0.65)
        } else {
            Button {
                applyDiscoveredProject(project)
            } label: {
                content
            }
            .buttonStyle(.plain)
            .accessibilityLabel("选择项目 \(project.displayName)")
        }
    }

    private func applyDiscoveredProject(_ project: DiscoveredProject) {
        focusedField = nil
        selectedDiscoveredPath = project.primaryPath
        workspaceKey = project.suggestedWorkspaceKey
        primaryPath = project.primaryPath
        antigravityProject = project.providerHints["agy"] ?? ""
    }

    private func startManualEntry() {
        selectedDiscoveredPath = nil
        workspaceKey = ""
        primaryPath = ""
        antigravityProject = ""
        focusedField = .workspaceKey
    }

    private func clearDiscoverySelectionIfEdited(path: String) {
        guard let selected = selectedDiscoveredPath,
              let project = store.discoveredProjects.first(where: { project in
                  project.primaryPath == selected
              }),
              path.trimmingCharacters(in: .whitespacesAndNewlines) != project.primaryPath else { return }
        selectedDiscoveredPath = nil
    }

    private func clearDiscoverySelectionIfEdited(key: String) {
        guard let selected = selectedDiscoveredPath,
              let project = store.discoveredProjects.first(where: { project in
                  project.primaryPath == selected
              }),
              key.trimmingCharacters(in: .whitespacesAndNewlines) != project.suggestedWorkspaceKey else { return }
        selectedDiscoveredPath = nil
    }

    #if os(macOS)
    private func appendExtraPaths(_ urls: [URL]) {
        var parts = extraPathsText.components(separatedBy: CharacterSet(charactersIn: ",\n"))
            .map { part in part.trimmingCharacters(in: .whitespacesAndNewlines) }
            .filter { part in !part.isEmpty }
        var seen = Set(parts)
        var changed = false
        for url in urls {
            let path = url.path(percentEncoded: false)
                .trimmingCharacters(in: .whitespacesAndNewlines)
            guard !path.isEmpty, seen.insert(path).inserted else { continue }
            parts.append(path)
            changed = true
        }
        if changed {
            extraPathsText = parts.joined(separator: "\n")
        }
    }
    #endif

    private enum ExistingSaveHint {
        case error(String)
        case saving
        case saved
    }

    private var existingSaveHint: ExistingSaveHint? {
        if let localValidationMessage { return .error(localValidationMessage) }
        switch autoSave.status {
        case .idle:
            return nil
        case .saving:
            return .saving
        case .saved:
            return .saved
        case .failed(let message):
            return .error(message)
        }
    }

    private var parsedExtraPaths: [String] {
        extraPathsText.components(separatedBy: CharacterSet(charactersIn: ",\n"))
            .map { part in part.trimmingCharacters(in: .whitespacesAndNewlines) }
            .filter { part in !part.isEmpty }
    }

    private var currentProviderHints: [String: String] {
        var hints = existing?.providerHints ?? [:]
        let project = antigravityProject.trimmingCharacters(in: .whitespacesAndNewlines)
        if project.isEmpty {
            hints.removeValue(forKey: "agy")
        } else {
            hints["agy"] = project
        }
        return hints
    }

    private var currentWorkspaceDraft: WorkspaceAutoSaveDraft {
        WorkspaceAutoSaveDraft(
            workspaceKey: trimmedKey,
            primaryPath: trimmedPrimary,
            extraPaths: parsedExtraPaths,
            providerHints: currentProviderHints,
            defaultPermission: defaultPermission.rawValue
        )
    }

    private func workspaceValidationMessage() -> String? {
        if trimmedKey.isEmpty { return "请填写项目标签。" }
        if trimmedPrimary.isEmpty { return "请填写主目录。" }
        if trimmedPrimary.contains(where: { character in character.isNewline }) {
            return "主目录不能包含换行。"
        }
        if !trimmedPrimary.hasPrefix("/") {
            return "主目录需填写绝对路径。"
        }
        if parsedExtraPaths.contains(where: { path in !path.hasPrefix("/") }) {
            return "附加目录需填写绝对路径。"
        }
        let project = antigravityProject.trimmingCharacters(in: .whitespacesAndNewlines)
        if !project.isEmpty {
            if project.utf8.count > 256 {
                return "Antigravity 项目名不能超过 256 字节。"
            }
            if project.unicodeScalars.contains(where: { scalar in
                scalar.value < 0x20 || scalar.value == 0x7f
            }) {
                return "Antigravity 项目名不能包含控制字符。"
            }
        }
        return nil
    }

    private func handleWorkspaceTextChange() {
        guard existing != nil else { return }
        debounceTask?.cancel()
        debounceTask = Task { @MainActor in
            try? await Task.sleep(nanoseconds: 500_000_000)
            guard !Task.isCancelled else { return }
            enqueueWorkspaceAutoSave()
        }
    }

    private func handleWorkspaceImmediateChange() {
        guard existing != nil else { return }
        debounceTask?.cancel()
        debounceTask = nil
        enqueueWorkspaceAutoSave()
    }

    @MainActor
    private func enqueueWorkspaceAutoSave() {
        guard existing != nil else { return }
        if let message = workspaceValidationMessage() {
            localValidationMessage = message
            return
        }
        localValidationMessage = nil
        autoSave.enqueue(currentWorkspaceDraft)
    }

    @MainActor
    private func flushWorkspaceAutoSave() {
        guard existing != nil else { return }
        debounceTask?.cancel()
        debounceTask = nil
        if let message = workspaceValidationMessage() {
            localValidationMessage = message
            return
        }
        localValidationMessage = nil
        autoSave.enqueue(currentWorkspaceDraft)
    }

    private func fieldCaption(_ text: String) -> some View {
        Text(text)
            .font(.caption.weight(.semibold))
            .foregroundStyle(.secondary)
    }

    private func save() {
        guard existing == nil else { return }
        guard canSubmit else { return }
        focusedField = nil
        let parts = parsedExtraPaths
        let hints = currentProviderHints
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
            if ok {
                focusedField = nil
                dismiss()
            }
        }
    }
}
