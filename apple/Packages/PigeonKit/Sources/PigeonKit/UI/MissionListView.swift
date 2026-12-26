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

    private var groups: [WorkspaceGroup] {
        var order: [String] = []
        var buckets: [String: [MissionSnapshot]] = [:]
        for mission in store.missions {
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
    @State private var templateRef = "core/0.1"
    @State private var submitting = false
    @State private var showingAdvanced = false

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
                    TextField("群聊名称，例如：Pigeon 界面打磨", text: $title)
                    TextField("所属项目，例如：Pigeon", text: $workspaceKey)
                    if !existingProjects.isEmpty {
                        existingProjectPicker
                    }
                } header: {
                    Text("群聊信息")
                } footer: {
                    Text("同一项目下的群会自动归在一起，且同一时间只允许一个任务修改该项目代码。")
                }

                DisclosureGroup("高级设置", isExpanded: $showingAdvanced) {
                    TextField("协作模板", text: $templateRef)
                    Text("默认 core/0.1，普通使用无需填写。")
                        .font(.caption)
                        .foregroundStyle(.secondary)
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
                                title: title, workspaceKey: workspaceKey, templateRef: templateRef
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
