import Foundation
import Combine
import SwiftUI

private struct RoleEngineOption: Identifiable {
    let value: String
    let label: String
    var id: String { value }
}

private let roleEngineOptions: [RoleEngineOption] = [
    RoleEngineOption(value: "agy", label: "Antigravity"),
    RoleEngineOption(value: "codex", label: "Codex"),
    RoleEngineOption(value: "dsf", label: "DSF"),
    RoleEngineOption(value: "m4", label: "MiniMax"),
    RoleEngineOption(value: "", label: "不绑定引擎"),
]

private func roleEngineLabel(_ kind: String?) -> String {
    let value = (kind ?? "").trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
    if value.isEmpty { return "不绑定引擎" }
    let known: Set<String> = [
        "agy", "antigravity", "codex", "dsf", "dsh", "deepseek", "deepseek-flash",
        "m4", "mcode", "minimax", "minimax-code",
    ]
    if known.contains(value) {
        return HumanPresentation.quotaProviderDisplayName(value)
    }
    return "\(value)（自定义引擎）"
}

@MainActor
private func roleWriteBlockedNotice(_ store: PigeonStore) -> String? {
    if store.isStopped {
        return "全局急停中：角色只能查看，恢复运行后才能修改。"
    }
    switch store.connectionState {
    case .online:
        return nil
    case .connecting:
        return "正在连接中：连接在线后才能修改角色。"
    case .offline:
        return "离线中：角色只能查看，恢复连接后才能修改。"
    case .unpaired, .revoked:
        return "尚未连接：连接成功后才能修改角色。"
    }
}

private func roleSlotIsValid(_ value: String) -> Bool {
    value.range(of: "^[a-z][a-z0-9._-]{0,63}$", options: .regularExpression) != nil
}

private func roleOptionIsSafe(_ value: String, maxBytes: Int) -> Bool {
    guard !value.isEmpty else { return true }
    guard value.utf8.count <= maxBytes else { return false }
    return !value.unicodeScalars.contains { scalar in
        scalar.value < 0x20 || scalar.value == 0x7f
    }
}

private func roleColorName(_ tone: RoleTone) -> String {
    switch tone {
    case .indigo: return "靛蓝"
    case .purple: return "紫"
    case .orange: return "橙"
    case .teal: return "青绿"
    case .blue: return "蓝"
    case .pink: return "粉"
    case .green: return "绿"
    }
}

private struct RoleEditorContext: Identifiable {
    let id = UUID()
    let role: RoleProfile?
}

private struct IndexedRole: Identifiable {
    let index: Int
    let role: RoleProfile
    var id: String { role.slot }
}

/// Durable role editor shared by the macOS global section and the iOS tab.
/// It only reads from PigeonStore and never queues a change while offline or
/// while the global kill switch is engaged.
struct RoleManagementView: View {
    @ObservedObject var store: PigeonStore
    @State private var editorContext: RoleEditorContext?
    @State private var roleToDelete: RoleProfile?
    @State private var isReordering = false

