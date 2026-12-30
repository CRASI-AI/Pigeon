import SwiftUI

private struct WorkspaceGroup: Identifiable {
    let id: String
    let missions: [MissionSnapshot]
}

struct MissionListRow: View {
    @ObservedObject var store: PigeonStore
    let mission: MissionSnapshot

    var body: some View {
        HStack(alignment: .top, spacing: 10) {
            VStack(alignment: .leading, spacing: 3) {
                Text(mission.title)
                    .font(.headline)
                    .lineLimit(2)
                Text(mission.workspaceKey)
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    .lineLimit(1)
            }
            Spacer(minLength: 6)
            VStack(alignment: .trailing, spacing: 4) {
                if mission.state == "archived" {
                    StatusPill(text: "已归档", color: .secondary)
                }
                if store.isStopped { StoppedBadge() }
                PendingGateBadge(count: store.pendingGateCount(for: mission.id))
            }
        }
        .padding(.vertical, 3)
    }
}

/// iOS group-list screen. Missions are grouped by their big-theme workspace
/// key; each row loudly marks pending approvals and the global stopped state.
struct MissionListView: View {
    @ObservedObject var store: PigeonStore
    @State private var showingNewMission = false
    @State private var showingArchived = false

    private var activeMissions: [MissionSnapshot] {
        store.missions.filter { mission in mission.state != "archived" }
    }

    private var archivedMissions: [MissionSnapshot] {
        store.missions.filter { mission in mission.state == "archived" }
    }

    private var groups: [WorkspaceGroup] {
        var order: [String] = []
        var buckets: [String: [MissionSnapshot]] = [:]
        for mission in activeMissions {
            if buckets[mission.workspaceKey] == nil { order.append(mission.workspaceKey) }
            buckets[mission.workspaceKey, default: []].append(mission)
        }
        return order.sorted().map { key in WorkspaceGroup(id: key, missions: buckets[key] ?? []) }
    }

    var body: some View {
        List {
            if store.isStopped {
                StoppedBanner(store: store).listRowInsets(EdgeInsets())
            }
            if let offline = store.offlineSummary {
                OfflineBanner(
                    text: offline,
                    isReconnecting: store.connectionState == .connecting,
                    onRetry: {
                        Task { await store.reconnectNow(resetTransport: true) }
                    }
                ).listRowInsets(EdgeInsets())
            }
            if store.missions.isEmpty {
                Text("还没有议题。点右上角「新建议题」创建第一个议题。")
                    .foregroundStyle(.secondary)
            } else if activeMissions.isEmpty {
                Text("没有活跃的议题。已归档的议题可在下方展开查看或删除。")
                    .font(.callout)
                    .foregroundStyle(.secondary)
            }
            ForEach(groups) { group in
                Section {
                    ForEach(group.missions) { mission in
                        NavigationLink(value: mission.id) {
                            MissionListRow(store: store, mission: mission)
                        }
                    }
                } header: {
                    Text(group.id)
                }
            }
            if !archivedMissions.isEmpty {
                Section {
                    DisclosureGroup(isExpanded: $showingArchived) {
                        ForEach(archivedMissions) { mission in
                            NavigationLink(value: mission.id) {
                                MissionListRow(store: store, mission: mission)
                            }
                        }
                    } label: {
                        Label("已归档（\(archivedMissions.count)）", systemImage: "archivebox")
                            .font(.subheadline.weight(.semibold))
                            .foregroundStyle(.secondary)
                    }
                }
            }
        }
        .navigationTitle("议题")
        .toolbar {
            ToolbarItem(placement: .primaryAction) {
                Button {
                    showingNewMission = true
                } label: {
                    Label("新建议题", systemImage: "plus")
                }
                .disabled(!store.canWrite)
            }
        }
        .sheet(isPresented: $showingNewMission) {
            NewMissionSheet(store: store)
        }
        .refreshable {
            await store.resumeFromForeground()
        }
    }
}

struct NewMissionSheet: View {
    @ObservedObject var store: PigeonStore
    @Environment(\.dismiss) private var dismiss
    @State private var title = ""
    @State private var workspaceKey = ""
    @State private var submitting = false
    @State private var selectedDiscoveredPath: String?

