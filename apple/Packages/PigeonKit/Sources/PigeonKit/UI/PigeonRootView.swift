import SwiftUI

/// The single shared SwiftUI entry point. macOS uses a two-column
/// NavigationSplitView; iOS uses a TabView with a NavigationStack per tab.
/// scenePhase == .active triggers cursor catch-up + WS reconnect.
public struct PigeonRootView: View {
    @ObservedObject private var store: PigeonStore
    @Environment(\.scenePhase) private var scenePhase
    @State private var didStart = false

    public init(store: PigeonStore) {
        self.store = store
    }

    public var body: some View {
        Group {
            if store.connectionState == .unpaired || store.connectionState == .revoked {
                NavigationStack {
                    PairingConnectionView(store: store)
                }
            } else {
                #if os(macOS)
                MacShellView(store: store)
                #else
                PhoneShellView(store: store)
                #endif
            }
        }
        .task {
            guard !didStart else { return }
            didStart = true
            await store.restore()
            await store.syncRemoteNotificationRegistration()
        }
        .onChange(of: scenePhase) { _, newPhase in
            if newPhase == .active {
                Task { await store.resumeFromForeground() }
            }
        }
    }
}

#if os(macOS)
private struct MacMissionGroup: Identifiable {
    let id: String
    let missions: [MissionSnapshot]
}

private enum MacDestination: Hashable {
    case mission(String)
    case quotas
    case roles
    case workspaces
    case connection
}

private struct MacShellView: View {
    @ObservedObject var store: PigeonStore
    @State private var selection: MacDestination?
    @State private var showingNewMission = false
    @State private var showingArchived = false

    var body: some View {
        NavigationSplitView {
            List(selection: $selection) {
                ForEach(missionGroups) { group in
                    Section(group.id) {
                        ForEach(group.missions) { mission in
                            MissionListRow(store: store, mission: mission)
                                .tag(MacDestination.mission(mission.id))
                        }
                    }
                }
                if activeMissions.isEmpty {
                    Section("群聊") {
                        Text("没有活跃的群").font(.caption).foregroundStyle(.secondary)
                    }
                }
                if !archivedMissions.isEmpty {
                    Section {
                        DisclosureGroup(isExpanded: $showingArchived) {
                            ForEach(archivedMissions) { mission in
                                MissionListRow(store: store, mission: mission)
                                    .tag(MacDestination.mission(mission.id))
                            }
                        } label: {
                            Label("已归档（\(archivedMissions.count)）", systemImage: "archivebox")
                                .font(.subheadline.weight(.semibold))
                                .foregroundStyle(.secondary)
                        }
                    }
                }
                Section("全局") {
                    Label("全局额度", systemImage: "gauge.with.needle")
                        .tag(MacDestination.quotas)
                    Label("角色管理", systemImage: "person.2.badge.gearshape")
                        .tag(MacDestination.roles)
                    Label("工作区", systemImage: "folder.badge.gearshape")
                        .tag(MacDestination.workspaces)
                    Label("配对与连接", systemImage: "link")
                        .tag(MacDestination.connection)
                }
            }
            .listStyle(.sidebar)
            .navigationTitle("Pigeon")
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
        } detail: {
            detail
        }
        .navigationSplitViewStyle(.balanced)
        .onAppear {
            ensureSelection(previousIDs: [], ids: store.missions.map(\.id))
            applyPendingMissionNavigation()
        }
        .onChange(of: store.missions.map(\.id)) { oldIDs, ids in
            ensureSelection(previousIDs: oldIDs, ids: ids)
            applyPendingMissionNavigation()
        }
        .onChange(of: store.pendingNavigationMissionID) { _, _ in
            applyPendingMissionNavigation()
        }
    }

    private var activeMissions: [MissionSnapshot] {
        store.missions.filter { mission in mission.state != "archived" }
    }

    private var archivedMissions: [MissionSnapshot] {
        store.missions.filter { mission in mission.state == "archived" }
    }