    var body: some View {
        let roles = store.roles
        let indexedRoles = roles.enumerated().map { item in
            IndexedRole(index: item.offset, role: item.element)
        }
        ScrollView {
            LazyVStack(alignment: .leading, spacing: 14) {
                header
                if let notice = roleWriteBlockedNotice(store) {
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
                if roles.isEmpty {
                    emptyState
                } else {
                    ForEach(indexedRoles) { item in
                        RoleManagementCard(
                            role: item.role,
                            allRoles: roles,
                            index: item.index,
                            total: roles.count,
                            canEdit: store.canWrite && !isReordering && !store.isMutatingRole,
                            onEdit: { editorContext = RoleEditorContext(role: item.role) },
                            onDelete: { roleToDelete = item.role },
                            onMove: { offset in
                                Task { await moveRole(slot: item.role.slot, offset: offset) }
                            }
                        )
                    }
                }
            }
            .padding()
        }
        .navigationTitle("角色管理")
        .task {
            await store.loadEngineCatalog()
        }
        .sheet(item: $editorContext) { context in
            RoleEditorSheet(store: store, original: context.role)
        }
        .confirmationDialog(
            "删除这个角色？",
            isPresented: Binding(
                get: { roleToDelete != nil },
                set: { presented in if !presented { roleToDelete = nil } }
            ),
            titleVisibility: .visible,
            presenting: roleToDelete
        ) { role in
            Button("删除「\(role.displayName)」", role: .destructive) {
                roleToDelete = nil
                Task { await store.deleteRole(slot: role.slot, expectedRev: role.rev) }
            }
            Button("取消", role: .cancel) { roleToDelete = nil }
        } message: { _ in
            Text("历史消息与议题仍会保留；该角色会从角色列表和额度页移除。")
        }
    }

    private var header: some View {
        HStack(alignment: .top, spacing: 12) {
            VStack(alignment: .leading, spacing: 4) {
                Text("自定义每个角色的展示、额度来源与默认执行配置")
                    .font(.title3.weight(.semibold))
                Text("角色名、色标、绑定引擎与默认执行配置会同步到议题与额度页，修改后立即生效。")
                    .font(.callout)
                    .foregroundStyle(.secondary)
            }
            Spacer(minLength: 12)
            Button {
                editorContext = RoleEditorContext(role: nil)
            } label: {
                Label("新建角色", systemImage: "plus")
            }
            .buttonStyle(.borderedProminent)
            .disabled(!store.canWrite || isReordering || store.isMutatingRole)
        }
    }

    private var emptyState: some View {
        VStack(alignment: .leading, spacing: 8) {
            Label("还没有角色", systemImage: "person.2")
                .font(.headline)
            Text("新建一个角色，或为已有角色配置展示名称、色标、绑定引擎与默认执行配置。")
                .font(.callout)
                .foregroundStyle(.secondary)
        }
        .padding(20)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Color.secondary.opacity(0.06), in: RoundedRectangle(cornerRadius: 12))
        .overlay(RoundedRectangle(cornerRadius: 12).stroke(Color.secondary.opacity(0.18)))
    }

    @MainActor
    private func moveRole(slot: String, offset: Int) async {
        guard store.canWrite, !isReordering, !store.isMutatingRole else { return }
        var ordered = store.roles
        guard let index = ordered.firstIndex(where: { role in role.slot == slot }) else { return }
        let target = index + offset
        guard ordered.indices.contains(target) else { return }
        ordered.swapAt(index, target)
        isReordering = true
        defer { isReordering = false }
        for (order, role) in ordered.enumerated() where role.sortOrder != order {
            let saved = await store.upsertRole(
                slot: role.slot,
                displayName: role.displayName,
                description: role.description ?? "",
                colorToken: role.colorToken,
                providerKind: role.providerKind ?? "",
                sortOrder: order,
                enabled: role.enabled,
                expectedRev: role.rev,
                defaultModel: role.defaultModel,
                defaultReasoningEffort: role.defaultReasoningEffort,
                defaultPermission: role.defaultPermission,
                defaultSessionMode: role.defaultSessionMode
            )
            if !saved { return }
        }
    }
}

private struct RoleManagementCard: View {
    let role: RoleProfile
    let allRoles: [RoleProfile]
    let index: Int
    let total: Int
    let canEdit: Bool
    let onEdit: () -> Void
    let onDelete: () -> Void
    let onMove: (Int) -> Void

