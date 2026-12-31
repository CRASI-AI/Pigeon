import Combine
import Foundation

private struct StreamResetSignal: Error {}

/// User-facing OS notification permission state. `denied` means the system
/// setting is off and only Settings can change it (not another prompt).
public enum NotificationPermissionState: Equatable, Sendable {
    case notDetermined
    case authorized
    case denied

    public var isAuthorized: Bool { self == .authorized }

    public var label: String {
        switch self {
        case .notDetermined: return "未申请"
        case .authorized: return "已开启"
        case .denied: return "系统设置已关闭"
        }
    }
}

public enum PigeonConnectionState: Equatable, Sendable {
    case unpaired
    case connecting
    case online
    case offline
    case revoked

    public var isOnline: Bool { self == .online }
    public var needsPairing: Bool { self == .unpaired || self == .revoked }
}

/// @MainActor client coordinator. It owns the single reducer state, follows
/// snapshot -> messages -> events:ws after bootstrap, catches up by cursor on
/// disconnect/foreground resume, and treats every 401 as device revocation.
///
/// It never queues a command while offline and never computes an approval
/// locally: decide/post/stop/rearm all call POST /v0/commands or /v0/stop and
/// then apply the authoritative receipt and event stream.
@MainActor
public final class PigeonStore: ObservableObject {
    @Published public private(set) var state = PigeonState()
    @Published public private(set) var connectionState: PigeonConnectionState = .unpaired
    /// Monotonic identity of the current pairing. It advances on every
    /// unpair, revocation and (re)pairing, so asynchronous work captured for
    /// an older server can be recognized and dropped before it touches the
    /// new server's credentials or state.
    @Published public private(set) var pairingEpoch: UInt64 = 0
    @Published public private(set) var lastSyncedAt: Date?
    @Published public private(set) var pairedDevice: DeviceView?
    @Published public private(set) var serverURL: URL?
    @Published public private(set) var quotas: [QuotaSnapshot] = []
    @Published public private(set) var quotaError: String?
    public private(set) var telemetry: [SessionTelemetry] = []
    public private(set) var telemetryError: String?
    @Published public private(set) var missionTelemetryByMission: [String: [SessionTelemetry]] = [:]
    @Published public private(set) var workspaceSessionsByKey: [String: [WorkspaceSessionRef]] = [:]
    @Published public private(set) var workspaceSessionsLoadingKey: String?
    @Published public private(set) var workspaceSessionsError: String?
    @Published public private(set) var discoveredProjects: [DiscoveredProject] = []
    @Published public private(set) var discoveredProjectsLoading = false
    @Published public private(set) var discoveredProjectsError: String?
    public private(set) var workspaceTelemetryByKey: [String: TelemetryList] = [:]
    public private(set) var workspaceTelemetryError: String?
    @Published public private(set) var lastErrorMessage: String?
    @Published public private(set) var lastCommandErrorMessage: String?
    @Published public private(set) var lastArtifactError: String?
    @Published public private(set) var lastWorkspaceFileError: String?
    @Published public private(set) var sessionHistoryError: String?
    public private(set) var artifactPreviews: [String: ArtifactPreview] = [:]
    @Published public private(set) var engineCatalog: [String: EngineCatalogEntry] = [:]
    public private(set) var engineCatalogError: String?
    @Published public private(set) var pendingDecisionGateIDs: Set<String> = []
    @Published public private(set) var isPostingMessage = false
    public private(set) var isCreatingMission = false
    @Published public private(set) var isArchivingMission = false
    @Published public private(set) var isDeletingMission = false
    @Published public private(set) var isRenamingMission = false
    @Published public private(set) var isStopping = false
    @Published public private(set) var isRearming = false
    @Published public private(set) var isMutatingRole = false
    @Published public private(set) var isMutatingWorkspace = false
    @Published public private(set) var isDispatchingTask = false
    @Published public private(set) var isBindingSession = false
    @Published public private(set) var isSyncingExternalSessions = false
    @Published public private(set) var notificationPermission: NotificationPermissionState = .notDetermined
    @Published public private(set) var pendingNavigationMissionID: String?
    @Published public private(set) var appearancePreference: PigeonAppearancePreference = .system
    @Published public private(set) var missionRolePreferences: [String: MissionRoleExecutionPreference] = [:]
    @Published public private(set) var loadedMessageMissionIDs: Set<String> = []
    public private(set) var isBootstrapping = false

    /// APNs device token material lives in memory only. It is never written
    /// to UserDefaults, the Keychain, a log line, an error message or the UI.
    private var apnsDeviceToken: String?
    private var uploadedAPNSToken: String?
    private var isUploadingAPNSToken = false
    private var discoveredProjectsLoaded = false
    private var imageDataCache: [String: Data] = [:]

    private let http: any PigeonHTTPTransport
    private let ws: any PigeonWSStreaming
    private let tokenStore: any TokenStore
    private let profileStore: any ConnectionProfileStore
    private let apnsTokenTransportFactory: (URL, String) -> any PigeonHTTPTransport
    private let networkMonitor: (any NetworkPathMonitoring)?
    private let networkDebounceNanoseconds: UInt64
    private var syncTask: Task<Void, Never>?
    private var networkDebounceTask: Task<Void, Never>?
    private var networkMonitorActive = false
    private var lastNetworkSnapshot: NetworkPathSnapshot?
    private var lastCommandErrorIsTransport = false
    private var generation: UInt64 = 0
    /// In-flight message load counts keyed by sync generation. A stale
    /// generation can never keep the current generation's history load from
    /// starting; entries for old generations are dropped on every generation
    /// switch.
    private var messageLoadCounts: [UInt64: [String: Int]] = [:]
    /// Hot-path arbiter for `connectionState` / `lastSyncedAt` writes. Every
    /// heartbeat/event frame goes through it so an unchanged frame is a no-op.
    private var connectionCoordinator = ConnectionCoordinator()
    /// Snapshot/message refresh arbitration: monotonic sequences, sync
    /// generation, expected stream id and per-key in-flight coalescing.
    private var refreshCoordinator = MissionRefreshCoordinator()

    /// Installed by the app target's APNs bridge. The store itself only holds
    /// the permission enum, so the package stays free of platform app APIs.
    public var notificationPermissionRequester: (() async -> NotificationPermissionState)?
    public var notificationPermissionReader: (() async -> NotificationPermissionState)?
    public var remoteNotificationRegistrar: (() -> Void)?
    public var notificationSettingsOpener: (() -> Void)?

    public init(
        http: any PigeonHTTPTransport = PigeonHTTPClient(),
        ws: any PigeonWSStreaming = PigeonWSClient(),
        tokenStore: any TokenStore,
        profileStore: any ConnectionProfileStore = InMemoryProfileStore(),
        apnsTokenTransportFactory: ((URL, String) -> any PigeonHTTPTransport)? = nil,
        networkMonitor: (any NetworkPathMonitoring)? = nil,
        networkDebounceNanoseconds: UInt64 = 300_000_000
    ) {
        self.http = http
        self.ws = ws
        self.tokenStore = tokenStore
        self.profileStore = profileStore
        self.apnsTokenTransportFactory = apnsTokenTransportFactory ?? { url, token in
            PigeonHTTPClient(baseURL: url, bearerToken: token)
        }
        self.networkMonitor = networkMonitor
        self.networkDebounceNanoseconds = networkDebounceNanoseconds
        self.appearancePreference = profileStore.loadAppearance()
        self.missionRolePreferences = profileStore.loadMissionRolePreferences()
    }

    deinit {
        networkDebounceTask?.cancel()
        networkMonitor?.stop()
    }

    /// Production wiring: Keychain for the bearer token, UserDefaults only for
    /// the non-secret server URL and device display metadata.
    public static func live() -> PigeonStore {
        PigeonStore(
            tokenStore: KeychainTokenStore(),
            profileStore: UserDefaultsProfileStore(),
            networkMonitor: SystemNetworkPathMonitor()
        )
    }

    // MARK: Derived state for the thin UI

    public var missions: [MissionSnapshot] { state.missions }
    public var roles: [RoleProfile] { state.roles }
    public var workspaceBindings: [WorkspaceBinding] { state.workspaceBindings }
    public var control: SnapshotControl? { state.control }
    public var isStopped: Bool { state.control?.stopped ?? false }
    public var tokenIsPresent: Bool { (http.bearerToken ?? "").isEmpty == false }
    public var canWrite: Bool { connectionState == .online && state.control?.stopped == false }
    public var isMutatingMission: Bool { isArchivingMission || isDeletingMission || isRenamingMission }
    public var pendingGateTotal: Int { state.gates.values.filter { gate in gate.isPending }.count }

    public func messages(for missionID: String) -> [MessageView] {
        state.messagesByMission[missionID] ?? []
    }

    public func hasLoadedMessages(for missionID: String) -> Bool {
        loadedMessageMissionIDs.contains(missionID)
    }

    public func isLoadingMessages(for missionID: String) -> Bool {
        isLoadingMessages(for: missionID, generation: generation)
    }

    func isLoadingMessages(for missionID: String, generation loadGeneration: UInt64) -> Bool {
        (messageLoadCounts[loadGeneration]?[missionID] ?? 0) > 0
    }

    public func sessions(for missionID: String) -> [SessionSnapshot] {
        state.sessions.filter { session in session.missionID == missionID && session.active }
            .sorted { lhs, rhs in lhs.slot < rhs.slot }
    }

    /// Latest cached local telemetry for one capability slot, if any.
    public func telemetry(for slot: String) -> SessionTelemetry? {
        telemetry.first { item in item.slot == slot }
    }

    /// Latest cached per-mission telemetry for one active slot. When the
    /// server supplied a session id it must match the slot's current active
    /// session, so an older generation is never presented as current.
    public func missionTelemetry(missionID: String, slot: String) -> SessionTelemetry? {
        let items = missionTelemetryByMission[missionID] ?? []
        let currentSessionID = state.sessions.first { session in
            session.missionID == missionID && session.active && session.slot == slot
        }?.id
        return items.first { item in
            guard item.slot == slot else { return false }
            if let currentSessionID, let itemSessionID = item.sessionID, !itemSessionID.isEmpty {
                return itemSessionID == currentSessionID
            }
            return true
        }
    }

    public func workspaceBinding(for workspaceKey: String) -> WorkspaceBinding? {
        state.workspaceBindings.first { binding in binding.workspaceKey == workspaceKey }
    }

    public func workspaceSessions(for workspaceKey: String) -> [WorkspaceSessionRef] {
        workspaceSessionsByKey[workspaceKey] ?? []
    }

    public func workspaceTelemetry(for workspaceKey: String) -> TelemetryList? {
        workspaceTelemetryByKey[workspaceKey]
    }

    public func pendingGateCount(for missionID: String) -> Int {
        state.gates.values.filter { gate in gate.missionID == missionID && gate.isPending }.count
    }

    public func gate(for message: MessageView) -> GateSnapshot? {
        guard message.kind == PigeonMessageKind.gateCard else { return nil }
        if let id = message.entityRef, let gate = state.gates[id] { return gate }
        return message.gateBody?.withMissionID(message.missionID)
    }

    public var lastSyncedText: String {
        guard let lastSyncedAt else { return "—" }
        let formatter = DateFormatter()
        formatter.locale = Locale(identifier: "zh_CN")
        formatter.dateFormat = "HH:mm:ss"
        return formatter.string(from: lastSyncedAt)
    }

    /// Shown loudly by the chrome whenever the WebSocket is disconnected.
    public var offlineSummary: String? {
        guard connectionState == .offline else { return nil }
        return "离线 · 最后同步 \(lastSyncedText)"
    }

    public var connectionLabel: String {
        switch connectionState {
        case .unpaired: return "未配对"
        case .connecting: return "连接中…"
        case .online: return "在线"
        case .offline: return "离线 · 最后同步 \(lastSyncedText)"
        case .revoked: return "设备已撤销"
        }
    }

    public func clearCommandError() {
        lastCommandErrorMessage = nil
        lastCommandErrorIsTransport = false
    }

    /// Current appearance choice. Kept as an alias for callers that read the
    /// preference without the full enum name; changes still publish through
    /// `appearancePreference`.
    public var appearance: PigeonAppearancePreference { appearancePreference }