    private var missionGroups: [MacMissionGroup] {
        var order: [String] = []
        var buckets: [String: [MissionSnapshot]] = [:]
        for mission in activeMissions {
            if buckets[mission.workspaceKey] == nil { order.append(mission.workspaceKey) }
            buckets[mission.workspaceKey, default: []].append(mission)
        }
        return order.sorted().map { key in
            MacMissionGroup(id: key, missions: buckets[key] ?? [])
        }
    }

    @ViewBuilder
    private var detail: some View {
        switch selection {
        case .mission(let id):
            MissionChatView(store: store, missionID: id)
        case .quotas:
            QuotaView(store: store)
        case .roles:
            RoleManagementView(store: store)
        case .workspaces:
            WorkspaceBindingView(store: store)
        case .connection:
            PairingConnectionView(store: store)
        case .none:
            Text("从左侧选择一个群聊，或打开全局额度 / 角色管理 / 工作区 / 配对与连接。")
                .foregroundStyle(.secondary)
        }
    }

    private func ensureSelection(previousIDs: [String], ids: [String]) {
        let currentIDs = Set(ids)
        if case .mission(let current) = selection {
            if currentIDs.contains(current) { return }
            // The selected mission was deleted. Prefer the next active mission
            // in sidebar order, then fall back to the first active one. With no
            // active mission left the selection is cleared.
            let activeIDs = activeMissions.map(\.id)
            if let previousIndex = previousIDs.firstIndex(of: current) {
                for candidate in previousIDs.dropFirst(previousIndex + 1) where activeIDs.contains(candidate) {
                    selection = .mission(candidate)
                    return
                }
            }
            selection = activeIDs.first.map(MacDestination.mission)
            return
        }
        if selection == nil {
            selection = activeMissions.first.map(\.id).map(MacDestination.mission)
        }
    }

    /// A notification tap always replaces whatever is selected (quota, roles,
    /// connection, or another chat) with the target mission's chat and asks
    /// the store to catch up from the Hub.
    private func applyPendingMissionNavigation() {
        guard let missionID = store.pendingNavigationMissionID else { return }
        selection = .mission(missionID)
        store.consumePendingNavigationMissionID()
        Task { await store.resumeFromForeground() }
    }
}
#endif

#if os(iOS)
private struct PhoneShellView: View {
    @ObservedObject var store: PigeonStore
    @State private var selectedTab = 0
    @State private var chatPath: [String] = []

    var body: some View {
        TabView(selection: $selectedTab) {
            NavigationStack(path: $chatPath) {
                MissionListView(store: store)
                    .navigationDestination(for: String.self) { missionID in
                        MissionChatView(store: store, missionID: missionID)
                    }
            }
            .tabItem { Label("群聊", systemImage: "bubble.left.and.bubble.right") }
            .tag(0)

            NavigationStack {
                QuotaView(store: store)
            }
            .tabItem { Label("额度", systemImage: "gauge.with.needle") }
            .tag(1)

            NavigationStack {
                RoleManagementView(store: store)
            }
            .tabItem { Label("角色", systemImage: "person.2") }
            .tag(2)

            NavigationStack {
                PairingConnectionView(store: store)
            }
            .tabItem { Label("连接", systemImage: "link") }
            .tag(3)
        }
        .onAppear { applyPendingMissionNavigation() }
        .onChange(of: store.pendingNavigationMissionID) { _, _ in
            applyPendingMissionNavigation()
        }
        .onChange(of: store.missions.map(\.id)) { _, ids in
            pruneDeletedChatPath(ids)
        }
    }

    private func pruneDeletedChatPath(_ ids: [String]) {
        let alive = Set(ids)
        guard chatPath.contains(where: { missionID in !alive.contains(missionID) }) else { return }
        chatPath.removeAll { missionID in !alive.contains(missionID) }
    }

    /// Always switch to the chat tab, replace the navigation path with the
    /// notification's mission, consume the pending target, and force a
    /// foreground catch-up read.
    private func applyPendingMissionNavigation() {
        guard let missionID = store.pendingNavigationMissionID else { return }
        selectedTab = 0
        chatPath = [missionID]
        store.consumePendingNavigationMissionID()
        Task { await store.resumeFromForeground() }
    }
}
#endif