    private var descriptionText: String {
        (role.description ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
    }

    private var defaultSummary: String {
        var parts: [String] = []
        if let model = role.defaultModelOrNil {
            parts.append("模型 \(model)")
        }
        if let effort = role.defaultReasoningEffortOrNil {
            parts.append("推理 \(HumanPresentation.reasoningEffortDisplayName(effort))")
        }
        if let permission = role.defaultPermissionTier {
            parts.append("权限 \(permission.displayName)")
        }
        if let sessionMode = role.defaultSessionModeValue {
            parts.append("会话 \(sessionMode == .new ? "新开" : "续接")")
        }
        return parts.isEmpty ? "默认执行：跟随引擎与工作区" : "默认执行：" + parts.joined(separator: " · ")
    }

    var body: some View {
        HStack(alignment: .top, spacing: 12) {
            HStack(alignment: .top, spacing: 10) {
                RoleAvatar(slot: role.slot, roles: allRoles)
                VStack(alignment: .leading, spacing: 5) {
                    HStack(spacing: 6) {
                        Text(role.displayName)
                            .font(.headline)
                            .lineLimit(1)
                        StatusPill(
                            text: role.enabled ? "已启用" : "已停用",
                            color: role.enabled ? .green : .gray
                        )
                    }
                    if !descriptionText.isEmpty {
                        Text(descriptionText)
                            .font(.callout)
                            .foregroundStyle(.secondary)
                            .fixedSize(horizontal: false, vertical: true)
                    }
                    HStack(spacing: 10) {
                        Label(roleEngineLabel(role.providerKind), systemImage: "cpu")
                        Text("第 \(index + 1) / \(total) 位")
                    }
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    Text(defaultSummary)
                        .font(.caption)
                        .foregroundStyle(.secondary)
                        .lineLimit(1)
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            .contentShape(Rectangle())
            .onTapGesture { if canEdit { onEdit() } }

            HStack(spacing: 4) {
                Button { onMove(-1) } label: {
                    Image(systemName: "arrow.up")
                }
                .accessibilityLabel("上移 \(role.displayName)")
                .help("上移")
                .disabled(!canEdit || index == 0)

                Button { onMove(1) } label: {
                    Image(systemName: "arrow.down")
                }
                .accessibilityLabel("下移 \(role.displayName)")
                .help("下移")
                .disabled(!canEdit || index >= total - 1)

                Button { onEdit() } label: {
                    Image(systemName: "pencil")
                }
                .accessibilityLabel("编辑 \(role.displayName)")
                .help("编辑角色")
                .disabled(!canEdit)

                Button(role: .destructive) { onDelete() } label: {
                    Image(systemName: "trash")
                }
                .accessibilityLabel("删除 \(role.displayName)")
                .help("删除角色")
                .disabled(!canEdit)
            }
            .font(.callout)
            .buttonStyle(.borderless)
            .controlSize(.small)
        }
        .padding(14)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Color.secondary.opacity(0.06), in: RoundedRectangle(cornerRadius: 12))
        .overlay(RoundedRectangle(cornerRadius: 12).stroke(Color.secondary.opacity(0.18)))
    }
}

private struct RoleAutoSaveDraft: Equatable {
    let slot: String
    let displayName: String
    let descriptionText: String
    let colorToken: String
    let providerKind: String
    let defaultModel: String
    let defaultReasoningEffort: String
    let defaultPermission: String
    let defaultSessionMode: String
    let enabled: Bool
}

@MainActor
private final class RoleAutoSaveQueue: ObservableObject {
    enum Status: Equatable {
        case idle
        case saving
        case saved
        case failed(String)
    }

    @Published private(set) var status: Status = .idle

    private let store: PigeonStore
    private let slot: String
    private var lastSaved: RoleAutoSaveDraft
    private var pending: RoleAutoSaveDraft?
    private var inFlight = false

    init(store: PigeonStore, slot: String, initialSaved: RoleAutoSaveDraft) {
        self.store = store
        self.slot = slot
        self.lastSaved = initialSaved
    }

    func enqueue(_ draft: RoleAutoSaveDraft) {
        pending = draft
        startNextIfNeeded()
    }

    private func startNextIfNeeded() {
        guard !inFlight, let draft = pending else { return }
        pending = nil
        guard draft != lastSaved else { return }
        guard store.canWrite else {
            status = .failed(roleWriteBlockedNotice(store) ?? "当前不可修改角色。")
            return
        }
        inFlight = true
        status = .saving
        Task { @MainActor in
            guard let current = self.store.roles.first(where: { role in role.slot == self.slot }) else {
                self.inFlight = false
                self.status = .failed("角色不存在或尚未同步。")
                return
            }
            let ok = await self.store.upsertRole(
                slot: self.slot,
                displayName: draft.displayName,
                description: draft.descriptionText,
                colorToken: draft.colorToken,
                providerKind: draft.providerKind,
                sortOrder: current.sortOrder,
                enabled: draft.enabled,
                expectedRev: current.rev,
                defaultModel: draft.defaultModel,
                defaultReasoningEffort: draft.defaultReasoningEffort,
                defaultPermission: draft.defaultPermission,
                defaultSessionMode: draft.defaultSessionMode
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

private struct RoleEditorSheet: View {
    @ObservedObject var store: PigeonStore
    let original: RoleProfile?
    @Environment(\.dismiss) private var dismiss

    @State private var displayName: String
    @State private var descriptionText: String
    @State private var colorToken: String
    @State private var providerKind: String
    @State private var defaultModel: String
    @State private var defaultReasoningEffort: String
    @State private var defaultPermission: String
    @State private var defaultSessionMode: String
    @State private var enabled: Bool
    @State private var slot: String
    @State private var showAdvanced: Bool
    @State private var validationMessage: String?
    @State private var creating = false
    @State private var debounceTask: Task<Void, Never>?
    @StateObject private var autoSave: RoleAutoSaveQueue

    init(store: PigeonStore, original: RoleProfile?) {
        self.store = store
        self.original = original
        let token = original?.colorToken ?? "blue"
        let normalizedToken = RoleTone(rawValue: token) == nil ? "blue" : token
        let kind = original?.providerKind ?? ""
        let normalizedKind = kind.lowercased() == "none" ? "" : kind
        let permission = original?.defaultPermission ?? ""
        let validPermissions = ["", "readonly", "workspace", "elevated_once"]
        let normalizedPermission = validPermissions.contains(permission) ? permission : ""
        let sessionMode = original?.defaultSessionMode ?? ""
        let normalizedSessionMode = RoleSessionMode(rawValue: sessionMode)?.rawValue ?? ""
        let resolvedSlot = original?.slot ?? Self.makeSlot()
        _displayName = State(initialValue: original?.displayName ?? "")
        _descriptionText = State(initialValue: original?.description ?? "")
        _colorToken = State(initialValue: normalizedToken)
        _providerKind = State(initialValue: normalizedKind)
        _defaultModel = State(initialValue: original?.defaultModel ?? "")
        _defaultReasoningEffort = State(initialValue: original?.defaultReasoningEffort ?? "")
        _defaultPermission = State(initialValue: normalizedPermission)
        _defaultSessionMode = State(initialValue: normalizedSessionMode)
        _enabled = State(initialValue: original?.enabled ?? true)
        _slot = State(initialValue: resolvedSlot)
        _showAdvanced = State(initialValue: false)
        let baseline = RoleAutoSaveDraft(
            slot: resolvedSlot,
            displayName: (original?.displayName ?? "").trimmingCharacters(in: .whitespacesAndNewlines),
            descriptionText: (original?.description ?? "").trimmingCharacters(in: .whitespacesAndNewlines),
            colorToken: normalizedToken,
            providerKind: normalizedKind,
            defaultModel: (original?.defaultModel ?? "").trimmingCharacters(in: .whitespacesAndNewlines),
            defaultReasoningEffort: (original?.defaultReasoningEffort ?? "").trimmingCharacters(in: .whitespacesAndNewlines),
            defaultPermission: normalizedPermission,
            defaultSessionMode: normalizedSessionMode,
            enabled: original?.enabled ?? true
        )
        _autoSave = StateObject(
            wrappedValue: RoleAutoSaveQueue(
                store: store, slot: resolvedSlot, initialSaved: baseline
            )
        )
    }

    private static func makeSlot() -> String {
        let suffix = UUID().uuidString.replacingOccurrences(of: "-", with: "").lowercased()
        return "role_" + String(suffix.prefix(8))
    }

    var body: some View {
        Group {
            #if os(macOS)
            VStack(spacing: 0) {
                MacSheetHeaderBar(
                    title: title,
                    onClose: {
                        flushPendingAutoSave()
                        dismiss()
                    }
                )
                content
            }
            .frame(minWidth: 560, idealWidth: 620, minHeight: 600, idealHeight: 680)
            #else
            NavigationStack {
                content
                    .navigationTitle(title)
                    .navigationBarTitleDisplayMode(.inline)
                    .toolbar {
                        ToolbarItem(placement: .topBarTrailing) {
                            SheetCloseButton(action: {
                                flushPendingAutoSave()
                                dismiss()
                            })
                        }
                    }
            }
            #endif
        }
        .task { await store.loadEngineCatalog() }
    }

    private var title: String {
        original == nil ? "新建角色" : "编辑角色"
    }

    private var providerOptions: [RoleEngineOption] {
        var options = roleEngineOptions
        let current = providerKind.trimmingCharacters(in: .whitespacesAndNewlines)
        if !current.isEmpty, !options.contains(where: { option in option.value == current }) {
            options.append(RoleEngineOption(value: current, label: "\(current)（自定义引擎）"))
        }
        return options
    }

    private var selectedCatalogEntry: EngineCatalogEntry? {
        store.engineCatalogEntry(for: providerKind)
    }

    private var roleModelOptions: [EngineModelOption] {
        guard let entry = selectedCatalogEntry, entry.supportsModel else { return [] }
        return entry.models
    }

    private var selectedModelID: String? {
        let current = defaultModel.trimmingCharacters(in: .whitespacesAndNewlines)
        return current.isEmpty ? nil : current
    }

    private var roleEffortAvailability: RoleEffortAvailability? {
        selectedCatalogEntry?.effortAvailability(selectedModelID: selectedModelID)
    }

    private var roleEffortOptions: [String] {
        roleEffortAvailability?.options ?? []
    }

    private var showsDefaultEffortControl: Bool {
        roleEffortAvailability?.canChoose ?? false
    }

    private var defaultEffortReadOnlyHint: String {
        if let availability = roleEffortAvailability, !availability.canChoose {
            return availability.readOnlyHint ?? "当前引擎沿用默认推理配置"
        }
        if selectedCatalogEntry == nil {
            let current = providerKind.trimmingCharacters(in: .whitespacesAndNewlines)
            if current.isEmpty {
                return "未绑定引擎时沿用默认推理配置"
            }
            return "当前引擎沿用默认推理配置"
        }
        return ""
    }

    @ViewBuilder
    private var defaultModelControl: some View {
        let models = roleModelOptions
        let current = defaultModel.trimmingCharacters(in: .whitespacesAndNewlines)
        if selectedCatalogEntry?.supportsModel == false {
            Text("当前引擎沿用默认模型配置")
                .font(.callout)
                .foregroundStyle(.secondary)
                .accessibilityLabel("当前引擎沿用默认模型配置")
        } else if models.isEmpty {
            TextField("默认模型", text: $defaultModel, prompt: Text("留空跟随引擎默认"))
                .accessibilityLabel("默认模型")
        } else {
            Picker("默认模型", selection: $defaultModel) {
                Text("跟随引擎默认").tag("")
                ForEach(models) { option in
                    Text(option.displayName).tag(option.id)
                }
                if !current.isEmpty, !models.contains(where: { option in option.id == current }) {
                    Text("\(current)（当前值）").tag(current)
                }
            }
        }
    }

    @ViewBuilder
    private var defaultEffortControl: some View {
        let efforts = roleEffortOptions
        let current = defaultReasoningEffort.trimmingCharacters(in: .whitespacesAndNewlines)
        if showsDefaultEffortControl, !efforts.isEmpty {
            Picker("默认推理层级", selection: $defaultReasoningEffort) {
                Text("跟随模型/引擎默认").tag("")
                ForEach(efforts, id: \.self) { effort in
                    Text(HumanPresentation.reasoningEffortDisplayName(effort)).tag(effort)
                }
                if !current.isEmpty, !efforts.contains(current) {
                    Text("\(HumanPresentation.reasoningEffortDisplayName(current))（当前值）")
                        .tag(current)
                }
            }
        } else {
            Text(defaultEffortReadOnlyHint)
                .font(.callout)
                .foregroundStyle(.secondary)
                .accessibilityLabel(defaultEffortReadOnlyHint)
        }
    }

    private var content: some View {
        VStack(spacing: 0) {
            if let notice = roleWriteBlockedNotice(store) {
                Label(notice, systemImage: "info.circle")
                    .font(.callout)
                    .foregroundStyle(.orange)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(.horizontal, 20)
                    .padding(.vertical, 6)
            }

            Form {
                Section {
                    TextField("角色名称", text: $displayName, prompt: Text("例如：架构评审、测试官"))
                        .accessibilityLabel("角色名称")
                    TextField("职责说明", text: $descriptionText, prompt: Text("可选，简述这个角色负责什么"), axis: .vertical)
                        .lineLimit(2...5)
                        .accessibilityLabel("职责说明")
                } header: {
                    Text("角色")
                } footer: {
                    Text(
                        original == nil
                            ? "为新角色设定展示方式与额度来源。"
                            : "修改会自动保存并同步到双端，角色标识保持不变。"
                    )
                    .fixedSize(horizontal: false, vertical: true)
                }

                Section("头像色标") {
                    colorPicker
                }

                Section("绑定引擎 / 额度源") {
                    Picker("绑定引擎 / 额度源", selection: $providerKind) {
                        ForEach(providerOptions) { option in
                            Text(option.label).tag(option.value)
                        }
                    }
                    Toggle("启用", isOn: $enabled)
                    Text(enabled ? "启用后按绑定引擎在额度页展示。" : "停用后不占额度页展示，配置仍会保留。")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                }

                Section("默认执行配置") {
                    defaultModelControl
                    defaultEffortControl
                    Picker("默认授权档位", selection: $defaultPermission) {
                        Text("跟随工作区默认").tag("")
                        Text(WorkspacePermissionTier.readonly.displayName).tag("readonly")
                        Text(WorkspacePermissionTier.workspace.displayName).tag("workspace")
                        Text(WorkspacePermissionTier.elevatedOnce.displayName).tag("elevated_once")
                    }
                    Picker("默认会话续接", selection: $defaultSessionMode) {
                        Text("跟随系统默认（优先续接）").tag("")
                        Text("续接已有会话").tag(RoleSessionMode.resume.rawValue)
                        Text("每次新开会话").tag(RoleSessionMode.new.rawValue)
                    }
                    Text("角色默认值会用于该角色在所有议题中的派发；在议题输入栏单独选择后会按议题记住，未单独选择时自动沿用这里的默认值。")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                }

                Section {
                    DisclosureGroup("高级标识", isExpanded: $showAdvanced) {
                        if let original {
                            HStack(spacing: 8) {
                                Text("slot")
                                Text(original.slot)
                                    .font(.system(.body, design: .monospaced))
                                    .textSelection(.enabled)
                            }
                            Text("编辑时标识只读。")
                                .font(.caption)
                                .foregroundStyle(.secondary)
                        } else {
                            TextField("英文代号", text: $slot)
                                .font(.system(.body, design: .monospaced))
                                .accessibilityLabel("英文代号")
                            Text("已自动生成合规代号。通常无需修改；仅在需要与外部系统对齐时才展开改为小写英文代号。")
                                .font(.caption)
                                .foregroundStyle(.secondary)
                        }
                    }
                }
            }
            .formStyle(.grouped)
            .disabled(original != nil && !store.canWrite)
            .onAppear {
                if selectedCatalogEntry != nil, !showsDefaultEffortControl {
                    defaultReasoningEffort = ""
                }
            }
            .onChange(of: showsDefaultEffortControl) { _, visible in
                if !visible {
                    defaultReasoningEffort = ""
                }
            }
            .onChange(of: displayName) { _, _ in
                handleTextChange()
            }
            .onChange(of: descriptionText) { _, _ in
                handleTextChange()
            }
            .onChange(of: colorToken) { _, _ in
                handleImmediateChange()
            }
            .onChange(of: providerKind) { _, _ in
                if !showsDefaultEffortControl {
                    defaultReasoningEffort = ""
                }
                handleImmediateChange()
            }
            .onChange(of: defaultModel) { _, _ in
                if !showsDefaultEffortControl {
                    defaultReasoningEffort = ""
                }
                if usesModelTextField {
                    handleTextChange()
                } else {
                    handleImmediateChange()
                }
            }
            .onChange(of: defaultReasoningEffort) { _, _ in
                if showsDefaultEffortControl {
                    handleImmediateChange()
                }
            }
            .onChange(of: defaultPermission) { _, _ in
                handleImmediateChange()
            }
            .onChange(of: defaultSessionMode) { _, _ in
                handleImmediateChange()
            }
            .onChange(of: enabled) { _, _ in
                handleImmediateChange()
            }

            footer
        }
        .onDisappear { flushPendingAutoSave() }
    }

    private enum ExistingHint {
        case error(String)
        case saving
        case saved
    }

    private var existingHint: ExistingHint? {
        if let validationMessage { return .error(validationMessage) }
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

    @ViewBuilder
    private var footer: some View {
        if original == nil {
            Divider()
            HStack(alignment: .center, spacing: 12) {
                if let validationMessage {
                    Text(validationMessage)
                        .font(.caption)
                        .foregroundStyle(.red)
                        .lineLimit(2)
                        .frame(maxWidth: .infinity, alignment: .leading)
                } else {
                    Spacer(minLength: 0)
                }
                Button {
                    createRole()
                } label: {
                    Text(creating ? "创建中…" : "创建角色")
                }
                .buttonStyle(.borderedProminent)
                .disabled(!store.canWrite || creating)
                .keyboardShortcut(.defaultAction)
            }
            .padding(.horizontal, 20)
            .padding(.vertical, 12)
        } else if let existingHint {
            HStack(spacing: 6) {
                switch existingHint {
                case .error(let message):
                    Text(message)
                        .font(.caption)
                        .foregroundStyle(.red)
                        .lineLimit(2)
                case .saving:
                    ProgressView().controlSize(.small)
                    Text("同步中…")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                case .saved:
                    Image(systemName: "checkmark.circle.fill")
                        .font(.caption)
                        .foregroundStyle(.green)
                    Text("已自动保存")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                }
                Spacer(minLength: 0)
            }
            .padding(.horizontal, 20)
            .padding(.vertical, 10)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(Color.secondary.opacity(0.05))
            .overlay(alignment: .top) { Divider() }
        }
    }

    private var colorPicker: some View {
        HStack(spacing: 12) {
            ForEach(RoleTone.allCases, id: \.rawValue) { tone in
                Button {
                    colorToken = tone.rawValue
                } label: {
                    ZStack {
                        Circle()
                            .fill(tone.color)
                            .frame(width: 26, height: 26)
                        if colorToken == tone.rawValue {
                            Image(systemName: "checkmark")
                                .font(.system(size: 12, weight: .bold))
                                .foregroundStyle(.white)
                        }
                    }
                    .frame(width: 32, height: 32)
                    .overlay(
                        Circle()
                            .stroke(
                                colorToken == tone.rawValue ? tone.color : Color.clear,
                                lineWidth: 2
                            )
                            .padding(-3)
                    )
                }
                .buttonStyle(.plain)
                .accessibilityLabel("\(roleColorName(tone))色标")
                .accessibilityValue(colorToken == tone.rawValue ? "已选择" : "")
            }
        }
        .padding(.vertical, 2)
    }

    private func validationError() -> String? {
        let name = displayName.trimmingCharacters(in: .whitespacesAndNewlines)
        if name.isEmpty { return "请填写角色名称。" }
        if name.count > 64 { return "角色名称最多 64 个字符。" }
        let detail = descriptionText.trimmingCharacters(in: .whitespacesAndNewlines)
        if detail.count > 240 { return "职责说明最多 240 个字符。" }
        let model = defaultModel.trimmingCharacters(in: .whitespacesAndNewlines)
        if !roleOptionIsSafe(model, maxBytes: 256) {
            return "默认模型需为不超过 256 字节的安全引用。"
        }
        let effort = showsDefaultEffortControl
            ? defaultReasoningEffort.trimmingCharacters(in: .whitespacesAndNewlines)
            : ""
        if showsDefaultEffortControl, !roleOptionIsSafe(effort, maxBytes: 64) {
            return "默认推理层级需为不超过 64 字节的安全引用。"
        }
        if original == nil {
            let candidate = slot.trimmingCharacters(in: .whitespacesAndNewlines)
            if !roleSlotIsValid(candidate) {
                return "英文代号需以小写字母开头，仅含小写字母、数字、点、下划线和连字符，最长 64 个字符。"
            }
            if store.roles.contains(where: { role in role.slot == candidate }) {
                return "该英文代号已被使用，请换一个或直接编辑现有角色。"
            }
        }
        return nil
    }

    private var usesModelTextField: Bool {
        selectedCatalogEntry?.supportsModel != false && roleModelOptions.isEmpty
    }

    private var currentDraft: RoleAutoSaveDraft {
        let name = displayName.trimmingCharacters(in: .whitespacesAndNewlines)
        let detail = descriptionText.trimmingCharacters(in: .whitespacesAndNewlines)
        let model = defaultModel.trimmingCharacters(in: .whitespacesAndNewlines)
        let effort = showsDefaultEffortControl
            ? defaultReasoningEffort.trimmingCharacters(in: .whitespacesAndNewlines)
            : ""
        return RoleAutoSaveDraft(
            slot: original?.slot ?? slot.trimmingCharacters(in: .whitespacesAndNewlines),
            displayName: name,
            descriptionText: detail,
            colorToken: colorToken,
            providerKind: providerKind,
            defaultModel: model,
            defaultReasoningEffort: effort,
            defaultPermission: defaultPermission,
            defaultSessionMode: defaultSessionMode,
            enabled: enabled
        )
    }

    private func handleTextChange() {
        guard original != nil else { return }
        debounceTask?.cancel()
        debounceTask = Task { @MainActor in
            try? await Task.sleep(nanoseconds: 500_000_000)
            guard !Task.isCancelled else { return }
            enqueueAutoSave()
        }
    }

    private func handleImmediateChange() {
        guard original != nil else { return }
        debounceTask?.cancel()
        debounceTask = nil
        enqueueAutoSave()
    }

    @MainActor
    private func enqueueAutoSave() {
        guard original != nil else { return }
        if let message = validationError() {
            validationMessage = message
            return
        }
        validationMessage = nil
        autoSave.enqueue(currentDraft)
    }

    @MainActor
    private func flushPendingAutoSave() {
        guard original != nil else { return }
        debounceTask?.cancel()
        debounceTask = nil
        if let message = validationError() {
            validationMessage = message
            return
        }
        validationMessage = nil
        autoSave.enqueue(currentDraft)
    }

    @MainActor
    private func createRole() {
        validationMessage = nil
        if let message = validationError() {
            validationMessage = message
            return
        }
        guard store.canWrite else {
            validationMessage = roleWriteBlockedNotice(store) ?? "当前不可修改角色。"
            return
        }
        guard !creating else { return }
        creating = true
        let draft = currentDraft
        let resolvedSlot = original?.slot ?? slot.trimmingCharacters(in: .whitespacesAndNewlines)
        let order = (store.roles.map(\.sortOrder).max() ?? -1) + 1
        Task {
            let ok = await store.upsertRole(
                slot: resolvedSlot,
                displayName: draft.displayName,
                description: draft.descriptionText,
                colorToken: draft.colorToken,
                providerKind: draft.providerKind,
                sortOrder: order,
                enabled: draft.enabled,
                expectedRev: 0,
                defaultModel: draft.defaultModel,
                defaultReasoningEffort: draft.defaultReasoningEffort,
                defaultPermission: draft.defaultPermission,
                defaultSessionMode: draft.defaultSessionMode
            )
            creating = false
            if ok {
                dismiss()
            } else {
                validationMessage = store.lastCommandErrorMessage ?? "创建失败，请稍后再试。"
            }
        }
    }
}