    /// Applies the appearance across every surface and persists it locally.
    /// Unpairing or revocation never resets this device-level preference.
    public func setAppearance(_ preference: PigeonAppearancePreference) {
        guard appearancePreference != preference else { return }
        appearancePreference = preference
        profileStore.saveAppearance(preference)
    }

    public func setAppearancePreference(_ preference: PigeonAppearancePreference) {
        setAppearance(preference)
    }

    public func updateAppearance(_ preference: PigeonAppearancePreference) {
        setAppearance(preference)
    }

    // MARK: Per-mission role execution preferences

    /// Last composer choices for one role inside one mission. Missing values
    /// mean "not overridden here", so role system defaults apply.
    public func missionRolePreference(
        missionID: String,
        slot: String
    ) -> MissionRoleExecutionPreference? {
        missionRolePreferences[
            MissionRoleExecutionPreference.storageKey(missionID: missionID, slot: slot)
        ]
    }

    /// Resolve one role's effective model, reasoning effort and permission for
    /// a mission: mission-level override, then role system default, then the
    /// workspace default permission.
    public func resolvedRoleExecution(
        missionID: String,
        slot: String,
        role: RoleProfile,
        workspaceDefaultPermission: WorkspacePermissionTier
    ) -> ResolvedRoleExecution {
        role.resolvedExecution(
            preference: missionRolePreference(missionID: missionID, slot: slot),
            workspaceDefaultPermission: workspaceDefaultPermission
        )
    }

    @discardableResult
    public func setMissionRolePreference(
        _ preference: MissionRoleExecutionPreference?,
        missionID: String,
        slot: String
    ) -> MissionRoleExecutionPreference? {
        let mission = missionID.trimmingCharacters(in: .whitespacesAndNewlines)
        let cleanSlot = slot.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !mission.isEmpty, !cleanSlot.isEmpty else { return nil }
        let key = MissionRoleExecutionPreference.storageKey(
            missionID: mission, slot: cleanSlot
        )
        var updated = missionRolePreferences
        if let preference {
            let normalized = preference.normalized
            if normalized.isEmpty {
                updated.removeValue(forKey: key)
            } else {
                updated[key] = normalized
            }
        } else {
            updated.removeValue(forKey: key)
        }
        missionRolePreferences = updated
        profileStore.saveMissionRolePreferences(updated)
        return updated[key]
    }

    @discardableResult
    public func setMissionRoleModel(
        missionID: String,
        slot: String,
        model: String?
    ) -> MissionRoleExecutionPreference? {
        var preference = missionRolePreference(missionID: missionID, slot: slot)
            ?? MissionRoleExecutionPreference()
        preference.model = model?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        return setMissionRolePreference(preference, missionID: missionID, slot: slot)
    }

    @discardableResult
    public func setMissionRoleReasoningEffort(
        missionID: String,
        slot: String,
        reasoningEffort: String?
    ) -> MissionRoleExecutionPreference? {
        var preference = missionRolePreference(missionID: missionID, slot: slot)
            ?? MissionRoleExecutionPreference()
        preference.reasoningEffort = (reasoningEffort ?? "")
            .trimmingCharacters(in: .whitespacesAndNewlines)
        return setMissionRolePreference(preference, missionID: missionID, slot: slot)
    }

    @discardableResult
    public func setMissionRolePermission(
        missionID: String,
        slot: String,
        permission: WorkspacePermissionTier?
    ) -> MissionRoleExecutionPreference? {
        var preference = missionRolePreference(missionID: missionID, slot: slot)
            ?? MissionRoleExecutionPreference()
        preference.permission = permission?.rawValue ?? ""
        return setMissionRolePreference(preference, missionID: missionID, slot: slot)
    }

    @discardableResult
    public func setMissionRoleSessionMode(
        missionID: String,
        slot: String,
        sessionMode: RoleSessionMode?
    ) -> MissionRoleExecutionPreference? {
        var preference = missionRolePreference(missionID: missionID, slot: slot)
            ?? MissionRoleExecutionPreference()
        preference.sessionMode = sessionMode?.rawValue ?? ""
        return setMissionRolePreference(preference, missionID: missionID, slot: slot)
    }

    // MARK: Session lifecycle

    /// Restore a previous pairing (Keychain token + non-secret profile). The
    /// app calls this once from `.task`; it is a no-op if already running.
    public func restore() async {
        guard connectionState == .unpaired || connectionState == .revoked else { return }
        guard let token = tokenStore.load(), !token.isEmpty else {
            setConnectionState(.unpaired)
            return
        }
        guard let url = profileStore.loadBaseURL() else {
            tokenStore.clear()
            setConnectionState(.unpaired)
            return
        }
        advancePairingEpoch()
        serverURL = url
        http.baseURL = url
        http.bearerToken = token
        pairedDevice = profileStore.loadDevice()
        setConnectionState(.connecting)
        lastCommandErrorIsTransport = false
        startNetworkMonitoring()
        startSyncLoop()
        uploadedAPNSToken = nil
        Task { [weak self] in await self?.uploadAPNSTokenIfPossible() }
        Task { [weak self] in await self?.loadDiscoveredProjects() }
    }

    /// Pair with a one-time code: POST /v0/pair/complete. The returned bearer
    /// token goes straight to TokenStore (Keychain in production) and is never
    /// written to UserDefaults, a log line or an error message.
    @discardableResult
    public func pair(serverURL: String, code: String, deviceName: String, platform: String) async -> Bool {
        lastErrorMessage = nil
        guard let url = Self.normalizeBaseURL(serverURL) else {
            lastErrorMessage = "请输入 http(s) 开头且包含主机名的服务端地址"
            return false
        }
        let trimmedCode = code.trimmingCharacters(in: .whitespacesAndNewlines)
        let trimmedName = deviceName.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmedCode.isEmpty, !trimmedName.isEmpty else {
            lastErrorMessage = "配对码与设备名不能为空"
            return false
        }
        advancePairingEpoch()
        let epoch = pairingEpoch
        cancelSyncLoop()
        http.baseURL = url
        http.bearerToken = nil
        setConnectionState(.connecting)
        do {
            let response = try await http.pairComplete(code: trimmedCode, name: trimmedName, platform: platform)
            guard epoch == pairingEpoch else { return false }
            guard tokenStore.save(response.token) else {
                lastErrorMessage = "无法把设备凭据写入 Keychain"
                setConnectionState(.unpaired)
                return false
            }
            self.serverURL = url
            http.bearerToken = response.token
            pairedDevice = response.device
            profileStore.saveBaseURL(url)
            profileStore.saveDevice(response.device)
            state = PigeonState()
            quotas = []
            quotaError = nil
            telemetry = []
            telemetryError = nil
            missionTelemetryByMission = [:]
            workspaceSessionsByKey = [:]
            workspaceSessionsLoadingKey = nil
            workspaceSessionsError = nil
            discoveredProjects = []
            discoveredProjectsLoading = false
            discoveredProjectsError = nil
            discoveredProjectsLoaded = false
            engineCatalog = [:]
            engineCatalogError = nil
            imageDataCache = [:]
            loadedMessageMissionIDs.removeAll()
            messageLoadCounts.removeAll()
            isBootstrapping = false
            workspaceTelemetryByKey = [:]
            workspaceTelemetryError = nil
            refreshCoordinator.reset()
            connectionCoordinator.reset()
            clearLastSyncedAt()
            setConnectionState(.connecting)
            lastCommandErrorMessage = nil
            lastCommandErrorIsTransport = false
            startNetworkMonitoring()
            startSyncLoop()
            uploadedAPNSToken = nil
            Task { [weak self] in await self?.uploadAPNSTokenIfPossible() }
            return true
        } catch {
            guard epoch == pairingEpoch else { return false }
            if let clientError = error as? PigeonClientError, clientError.isPairingEpochChanged {
                return false
            }
            stopNetworkMonitoring()
            lastErrorMessage = Self.message(for: error)
            setConnectionState(.unpaired)
            return false
        }
    }

    /// Local disconnect: clears the token and all in-memory state and returns
    /// to the pairing guide. It does not revoke the device server-side (use
    /// `pigeond admin revoke-device` for that; the next request will 401).
    public func unpairLocal() {
        let clearURL = serverURL
        let clearBearer = http.bearerToken
        advancePairingEpoch()
        bestEffortClearServerAPNSToken(url: clearURL, bearerToken: clearBearer)
        cancelSyncLoop()
        stopNetworkMonitoring()
        tokenStore.clear()
        http.bearerToken = nil
        profileStore.saveDevice(nil)
        pairedDevice = nil
        state = PigeonState()
        quotas = []
        quotaError = nil
        telemetry = []
        telemetryError = nil
        missionTelemetryByMission = [:]
        clearLastSyncedAt()
        lastErrorMessage = nil
        lastCommandErrorMessage = nil
        lastCommandErrorIsTransport = false
        artifactPreviews = [:]
        engineCatalog = [:]
        engineCatalogError = nil
        imageDataCache = [:]
        workspaceSessionsByKey = [:]
        workspaceSessionsLoadingKey = nil
        workspaceSessionsError = nil
        discoveredProjects = []
        discoveredProjectsLoading = false
        discoveredProjectsError = nil
        discoveredProjectsLoaded = false
        workspaceTelemetryByKey = [:]
        workspaceTelemetryError = nil
        sessionHistoryError = nil
        pendingNavigationMissionID = nil
        loadedMessageMissionIDs.removeAll()
        messageLoadCounts.removeAll()
        refreshCoordinator.reset()
        connectionCoordinator.reset()
        isBootstrapping = false
        uploadedAPNSToken = nil
        setConnectionState(.unpaired)
    }

    /// The server's stream_id changed or the foreground returned. Re-run the
    /// cursor catch-up (GET /v0/events?after=<cursor>) and reopen the WS.
    public func resumeFromForeground() async {
        guard connectionState == .online || connectionState == .offline || connectionState == .connecting else { return }
        guard serverURL != nil, (http.bearerToken ?? "").isEmpty == false else { return }
        // A foreground resume must not cancel a bootstrap that is already
        // fetching the snapshot/message history. Let that single hydration
        // finish so a push target's first message fetch is never dropped.
        if isBootstrapping { return }
        if state.control == nil {
            startSyncLoop()
            return
        }
        // Cancel the live subscription; the new loop first calls
        // GET /v0/events?after=<state.cursor> (and message refresh where
        // needed), then GET /v0/events/ws?after=<cursor> again.
        startSyncLoop()
    }

    /// Restart the sync loop immediately without the foreground-resume
    /// bootstrap guard. Used by manual retry, network path recovery and
    /// transport failures to break a half-open connection instead of waiting
    /// for the exponential backoff to expire.
    public func reconnectNow(resetTransport: Bool = true) async {
        guard connectionState != .unpaired, connectionState != .revoked,
              serverURL != nil,
              let token = http.bearerToken, !token.isEmpty else { return }
        if isBootstrapping && !resetTransport { return }
        if resetTransport {
            http.resetConnections()
            ws.resetConnections()
            if isBootstrapping {
                isBootstrapping = false
            }
        }
        startSyncLoop()
    }

    func handleNetworkPathChange(_ snapshot: NetworkPathSnapshot) {
        guard networkMonitorActive else { return }
        if let lastNetworkSnapshot {
            guard snapshot != lastNetworkSnapshot else { return }
        } else {
            lastNetworkSnapshot = snapshot
            return
        }
        lastNetworkSnapshot = snapshot
        if !snapshot.isSatisfied {
            networkDebounceTask?.cancel()
            networkDebounceTask = nil
            ws.resetConnections()
            http.resetConnections()
            if connectionState != .unpaired && connectionState != .revoked {
                setConnectionState(.offline)
            }
            return
        }
        networkDebounceTask?.cancel()
        let delay = networkDebounceNanoseconds
        networkDebounceTask = Task { [weak self] in
            do {
                try await Task.sleep(nanoseconds: delay)
            } catch {
                return
            }
            guard !Task.isCancelled else { return }
            await self?.reconnectNow(resetTransport: true)
        }
    }

    private func startNetworkMonitoring() {
        guard let networkMonitor else { return }
        networkDebounceTask?.cancel()
        networkDebounceTask = nil
        lastNetworkSnapshot = nil
        networkMonitorActive = true
        networkMonitor.start { [weak self] snapshot in
            Task { @MainActor [weak self] in
                guard let self, self.networkMonitorActive else { return }
                self.handleNetworkPathChange(snapshot)
            }
        }
    }