    private var existingProjects: [String] {
        var seen = Set<String>()
        let missionKeys = store.missions
            .map { mission in mission.workspaceKey.trimmingCharacters(in: .whitespacesAndNewlines) }
            .filter { project in !project.isEmpty && seen.insert(project).inserted }
        let bindingKeys = store.workspaceBindings
            .map { binding in binding.workspaceKey.trimmingCharacters(in: .whitespacesAndNewlines) }
            .filter { project in !project.isEmpty && seen.insert(project).inserted }
        return (missionKeys + bindingKeys).sorted()
    }

    private var unboundDiscoveredProjects: [DiscoveredProject] {
        let existingKeys = Set(existingProjects)
        return store.discoveredProjects.filter { project in
            !project.alreadyBound && !existingKeys.contains(project.suggestedWorkspaceKey)
        }
    }

    private var selectedDiscoveredProject: DiscoveredProject? {
        guard let path = selectedDiscoveredPath else { return nil }
        return store.discoveredProjects.first { project in project.primaryPath == path }
    }

    private var hasProjectChoices: Bool {
        !existingProjects.isEmpty || !unboundDiscoveredProjects.isEmpty
    }

    var body: some View {
        Group {
            #if os(macOS)
            VStack(spacing: 0) {
                MacSheetHeaderBar(title: "新建议题", onClose: { dismiss() })
                newMissionForm
            }
            .frame(minWidth: 440, minHeight: 360)
            #else
            NavigationStack {
                newMissionForm
                    .navigationTitle("新建议题")
                    .navigationBarTitleDisplayMode(.inline)
                    .toolbar {
                        ToolbarItem(placement: .topBarTrailing) {
                            SheetCloseButton(action: { dismiss() })
                        }
                    }
            }
            #endif
        }
    }

    private var newMissionForm: some View {
        Form {
                Section {
                    TextField("议题名称", text: $title, prompt: Text("例如：Pigeon 界面打磨"))
                    TextField("所属项目", text: $workspaceKey, prompt: Text("例如：Pigeon"))
                    if hasProjectChoices {
                        projectPicker
                    } else if store.discoveredProjectsLoading {
                        HStack(spacing: 8) {
                            ProgressView().controlSize(.small)
                            Text("正在扫描已有项目…")
                                .font(.caption)
                                .foregroundStyle(.secondary)
                        }
                    }
                    if let selected = selectedDiscoveredProject {
                        Text("创建议题时会自动绑定目录 \(selected.primaryPath)")
                            .font(.caption)
                            .foregroundStyle(.secondary)
                            .fixedSize(horizontal: false, vertical: true)
                    }
                } header: {
                    Text("议题信息")
                } footer: {
                    Text("所属项目既是归类标签，也决定写冲突边界：同一项目同时只允许一个任务修改，不同项目可以并行。")
                }

                Section {
                    if !store.canWrite {
                        Text(store.isStopped ? "全局已急停：暂不能新建议题。" : "当前离线：暂不能新建议题。")
                            .font(.caption)
                            .foregroundStyle(.orange)
                    }
                    ErrorLine(
                        text: store.lastCommandErrorMessage,
                        onDismiss: { store.clearCommandError() }
                    )
                    Button {
                        submitting = true
                        Task {
                            let trimmedTitle = title.trimmingCharacters(in: .whitespacesAndNewlines)
                            var trimmedKey = workspaceKey.trimmingCharacters(in: .whitespacesAndNewlines)
                            if let project = selectedDiscoveredProject {
                                if project.alreadyBound,
                                   let boundKey = project.boundWorkspaceKey,
                                   !boundKey.isEmpty,
                                   store.workspaceBinding(for: trimmedKey) == nil {
                                    trimmedKey = boundKey
                                    workspaceKey = boundKey
                                }
                                if store.workspaceBinding(for: trimmedKey) == nil {
                                    let bound = await store.upsertWorkspace(
                                        workspaceKey: trimmedKey,
                                        primaryPath: project.primaryPath,
                                        extraPaths: [],
                                        providerHints: project.providerHints,
                                        defaultPermission: .readonly
                                    )
                                    if !bound {
                                        submitting = false
                                        return
                                    }
                                }
                            }
                            let ok = await store.createMission(
                                title: trimmedTitle, workspaceKey: trimmedKey, templateRef: "core/0.1"
                            )
                            submitting = false
                            if ok { dismiss() }
                        }
                    } label: {
                        HStack {
                            if submitting { ProgressView().controlSize(.small) }
                            Text("创建议题")
                                .fontWeight(.semibold)
                        }
                        .frame(maxWidth: .infinity)
                    }
                    .buttonStyle(.borderedProminent)
                    .controlSize(.large)
                    .disabled(submitting || !store.canWrite || title.trimmingCharacters(in: .whitespaces).isEmpty
                              || workspaceKey.trimmingCharacters(in: .whitespaces).isEmpty)
                }
            }
            #if os(macOS)
            .formStyle(.grouped)
            #endif
            #if os(iOS)
            .listSectionSpacing(18)
            #endif
            .task {
                await store.loadDiscoveredProjects(force: true)
            }
            .onChange(of: workspaceKey) { _, newValue in
                guard let path = selectedDiscoveredPath,
                      let project = store.discoveredProjects.first(where: { project in
                          project.primaryPath == path
                      }) else {
                    return
                }
                if newValue.trimmingCharacters(in: .whitespacesAndNewlines) != project.suggestedWorkspaceKey {
                    selectedDiscoveredPath = nil
                }
            }
    }

