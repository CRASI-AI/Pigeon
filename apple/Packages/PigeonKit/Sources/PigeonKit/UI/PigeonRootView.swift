import SwiftUI
#if os(macOS)
import AppKit
#elseif os(iOS)
import UIKit
#endif

/// The single shared SwiftUI entry point.
/// - macOS always uses the two-column `SidebarShellView`.
/// - iPad regular width shares the same sidebar shell.
/// - iPhone (and narrow iPad Slide Over) uses the compact three-tab shell.
/// scenePhase == .active triggers cursor catch-up + WS reconnect.
public struct PigeonRootView: View {
    @ObservedObject private var store: PigeonStore
    @Environment(\.scenePhase) private var scenePhase
    #if os(iOS)
    @Environment(\.horizontalSizeClass) private var horizontalSizeClass
    #endif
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
                SidebarShellView(store: store)
                #else
                if horizontalSizeClass == .regular {
                    SidebarShellView(store: store)
                } else {
                    PhoneShellView(store: store)
                }
                #endif
            }
        }
        .preferredColorScheme(store.appearancePreference.colorScheme)
        .onAppear {
            applyPlatformAppearance(store.appearancePreference)
        }
        .onChange(of: store.appearancePreference) { _, preference in
            applyPlatformAppearance(preference)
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

    /// Keep native window chrome, sheets/popovers and the keyboard in sync
    /// with the in-app preference, including returning to follow the system.
    private func applyPlatformAppearance(_ preference: PigeonAppearancePreference) {
        #if os(macOS)
        let appearance: NSAppearance?
        switch preference {
        case .system:
            appearance = nil
        case .light:
            appearance = NSAppearance(named: .aqua)
        case .dark:
            appearance = NSAppearance(named: .darkAqua)
        }
        NSApp?.appearance = appearance
        #elseif os(iOS)
        let style: UIUserInterfaceStyle
        switch preference {
        case .system:
            style = .unspecified
        case .light:
            style = .light
        case .dark:
            style = .dark
        }
        let windows = UIApplication.shared.connectedScenes
            .compactMap { scene in scene as? UIWindowScene }
            .flatMap(\.windows)
        for window in windows {
            window.overrideUserInterfaceStyle = style
        }
        #endif
    }
}

private struct SidebarMissionGroup: Identifiable {
    let id: String
    let missions: [MissionSnapshot]
}

private enum SidebarDestination: Hashable {
    case mission(String)
    case quotas
    case roles
    case workspaces
    case settings
}

let iPadSidebarWidthDefaultsKey = "pigeon.ipad.sidebar_width"
let iPadSidebarDefaultWidth: CGFloat = 290

func clampIPadSidebarWidth(_ width: CGFloat, containerWidth: CGFloat) -> CGFloat {
    let minWidth: CGFloat = 220
    let maxWidth = min(420, max(260, containerWidth * 0.48))
    let candidate = width.isFinite ? width : iPadSidebarDefaultWidth
    return min(max(candidate, minWidth), maxWidth)
}

/// Shared two-column shell for macOS and regular-width iPad.
private struct SidebarShellView: View {
    @ObservedObject var store: PigeonStore
    @State private var selection: SidebarDestination?
    @State private var showingNewMission = false
    @State private var showingArchived = false
    #if os(macOS)
    @State private var columnVisibility: NavigationSplitViewVisibility = .all
    #endif

