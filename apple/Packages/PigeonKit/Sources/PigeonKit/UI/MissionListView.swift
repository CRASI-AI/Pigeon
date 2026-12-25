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
                Text("rev \(mission.rev)")
                    .font(.caption2)
                    .foregroundStyle(.tertiary)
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
                Text("还没有群。点右上角「新建群」创建第一个大主题。")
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

    var body: some View {
        NavigationStack {
            Form {
                Section("大主题") {
                    TextField("群名", text: $title)
                    TextField("工作区标识（workspace_key）", text: $workspaceKey)
                    TextField("模板引用", text: $templateRef)
                }
                Section {
                    if !store.canWrite {
                        Text(store.isStopped ? "全局已急停：不能新建群。" : "离线：不能新建群，也不会缓存补发。")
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
                            Text("创建群")
                        }
                    }
                    .disabled(submitting || !store.canWrite || title.trimmingCharacters(in: .whitespaces).isEmpty
                              || workspaceKey.trimmingCharacters(in: .whitespaces).isEmpty)
                } header: {
                    Text("create_mission（POST /v0/commands）")
                }
            }
            .navigationTitle("新建群")
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("取消") { dismiss() }
                }
            }
        }
    }
}