    private var projectPicker: some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack(spacing: 8) {
                Text("已有项目 / 工作区")
                    .font(.caption)
                    .foregroundStyle(.secondary)
                Spacer(minLength: 8)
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
            }
            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 8) {
                    ForEach(existingProjects, id: \.self) { project in
                        let selected = workspaceKey.trimmingCharacters(in: .whitespacesAndNewlines) == project
                        Button {
                            selectedDiscoveredPath = nil
                            workspaceKey = project
                        } label: {
                            Text(project)
                                .font(.caption.weight(selected ? .semibold : .regular))
                                .lineLimit(1)
                                .foregroundStyle(selected ? Color.accentColor : Color.primary)
                                .padding(.horizontal, 10)
                                .padding(.vertical, 5)
                                .background(
                                    selected ? Color.accentColor.opacity(0.14) : Color.secondary.opacity(0.10),
                                    in: Capsule()
                                )
                                .overlay(
                                    Capsule().stroke(
                                        selected ? Color.accentColor.opacity(0.35) : Color.clear,
                                        lineWidth: 1
                                    )
                                )
                        }
                        .buttonStyle(.plain)
                        .accessibilityLabel("选择项目 \(project)")
                    }
                    ForEach(unboundDiscoveredProjects) { project in
                        let selected = selectedDiscoveredPath == project.primaryPath
                        Button {
                            selectedDiscoveredPath = project.primaryPath
                            workspaceKey = project.suggestedWorkspaceKey
                        } label: {
                            VStack(alignment: .leading, spacing: 2) {
                                Text(project.displayName)
                                    .font(.caption.weight(selected ? .semibold : .regular))
                                    .lineLimit(1)
                                    .foregroundStyle(selected ? Color.accentColor : Color.primary)
                                Text(discoveredSourceText(project))
                                    .font(.caption2)
                                    .lineLimit(1)
                                    .foregroundStyle(.secondary)
                            }
                            .padding(.horizontal, 10)
                            .padding(.vertical, 5)
                            .background(
                                selected ? Color.accentColor.opacity(0.14) : Color.secondary.opacity(0.10),
                                in: RoundedRectangle(cornerRadius: 8)
                            )
                            .overlay(
                                RoundedRectangle(cornerRadius: 8).stroke(
                                    selected ? Color.accentColor.opacity(0.35) : Color.secondary.opacity(0.14),
                                    lineWidth: 1
                                )
                            )
                        }
                        .buttonStyle(.plain)
                        .accessibilityLabel("选择未绑定项目 \(project.displayName)")
                    }
                }
                .padding(.vertical, 1)
            }
        }
    }

    private func discoveredSourceText(_ project: DiscoveredProject) -> String {
        let labels = project.providerLabels
        let sources = labels.isEmpty ? "已有项目" : labels.joined(separator: "/")
        return "未绑定 · \(sources)"
    }
}