    var body: some View {
        Group {
            #if os(iOS)
            IPadSidebarShell(selection: $selection) {
                sidebarColumn
            } detail: {
                detail
            }
            #else
            NavigationSplitView(columnVisibility: $columnVisibility) {
                sidebarColumn
                    .navigationSplitViewColumnWidth(min: 220, ideal: 260, max: 400)
            } detail: {
                detail
            }
            .navigationSplitViewStyle(.balanced)
            #endif
        }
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

    private var sidebarColumn: some View {
        List(selection: $selection) {
            ForEach(missionGroups) { group in
                Section(group.id) {
                    ForEach(group.missions) { mission in
                        MissionListRow(store: store, mission: mission)
                            .tag(SidebarDestination.mission(mission.id))
                    }
                }
            }
            if activeMissions.isEmpty {
                Section("议题") {
                    Text("没有活跃的议题").font(.caption).foregroundStyle(.secondary)
                }
            }
            if !archivedMissions.isEmpty {
                Section {
                    DisclosureGroup(isExpanded: $showingArchived) {
                        ForEach(archivedMissions) { mission in
                            MissionListRow(store: store, mission: mission)
                                .tag(SidebarDestination.mission(mission.id))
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
                    .tag(SidebarDestination.quotas)
                Label("工作区", systemImage: "folder.badge.gearshape")
                    .tag(SidebarDestination.workspaces)
                Label("角色管理", systemImage: "person.2.badge.gearshape")
                    .tag(SidebarDestination.roles)
                Label("设置", systemImage: "gearshape")
                    .tag(SidebarDestination.settings)
            }
        }
        .listStyle(.sidebar)
        .navigationTitle("Pigeon")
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
    }

    private var activeMissions: [MissionSnapshot] {
        store.missions.filter { mission in mission.state != "archived" }
    }

    private var archivedMissions: [MissionSnapshot] {
        store.missions.filter { mission in mission.state == "archived" }
    }

    private var missionGroups: [SidebarMissionGroup] {
        var order: [String] = []
        var buckets: [String: [MissionSnapshot]] = [:]
        for mission in activeMissions {
            if buckets[mission.workspaceKey] == nil { order.append(mission.workspaceKey) }
            buckets[mission.workspaceKey, default: []].append(mission)
        }
        return order.sorted().map { key in
            SidebarMissionGroup(id: key, missions: buckets[key] ?? [])
        }
    }

    @ViewBuilder
    private var detail: some View {
        switch selection {
        case .mission(let id):
            MissionChatView(store: store, missionID: id, isEmbeddedInSidebar: true)
        case .quotas:
            QuotaView(store: store)
        case .roles:
            RoleManagementView(store: store)
        case .workspaces:
            WorkspaceBindingView(store: store)
        case .settings:
            PairingConnectionView(store: store)
        case .none:
            Text("从左侧选择一个议题，或打开全局额度 / 工作区 / 角色管理 / 设置。")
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
            selection = activeIDs.first.map(SidebarDestination.mission)
            return
        }
        if selection == nil {
            selection = activeMissions.first.map(\.id).map(SidebarDestination.mission)
        }
    }

    /// A notification tap always replaces whatever is selected (quota, roles,
    /// workspaces, settings, or another mission) with the target mission and
    /// asks the store to catch up from the Hub.
    private func applyPendingMissionNavigation() {
        guard let missionID = store.pendingNavigationMissionID else { return }
        selection = .mission(missionID)
        guard store.state.control != nil else {
            Task { await store.resumeFromForeground() }
            return
        }
        guard store.missions.contains(where: { mission in mission.id == missionID }) else {
            Task { await store.resumeFromForeground() }
            return
        }
        store.consumePendingNavigationMissionID()
        Task {
            await store.resumeFromForeground()
            await store.ensureMessagesLoaded(missionID: missionID)
        }
    }
}

#if os(iOS)
private struct IPadSidebarShell<Sidebar: View, Detail: View>: View {
    @Binding var selection: SidebarDestination?
    let sidebar: Sidebar
    let detail: Detail
    @State private var sidebarWidth: CGFloat
    @State private var sidebarCollapsed = false
    @State private var dragStartWidth: CGFloat?

    init(
        selection: Binding<SidebarDestination?>,
        @ViewBuilder sidebar: () -> Sidebar,
        @ViewBuilder detail: () -> Detail
    ) {
        self._selection = selection
        self.sidebar = sidebar()
        self.detail = detail()
        let saved = UserDefaults.standard.double(forKey: iPadSidebarWidthDefaultsKey)
        let initial = saved > 0 ? CGFloat(saved) : iPadSidebarDefaultWidth
        self._sidebarWidth = State(initialValue: initial)
    }

    var body: some View {
        GeometryReader { geometry in
            let containerWidth = geometry.size.width
            let width = clampIPadSidebarWidth(sidebarWidth, containerWidth: containerWidth)
            HStack(spacing: 0) {
                if !sidebarCollapsed {
                    NavigationStack {
                        sidebar
                    }
                    .frame(width: width)
                    .frame(maxHeight: .infinity)
                    .clipped()

                    resizeHandle(currentWidth: width, containerWidth: containerWidth)
                }

                NavigationStack {
                    detail
                        .toolbar {
                            ToolbarItem(placement: .topBarLeading) {
                                Button {
                                    withAnimation(.easeInOut(duration: 0.2)) {
                                        sidebarCollapsed.toggle()
                                    }
                                } label: {
                                    Image(systemName: "sidebar.left")
                                }
                                .accessibilityLabel(sidebarCollapsed ? "展开左侧栏" : "收起左侧栏")
                                .help(sidebarCollapsed ? "展开左侧栏" : "收起左侧栏")
                            }
                        }
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            }
            .coordinateSpace(name: "pigeon-ipad-split")
            .onAppear {
                sidebarWidth = width
            }
            .onChange(of: containerWidth) { _, newWidth in
                let clamped = clampIPadSidebarWidth(sidebarWidth, containerWidth: newWidth)
                if sidebarWidth != clamped {
                    sidebarWidth = clamped
                }
            }
        }
    }

    private func resizeHandle(currentWidth: CGFloat, containerWidth: CGFloat) -> some View {
        ZStack {
            Rectangle()
                .fill(Color.primary.opacity(0.14))
                .frame(width: 0.5)
                .frame(maxHeight: .infinity)
            Capsule()
                .fill(
                    dragStartWidth != nil
                        ? Color.accentColor.opacity(0.65)
                        : Color.secondary.opacity(0.36)
                )
                .frame(width: 4, height: 34)
        }
        .frame(width: 16)
        .frame(maxHeight: .infinity)
        .contentShape(Rectangle())
        .gesture(
            DragGesture(minimumDistance: 2, coordinateSpace: .named("pigeon-ipad-split"))
                .onChanged { value in
                    let start = dragStartWidth ?? currentWidth
                    if dragStartWidth == nil { dragStartWidth = start }
                    sidebarWidth = clampIPadSidebarWidth(
                        start + value.translation.width,
                        containerWidth: containerWidth
                    )
                }
                .onEnded { value in
                    let start = dragStartWidth ?? currentWidth
                    let finalWidth = clampIPadSidebarWidth(
                        start + value.translation.width,
                        containerWidth: containerWidth
                    )
                    sidebarWidth = finalWidth
                    dragStartWidth = nil
                    UserDefaults.standard.set(
                        Double(finalWidth), forKey: iPadSidebarWidthDefaultsKey
                    )
                }
        )
        .simultaneousGesture(
            TapGesture(count: 2).onEnded {
                let restored = clampIPadSidebarWidth(
                    iPadSidebarDefaultWidth, containerWidth: containerWidth
                )
                withAnimation(.easeInOut(duration: 0.18)) {
                    sidebarWidth = restored
                }
                dragStartWidth = nil
                UserDefaults.standard.set(
                    Double(restored), forKey: iPadSidebarWidthDefaultsKey
                )
            }
        )
        .accessibilityLabel("调整左侧栏宽度")
        .accessibilityHint("左右拖动调整宽度，双击恢复默认宽度")
    }
}
#endif

#if os(iOS)
private struct PhoneShellView: View {
    @ObservedObject var store: PigeonStore
    @State private var selectedTab = 0
    @State private var chatPath: [String] = []
    @State private var pendingSnapshotResumeMissionID: String?
    @State private var pendingCatchUpMissionID: String?
    @State private var navigationTaskMissionID: String?

    var body: some View {
        TabView(selection: $selectedTab) {
            NavigationStack(path: $chatPath) {
                MissionListView(store: store)
                    .navigationDestination(for: String.self) { missionID in
                        MissionChatView(store: store, missionID: missionID)
                    }
            }
            .tabItem { Label("议题", systemImage: "text.bubble") }
            .tag(0)

            NavigationStack {
                QuotaView(store: store)
            }
            .tabItem { Label("额度", systemImage: "gauge.with.needle") }
            .tag(1)

            NavigationStack {
                PairingConnectionView(store: store, showWorkspaceAndRoleNavigation: true)
            }
            .tabItem { Label("设置", systemImage: "gearshape") }
            .tag(2)
        }
        .onAppear { applyPendingMissionNavigation() }
        .onChange(of: store.pendingNavigationMissionID) { _, _ in
            applyPendingMissionNavigation()
        }
        .onChange(of: store.missions.map(\.id)) { _, ids in
            pruneDeletedChatPath(ids)
            applyPendingMissionNavigation()
        }
        .onChange(of: store.connectionState) { _, _ in
            applyPendingMissionNavigation()
        }
        .onChange(of: store.lastSyncedAt) { _, _ in
            applyPendingMissionNavigation()
        }
    }

    private func pruneDeletedChatPath(_ ids: [String]) {
        // A cold-start snapshot is still empty until bootstrap completes.
        // Pruning the freshly routed path during that window would immediately
        // drop the notification target.
        guard store.state.control != nil else { return }
        let alive = Set(ids)
        guard chatPath.contains(where: { missionID in !alive.contains(missionID) }) else { return }
        chatPath.removeAll { missionID in !alive.contains(missionID) }
    }

    /// Route a notification target without dropping it while the first
    /// snapshot is still in flight. Only consume after the target is present
    /// in the snapshot and has been installed as the chat navigation path.
    private func applyPendingMissionNavigation() {
        guard let missionID = store.pendingNavigationMissionID else {
            pendingSnapshotResumeMissionID = nil
            pendingCatchUpMissionID = nil
            navigationTaskMissionID = nil
            return
        }
        synchronizeNavigationTracking(with: missionID)

        guard store.state.control != nil else {
            if pendingSnapshotResumeMissionID != missionID {
                pendingSnapshotResumeMissionID = missionID
                Task { await store.resumeFromForeground() }
            }
            return
        }

        guard navigationTaskMissionID != missionID else { return }

        guard store.missions.contains(where: { mission in mission.id == missionID }) else {
            if pendingCatchUpMissionID == missionID {
                // One foreground catch-up already ran and the target is still
                // absent (for example a deleted mission). Consume safely so
                // a stale notification id can never cause a navigation loop.
                pendingCatchUpMissionID = nil
                pendingSnapshotResumeMissionID = nil
                store.consumePendingNavigationMissionID()
                return
            }
            pendingCatchUpMissionID = missionID
            navigationTaskMissionID = missionID
            Task { @MainActor in
                await store.resumeFromForeground()
                // resumeFromForeground starts the catch-up loop. Give it a
                // bounded window to publish the snapshot while preserving the
                // pending target, then re-enter navigation.
                for _ in 0..<30 {
                    if Task.isCancelled { break }
                    if store.pendingNavigationMissionID != missionID { break }
                    if store.missions.contains(where: { mission in mission.id == missionID }) {
                        break
                    }
                    try? await Task.sleep(nanoseconds: 100_000_000)
                }
                if navigationTaskMissionID == missionID { navigationTaskMissionID = nil }
                applyPendingMissionNavigation()
            }
            return
        }

        pendingCatchUpMissionID = nil
        pendingSnapshotResumeMissionID = nil
        navigationTaskMissionID = missionID
        selectedTab = 0
        Task { @MainActor in
            await Task.yield()
            guard store.pendingNavigationMissionID == missionID else {
                if navigationTaskMissionID == missionID { navigationTaskMissionID = nil }
                return
            }
            selectedTab = 0
            chatPath = [missionID]
            await Task.yield()
            guard selectedTab == 0,
                  chatPath == [missionID],
                  store.pendingNavigationMissionID == missionID else {
                if navigationTaskMissionID == missionID { navigationTaskMissionID = nil }
                return
            }
            store.consumePendingNavigationMissionID()
            if navigationTaskMissionID == missionID { navigationTaskMissionID = nil }
            await store.resumeFromForeground()
        }
    }

    private func synchronizeNavigationTracking(with missionID: String) {
        if pendingSnapshotResumeMissionID != missionID {
            pendingSnapshotResumeMissionID = nil
        }
        if pendingCatchUpMissionID != missionID {
            pendingCatchUpMissionID = nil
        }
        if let navigationTaskMissionID, navigationTaskMissionID != missionID {
            self.navigationTaskMissionID = nil
        }
    }
}
#endif