    private func stopNetworkMonitoring() {
        networkDebounceTask?.cancel()
        networkDebounceTask = nil
        networkMonitorActive = false
        lastNetworkSnapshot = nil
        networkMonitor?.stop()
    }

    // MARK: APNs registration and notification navigation

    /// Called by the app-layer `PigeonAPNsBridge` with the APNs device token
    /// as lowercase hex. The token is kept only in memory. A paired device
    /// uploads it immediately; otherwise the next pair/restore uploads it.
    @discardableResult
    public func registerAPNSToken(_ token: String) async -> Bool {
        let epoch = pairingEpoch
        guard let normalized = Self.normalizeAPNSToken(token) else { return false }
        apnsDeviceToken = normalized
        uploadedAPNSToken = nil
        await uploadAPNSTokenIfPossible()
        guard epoch == pairingEpoch else { return false }
        return uploadedAPNSToken == normalized
    }

    private static func normalizeAPNSToken(_ token: String) -> String? {
        let trimmed = token.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty, trimmed.count <= 4096 else { return nil }
        for scalar in trimmed.unicodeScalars {
            if CharacterSet.whitespacesAndNewlines.contains(scalar) ||
                CharacterSet.controlCharacters.contains(scalar) {
                return nil
            }
        }
        return trimmed.lowercased()
    }

    /// Best-effort upload of the in-memory APNs token to this paired device.
    /// Success is remembered for the current connection; failures leave the
    /// marker unset so the next bootstrap/foreground catch-up retries.
    private func uploadAPNSTokenIfPossible() async {
        let epoch = pairingEpoch
        guard let token = apnsDeviceToken, !token.isEmpty else { return }
        guard connectionState != .unpaired, connectionState != .revoked else { return }
        guard serverURL != nil, (http.bearerToken ?? "").isEmpty == false else { return }
        guard uploadedAPNSToken != token, !isUploadingAPNSToken else { return }
        isUploadingAPNSToken = true
        defer {
            if epoch == pairingEpoch { isUploadingAPNSToken = false }
        }
        do {
            try await http.updateAPNSToken(token)
            guard epoch == pairingEpoch else { return }
            uploadedAPNSToken = token
        } catch let error as PigeonClientError where error.isUnauthorized {
            guard epoch == pairingEpoch else { return }
            handleUnauthorized(epoch: epoch)
        } catch {
            // Deliberately silent: never surface an APNs token in an error
            // message. The next bootstrap or foreground resume retries.
        }
    }

    /// Capture the current credentials before local teardown and make one
    /// best-effort authenticated clear call on a fresh transport. A clear is
    /// only attempted when this session actually received an APNs token.
    private func bestEffortClearServerAPNSToken(url: URL?, bearerToken: String?) {
        guard apnsDeviceToken != nil,
              let url,
              let bearer = bearerToken, !bearer.isEmpty,
              connectionState != .unpaired, connectionState != .revoked else { return }
        let transport = apnsTokenTransportFactory(url, bearer)
        Task { try? await transport.updateAPNSToken("") }
    }

    /// Refresh the cached OS notification permission through the app-layer
    /// reader closure (no-op when no bridge is installed, e.g. unit tests).
    public func refreshNotificationPermission() async {
        guard let reader = notificationPermissionReader else { return }
        notificationPermission = await reader()
    }

    /// One-tap enable from the pairing page: ask the OS, then trigger remote
    /// notification registration when the permission is now authorized.
    @discardableResult
    public func enableNotificationPermission() async -> Bool {
        if notificationPermission == .authorized {
            remoteNotificationRegistrar?()
            return true
        }
        guard let requester = notificationPermissionRequester else { return false }
        notificationPermission = await requester()
        if notificationPermission == .authorized {
            remoteNotificationRegistrar?()
            return true
        }
        return false
    }

    /// Called at launch/foreground so an already-authorized app re-registers
    /// and receives a rotated APNs token.
    public func syncRemoteNotificationRegistration() async {
        await refreshNotificationPermission()
        if notificationPermission == .authorized {
            remoteNotificationRegistrar?()
        }
    }

    public func openNotificationSettings() {
        notificationSettingsOpener?()
    }

