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
                OfflineBanner(text: offline).listRowInsets(EdgeInsets())
            }
            if store.missions.isEmpty {
                Text("还没有群。点右上角「新建群」创建第一个群聊。")
                    .foregroundStyle(.secondary)
            } else if activeMissions.isEmpty {
                Text("没有活跃的群聊。已归档的群聊可在下方展开查看或删除。")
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
        .navigationTitle("群聊")
        .toolbar {
            ToolbarItem(placement: .primaryAction) {
                Button {
                    showingNewMission = true
                } label: {
                    Label("新建群", systemImage: "plus")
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

    private var existingProjects: [String] {
        var seen = Set<String>()
        return store.missions
            .map { mission in mission.workspaceKey.trimmingCharacters(in: .whitespacesAndNewlines) }
            .filter { project in !project.isEmpty && seen.insert(project).inserted }
            .sorted()
    }

    var body: some View {
        NavigationStack {
            Form {
                Section {
                    TextField("群聊名称", text: $title, prompt: Text("例如：Pigeon 界面打磨"))
                    TextField("所属项目", text: $workspaceKey, prompt: Text("例如：Pigeon"))
                    if !existingProjects.isEmpty {
                        existingProjectPicker
                    }
                } header: {
                    Text("群聊信息")
                } footer: {
                    Text("所属项目既是归类标签，也决定写冲突边界：同一项目同时只允许一个任务修改，不同项目可以并行。")
                }

                Section {
                    if !store.canWrite {
                        Text(store.isStopped ? "全局已急停：暂不能新建群聊。" : "当前离线：暂不能新建群聊。")
                            .font(.caption)
                            .foregroundStyle(.orange)
                    }
                    ErrorLine(text: store.lastCommandErrorMessage)
                    Button {
                        submitting = true
                        Task {
                            let ok = await store.createMission(
                                title: title, workspaceKey: workspaceKey, templateRef: "core/0.1"
                            )
                            submitting = false
                            if ok { dismiss() }
                        }
                    } label: {
                        HStack {
                            if submitting { ProgressView().controlSize(.small) }
                            Text("创建群聊")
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
            .navigationTitle("新建群")
            #if os(macOS)
            .formStyle(.grouped)
            #endif
            #if os(iOS)
            .listSectionSpacing(18)
            #endif
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("取消") { dismiss() }
                }
            }
        }
        #if os(macOS)
        .frame(minWidth: 440, minHeight: 360)
        #endif
    }

    private var existingProjectPicker: some View {
        VStack(alignment: .leading, spacing: 6) {
            Text("已有项目")
                .font(.caption)
                .foregroundStyle(.secondary)
            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 8) {
                    ForEach(existingProjects, id: \.self) { project in
                        let selected = workspaceKey.trimmingCharacters(in: .whitespacesAndNewlines) == project
                        Button {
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
                }
                .padding(.vertical, 1)
            }
        }
    }
}
