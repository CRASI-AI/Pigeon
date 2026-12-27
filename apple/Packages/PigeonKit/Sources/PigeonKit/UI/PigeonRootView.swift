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
    case connection
}

private struct MacShellView: View {
    @ObservedObject var store: PigeonStore
    @State private var selection: MacDestination?
    @State private var showingNewMission = false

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
                if store.missions.isEmpty {
                    Section("群聊") {
                        Text("还没有群").font(.caption).foregroundStyle(.secondary)
                    }
                }
                Section("全局") {
                    Label("全局额度", systemImage: "gauge.with.needle")
                        .tag(MacDestination.quotas)
                    Label("角色管理", systemImage: "person.2.badge.gearshape")
                        .tag(MacDestination.roles)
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
            ensureSelection(ids: store.missions.map(\.id))
            applyPendingMissionNavigation()
        }
        .onChange(of: store.missions.map(\.id)) { _, ids in
            ensureSelection(ids: ids)
            applyPendingMissionNavigation()
        }
        .onChange(of: store.pendingNavigationMissionID) { _, _ in
            applyPendingMissionNavigation()
        }
    }

    private var missionGroups: [MacMissionGroup] {
        var order: [String] = []
        var buckets: [String: [MissionSnapshot]] = [:]
        for mission in store.missions {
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
        case .connection:
            PairingConnectionView(store: store)
        case .none:
            Text("从左侧选择一个群聊，或打开全局额度 / 角色管理 / 配对与连接。")
                .foregroundStyle(.secondary)
        }
    }

    private func ensureSelection(ids: [String]) {
        if case .mission(let current) = selection, ids.contains(current) { return }
        if selection == nil || isMissionSelection {
            selection = ids.first.map(MacDestination.mission)
        }
    }

    private var isMissionSelection: Bool {
        if case .mission = selection { return true }
        return false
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