    /// App-level notification tap callback: remember the target mission. Root
    /// views observe `pendingNavigationMissionID` to switch tabs/selection to
    /// that mission's chat and call `resumeFromForeground()`.
    public func openMissionFromNotification(missionID: String) {
        let trimmed = missionID.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return }
        pendingNavigationMissionID = trimmed
    }

    public func consumePendingNavigationMissionID() {
        pendingNavigationMissionID = nil
    }

    // MARK: Connection & sync timestamp helpers

    /// Applies only the non-nil fields of a coordinator update. Used by every
    /// connection/timestamp write so equal values never re-publish.
    private func applyConnectionUpdate(_ update: ConnectionCoordinator.Update) {
        if let next = update.connectionState, connectionState != next {
            connectionState = next
        }
        if let timestamp = update.lastSyncedAt, lastSyncedAt != timestamp {
            lastSyncedAt = timestamp
        }
        if update.clearsLastError, lastErrorMessage != nil {
            lastErrorMessage = nil
        }
    }

    /// Equality-guarded connection transition outside the WS hot path.
    private func setConnectionState(_ next: PigeonConnectionState) {
        applyConnectionUpdate(
            connectionCoordinator.noteConnection(current: connectionState, next: next)
        )
    }

    /// Explicit command receipt / bootstrap / authoritative-sync timestamp.
    private func markSynced(force: Bool = true) {
        applyConnectionUpdate(
            connectionCoordinator.noteSynced(current: connectionState, now: Date(), force: force)
        )
    }

    private func clearLastSyncedAt() {
        guard lastSyncedAt != nil else { return }
        lastSyncedAt = nil
    }

    // MARK: Sync loop

    private func cancelSyncLoop() {
        generation &+= 1
        messageLoadCounts.removeAll()
        syncTask?.cancel()
        syncTask = nil
        ws.cancel()
    }

    private func startSyncLoop() {
        cancelSyncLoop()
        let myGeneration = generation
        syncTask = Task { [weak self] in
            await self?.runSyncLoop(generation: myGeneration)
        }
    }

    private func runSyncLoop(generation myGeneration: UInt64) async {
        let epoch = pairingEpoch
        var attempt = 0
        while !Task.isCancelled, myGeneration == generation, epoch == pairingEpoch {
            do {
                if state.control == nil {
                    try await bootstrapOnce()
                } else {
                    if connectionState == .offline { setConnectionState(.connecting) }
                    try await loadMissingMissionMessages()
                    try await flushPendingRefreshes()
                    try await catchUpEventsOnce()
                }
                if Task.isCancelled || myGeneration != generation || epoch != pairingEpoch { return }
                let reset = try await consumeWebSocket()
                if Task.isCancelled || myGeneration != generation || epoch != pairingEpoch { return }
                if reset {
                    handleStreamReset()
                    attempt = 0
                    continue
                }
                if connectionState == .online { attempt = 0 }
                setConnectionState(.offline)
            } catch is StreamResetSignal {
                // stream_id changed: drop everything and redo snapshot ->
                // message history -> WS from the very top.
                handleStreamReset()
                attempt = 0
                continue
            } catch is CancellationError {
                // A real task cancellation or pairing/generation change ends
                // this loop. A transport-level `CancellationError` (for
                // example a URLSession reset triggered by an unrelated read)
                // leaves the task alive and the generation unchanged: treat it
                // as a recoverable outage and let the backoff loop retry.
                if Task.isCancelled || myGeneration != generation || epoch != pairingEpoch {
                    return
                }
                if connectionState != .revoked && connectionState != .unpaired {
                    setConnectionState(.offline)
                }
            } catch let error as PigeonClientError where error.isPairingEpochChanged {
                // Stale pairing request: silently abandon the old loop.
                return
            } catch let error as PigeonClientError where error.isUnauthorized {
                handleUnauthorized(epoch: epoch)
                return
            } catch {
                if Task.isCancelled || myGeneration != generation || epoch != pairingEpoch { return }
                if let clientError = error as? PigeonClientError, clientError.isPairingEpochChanged {
                    return
                }
                lastErrorMessage = Self.message(for: error)
                if connectionState != .revoked && connectionState != .unpaired {
                    setConnectionState(.offline)
                }
            }
            if Task.isCancelled || myGeneration != generation || epoch != pairingEpoch { return }
            if connectionState == .revoked || connectionState == .unpaired { return }
            attempt += 1
            let delay = min(pow(2.0, Double(attempt - 1)) * 0.5, 8.0)
            do {
                try await Task.sleep(nanoseconds: UInt64(delay * 1_000_000_000))
            } catch {
                return
            }
        }
    }

    /// Initial hydration order is strict: GET /v0/snapshot, then every
    /// GET /v0/missions/{id}/messages, then consumeWebSocket(after: cursor).
    private func bootstrapOnce() async throws {
        let epoch = pairingEpoch
        if connectionState == .revoked || connectionState == .unpaired || serverURL == nil {
            throw CancellationError()
        }
        let bootstrapGeneration = generation
        isBootstrapping = true
        defer {
            if generation == bootstrapGeneration {
                isBootstrapping = false
            }
        }
        setConnectionState(.connecting)
        guard let snapshotRequest = refreshCoordinator.beginSnapshotLoad(
            generation: bootstrapGeneration, streamID: state.streamID
        ) else {
            // Another task already owns the in-flight snapshot slot; that
            // owner drains the pending demand after its completion.
            return
        }
        let snapshot: PigeonSnapshot
        do {
            snapshot = try await http.snapshot()
            try Task.checkCancellation()
            guard epoch == pairingEpoch else {
                refreshCoordinator.failSnapshot(snapshotRequest)
                throw CancellationError()
            }
        } catch {
            refreshCoordinator.failSnapshot(snapshotRequest)
            throw error
        }
        switch refreshCoordinator.completeSnapshot(
            snapshotRequest,
            responseStreamID: snapshot.streamID,
            generation: generation,
            streamID: state.streamID,
            snapshotHighWater: snapshot.highWater,
            appliedCursor: state.cursor,
            appliedHighWater: state.highWater
        ) {
        case .stale:
            return
        case .streamReset:
            handleStreamReset()
            throw StreamResetSignal()
        case .apply:
            let hadSnapshot = state.control != nil
            let priorHighWater = state.highWater
            let effects = PigeonReducer.apply(snapshot: snapshot, to: &state)
            if effects.streamReset {
                loadedMessageMissionIDs.removeAll()
            }
            if !hadSnapshot {
                state.highWater = max(state.highWater, priorHighWater)
                state.cursor = max(state.cursor, snapshot.highWater)
            }
        }
        let missionIDs = prioritizedMissionIDs(snapshot.missions.map(\.id))
        for missionID in missionIDs {
            try Task.checkCancellation()
            if loadedMessageMissionIDs.contains(missionID) { continue }
            try await loadMessages(missionID: missionID)
        }
        guard epoch == pairingEpoch else { throw CancellationError() }
        markSynced(force: true)
        if lastErrorMessage != nil { lastErrorMessage = nil }
        clearTransportCommandErrorIfNeeded()
        // Quota and local telemetry are separate non-blocking reads; neither
        // must ever hold the WebSocket.
        Task { [weak self] in await self?.refreshQuotas() }
        Task { [weak self] in await self?.refreshTelemetry() }
        Task { [weak self] in await self?.loadEngineCatalog() }
        Task { [weak self] in await self?.uploadAPNSTokenIfPossible() }
    }

    private func catchUpEventsOnce() async throws {
        let epoch = pairingEpoch
        var after = state.cursor
        var pages = 0
        while true {
            let batch = try await http.events(after: after, limit: 200)
            try Task.checkCancellation()
            guard epoch == pairingEpoch else { throw CancellationError() }
            if batch.streamID != state.streamID {
                handleStreamReset()
                throw StreamResetSignal()
            }
            let effects = PigeonReducer.apply(
                events: batch.events, streamID: batch.streamID,
                highWater: batch.highWater, to: &state
            )
            if effects.streamReset {
                handleStreamReset()
                throw StreamResetSignal()
            }
            try await handle(effects)
            try Task.checkCancellation()
            guard epoch == pairingEpoch else { throw CancellationError() }
            after = state.cursor
            pages += 1
            if !batch.hasMore || pages > 10_000 { break }
        }
        guard epoch == pairingEpoch else { throw CancellationError() }
        markSynced(force: true)
        if lastErrorMessage != nil { lastErrorMessage = nil }
        clearTransportCommandErrorIfNeeded()
        Task { [weak self] in await self?.uploadAPNSTokenIfPossible() }
    }

    /// What a snapshot fetch is allowed to do when it completes.
    private enum SnapshotFetchMode {
        /// Direct authoritative load (`refreshAuthoritativeState`).
        case load
        /// Demand-driven refresh (`flushPendingRefreshes`).
        case refresh
    }

    /// What a message fetch is allowed to do when it completes.
    private enum MessageFetchMode {
        /// Direct load (bootstrap / ensure / authoritative refresh).
        case load
        /// Demand-driven refresh (`refreshMissionMessages` / events).
        case refresh
    }

    private func handle(_ effects: PigeonReducerEffects) async throws {
        if effects.snapshotRefresh {
            refreshCoordinator.requestSnapshotRefresh()
        }
        refreshCoordinator.requestMessageRefreshes(effects.refreshMissionIDs)
        try await flushPendingRefreshes()
    }

    /// Drains registered snapshot/message demands in priority order: snapshot
    /// first, then missions (navigation target first). Each fetch loops while
    /// the coordinator still reports pending work for its key, so a refresh
    /// requested while a request is in flight gets a follow-up fetch instead of
    /// being dropped or mis-cleared.
    private func flushPendingRefreshes() async throws {
        if state.control != nil {
            refreshCoordinator.pruneMissions(keeping: Set(state.missions.map(\.id)))
        }
        if refreshCoordinator.pendingSnapshot {
            try await fetchSnapshotKeepingCursor(mode: .refresh)
        }
        let pendingMissionIDs = prioritizedMissionIDs(
            Array(refreshCoordinator.pendingMessageMissionIDs)
        )
        for missionID in pendingMissionIDs {
            try Task.checkCancellation()
            guard refreshCoordinator.pendingMessageMissionIDs.contains(missionID) else { continue }
            try await fetchMessages(missionID: missionID, mode: .refresh)
        }
    }

    /// Refetch snapshot without moving the applied event cursor. Snapshot has
    /// no message bodies, so advancing cursor from it would skip chat events.
    private func fetchSnapshotKeepingCursor(mode: SnapshotFetchMode) async throws {
        let epoch = pairingEpoch
        var currentMode = mode
        var staleRetries = 0
        while true {
            guard epoch == pairingEpoch else { throw CancellationError() }
            let request: MissionRefreshCoordinator.Request?
            switch currentMode {
            case .refresh:
                request = refreshCoordinator.beginSnapshotRefresh(
                    generation: generation, streamID: state.streamID
                )
            case .load:
                request = refreshCoordinator.beginSnapshotLoad(
                    generation: generation, streamID: state.streamID
                )
            }
            // Another task owns the in-flight slot; its completion loop drains
            // any pending demand for this key.
            guard let request else { return }
            let snapshot: PigeonSnapshot
            do {
                snapshot = try await http.snapshot()
                try Task.checkCancellation()
                guard epoch == pairingEpoch else {
                    refreshCoordinator.failSnapshot(request)
                    throw CancellationError()
                }
            } catch {
                refreshCoordinator.failSnapshot(request)
                throw error
            }
            let verdict = refreshCoordinator.completeSnapshot(
                request,
                responseStreamID: snapshot.streamID,
                generation: generation,
                streamID: state.streamID,
                snapshotHighWater: snapshot.highWater,
                appliedCursor: state.cursor,
                appliedHighWater: state.highWater
            )
            switch verdict {
            case .stale:
                // Same-generation but older than the applied WS state: keep
                // the refresh demand and refetch, bounded so a server that
                // keeps returning an old snapshot cannot spin forever.
                if refreshCoordinator.pendingSnapshot,
                   staleRetries < Self.maxStaleSnapshotRetries {
                    staleRetries += 1
                    currentMode = .refresh
                    continue
                }
                return
            case .streamReset:
                handleStreamReset()
                throw StreamResetSignal()
            case .apply(let clearPending):
                staleRetries = 0
                _ = PigeonReducer.apply(snapshot: snapshot, to: &state)
                guard !clearPending, refreshCoordinator.pendingSnapshot else { return }
                currentMode = .refresh
            }
        }
    }

    private func refreshMessages(missionID: String) async throws {
        try await loadMessages(missionID: missionID)
    }

    private func prioritizedMissionIDs(_ ids: [String]) -> [String] {
        guard let target = pendingNavigationMissionID, ids.contains(target) else { return ids }
        var ordered = [target]
        ordered.append(contentsOf: ids.filter { missionID in missionID != target })
        return ordered
    }

    private func loadMissingMissionMessages() async throws {
        let loadGeneration = generation
        let missing = state.missions.map(\.id).filter { missionID in
            !loadedMessageMissionIDs.contains(missionID) &&
                !isLoadingMessages(for: missionID, generation: loadGeneration)
        }
        for missionID in prioritizedMissionIDs(missing) {
            try Task.checkCancellation()
            try await loadMessages(missionID: missionID)
        }
    }

    private func beginMessageLoad(_ missionID: String, generation loadGeneration: UInt64) {
        messageLoadCounts[loadGeneration, default: [:]][missionID, default: 0] += 1
    }

    private func endMessageLoad(_ missionID: String, generation loadGeneration: UInt64) {
        guard var counts = messageLoadCounts[loadGeneration] else { return }
        let next = (counts[missionID] ?? 1) - 1
        if next > 0 {
            counts[missionID] = next
        } else {
            counts.removeValue(forKey: missionID)
        }
        if counts.isEmpty {
            messageLoadCounts.removeValue(forKey: loadGeneration)
        } else {
            messageLoadCounts[loadGeneration] = counts
        }
    }

    private func loadMessages(missionID: String) async throws {
        try await fetchMessages(missionID: missionID, mode: .load)
    }

    /// One fetch pass for a mission's newest history page. Direct loads and
    /// demand-driven refreshes share the coordinator's in-flight slot; when the
    /// completing request did not satisfy the latest demand (a refresh arrived
    /// while the fetch was suspended) the loop fetches once more.
    private func fetchMessages(missionID: String, mode: MessageFetchMode) async throws {
        let epoch = pairingEpoch
        var currentMode = mode
        while true {
            guard epoch == pairingEpoch else { throw CancellationError() }
            let loadGeneration = generation
            let request: MissionRefreshCoordinator.MessageRequest?
            switch currentMode {
            case .refresh:
                request = refreshCoordinator.beginMessageRefresh(
                    missionID: missionID, generation: generation, streamID: state.streamID
                )
            case .load:
                request = refreshCoordinator.beginMessageLoad(
                    missionID: missionID, generation: generation, streamID: state.streamID
                )
            }
            // Another task already owns this mission's in-flight slot; its
            // completion loop drains the pending demand.
            guard let request else { return }
            beginMessageLoad(missionID, generation: loadGeneration)
            let list: MessageList
            do {
                list = try await http.messages(missionID: missionID, limit: 100)
                try Task.checkCancellation()
                guard epoch == pairingEpoch else {
                    endMessageLoad(missionID, generation: loadGeneration)
                    refreshCoordinator.failMessageRefresh(request)
                    throw CancellationError()
                }
            } catch {
                endMessageLoad(missionID, generation: loadGeneration)
                refreshCoordinator.failMessageRefresh(request)
                throw error
            }
            let verdict = refreshCoordinator.completeMessageRefresh(
                request,
                responseStreamID: list.streamID,
                generation: generation,
                streamID: state.streamID
            )
            switch verdict {
            case .stale:
                endMessageLoad(missionID, generation: loadGeneration)
                return
            case .streamReset:
                endMessageLoad(missionID, generation: loadGeneration)
                handleStreamReset()
                throw StreamResetSignal()
            case .apply(let clearPending):
                endMessageLoad(missionID, generation: loadGeneration)
                if state.control != nil,
                   !state.missions.contains(where: { mission in mission.id == missionID }) {
                    return
                }
                _ = PigeonReducer.apply(messageList: list, to: &state)
                loadedMessageMissionIDs.insert(missionID)
                guard !clearPending,
                      refreshCoordinator.pendingMessageMissionIDs.contains(missionID) else { return }
                currentMode = .refresh
            }
        }
    }

    public func ensureMessagesLoaded(missionID: String) async {
        let epoch = pairingEpoch
        let trimmed = missionID.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return }
        guard connectionState != .unpaired, connectionState != .revoked,
              serverURL != nil, (http.bearerToken ?? "").isEmpty == false else { return }
        guard !loadedMessageMissionIDs.contains(trimmed), !isLoadingMessages(for: trimmed) else { return }
        do {
            try await loadMessages(missionID: trimmed)
        } catch is CancellationError {
            return
        } catch let error as PigeonClientError where error.isPairingEpochChanged {
            return
        } catch let error as PigeonClientError where error.isUnauthorized {
            guard epoch == pairingEpoch else { return }
            handleUnauthorized(epoch: epoch)
        } catch is StreamResetSignal {
            return
        } catch {
            guard !isStalePairing(epoch, error: error) else { return }
            lastErrorMessage = Self.message(for: error)
        }
    }

    /// Force-refresh the newest history page for this mission even when its
    /// initial history was already loaded. Used by pull-to-refresh and when
    /// the app returns to the foreground. A failed read keeps the currently
    /// visible history intact and stays pending so the next reconnect retries.
    public func refreshMissionMessages(missionID: String) async {
        let epoch = pairingEpoch
        let trimmed = missionID.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return }
        guard connectionState != .unpaired, connectionState != .revoked,
              serverURL != nil, (http.bearerToken ?? "").isEmpty == false else { return }
        refreshCoordinator.requestMessageRefresh(missionID: trimmed)
        do {
            try await fetchMessages(missionID: trimmed, mode: .refresh)
        } catch is CancellationError {
            return
        } catch let error as PigeonClientError where error.isPairingEpochChanged {
            return
        } catch let error as PigeonClientError where error.isUnauthorized {
            guard epoch == pairingEpoch else { return }
            handleUnauthorized(epoch: epoch)
        } catch is StreamResetSignal {
            return
        } catch {
            guard !isStalePairing(epoch, error: error) else { return }
            lastErrorMessage = Self.message(for: error)
        }
    }

    private func handleStreamReset() {
        ws.cancel()
        state = PigeonState()
        loadedMessageMissionIDs.removeAll()
        refreshCoordinator.reset()
        connectionCoordinator.reset()
    }

    /// Returns true when a stream_id change requires a fresh snapshot.
    private func consumeWebSocket() async throws -> Bool {
        let epoch = pairingEpoch
        guard let url = serverURL, let token = http.bearerToken, !token.isEmpty else {
            throw CancellationError()
        }
        let stream = ws.frames(baseURL: url, token: token, after: state.cursor)
        for try await frame in stream {
            if Task.isCancelled || epoch != pairingEpoch { throw CancellationError() }
            // Reduce into a local copy first: an unchanged heartbeat must be a
            // pure no-op (no `@Published state` write), and the frame's effects
            // tell us whether anything actually advanced.
            var nextState = state
            let effects = PigeonReducer.apply(frame: frame, to: &nextState)
            if effects.streamReset {
                ws.cancel()
                return true
            }
            let stateAdvanced = nextState != state
            if stateAdvanced {
                state = nextState
            }
            switch frame {
            case .hello:
                applyConnectionUpdate(
                    connectionCoordinator.noteHello(current: connectionState, now: Date())
                )
                clearTransportCommandErrorIfNeeded()
                Task { [weak self] in await self?.loadDiscoveredProjects() }
            case .events, .heartbeat:
                applyConnectionUpdate(
                    connectionCoordinator.noteOnlineActivity(
                        current: connectionState, now: Date(), stateAdvanced: stateAdvanced
                    )
                )
            case .unknown:
                break
            }
            try await handle(effects)
            if epoch != pairingEpoch { throw CancellationError() }
        }
        if epoch != pairingEpoch { throw CancellationError() }
        return false
    }

    private func handleUnauthorized(epoch: UInt64) {
        guard epoch == pairingEpoch else { return }
        advancePairingEpoch()
        cancelSyncLoop()
        stopNetworkMonitoring()
        http.bearerToken = nil
        tokenStore.clear()
        profileStore.saveDevice(nil)
        pairedDevice = nil
        state = PigeonState()
        quotas = []
        quotaError = nil
        telemetry = []
        telemetryError = nil
        missionTelemetryByMission = [:]
        workspaceSessionsByKey = [:]
        workspaceSessionsLoadingKey = nil
        workspaceSessionsError = nil
        discoveredProjects = []
        discoveredProjectsLoading = false
        discoveredProjectsError = nil
        discoveredProjectsLoaded = false
        workspaceTelemetryByKey = [:]
        workspaceTelemetryError = nil
        clearLastSyncedAt()
        lastCommandErrorMessage = nil
        lastCommandErrorIsTransport = false
        artifactPreviews = [:]
        engineCatalog = [:]
        engineCatalogError = nil
        imageDataCache = [:]
        pendingNavigationMissionID = nil
        loadedMessageMissionIDs.removeAll()
        messageLoadCounts.removeAll()
        refreshCoordinator.reset()
        connectionCoordinator.reset()
        isBootstrapping = false
        uploadedAPNSToken = nil
        setConnectionState(.revoked)
        lastErrorMessage = "设备已被撤销或未授权（401）：已清空本地 Token 并断开连接，请重新配对。"
    }

    // MARK: Device commands (server receipts + event stream are the truth)

    @discardableResult
    public func createMission(title: String, workspaceKey: String, templateRef: String = "core/0.1") async -> Bool {
        let epoch = pairingEpoch
        lastCommandErrorMessage = nil
        let trimmedTitle = title.trimmingCharacters(in: .whitespacesAndNewlines)
        let trimmedWorkspace = workspaceKey.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmedTitle.isEmpty, !trimmedWorkspace.isEmpty else {
            lastCommandErrorMessage = "议题名称与工作区标识不能为空"
            return false
        }
        do { try requireWritable() } catch { lastCommandErrorMessage = Self.message(for: error); return false }
        guard !isCreatingMission else { return false }
        isCreatingMission = true
        defer { isCreatingMission = false }
        let command = DeviceCommand(
            msgID: newMessageID("cmd"), action: CommandAction.createMission, expectedRev: 0,
            title: trimmedTitle, workspaceKey: trimmedWorkspace,
            templateRef: templateRef.isEmpty ? "core/0.1" : templateRef
        )
        do {
            let response = try await http.command(command)
            guard epoch == pairingEpoch else { return false }
            guard let mission = response.result?.decoded(MissionSnapshot.self) else {
                lastCommandErrorMessage = "create_mission 回执无法解析"
                return false
            }
            PigeonReducer.apply(createdMission: mission, to: &state)
            markSynced(force: true)
            return true
        } catch {
            return handleCommandError(error, epoch: epoch)
        }
    }

    @discardableResult
    public func postMessage(
        missionID: String,
        text: String,
        expectedPairingEpoch: UInt64? = nil
    ) async -> Bool {
        if let expectedPairingEpoch, expectedPairingEpoch != pairingEpoch { return false }
        let epoch = expectedPairingEpoch ?? pairingEpoch
        lastCommandErrorMessage = nil
        let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else {
            lastCommandErrorMessage = "消息不能为空"
            return false
        }
        do { try requireWritable() } catch { lastCommandErrorMessage = Self.message(for: error); return false }
        guard !isPostingMessage else { return false }
        guard let mission = state.missions.first(where: { candidate in candidate.id == missionID }) else {
            lastCommandErrorMessage = "议题不存在或快照尚未加载"
            return false
        }
        isPostingMessage = true
        defer { isPostingMessage = false }
        let command = DeviceCommand(
            msgID: newMessageID("cmd"), action: CommandAction.post,
            expectedRev: mission.rev, missionID: missionID, text: trimmed
        )
        do {
            let response = try await http.command(command)
            guard epoch == pairingEpoch else { return false }
            guard let result = response.result?.decoded(PostMessageResult.self) else {
                lastCommandErrorMessage = "post 回执无法解析"
                return false
            }
            PigeonReducer.apply(postResult: result, to: &state)
            markSynced(force: true)
            return true
        } catch {
            return handleCommandError(error, missionID: missionID, epoch: epoch)
        }
    }

    // MARK: Mission lifecycle commands

    /// Archive one mission. The server ends its sessions, invalidates pending
    /// gates, releases leases and revokes capability tokens transactionally;
    /// the receipt carries the authoritative archived MissionSnapshot.
    @discardableResult
    public func archiveMission(missionID: String) async -> Bool {
        let epoch = pairingEpoch
        lastCommandErrorMessage = nil
        do { try requireWritable() } catch { lastCommandErrorMessage = Self.message(for: error); return false }
        guard let mission = state.missions.first(where: { candidate in candidate.id == missionID }) else {
            lastCommandErrorMessage = "议题不存在或快照尚未加载"
            return false
        }
        guard !isArchivingMission, !isDeletingMission else { return false }
        isArchivingMission = true
        defer { isArchivingMission = false }
        let command = DeviceCommand(
            msgID: newMessageID("cmd"), action: CommandAction.archiveMission,
            expectedRev: mission.rev, missionID: missionID
        )
        do {
            let response = try await http.command(command)
            guard epoch == pairingEpoch else { return false }
            guard let archived = response.result?.decoded(MissionSnapshot.self) else {
                lastCommandErrorMessage = "archive_mission 回执无法解析"
                return false
            }
            PigeonReducer.apply(archivedMission: archived, to: &state)
            markSynced(force: true)
            return true
        } catch {
            return handleCommandError(error, missionID: missionID, epoch: epoch)
        }
    }

    /// Rename one active mission using the mission's optimistic revision.
    /// The receipt is the authoritative MissionSnapshot, so the top bar and
    /// the mission list update immediately from the same reducer state.
    @discardableResult
    public func renameMission(
        missionID: String, title: String, expectedRev: Int64? = nil
    ) async -> Bool {
        let epoch = pairingEpoch
        lastCommandErrorMessage = nil
        let trimmedMissionID = missionID.trimmingCharacters(in: .whitespacesAndNewlines)
        let trimmedTitle = title.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmedMissionID.isEmpty, !trimmedTitle.isEmpty else {
            lastCommandErrorMessage = "议题名称不能为空"
            return false
        }
        do { try requireWritable() } catch { lastCommandErrorMessage = Self.message(for: error); return false }
        guard let mission = state.missions.first(where: { candidate in candidate.id == trimmedMissionID }) else {
            lastCommandErrorMessage = "议题不存在或快照尚未加载"
            return false
        }
        guard mission.state != "archived" else {
            lastCommandErrorMessage = "已归档的议题不能重命名"
            return false
        }
        guard !isRenamingMission, !isArchivingMission, !isDeletingMission else { return false }
        isRenamingMission = true
        defer { isRenamingMission = false }
        let command = DeviceCommand(
            msgID: newMessageID("cmd"), action: CommandAction.renameMission,
            expectedRev: expectedRev ?? mission.rev, missionID: trimmedMissionID,
            title: trimmedTitle
        )
        do {
            let response = try await http.command(command)
            guard epoch == pairingEpoch else { return false }
            guard let renamed = response.result?.decoded(MissionSnapshot.self) else {
                lastCommandErrorMessage = "rename_mission 回执无法解析"
                return false
            }
            PigeonReducer.apply(renamedMission: renamed, to: &state)
            markSynced(force: true)
            return true
        } catch {
            return handleCommandError(error, missionID: trimmedMissionID, epoch: epoch)
        }
    }

    /// Permanently delete one mission and its exclusive artifact copies. The
    /// server receipt is authoritative; the local projections keyed by the
    /// mission are dropped immediately and a later WS event is idempotent.
    @discardableResult
    public func deleteMission(missionID: String) async -> Bool {
        let epoch = pairingEpoch
        lastCommandErrorMessage = nil
        do { try requireWritable() } catch { lastCommandErrorMessage = Self.message(for: error); return false }
        guard let mission = state.missions.first(where: { candidate in candidate.id == missionID }) else {
            lastCommandErrorMessage = "议题不存在或快照尚未加载"
            return false
        }
        guard !isDeletingMission, !isArchivingMission else { return false }
        isDeletingMission = true
        defer { isDeletingMission = false }
        let command = DeviceCommand(
            msgID: newMessageID("cmd"), action: CommandAction.deleteMission,
            expectedRev: mission.rev, missionID: missionID
        )
        do {
            let response = try await http.command(command)
            guard epoch == pairingEpoch else { return false }
            let deleted = response.result?.decoded(MissionDeletedResult.self)
            let deletedID = deleted.flatMap { result in
                result.missionID.isEmpty ? nil : result.missionID
            } ?? missionID
            PigeonReducer.apply(deletedMissionID: deletedID, to: &state)
            artifactPreviews = artifactPreviews.filter { entry in
                entry.value.missionID != deletedID
            }
            missionTelemetryByMission.removeValue(forKey: deletedID)
            let preferencePrefix = deletedID + "|"
            let stalePreferenceKeys = missionRolePreferences.keys.filter { key in
                key.hasPrefix(preferencePrefix)
            }
            if !stalePreferenceKeys.isEmpty {
                var updated = missionRolePreferences
                for key in stalePreferenceKeys {
                    updated.removeValue(forKey: key)
                }
                missionRolePreferences = updated
                profileStore.saveMissionRolePreferences(updated)
            }
            loadedMessageMissionIDs.remove(deletedID)
            refreshCoordinator.removeMission(deletedID)
            if pendingNavigationMissionID == deletedID {
                pendingNavigationMissionID = nil
            }
            markSynced(force: true)
            return true
        } catch {
            return handleCommandError(error, missionID: missionID, epoch: epoch)
        }
    }

    @discardableResult
    public func decide(
        gateID: String, decision: GateDecision, replyText: String = "",
        selectedOption: String? = nil
    ) async -> Bool {
        let epoch = pairingEpoch
        lastCommandErrorMessage = nil
        do { try requireWritable() } catch { lastCommandErrorMessage = Self.message(for: error); return false }
        guard !pendingDecisionGateIDs.contains(gateID) else { return false }
        guard let gate = state.gates[gateID], gate.isPending else {
            lastCommandErrorMessage = "该审批卡已结门或不存在"
            return false
        }
        pendingDecisionGateIDs.insert(gateID)
        defer { pendingDecisionGateIDs.remove(gateID) }
        let command = DeviceCommand(
            msgID: newMessageID("cmd"), action: CommandAction.decide, expectedRev: gate.rev,
            missionID: gate.missionID.isEmpty ? nil : gate.missionID, gateID: gateID,
            subject: gate.subject, decision: decision.rawValue, replyText: replyText,
            selectedOption: selectedOption
        )
        do {
            let response = try await http.command(command)
            guard epoch == pairingEpoch else { return false }
            if let updated = response.result?.decoded(GateSnapshot.self) {
                PigeonReducer.apply(gate: updated, to: &state)
            }
            markSynced(force: true)
            return true
        } catch {
            return handleCommandError(error, missionID: gate.missionID, epoch: epoch)
        }
    }

    @discardableResult
    public func stop(reason: String = "client kill switch") async -> Bool {
        let epoch = pairingEpoch
        lastCommandErrorMessage = nil
        guard connectionState == .online else {
            lastCommandErrorMessage = "离线时不能急停（不会缓存补发）"
            return false
        }
        guard !isStopping else { return false }
        isStopping = true
        defer { isStopping = false }
        do {
            let response = try await http.stop(reason: reason, msgID: newMessageID("stop"))
            guard epoch == pairingEpoch else { return false }
            PigeonReducer.apply(stop: response, to: &state)
            markSynced(force: true)
            return true
        } catch {
            return handleCommandError(error, epoch: epoch)
        }
    }

    @discardableResult
    public func rearm() async -> Bool {
        let epoch = pairingEpoch
        lastCommandErrorMessage = nil
        // rearm is the one device command that is valid while the global
        // stopped flag is set. requireWritable() would reject it with STOPPED;
        // only the transport availability gate applies here, exactly like stop().
        guard connectionState == .online else {
            lastCommandErrorMessage = "离线时不能恢复（不会缓存补发）"
            return false
        }
        guard let control = state.control else { return false }
        guard control.stopped else { return true }
        guard !isRearming else { return false }
        isRearming = true
        defer { isRearming = false }
        let command = DeviceCommand(
            msgID: newMessageID("cmd"), action: CommandAction.rearm,
            expectedRev: control.rev, expectedEpoch: control.epoch
        )
        do {
            let response = try await http.command(command)
            guard epoch == pairingEpoch else { return false }
            if let updated = response.result?.decoded(ControlView.self) {
                PigeonReducer.apply(control: updated, to: &state)
            }
            markSynced(force: true)
            return true
        } catch {
            return handleCommandError(error, epoch: epoch)
        }
    }

    // MARK: Role profile commands

    @discardableResult
    public func upsertRole(
        slot: String,
        displayName: String,
        description: String = "",
        colorToken: String = "blue",
        providerKind: String = "",
        sortOrder: Int = 0,
        enabled: Bool = true,
        expectedRev: Int64? = nil,
        defaultModel: String = "",
        defaultReasoningEffort: String = "",
        defaultPermission: String = "",
        defaultSessionMode: String = ""
    ) async -> Bool {
        let epoch = pairingEpoch
        lastCommandErrorMessage = nil
        do {
            try requireWritable()
        } catch {
            lastCommandErrorMessage = Self.message(for: error)
            return false
        }
        guard !isMutatingRole else { return false }
        let rev = expectedRev ?? state.roles.first(where: { role in role.slot == slot })?.rev ?? 0
        let trimmedDefaultModel = defaultModel
            .trimmingCharacters(in: .whitespacesAndNewlines)
        let trimmedDefaultEffort = defaultReasoningEffort
            .trimmingCharacters(in: .whitespacesAndNewlines)
        let trimmedDefaultPermission = defaultPermission
            .trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        let trimmedDefaultSessionMode = defaultSessionMode
            .trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        isMutatingRole = true
        defer { isMutatingRole = false }
        let command = DeviceCommand(
            msgID: newMessageID("cmd"), action: CommandAction.upsertRole, expectedRev: rev,
            slot: slot, displayName: displayName, description: description,
            colorToken: colorToken, providerKind: providerKind,
            sortOrder: sortOrder, enabled: enabled,
            defaultModel: trimmedDefaultModel.isEmpty ? nil : trimmedDefaultModel,
            defaultReasoningEffort: trimmedDefaultEffort.isEmpty ? nil : trimmedDefaultEffort,
            defaultPermission: trimmedDefaultPermission.isEmpty ? nil : trimmedDefaultPermission,
            defaultSessionMode: trimmedDefaultSessionMode.isEmpty ? nil : trimmedDefaultSessionMode
        )
        do {
            let response = try await http.command(command)
            guard epoch == pairingEpoch else { return false }
            guard let role = response.result?.decoded(RoleProfile.self) else {
                lastCommandErrorMessage = "角色保存回执无法解析"
                return false
            }
            PigeonReducer.apply(upsertedRole: role, to: &state)
            markSynced(force: true)
            Task { [weak self] in await self?.refreshQuotas() }
            Task { [weak self] in await self?.refreshTelemetry() }
            return true
        } catch {
            return handleCommandError(error, epoch: epoch)
        }
    }

    @discardableResult
    public func deleteRole(slot: String, expectedRev: Int64? = nil) async -> Bool {
        let epoch = pairingEpoch
        lastCommandErrorMessage = nil
        do {
            try requireWritable()
        } catch {
            lastCommandErrorMessage = Self.message(for: error)
            return false
        }
        guard !isMutatingRole else { return false }
        let rev: Int64
        if let expectedRev {
            rev = expectedRev
        } else if let current = state.roles.first(where: { role in role.slot == slot }) {
            rev = current.rev
        } else {
            lastCommandErrorMessage = "角色不存在或尚未同步"
            return false
        }
        isMutatingRole = true
        defer { isMutatingRole = false }
        let command = DeviceCommand(
            msgID: newMessageID("cmd"), action: CommandAction.deleteRole,
            expectedRev: rev, slot: slot
        )
        do {
            _ = try await http.command(command)
            guard epoch == pairingEpoch else { return false }
            PigeonReducer.apply(deletedRoleSlot: slot, to: &state)
            markSynced(force: true)
            Task { [weak self] in await self?.refreshQuotas() }
            Task { [weak self] in await self?.refreshTelemetry() }
            return true
        } catch {
            return handleCommandError(error, epoch: epoch)
        }
    }

    // MARK: Workspace binding and dispatch commands

    @discardableResult
    public func upsertWorkspace(
        workspaceKey: String,
        primaryPath: String,
        extraPaths: [String] = [],
        providerHints: [String: String] = [:],
        defaultPermission: WorkspacePermissionTier = .readonly
    ) async -> Bool {
        let epoch = pairingEpoch
        lastCommandErrorMessage = nil
        let key = workspaceKey.trimmingCharacters(in: .whitespacesAndNewlines)
        let primary = primaryPath.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !key.isEmpty, !primary.isEmpty else {
            lastCommandErrorMessage = "工作区标签与主目录不能为空"
            return false
        }
        do { try requireWritable() } catch { lastCommandErrorMessage = Self.message(for: error); return false }
        guard !isMutatingWorkspace else { return false }
        let extras = extraPaths
            .map { path in path.trimmingCharacters(in: .whitespacesAndNewlines) }
            .filter { path in !path.isEmpty }
        var hints: [String: String] = [:]
        for (hintKey, hintValue) in providerHints {
            let trimmedKey = hintKey.trimmingCharacters(in: .whitespacesAndNewlines)
            let trimmedValue = hintValue.trimmingCharacters(in: .whitespacesAndNewlines)
            if !trimmedKey.isEmpty, !trimmedValue.isEmpty { hints[trimmedKey] = trimmedValue }
        }
        let existing = state.workspaceBindings.first { binding in binding.workspaceKey == key }
        isMutatingWorkspace = true
        defer { isMutatingWorkspace = false }
        let command = DeviceCommand(
            msgID: newMessageID("cmd"), action: CommandAction.upsertWorkspace,
            expectedRev: existing?.rev ?? 0, workspaceKey: key,
            workspacePrimaryPath: primary, workspaceExtraPaths: extras,
            workspaceProviderHints: hints, workspaceDefaultPermission: defaultPermission.rawValue
        )
        do {
            let response = try await http.command(command)
            guard epoch == pairingEpoch else { return false }
            guard let binding = response.result?.decoded(WorkspaceBinding.self) else {
                lastCommandErrorMessage = "工作区绑定回执无法解析"
                return false
            }
            PigeonReducer.apply(upsertedWorkspaceBinding: binding, to: &state)
            markSynced(force: true)
            return true
        } catch {
            return handleCommandError(error, epoch: epoch)
        }
    }

    @discardableResult
    public func deleteWorkspace(workspaceKey: String, expectedRev: Int64? = nil) async -> Bool {
        let epoch = pairingEpoch
        lastCommandErrorMessage = nil
        do { try requireWritable() } catch { lastCommandErrorMessage = Self.message(for: error); return false }
        guard !isMutatingWorkspace else { return false }
        let rev: Int64
        if let expectedRev {
            rev = expectedRev
        } else if let existing = state.workspaceBindings.first(where: { binding in binding.workspaceKey == workspaceKey }) {
            rev = existing.rev
        } else {
            lastCommandErrorMessage = "工作区绑定不存在或尚未同步"
            return false
        }
        isMutatingWorkspace = true
        defer { isMutatingWorkspace = false }
        let command = DeviceCommand(
            msgID: newMessageID("cmd"), action: CommandAction.deleteWorkspace,
            expectedRev: rev, workspaceKey: workspaceKey
        )
        do {
            _ = try await http.command(command)
            guard epoch == pairingEpoch else { return false }
            PigeonReducer.apply(deletedWorkspaceKey: workspaceKey, to: &state)
            workspaceSessionsByKey.removeValue(forKey: workspaceKey)
            workspaceTelemetryByKey.removeValue(forKey: workspaceKey)
            markSynced(force: true)
            return true
        } catch {
            return handleCommandError(error, epoch: epoch)
        }
    }

    @discardableResult
    public func dispatchTask(
        missionID: String,
        slot: String,
        providerKind: String,
        permission: WorkspacePermissionTier,
        prompt: String,
        nativeSessionID: String? = nil,
        model: String? = nil,
        reasoningEffort: String? = nil,
        attachmentIDs: [String] = [],
        expectedPairingEpoch: UInt64? = nil
    ) async -> Bool {
        if let expectedPairingEpoch, expectedPairingEpoch != pairingEpoch { return false }
        let epoch = expectedPairingEpoch ?? pairingEpoch
        lastCommandErrorMessage = nil
        let trimmedPrompt = prompt.trimmingCharacters(in: .whitespacesAndNewlines)
        let trimmedAttachments = attachmentIDs
            .map { item in item.trimmingCharacters(in: .whitespacesAndNewlines) }
            .filter { item in !item.isEmpty }
        guard !trimmedPrompt.isEmpty || !trimmedAttachments.isEmpty else {
            lastCommandErrorMessage = "任务指令不能为空"
            return false
        }
        guard trimmedAttachments.count <= 4 else {
            lastCommandErrorMessage = "单条消息最多附带 4 张图片"
            return false
        }
        do { try requireWritable() } catch { lastCommandErrorMessage = Self.message(for: error); return false }
        guard let mission = state.missions.first(where: { candidate in candidate.id == missionID }) else {
            lastCommandErrorMessage = "议题不存在或快照尚未加载"
            return false
        }
        guard mission.state != "archived" else {
            lastCommandErrorMessage = "已归档的议题不能派发任务"
            return false
        }
        guard let binding = workspaceBinding(for: mission.workspaceKey) else {
            lastCommandErrorMessage = "当前议题的工作区尚未绑定目录，请先完成项目工作区绑定"
            return false
        }
        guard !isDispatchingTask else { return false }
        let nativeRef = nativeSessionID?.trimmingCharacters(in: .whitespacesAndNewlines)
        let trimmedModel = model?.trimmingCharacters(in: .whitespacesAndNewlines)
        let trimmedEffort = reasoningEffort?.trimmingCharacters(in: .whitespacesAndNewlines)
        isDispatchingTask = true
        defer { isDispatchingTask = false }
        let command = DeviceCommand(
            msgID: newMessageID("cmd"), action: CommandAction.dispatch,
            expectedRev: mission.rev, missionID: missionID,
            workspaceKey: mission.workspaceKey,
            text: trimmedPrompt.isEmpty ? nil : trimmedPrompt, slot: slot,
            objectiveRef: "objective:dispatch", providerKind: providerKind,
            permissionTier: permission.rawValue,
            nativeRef: (nativeRef?.isEmpty ?? true) ? nil : nativeRef,
            model: (trimmedModel?.isEmpty ?? true) ? nil : trimmedModel,
            reasoningEffort: (trimmedEffort?.isEmpty ?? true) ? nil : trimmedEffort,
            attachmentIDs: trimmedAttachments.isEmpty ? nil : trimmedAttachments,
            workspacePrimaryPath: binding.primaryPath,
            workspaceExtraPaths: binding.extraPaths,
            workspaceProviderHints: binding.providerHints,
            workspaceDefaultPermission: binding.defaultPermission
        )
        do {
            _ = try await http.command(command)
            guard epoch == pairingEpoch else { return false }
            markSynced(force: true)
            return true
        } catch {
            return handleCommandError(error, missionID: missionID, epoch: epoch)
        }
    }

    /// Mount a discovered native session onto one mission seat without
    /// dispatching anything. The receipt is authoritative for the new active
    /// session snapshot; per-mission telemetry is refetched immediately so
    /// the seat capsule can show context usage and compaction count.
    @discardableResult
    public func bindSession(missionID: String, slot: String, nativeRef: String) async -> Bool {
        let epoch = pairingEpoch
        lastCommandErrorMessage = nil
        let trimmedRef = nativeRef.trimmingCharacters(in: .whitespacesAndNewlines)
        let trimmedSlot = slot.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmedRef.isEmpty, !trimmedSlot.isEmpty else {
            lastCommandErrorMessage = "请选择一个角色和要关联的已有会话"
            return false
        }
        do { try requireWritable() } catch { lastCommandErrorMessage = Self.message(for: error); return false }
        guard let mission = state.missions.first(where: { candidate in candidate.id == missionID }) else {
            lastCommandErrorMessage = "议题不存在或快照尚未加载"
            return false
        }
        guard mission.state != "archived" else {
            lastCommandErrorMessage = "已归档的议题不能关联会话"
            return false
        }
        guard !isBindingSession else { return false }
        isBindingSession = true
        defer { isBindingSession = false }
        let command = DeviceCommand(
            msgID: newMessageID("cmd"), action: CommandAction.bindSession,
            expectedRev: mission.rev, missionID: missionID,
            slot: trimmedSlot, nativeRef: trimmedRef
        )
        do {
            let response = try await http.command(command)
            guard epoch == pairingEpoch else { return false }
            guard let session = response.result?.decoded(SessionSnapshot.self) else {
                lastCommandErrorMessage = "bind_session 回执无法解析"
                return false
            }
            PigeonReducer.apply(attachedSession: session, to: &state)
            markSynced(force: true)
            await refreshMissionTelemetry(missionID: missionID)
            guard epoch == pairingEpoch else { return false }
            return true
        } catch {
            return handleCommandError(error, missionID: missionID, epoch: epoch)
        }
    }

    /// Ask the server to immediately publish the latest completed external
    /// reply of every bound role in this mission, then refresh this mission's
    /// chat history and per-session telemetry. Returns the number of newly
    /// published replies, or nil when offline/stopped/archived or on failure.
    @discardableResult
    public func syncExternalSessions(missionID: String) async -> Int? {
        let epoch = pairingEpoch
        lastCommandErrorMessage = nil
        let id = missionID.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !id.isEmpty else {
            lastCommandErrorMessage = "议题不存在或快照尚未加载"
            return nil
        }
        do { try requireWritable() } catch { lastCommandErrorMessage = Self.message(for: error); return nil }
        guard let mission = state.missions.first(where: { candidate in candidate.id == id }) else {
            lastCommandErrorMessage = "议题不存在或快照尚未加载"
            return nil
        }
        guard mission.state != "archived" else {
            lastCommandErrorMessage = "已归档的议题不能同步最新进展"
            return nil
        }
        guard !isSyncingExternalSessions else { return nil }
        isSyncingExternalSessions = true
        defer { isSyncingExternalSessions = false }
        do {
            let synced = try await http.syncMissionExternal(missionID: id)
            guard epoch == pairingEpoch else { return nil }
            markSynced(force: true)
            try await refreshMessages(missionID: id)
            guard epoch == pairingEpoch else { return nil }
            await refreshMissionTelemetry(missionID: id)
            guard epoch == pairingEpoch else { return nil }
            return synced
        } catch {
            _ = handleCommandError(error, missionID: id, epoch: epoch)
            return nil
        }
    }

    /// Release the active native session of one mission role without
    /// dispatching anything. The next explicit user message starts a fresh
    /// session with the composer's selected permission tier.
    @discardableResult
    public func unbindSession(missionID: String, slot: String) async -> Bool {
        let epoch = pairingEpoch
        lastCommandErrorMessage = nil
        let trimmedMissionID = missionID.trimmingCharacters(in: .whitespacesAndNewlines)
        let trimmedSlot = slot.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmedMissionID.isEmpty, !trimmedSlot.isEmpty else {
            lastCommandErrorMessage = "请选择一个角色后再开启新会话"
            return false
        }
        do { try requireWritable() } catch { lastCommandErrorMessage = Self.message(for: error); return false }
        guard let mission = state.missions.first(where: { candidate in candidate.id == trimmedMissionID }) else {
            lastCommandErrorMessage = "议题不存在或快照尚未加载"
            return false
        }
        guard mission.state != "archived" else {
            lastCommandErrorMessage = "已归档的议题不能开启新会话"
            return false
        }
        guard !isBindingSession else { return false }
        isBindingSession = true
        defer { isBindingSession = false }
        let command = DeviceCommand(
            msgID: newMessageID("cmd"), action: CommandAction.unbindSession,
            expectedRev: mission.rev, missionID: trimmedMissionID, slot: trimmedSlot
        )
        do {
            let response = try await http.command(command)
            guard epoch == pairingEpoch else { return false }
            guard let result = response.result?.decoded(SessionDetachedResult.self) else {
                lastCommandErrorMessage = "unbind_session 回执无法解析"
                return false
            }
            PigeonReducer.apply(detachedSession: result, to: &state)
            markSynced(force: true)
            await refreshMissionTelemetry(missionID: missionID)
            guard epoch == pairingEpoch else { return false }
            return true
        } catch {
            return handleCommandError(error, missionID: missionID, epoch: epoch)
        }
    }

    /// Fetch the discovered local sessions for a bound workspace. Results are
    /// cached per key and never contain transcript bodies or host paths.
    public func loadWorkspaceSessions(for workspaceKey: String, force: Bool = false) async {
        let epoch = pairingEpoch
        let key = workspaceKey.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !key.isEmpty, connectionState != .unpaired, connectionState != .revoked else { return }
        if !force, workspaceSessionsByKey[key] != nil { return }
        workspaceSessionsLoadingKey = key
        workspaceSessionsError = nil
        defer {
            if epoch == pairingEpoch, workspaceSessionsLoadingKey == key {
                workspaceSessionsLoadingKey = nil
            }
        }
        do {
            let list = try await http.workspaceSessions(workspaceKey: key)
            guard epoch == pairingEpoch else { return }
            workspaceSessionsByKey[key] = list.sessions
        } catch let error as PigeonClientError where error.isUnauthorized {
            guard epoch == pairingEpoch else { return }
            handleUnauthorized(epoch: epoch)
        } catch {
            guard !isStalePairing(epoch, error: error) else { return }
            workspaceSessionsError = Self.message(for: error)
        }
    }

    /// Read the engine model/reasoning catalog. `force` asks the server to
    /// bypass its five-minute cache; ordinary calls reuse the warm server
    /// catalog and avoid redundant CLI/config scans.
    public func loadEngineCatalog(force: Bool = false) async {
        let epoch = pairingEpoch
        guard connectionState != .unpaired, connectionState != .revoked else { return }
        if !force, !engineCatalog.isEmpty { return }
        do {
            let catalog = try await http.fetchEngineCatalog(refresh: force)
            guard epoch == pairingEpoch else { return }
            engineCatalog = Dictionary(
                catalog.engines.map { entry in
                    (entry.provider.trimmingCharacters(in: .whitespacesAndNewlines).lowercased(), entry)
                },
                uniquingKeysWith: { _, latest in latest }
            )
            engineCatalogError = nil
        } catch let error as PigeonClientError where error.isUnauthorized {
            guard epoch == pairingEpoch else { return }
            handleUnauthorized(epoch: epoch)
        } catch {
            guard !isStalePairing(epoch, error: error) else { return }
            engineCatalogError = Self.message(for: error)
        }
    }

    /// Resolve a role's provider kind (including legacy aliases) against the
    /// read-only catalog without coupling presentation to provider names.
    public func engineCatalogEntry(for providerKind: String?) -> EngineCatalogEntry? {
        let key = (providerKind ?? "").trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        guard !key.isEmpty else { return nil }
        if let direct = engineCatalog[key] { return direct }
        guard let spec = EngineRegistry.lookup(key) else { return nil }
        return engineCatalog[spec.id]
    }

    /// Upload one image attachment for a mission and return its metadata
    /// receipt. Raw image bytes are never stored in error messages or logs.
    @discardableResult
    public func uploadAttachment(
        missionID: String,
        mediaType: String,
        data: Data,
        expectedPairingEpoch: UInt64? = nil
    ) async -> UploadedAttachment? {
        if let expectedPairingEpoch, expectedPairingEpoch != pairingEpoch { return nil }
        let epoch = expectedPairingEpoch ?? pairingEpoch
        lastCommandErrorMessage = nil
        let id = missionID.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !id.isEmpty else {
            lastCommandErrorMessage = "议题标识不能为空"
            return nil
        }
        guard !data.isEmpty else {
            lastCommandErrorMessage = "图片内容为空"
            return nil
        }
        guard data.count <= 10 << 20 else {
            lastCommandErrorMessage = "单张图片不能超过 10 MB"
            return nil
        }
        do {
            try requireWritable()
        } catch {
            lastCommandErrorMessage = Self.message(for: error)
            return nil
        }
        do {
            let uploaded = try await http.uploadMissionAttachment(
                missionID: id, mediaType: mediaType, data: data
            )
            guard epoch == pairingEpoch else { return nil }
            return uploaded
        } catch {
            _ = handleCommandError(error, missionID: id, epoch: epoch)
            return nil
        }
    }

    /// Load an immutable image artifact through the authenticated raw route.
    /// Successful bytes stay in a process-memory cache only.
    @discardableResult
    public func loadImageData(artifactID: String, force: Bool = false) async -> Data? {
        let epoch = pairingEpoch
        let id = artifactID.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !id.isEmpty else {
            lastArtifactError = "图片标识不能为空"
            return nil
        }
        if !force, let cached = imageDataCache[id] { return cached }
        guard connectionState != .unpaired, connectionState != .revoked else {
            lastArtifactError = "设备尚未配对或已被撤销"
            return nil
        }
        lastArtifactError = nil
        do {
            let data = try await http.fetchRawArtifactData(artifactID: id)
            guard epoch == pairingEpoch else { return nil }
            imageDataCache[id] = data
            return data
        } catch let error as PigeonClientError where error.isUnauthorized {
            guard epoch == pairingEpoch else { return nil }
            handleUnauthorized(epoch: epoch)
            return nil
        } catch {
            guard !isStalePairing(epoch, error: error) else { return nil }
            lastArtifactError = Self.message(for: error)
            return nil
        }
    }

    /// Fetch existing local projects/workspaces discovered read-only on the
    /// Hub machine. Results are cached in memory; callers that are about to
    /// bind a project pass `force: true` so already-bound markers stay fresh.
    public func loadDiscoveredProjects(force: Bool = false) async {
        let epoch = pairingEpoch
        guard connectionState != .unpaired, connectionState != .revoked else { return }
        guard !discoveredProjectsLoading else { return }
        if !force, discoveredProjectsLoaded { return }
        discoveredProjectsLoading = true
        discoveredProjectsError = nil
        defer {
            if epoch == pairingEpoch { discoveredProjectsLoading = false }
        }
        do {
            let list = try await http.fetchDiscoveredProjects()
            guard epoch == pairingEpoch else { return }
            discoveredProjects = list.projects
            discoveredProjectsLoaded = true
        } catch let error as PigeonClientError where error.isUnauthorized {
            guard epoch == pairingEpoch else { return }
            handleUnauthorized(epoch: epoch)
        } catch {
            guard !isStalePairing(epoch, error: error) else { return }
            discoveredProjectsError = Self.message(for: error)
        }
    }

    /// Ask the server for workspace-scoped telemetry. The response states its
    /// scope explicitly; the UI falls back to the global cache when needed.
    public func refreshWorkspaceTelemetry(for workspaceKey: String) async {
        let epoch = pairingEpoch
        let key = workspaceKey.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !key.isEmpty, connectionState != .unpaired, connectionState != .revoked else { return }
        do {
            let list = try await http.telemetry(workspaceKey: key)
            guard epoch == pairingEpoch else { return }
            workspaceTelemetryByKey[key] = list
            workspaceTelemetryError = nil
        } catch let error as PigeonClientError where error.isUnauthorized {
            guard epoch == pairingEpoch else { return }
            handleUnauthorized(epoch: epoch)
        } catch {
            guard !isStalePairing(epoch, error: error) else { return }
            workspaceTelemetryError = Self.message(for: error)
        }
    }

    // MARK: Non-blocking reads

    public func refreshQuotas() async {
        let epoch = pairingEpoch
        guard connectionState != .unpaired, connectionState != .revoked else { return }
        do {
            let list = try await http.quotas()
            guard epoch == pairingEpoch else { return }
            quotas = list.quotas
            quotaError = nil
        } catch let error as PigeonClientError where error.isUnauthorized {
            guard epoch == pairingEpoch else { return }
            handleUnauthorized(epoch: epoch)
        } catch {
            guard !isStalePairing(epoch, error: error) else { return }
            quotaError = Self.message(for: error)
        }
    }

    /// Non-blocking read of GET /v0/telemetry. A 401 is treated exactly like
    /// any other revoked-device response. Failure keeps the last good list
    /// visible and only records a friendly error.
    public func refreshTelemetry() async {
        let epoch = pairingEpoch
        guard connectionState != .unpaired, connectionState != .revoked else { return }
        do {
            let list = try await http.telemetry()
            guard epoch == pairingEpoch else { return }
            telemetry = list.telemetry
            telemetryError = nil
        } catch let error as PigeonClientError where error.isUnauthorized {
            guard epoch == pairingEpoch else { return }
            handleUnauthorized(epoch: epoch)
        } catch {
            guard !isStalePairing(epoch, error: error) else { return }
            telemetryError = Self.message(for: error)
        }
    }

    /// Non-blocking read of GET /v0/missions/{id}/telemetry. Only this exact
    /// mission's active-session items are cached; a 401 takes the same
    /// revoked-device path as every other read. Failure keeps the last good
    /// sample visible and the next session change or refresh retries.
    public func refreshMissionTelemetry(missionID: String) async {
        let epoch = pairingEpoch
        let id = missionID.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !id.isEmpty, connectionState != .unpaired, connectionState != .revoked else { return }
        do {
            let list = try await http.missionTelemetry(missionID: id)
            guard epoch == pairingEpoch else { return }
            guard list.missionID.isEmpty || list.missionID == id else { return }
            guard state.missions.contains(where: { mission in mission.id == id }) else { return }
            missionTelemetryByMission[id] = list.telemetry
        } catch let error as PigeonClientError where error.isUnauthorized {
            guard epoch == pairingEpoch else { return }
            handleUnauthorized(epoch: epoch)
        } catch {
            // Keep the last good mission sample; the UI stays honest because
            // missing items are rendered as "not collected yet".
        }
    }

    @discardableResult
    public func loadArtifactPreview(artifactID: String, maxBytes: Int? = nil) async -> ArtifactPreview? {
        let epoch = pairingEpoch
        lastArtifactError = nil
        do {
            let preview = try await http.artifactPreview(artifactID: artifactID, maxBytes: maxBytes)
            guard epoch == pairingEpoch else { return nil }
            artifactPreviews[artifactID] = preview
            return preview
        } catch let error as PigeonClientError where error.isUnauthorized {
            guard epoch == pairingEpoch else { return nil }
            handleUnauthorized(epoch: epoch)
            return nil
        } catch {
            guard !isStalePairing(epoch, error: error) else { return nil }
            lastArtifactError = Self.message(for: error)
            return nil
        }
    }

    /// Read one bounded preview of a text/Markdown/code file from the
    /// mission's bound workspace roots. The Hub enforces path containment,
    /// sensitive-name denial and the 128 KB content ceiling; the client only
    /// renders the authenticated response or its clear Chinese error.
    public func loadWorkspaceFile(
        missionID: String, path: String, startLine: Int? = nil, endLine: Int? = nil
    ) async -> WorkspaceFilePreview? {
        let epoch = pairingEpoch
        lastWorkspaceFileError = nil
        let id = missionID.trimmingCharacters(in: .whitespacesAndNewlines)
        let trimmedPath = path.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !id.isEmpty, !trimmedPath.isEmpty else {
            lastWorkspaceFileError = "缺少议题或文件路径"
            return nil
        }
        guard connectionState != .unpaired, connectionState != .revoked else {
            lastWorkspaceFileError = "设备尚未配对或已被撤销"
            return nil
        }
        do {
            let preview = try await http.fetchWorkspaceFile(
                missionID: id,
                path: trimmedPath,
                startLine: startLine,
                endLine: endLine
            )
            guard epoch == pairingEpoch else { return nil }
            guard preview.missionID.isEmpty || preview.missionID == id else {
                lastWorkspaceFileError = "返回的文件预览不属于当前议题"
                return nil
            }
            return preview
        } catch let error as PigeonClientError where error.isUnauthorized {
            guard epoch == pairingEpoch else { return nil }
            handleUnauthorized(epoch: epoch)
            lastWorkspaceFileError = "设备已失效，请重新配对"
            return nil
        } catch {
            guard !isStalePairing(epoch, error: error) else { return nil }
            lastWorkspaceFileError = Self.workspaceFileErrorMessage(for: error)
            return nil
        }
    }

    /// Read-only native-session history for one mounted role. Returns nil on
    /// failure/offline; `sessionHistoryError` carries a short user-facing
    /// message. Transcript bodies are never logged or cached to disk.
    public func loadSessionHistory(
        missionID: String, slot: String, limit: Int = 40
    ) async -> SessionHistoryList? {
        let epoch = pairingEpoch
        sessionHistoryError = nil
        let id = missionID.trimmingCharacters(in: .whitespacesAndNewlines)
        let targetSlot = slot.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !id.isEmpty, !targetSlot.isEmpty else {
            sessionHistoryError = "缺少议题或角色信息"
            return nil
        }
        guard connectionState != .unpaired, connectionState != .revoked else {
            sessionHistoryError = "设备尚未配对或已被撤销"
            return nil
        }
        let boundedLimit = max(1, min(limit, 100))
        do {
            let list = try await http.fetchSessionHistory(
                missionID: id, slot: targetSlot, limit: boundedLimit
            )
            guard epoch == pairingEpoch else { return nil }
            guard list.missionID.isEmpty || list.missionID == id else {
                sessionHistoryError = "返回的历史记录不属于当前议题"
                return nil
            }
            guard list.slot.isEmpty || list.slot == targetSlot else {
                sessionHistoryError = "返回的历史记录不属于当前角色"
                return nil
            }
            return list
        } catch let error as PigeonClientError where error.isUnauthorized {
            guard epoch == pairingEpoch else { return nil }
            handleUnauthorized(epoch: epoch)
            return nil
        } catch {
            guard !isStalePairing(epoch, error: error) else { return nil }
            sessionHistoryError = Self.message(for: error)
            return nil
        }
    }

    // MARK: Helpers

    private func requireWritable() throws {
        guard connectionState == .online else { throw PigeonClientError.offline }
        guard let control = state.control, !control.stopped else {
            throw PigeonClientError.commandFailed(
                code: "STOPPED", message: "全局急停中，写操作已禁用", retryable: false
            )
        }
    }

    private func handleCommandError(
        _ error: Error, missionID: String? = nil, epoch: UInt64
    ) -> Bool {
        // A receipt from a previous pairing is silently discarded: it must not
        // write an error, mark the store offline or clear the new credentials.
        guard epoch == pairingEpoch else { return false }
        if let clientError = error as? PigeonClientError, clientError.isPairingEpochChanged {
            return false
        }
        if let clientError = error as? PigeonClientError, clientError.isUnauthorized {
            lastCommandErrorIsTransport = false
            handleUnauthorized(epoch: epoch)
        } else if Self.isStaleRevision(error) {
            lastCommandErrorIsTransport = false
            lastCommandErrorMessage = "状态刚刚已变化，已为你同步最新结果，请核对后再操作。"
            refreshAuthoritativeState(afterStaleRevisionFor: missionID)
        } else {
            lastCommandErrorMessage = Self.message(for: error)
            if let clientError = error as? PigeonClientError, clientError.isTransport {
                lastCommandErrorIsTransport = true
                http.resetConnections()
                if connectionState != .unpaired && connectionState != .revoked {
                    setConnectionState(.offline)
                    Task { [weak self] in
                        await self?.reconnectNow(resetTransport: false)
                    }
                }
            } else {
                lastCommandErrorIsTransport = false
                if case PigeonClientError.offline = error { setConnectionState(.offline) }
            }
        }
        return false
    }

    private func clearTransportCommandErrorIfNeeded() {
        guard lastCommandErrorIsTransport else { return }
        lastCommandErrorMessage = nil
        lastCommandErrorIsTransport = false
    }

    private static func isStaleRevision(_ error: Error) -> Bool {
        guard let clientError = error as? PigeonClientError else { return false }
        switch clientError {
        case .http(_, let code, _):
            return code == "STALE_REV"
        case .commandFailed(let code, _, _):
            return code == "STALE_REV"
        default:
            return false
        }
    }

    /// A rejected optimistic revision means this client's projection is old.
    /// Refresh the snapshot and the affected mission's history in the
    /// background; neither read moves the event cursor.
    private func refreshAuthoritativeState(afterStaleRevisionFor missionID: String?) {
        Task { [weak self] in
            await self?.refreshAuthoritativeState(missionID: missionID)
        }
    }

    private func refreshAuthoritativeState(missionID: String?) async {
        let epoch = pairingEpoch
        do {
            try await fetchSnapshotKeepingCursor(mode: .load)
            guard epoch == pairingEpoch else { return }
            if let missionID, !missionID.isEmpty,
               state.missions.contains(where: { mission in mission.id == missionID }) {
                try await refreshMessages(missionID: missionID)
            }
            guard epoch == pairingEpoch else { return }
            markSynced(force: true)
        } catch is CancellationError {
            return
        } catch let error as PigeonClientError where error.isPairingEpochChanged {
            return
        } catch is StreamResetSignal {
            return
        } catch let error as PigeonClientError where error.isUnauthorized {
            guard epoch == pairingEpoch else { return }
            handleUnauthorized(epoch: epoch)
        } catch {
            guard !isStalePairing(epoch, error: error) else { return }
            lastErrorMessage = Self.message(for: error)
        }
    }

    private func newMessageID(_ prefix: String) -> String {
        "\(prefix)_" + UUID().uuidString.replacingOccurrences(of: "-", with: "").lowercased()
    }

    /// Bounded same-generation snapshot refetches when the server keeps
    /// returning a snapshot older than the already-applied WS state.
    private static let maxStaleSnapshotRetries = 3

    /// Strictly monotonic pairing identity. Never rewinds; every teardown or
    /// establishment of a pairing is a new epoch.
    private func advancePairingEpoch() {
        if pairingEpoch < UInt64.max {
            pairingEpoch += 1
        }
        http.setPairingEpoch(pairingEpoch)
        // Any upload still in flight belongs to the old epoch; its deferred
        // cleanup checks the captured epoch and will not clear this flag.
        isUploadingAPNSToken = false
    }

    /// True when a response/error belongs to a pairing that is no longer
    /// current and must be dropped without touching state or credentials.
    private func isStalePairing(_ epoch: UInt64, error: Error? = nil) -> Bool {
        if epoch != pairingEpoch { return true }
        if let clientError = error as? PigeonClientError, clientError.isPairingEpochChanged {
            return true
        }
        return false
    }

    private static func message(for error: Error) -> String {
        if let clientError = error as? PigeonClientError {
            return clientError.errorDescription ?? "请求失败"
        }
        return error.localizedDescription
    }

    /// Prefer the server's short Chinese business message over the generic
    /// HTTP envelope so denied paths and binary files read clearly in the UI.
    private static func workspaceFileErrorMessage(for error: Error) -> String {
        if let clientError = error as? PigeonClientError {
            switch clientError {
            case .http(_, _, let message):
                if let message, !message.isEmpty { return message }
            case .commandFailed(let code, let message, _):
                if !message.isEmpty { return "\(code)：\(message)" }
            case .unauthorized(let code, let message):
                if let message, !message.isEmpty { return message }
                if let code, !code.isEmpty { return "设备未授权（\(code)）" }
            default:
                break
            }
            return clientError.errorDescription ?? "无法读取文件"
        }
        return error.localizedDescription
    }

    public static func normalizeBaseURL(_ text: String) -> URL? {
        let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard var components = URLComponents(string: trimmed),
              let scheme = components.scheme?.lowercased(),
              scheme == "http" || scheme == "https",
              let host = components.host, !host.isEmpty else { return nil }
        components.query = nil
        components.fragment = nil
        var path = components.path
        while path.hasSuffix("/") { path.removeLast() }
        components.path = path
        return components.url
    }
}
