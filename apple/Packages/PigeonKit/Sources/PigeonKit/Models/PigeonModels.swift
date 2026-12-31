import Foundation

// MARK: - Frozen sync protocol models (internal/protocol/sync.go, internal/api/ws.go)

public struct PigeonSnapshot: Codable, Equatable, Sendable {
    public let v: String
    public let streamID: String
    public let highWater: Int64
    public let generatedAt: String
    public let control: SnapshotControl
    public let missions: [MissionSnapshot]
    public let sessions: [SessionSnapshot]
    public let gates: [GateSnapshot]
    public var roles: [RoleProfile] = []
    public var workspaceBindings: [WorkspaceBinding] = []

    enum CodingKeys: String, CodingKey {
        case v
        case streamID = "stream_id"
        case highWater = "high_water"
        case generatedAt = "generated_at"
        case control, missions, sessions, gates, roles
        case workspaceBindings = "workspace_bindings"
    }
}

public extension PigeonSnapshot {
    /// Older snapshots predate the durable role table and omit `roles`
    /// entirely; they must decode as an empty role list rather than fail.
    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        v = try container.decode(String.self, forKey: .v)
        streamID = try container.decode(String.self, forKey: .streamID)
        highWater = try container.decode(Int64.self, forKey: .highWater)
        generatedAt = try container.decode(String.self, forKey: .generatedAt)
        control = try container.decode(SnapshotControl.self, forKey: .control)
        missions = try container.decode([MissionSnapshot].self, forKey: .missions)
        sessions = try container.decode([SessionSnapshot].self, forKey: .sessions)
        gates = try container.decode([GateSnapshot].self, forKey: .gates)
        roles = try container.decodeIfPresent([RoleProfile].self, forKey: .roles) ?? []
        workspaceBindings = try container.decodeIfPresent([WorkspaceBinding].self, forKey: .workspaceBindings) ?? []
    }
}

public struct SnapshotControl: Codable, Equatable, Sendable {
    public let streamID: String
    public let epoch: Int64
    public let stopped: Bool
    public let rev: Int64

    enum CodingKeys: String, CodingKey {
        case streamID = "stream_id"
        case epoch, stopped, rev
    }
}

/// Durable default session continuation mode for a role, or for one role
/// inside one mission.
public enum RoleSessionMode: String, Codable, CaseIterable, Sendable {
    case resume
    case new

    public var displayName: String {
        switch self {
        case .resume: return "续接会话"
        case .new: return "新开会话"
        }
    }
}

public struct RoleProfile: Codable, Equatable, Sendable, Identifiable {
    public let slot: String
    public let displayName: String
    public let description: String?
    public let colorToken: String
    public let providerKind: String?
    public let defaultModel: String
    public let defaultReasoningEffort: String
    public let defaultPermission: String
    public let defaultSessionMode: String
    public let sortOrder: Int
    public let enabled: Bool
    public let rev: Int64
    public let createdAt: String
    public let updatedAt: String

    public var id: String { slot }

    public init(
        slot: String,
        displayName: String,
        description: String? = nil,
        colorToken: String = "blue",
        providerKind: String? = nil,
        defaultModel: String = "",
        defaultReasoningEffort: String = "",
        defaultPermission: String = "",
        defaultSessionMode: String = "",
        sortOrder: Int = 0,
        enabled: Bool = true,
        rev: Int64 = 1,
        createdAt: String = "",
        updatedAt: String = ""
    ) {
        self.slot = slot
        self.displayName = displayName
        self.description = description
        self.colorToken = colorToken
        self.providerKind = providerKind
        self.defaultModel = defaultModel
        self.defaultReasoningEffort = defaultReasoningEffort
        self.defaultPermission = defaultPermission
        self.defaultSessionMode = defaultSessionMode
        self.sortOrder = sortOrder
        self.enabled = enabled
        self.rev = rev
        self.createdAt = createdAt
        self.updatedAt = updatedAt
    }

    enum CodingKeys: String, CodingKey {
        case slot
        case displayName = "display_name"
        case description
        case colorToken = "color_token"
        case providerKind = "provider_kind"
        case defaultModel = "default_model"
        case defaultReasoningEffort = "default_reasoning_effort"
        case defaultPermission = "default_permission"
        case defaultSessionMode = "default_session_mode"
        case sortOrder = "sort_order"
        case enabled, rev
        case createdAt = "created_at"
        case updatedAt = "updated_at"
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        slot = try c.decode(String.self, forKey: .slot)
        displayName = try c.decode(String.self, forKey: .displayName)
        description = try c.decodeIfPresent(String.self, forKey: .description)
        colorToken = try c.decodeIfPresent(String.self, forKey: .colorToken) ?? "blue"
        providerKind = try c.decodeIfPresent(String.self, forKey: .providerKind)
        defaultModel = try c.decodeIfPresent(String.self, forKey: .defaultModel) ?? ""
        defaultReasoningEffort = try c.decodeIfPresent(String.self, forKey: .defaultReasoningEffort) ?? ""
        defaultPermission = try c.decodeIfPresent(String.self, forKey: .defaultPermission) ?? ""
        defaultSessionMode = try c.decodeIfPresent(String.self, forKey: .defaultSessionMode) ?? ""
        sortOrder = try c.decodeIfPresent(Int.self, forKey: .sortOrder) ?? 0
        enabled = try c.decodeIfPresent(Bool.self, forKey: .enabled) ?? true
        rev = try c.decodeIfPresent(Int64.self, forKey: .rev) ?? 1
        createdAt = try c.decodeIfPresent(String.self, forKey: .createdAt) ?? ""
        updatedAt = try c.decodeIfPresent(String.self, forKey: .updatedAt) ?? ""
    }
}

/// The composer choices last made for one role inside one mission. Empty
/// values are not overrides and fall through to the role's system defaults.
/// The value lives in local, non-secret profile storage keyed by
/// `(missionID, slot)` so each mission remembers its own role setup.
public struct MissionRoleExecutionPreference: Codable, Equatable, Sendable {
    public var model: String
    public var reasoningEffort: String
    public var permission: String
    public var sessionMode: String

    public init(
        model: String = "",
        reasoningEffort: String = "",
        permission: String = "",
        sessionMode: String = ""
    ) {
        self.model = model
        self.reasoningEffort = reasoningEffort
        self.permission = permission
        self.sessionMode = sessionMode
    }

    enum CodingKeys: String, CodingKey {
        case model, reasoningEffort, permission, sessionMode
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        model = try c.decodeIfPresent(String.self, forKey: .model) ?? ""
        reasoningEffort = try c.decodeIfPresent(String.self, forKey: .reasoningEffort) ?? ""
        permission = try c.decodeIfPresent(String.self, forKey: .permission) ?? ""
        sessionMode = try c.decodeIfPresent(String.self, forKey: .sessionMode) ?? ""
    }

    public var isEmpty: Bool {
        model.isEmpty && reasoningEffort.isEmpty && permission.isEmpty && sessionMode.isEmpty
    }

    public var normalized: MissionRoleExecutionPreference {
        MissionRoleExecutionPreference(
            model: model.trimmingCharacters(in: .whitespacesAndNewlines),
            reasoningEffort: reasoningEffort.trimmingCharacters(in: .whitespacesAndNewlines),
            permission: permission.trimmingCharacters(in: .whitespacesAndNewlines).lowercased(),
            sessionMode: sessionMode.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        )
    }

    public static func storageKey(missionID: String, slot: String) -> String {
        missionID + "|" + slot
    }
}

/// Fully resolved execution choice for one mission role: a mission-level
/// override wins, then the role's system default, then the workspace default
/// permission for permission specifically.
public struct ResolvedRoleExecution: Equatable, Sendable {
    public let model: String
    public let reasoningEffort: String
    public let permission: WorkspacePermissionTier
    public let sessionMode: RoleSessionMode

    public init(
        model: String = "",
        reasoningEffort: String = "",
        permission: WorkspacePermissionTier = .readonly,
        sessionMode: RoleSessionMode = .resume
    ) {
        self.model = model
        self.reasoningEffort = reasoningEffort
        self.permission = permission
        self.sessionMode = sessionMode
    }

    public var modelOrNil: String? { model.isEmpty ? nil : model }
    public var reasoningEffortOrNil: String? { reasoningEffort.isEmpty ? nil : reasoningEffort }
}

public extension RoleProfile {
    var defaultModelOrNil: String? {
        let value = defaultModel.trimmingCharacters(in: .whitespacesAndNewlines)
        return value.isEmpty ? nil : value
    }

    var defaultReasoningEffortOrNil: String? {
        let value = defaultReasoningEffort.trimmingCharacters(in: .whitespacesAndNewlines)
        return value.isEmpty ? nil : value
    }

    var defaultPermissionTier: WorkspacePermissionTier? {
        let value = defaultPermission.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        return WorkspacePermissionTier(rawValue: value)
    }

    var defaultSessionModeValue: RoleSessionMode? {
        let value = defaultSessionMode.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        return RoleSessionMode(rawValue: value)
    }

    func resolvedExecution(
        preference: MissionRoleExecutionPreference?,
        workspaceDefaultPermission: WorkspacePermissionTier
    ) -> ResolvedRoleExecution {
        let override = preference?.normalized
        let overrideModel = override?.model ?? ""
        let overrideEffort = override?.reasoningEffort ?? ""
        let overridePermission = WorkspacePermissionTier(
            rawValue: override?.permission ?? ""
        )
        let overrideSessionMode = RoleSessionMode(
            rawValue: override?.sessionMode ?? ""
        )
        let model = overrideModel.isEmpty
            ? (defaultModelOrNil ?? "")
            : overrideModel
        let effort = overrideEffort.isEmpty
            ? (defaultReasoningEffortOrNil ?? "")
            : overrideEffort
        let permission = overridePermission
            ?? defaultPermissionTier
            ?? workspaceDefaultPermission
        let sessionMode = overrideSessionMode
            ?? defaultSessionModeValue
            ?? .resume
        return ResolvedRoleExecution(
            model: model,
            reasoningEffort: effort,
            permission: permission,
            sessionMode: sessionMode
        )
    }
}

/// One locally stored project workspace binding. Paths are shown only in the
/// authenticated management UI and never included in push payloads.
public struct WorkspaceBinding: Codable, Equatable, Sendable, Identifiable {
    public let workspaceKey: String
    public let primaryPath: String
    public let extraPaths: [String]
    public let providerHints: [String: String]
    public let defaultPermission: String
    public let rev: Int64
    public let createdAt: String
    public let updatedAt: String

    public var id: String { workspaceKey }

    public init(
        workspaceKey: String,
        primaryPath: String,
        extraPaths: [String] = [],
        providerHints: [String: String] = [:],
        defaultPermission: String = "readonly",
        rev: Int64 = 1,
        createdAt: String = "",
        updatedAt: String = ""
    ) {
        self.workspaceKey = workspaceKey
        self.primaryPath = primaryPath
        self.extraPaths = extraPaths
        self.providerHints = providerHints
        self.defaultPermission = defaultPermission
        self.rev = rev
        self.createdAt = createdAt
        self.updatedAt = updatedAt
    }

    enum CodingKeys: String, CodingKey {
        case workspaceKey = "workspace_key"
        case primaryPath = "primary_path"
        case extraPaths = "extra_paths"
        case providerHints = "provider_hints"
        case defaultPermission = "default_permission"
        case rev
        case createdAt = "created_at"
        case updatedAt = "updated_at"
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        workspaceKey = try c.decode(String.self, forKey: .workspaceKey)
        primaryPath = try c.decode(String.self, forKey: .primaryPath)
        extraPaths = try c.decodeIfPresent([String].self, forKey: .extraPaths) ?? []
        providerHints = try c.decodeIfPresent([String: String].self, forKey: .providerHints) ?? [:]
        defaultPermission = try c.decodeIfPresent(String.self, forKey: .defaultPermission) ?? "readonly"
        rev = try c.decodeIfPresent(Int64.self, forKey: .rev) ?? 1
        createdAt = try c.decodeIfPresent(String.self, forKey: .createdAt) ?? ""
        updatedAt = try c.decodeIfPresent(String.self, forKey: .updatedAt) ?? ""
    }
}

/// One read-only model option reported by an engine catalog.
public struct EngineModelOption: Codable, Equatable, Sendable, Identifiable {
    public let id: String
    public let displayName: String
    public let defaultEffort: String?
    public let efforts: [String]?

    public init(
        id: String, displayName: String,
        defaultEffort: String? = nil, efforts: [String]? = nil
    ) {
        self.id = id
        self.displayName = displayName
        self.defaultEffort = defaultEffort
        self.efforts = efforts
    }

    enum CodingKeys: String, CodingKey {
        case id
        case displayName = "display_name"
        case defaultEffort = "default_effort"
        case efforts
    }
}

/// One engine's read-only model/reasoning capability entry.
public struct EngineCatalogEntry: Codable, Equatable, Sendable, Identifiable {
    public let provider: String
    public let supportsModel: Bool
    public let supportsEffort: Bool
    public let supportsImages: Bool
    public let defaultEfforts: [String]?
    public let models: [EngineModelOption]
    public let note: String?

    public var id: String { provider }

    public init(
        provider: String,
        supportsModel: Bool,
        supportsEffort: Bool,
        supportsImages: Bool,
        defaultEfforts: [String]? = nil,
        models: [EngineModelOption] = [],
        note: String? = nil
    ) {
        self.provider = provider
        self.supportsModel = supportsModel
        self.supportsEffort = supportsEffort
        self.supportsImages = supportsImages
        self.defaultEfforts = defaultEfforts
        self.models = models
        self.note = note
    }

    enum CodingKeys: String, CodingKey {
        case provider
        case supportsModel = "supports_model"
        case supportsEffort = "supports_effort"
        case supportsImages = "supports_images"
        case defaultEfforts = "default_efforts"
        case models
        case note
    }
}

/// Resolved reasoning-effort choices for one engine/model combination. When
/// no choices exist, `readOnlyHint` explains why the control is read-only
/// instead of the UI silently hiding it.
public struct RoleEffortAvailability: Equatable, Sendable {
    public let options: [String]
    public let readOnlyHint: String?

    public init(options: [String], readOnlyHint: String? = nil) {
        self.options = options
        self.readOnlyHint = readOnlyHint
    }

    public var canChoose: Bool { !options.isEmpty }
}

public extension EngineCatalogEntry {
    func effortAvailability(selectedModelID: String?) -> RoleEffortAvailability {
        guard supportsEffort else {
            return RoleEffortAvailability(
                options: [], readOnlyHint: "当前引擎沿用默认推理配置"
            )
        }
        let selected = selectedModelID?
            .trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        let model = selected.isEmpty
            ? nil
            : models.first(where: { option in option.id == selected })
        let options = EngineRegistry.effortOptions(
            provider: provider,
            model: model,
            defaultEfforts: defaultEfforts
        )
        guard options.isEmpty else {
            return RoleEffortAvailability(options: options, readOnlyHint: nil)
        }
        // The registry owns the Go `omitempty` quirk. To explain why no
        // choices remain, ask it whether a non-empty engine fallback would
        // still be suppressed by the selected model: only an explicit empty
        // `efforts` list (or the agy omitted-efforts case) does that.
        let modelSuppressesEfforts = model.map { selectedModel in
            EngineRegistry.effortOptions(
                provider: provider,
                model: selectedModel,
                defaultEfforts: ["__pigeon_engine_default_probe__"]
            ).isEmpty
        } ?? false
        return RoleEffortAvailability(
            options: [],
            readOnlyHint: modelSuppressesEfforts
                ? "所选模型不提供单独推理程度"
                : "当前引擎沿用默认推理配置"
        )
    }
}

/// Authenticated read response for `GET /v0/engines/catalog`.
public struct EngineCatalog: Codable, Equatable, Sendable {
    public let v: String
    public let generatedAt: String
    public let engines: [EngineCatalogEntry]

    public init(v: String = "0.1", generatedAt: String = "", engines: [EngineCatalogEntry] = []) {
        self.v = v
        self.generatedAt = generatedAt
        self.engines = engines
    }

    public static let empty = EngineCatalog()

    enum CodingKeys: String, CodingKey {
        case v
        case generatedAt = "generated_at"
        case engines
    }
}

/// Metadata receipt for one authenticated mission image upload.
public struct UploadedAttachment: Codable, Equatable, Sendable, Identifiable {
    public let id: String
    public let mediaType: String
    public let bytes: Int64
    public let digest: String

    public init(id: String, mediaType: String, bytes: Int64, digest: String) {
        self.id = id
        self.mediaType = mediaType
        self.bytes = bytes
        self.digest = digest
    }

    enum CodingKeys: String, CodingKey {
        case id
        case mediaType = "media_type"
        case bytes, digest
    }
}

public enum WorkspacePermissionTier: String, Codable, CaseIterable, Sendable {
    case readonly
    case workspace
    case elevatedOnce = "elevated_once"

    public var displayName: String {
        switch self {
        case .readonly: return "只读调研"
        case .workspace: return "工作区读写"
        case .elevatedOnce: return "单次提权（需审批）"
        }
    }

    public var explanation: String {
        switch self {
        case .readonly: return "只读调研，不会修改项目目录，支持并行执行。"
        case .workspace: return "可修改工作区，执行前会占用该工作区的单写租约。"
        case .elevatedOnce: return "提交后先出现红色审批卡；只有批准后才会执行这一次提权任务。"
        }
    }
}

public struct WorkspaceSessionRef: Codable, Equatable, Sendable, Identifiable {
    public let provider: String
    public let sessionID: String
    public let shortRef: String
    public let title: String
    public let updatedAt: String
    public let source: String
    public let resumable: Bool
    public let origin: String?

    public var id: String { provider + ":" + sessionID }

    public init(
        provider: String, sessionID: String, shortRef: String,
        title: String, updatedAt: String, source: String,
        resumable: Bool = true, origin: String? = nil
    ) {
        self.provider = provider
        self.sessionID = sessionID
        self.shortRef = shortRef
        self.title = title
        self.updatedAt = updatedAt
        self.source = source
        self.resumable = resumable
        self.origin = origin
    }

    enum CodingKeys: String, CodingKey {
        case provider
        case sessionID = "session_id"
        case shortRef = "short_ref"
        case title
        case updatedAt = "updated_at"
        case source
        case resumable
        case origin
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        provider = try c.decodeIfPresent(String.self, forKey: .provider) ?? ""
        sessionID = try c.decodeIfPresent(String.self, forKey: .sessionID) ?? ""
        shortRef = try c.decodeIfPresent(String.self, forKey: .shortRef) ?? ""
        title = try c.decodeIfPresent(String.self, forKey: .title) ?? ""
        updatedAt = try c.decodeIfPresent(String.self, forKey: .updatedAt) ?? ""
        source = try c.decodeIfPresent(String.self, forKey: .source) ?? ""
        resumable = try c.decodeIfPresent(Bool.self, forKey: .resumable) ?? true
        origin = try c.decodeIfPresent(String.self, forKey: .origin)
    }
}

public struct WorkspaceSessionList: Codable, Equatable, Sendable {
    public let v: String
    public let workspaceKey: String
    public let generatedAt: String
    public let sessions: [WorkspaceSessionRef]

    public init(v: String = "0.1", workspaceKey: String, generatedAt: String = "", sessions: [WorkspaceSessionRef] = []) {
        self.v = v
        self.workspaceKey = workspaceKey
        self.generatedAt = generatedAt
        self.sessions = sessions
    }

    enum CodingKeys: String, CodingKey {
        case v
        case workspaceKey = "workspace_key"
        case generatedAt = "generated_at"
        case sessions
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        v = try c.decodeIfPresent(String.self, forKey: .v) ?? "0.1"
        workspaceKey = try c.decodeIfPresent(String.self, forKey: .workspaceKey) ?? ""
        generatedAt = try c.decodeIfPresent(String.self, forKey: .generatedAt) ?? ""
        sessions = try c.decodeIfPresent([WorkspaceSessionRef].self, forKey: .sessions) ?? []
    }
}

/// One chronological user/assistant message from a bound native session.
/// Content is read-only and only delivered over the authenticated API.
public struct SessionHistoryItem: Codable, Equatable, Sendable, Identifiable {
    public let id: String
    public let role: String
    public let content: String
    public let createdAt: String?
    public let truncated: Bool
    public let turnIndex: Int

    public var isUser: Bool { role == "user" }

    public init(
        id: String,
        role: String,
        content: String,
        createdAt: String? = nil,
        truncated: Bool = false,
        turnIndex: Int = 0
    ) {
        self.id = id
        self.role = role
        self.content = content
        self.createdAt = createdAt
        self.truncated = truncated
        self.turnIndex = turnIndex
    }

    enum CodingKeys: String, CodingKey {
        case id
        case role
        case content
        case createdAt = "created_at"
        case truncated
        case turnIndex = "turn_index"
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        id = try c.decodeIfPresent(String.self, forKey: .id) ?? ""
        role = try c.decodeIfPresent(String.self, forKey: .role) ?? "user"
        content = try c.decodeIfPresent(String.self, forKey: .content) ?? ""
        createdAt = try c.decodeIfPresent(String.self, forKey: .createdAt)
        truncated = try c.decodeIfPresent(Bool.self, forKey: .truncated) ?? false
        turnIndex = try c.decodeIfPresent(Int.self, forKey: .turnIndex) ?? 0
    }
}

public struct SessionHistoryList: Codable, Equatable, Sendable {
    public let v: String
    public let missionID: String
    public let slot: String
    public let provider: String
    public let nativeRef: String
    public let title: String?
    public let generatedAt: String
    public let hasMore: Bool
    public let totalItems: Int
    public let note: String?
    public let items: [SessionHistoryItem]

    public init(
        v: String = "0.1",
        missionID: String = "",
        slot: String = "",
        provider: String = "",
        nativeRef: String = "",
        title: String? = nil,
        generatedAt: String = "",
        hasMore: Bool = false,
        totalItems: Int = 0,
        note: String? = nil,
        items: [SessionHistoryItem] = []
    ) {
        self.v = v
        self.missionID = missionID
        self.slot = slot
        self.provider = provider
        self.nativeRef = nativeRef
        self.title = title
        self.generatedAt = generatedAt
        self.hasMore = hasMore
        self.totalItems = totalItems
        self.note = note
        self.items = items
    }

    public static func empty(missionID: String = "", slot: String = "") -> SessionHistoryList {
        SessionHistoryList(missionID: missionID, slot: slot)
    }

    enum CodingKeys: String, CodingKey {
        case v
        case missionID = "mission_id"
        case slot
        case provider
        case nativeRef = "native_ref"
        case title
        case generatedAt = "generated_at"
        case hasMore = "has_more"
        case totalItems = "total_items"
        case note
        case items
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        v = try c.decodeIfPresent(String.self, forKey: .v) ?? "0.1"
        missionID = try c.decodeIfPresent(String.self, forKey: .missionID) ?? ""
        slot = try c.decodeIfPresent(String.self, forKey: .slot) ?? ""
        provider = try c.decodeIfPresent(String.self, forKey: .provider) ?? ""
        nativeRef = try c.decodeIfPresent(String.self, forKey: .nativeRef) ?? ""
        title = try c.decodeIfPresent(String.self, forKey: .title)
        generatedAt = try c.decodeIfPresent(String.self, forKey: .generatedAt) ?? ""
        hasMore = try c.decodeIfPresent(Bool.self, forKey: .hasMore) ?? false
        totalItems = try c.decodeIfPresent(Int.self, forKey: .totalItems) ?? 0
        note = try c.decodeIfPresent(String.self, forKey: .note)
        items = try c.decodeIfPresent([SessionHistoryItem].self, forKey: .items) ?? []
    }
}

/// One existing project/workspace found read-only on the Hub machine. Paths
/// appear only in this authenticated control-plane response and are never
/// included in push payloads.
public struct DiscoveredProject: Codable, Equatable, Sendable, Identifiable {
    public let displayName: String
    public let suggestedWorkspaceKey: String
    public let primaryPath: String
    public let providers: [String]
    public let sessionCount: Int
    public let lastActiveAt: String?
    public let providerHints: [String: String]
    public let alreadyBound: Bool
    public let boundWorkspaceKey: String?

    public var id: String { primaryPath }

    public init(
        displayName: String,
        suggestedWorkspaceKey: String,
        primaryPath: String,
        providers: [String] = [],
        sessionCount: Int = 0,
        lastActiveAt: String? = nil,
        providerHints: [String: String] = [:],
        alreadyBound: Bool = false,
        boundWorkspaceKey: String? = nil
    ) {
        self.displayName = displayName
        self.suggestedWorkspaceKey = suggestedWorkspaceKey
        self.primaryPath = primaryPath
        self.providers = providers
        self.sessionCount = sessionCount
        self.lastActiveAt = lastActiveAt
        self.providerHints = providerHints
        self.alreadyBound = alreadyBound
        self.boundWorkspaceKey = boundWorkspaceKey
    }

    enum CodingKeys: String, CodingKey {
        case displayName = "display_name"
        case suggestedWorkspaceKey = "suggested_workspace_key"
        case primaryPath = "primary_path"
        case providers
        case sessionCount = "session_count"
        case lastActiveAt = "last_active_at"
        case providerHints = "provider_hints"
        case alreadyBound = "already_bound"
        case boundWorkspaceKey = "bound_workspace_key"
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        displayName = try c.decodeIfPresent(String.self, forKey: .displayName) ?? ""
        suggestedWorkspaceKey = try c.decodeIfPresent(String.self, forKey: .suggestedWorkspaceKey) ?? ""
        primaryPath = try c.decodeIfPresent(String.self, forKey: .primaryPath) ?? ""
        providers = try c.decodeIfPresent([String].self, forKey: .providers) ?? []
        sessionCount = try c.decodeIfPresent(Int.self, forKey: .sessionCount) ?? 0
        lastActiveAt = try c.decodeIfPresent(String.self, forKey: .lastActiveAt)
        providerHints = try c.decodeIfPresent([String: String].self, forKey: .providerHints) ?? [:]
        alreadyBound = try c.decodeIfPresent(Bool.self, forKey: .alreadyBound) ?? false
        boundWorkspaceKey = try c.decodeIfPresent(String.self, forKey: .boundWorkspaceKey)
    }

    public static func providerLabel(_ provider: String) -> String {
        if let spec = EngineRegistry.lookup(provider) {
            return spec.displayName
        }
        return provider
    }

    /// Lightweight source badges such as ["Antigravity", "Codex"].
    public var providerLabels: [String] {
        providers.map { provider in Self.providerLabel(provider) }
    }
}

public struct DiscoveredProjectList: Codable, Equatable, Sendable {
    public let v: String
    public let generatedAt: String
    public let projects: [DiscoveredProject]

    public init(
        v: String = "0.1",
        generatedAt: String = "",
        projects: [DiscoveredProject] = []
    ) {
        self.v = v
        self.generatedAt = generatedAt
        self.projects = projects
    }

    enum CodingKeys: String, CodingKey {
        case v
        case generatedAt = "generated_at"
        case projects
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        v = try c.decodeIfPresent(String.self, forKey: .v) ?? "0.1"
        generatedAt = try c.decodeIfPresent(String.self, forKey: .generatedAt) ?? ""
        projects = try c.decodeIfPresent([DiscoveredProject].self, forKey: .projects) ?? []
    }
}

public struct DispatchReceipt: Codable, Equatable, Sendable {
    public let runID: String
    public let state: String
    public let slot: String
    public let objectiveRef: String?
    public let permissionTier: String?
    public let providerKind: String?
    public let workspaceKey: String?
    public let gateID: String?

    enum CodingKeys: String, CodingKey {
        case runID = "run_id"
        case state, slot
        case objectiveRef = "objective_ref"
        case permissionTier = "permission_tier"
        case providerKind = "provider_kind"
        case workspaceKey = "workspace_key"
        case gateID = "gate_id"
    }
}

public struct MissionSnapshot: Codable, Equatable, Sendable, Identifiable {
    public let id: String
    public let title: String
    public let workspaceKey: String
    public let templateRef: String
    public let ledgerRev: Int64
    public let state: String
    public let rev: Int64
    public let createdAt: String
    public let updatedAt: String

    enum CodingKeys: String, CodingKey {
        case id, title
        case workspaceKey = "workspace_key"
        case templateRef = "template_ref"
        case ledgerRev = "ledger_rev"
        case state, rev
        case createdAt = "created_at"
        case updatedAt = "updated_at"
    }
}

public struct SessionSnapshot: Codable, Equatable, Sendable, Identifiable {
    public let id: String
    public let missionID: String
    public let slot: String
    public let generation: Int64
    public let active: Bool
    public let actorID: String
    public let state: String
    public let runID: String?
    public let activeTurnID: String?
    public let rev: Int64
    public let updatedAt: String
    public let nativeRef: String?

    public init(
        id: String,
        missionID: String,
        slot: String,
        generation: Int64,
        active: Bool,
        actorID: String,
        state: String,
        runID: String?,
        activeTurnID: String?,
        rev: Int64,
        updatedAt: String,
        nativeRef: String? = nil
    ) {
        self.id = id
        self.missionID = missionID
        self.slot = slot
        self.generation = generation
        self.active = active
        self.actorID = actorID
        self.state = state
        self.runID = runID
        self.activeTurnID = activeTurnID
        self.rev = rev
        self.updatedAt = updatedAt
        self.nativeRef = nativeRef
    }

    enum CodingKeys: String, CodingKey {
        case id
        case missionID = "mission_id"
        case slot, generation, active
        case actorID = "actor_id"
        case state
        case runID = "run_id"
        case activeTurnID = "active_turn_id"
        case nativeRef = "native_ref"
        case rev
        case updatedAt = "updated_at"
    }
}

public struct GateSnapshot: Codable, Equatable, Sendable, Identifiable {
    public let gateID: String
    public var missionID: String
    public let runID: String?
    public let kind: String
    public let state: String
    public let rev: Int64
    public let blocked: Bool
    public let subject: String
    public let expiresAt: String?
    public let question: String?
    public let options: [String]?
    public let proposalRef: String?
    public let reason: String?
    public let targetSlot: String?
    public let targetProvider: String?
    public let sessionMode: String?
    public let permissionTier: String?
    public let taskSummary: String?
    public let promptPreview: String?
    public let sourceSlot: String?
    public let nativeRef: String?
    public let decision: String?
    public let replyText: String
    public let selectedOption: String
    public let deciderID: String?
    public let decidedAt: String?

    public var id: String { gateID }

    enum CodingKeys: String, CodingKey {
        case gateID = "gate_id"
        case missionID = "mission_id"
        case runID = "run_id"
        case kind, state, rev, blocked, subject
        case expiresAt = "expires_at"
        case question, options
        case proposalRef = "proposal_ref"
        case reason, decision
        case targetSlot = "target_slot"
        case targetProvider = "target_provider"
        case sessionMode = "session_mode"
        case permissionTier = "permission_tier"
        case taskSummary = "task_summary"
        case promptPreview = "prompt_preview"
        case sourceSlot = "source_slot"
        case nativeRef = "native_ref"
        case replyText = "reply_text"
        case selectedOption = "selected_option"
        case deciderID = "decider_id"
        case decidedAt = "decided_at"
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        gateID = try c.decode(String.self, forKey: .gateID)
        // GateView projections (gate.card bodies) omit mission_id; the
        // snapshot response includes it. Callers that know the event/message
        // mission attach it in the reducer.
        missionID = try c.decodeIfPresent(String.self, forKey: .missionID) ?? ""
        runID = try c.decodeIfPresent(String.self, forKey: .runID)
        kind = try c.decodeIfPresent(String.self, forKey: .kind) ?? ""
        state = try c.decodeIfPresent(String.self, forKey: .state) ?? ""
        rev = try c.decodeIfPresent(Int64.self, forKey: .rev) ?? 0
        blocked = try c.decodeIfPresent(Bool.self, forKey: .blocked) ?? false
        subject = try c.decodeIfPresent(String.self, forKey: .subject) ?? ""
        expiresAt = try c.decodeIfPresent(String.self, forKey: .expiresAt)
        question = try c.decodeIfPresent(String.self, forKey: .question)
        options = try c.decodeIfPresent([String].self, forKey: .options)
        proposalRef = try c.decodeIfPresent(String.self, forKey: .proposalRef)
        reason = try c.decodeIfPresent(String.self, forKey: .reason)
        targetSlot = try c.decodeIfPresent(String.self, forKey: .targetSlot)
        targetProvider = try c.decodeIfPresent(String.self, forKey: .targetProvider)
        sessionMode = try c.decodeIfPresent(String.self, forKey: .sessionMode)
        permissionTier = try c.decodeIfPresent(String.self, forKey: .permissionTier)
        taskSummary = try c.decodeIfPresent(String.self, forKey: .taskSummary)
        promptPreview = try c.decodeIfPresent(String.self, forKey: .promptPreview)
        sourceSlot = try c.decodeIfPresent(String.self, forKey: .sourceSlot)
        nativeRef = try c.decodeIfPresent(String.self, forKey: .nativeRef)
        decision = try c.decodeIfPresent(String.self, forKey: .decision)
        replyText = try c.decodeIfPresent(String.self, forKey: .replyText) ?? ""
        selectedOption = try c.decodeIfPresent(String.self, forKey: .selectedOption) ?? ""
        deciderID = try c.decodeIfPresent(String.self, forKey: .deciderID)
        decidedAt = try c.decodeIfPresent(String.self, forKey: .decidedAt)
    }
}

public struct EventView: Codable, Equatable, Sendable {
    public let seq: Int64
    public let missionID: String?
    public let kind: String
    public let entityRef: String
    public let entityRev: Int64
    public let opID: String?
    public let projection: JSONValue?
    public let at: String

    enum CodingKeys: String, CodingKey {
        case seq
        case missionID = "mission_id"
        case kind
        case entityRef = "entity_ref"
        case entityRev = "entity_rev"
        case opID = "op_id"
        case projection, at
    }
}

public struct EventsBatch: Codable, Equatable, Sendable {
    public let v: String
    public let streamID: String
    public let after: Int64
    public let highWater: Int64
    public let hasMore: Bool
    public let events: [EventView]

    enum CodingKeys: String, CodingKey {
        case v
        case streamID = "stream_id"
        case after
        case highWater = "high_water"
        case hasMore = "has_more"
        case events
    }
}

public struct ArtifactPreview: Codable, Equatable, Sendable {
    public let v: String
    public let artifactID: String
    public let missionID: String
    public let mediaType: String
    public let digest: String
    public let bytes: Int64
    public let preview: String
    public let previewBytes: Int
    public let previewSHA256: String
    public let truncated: Bool

    enum CodingKeys: String, CodingKey {
        case v
        case artifactID = "artifact_id"
        case missionID = "mission_id"
        case mediaType = "media_type"
        case digest = "sha256"
        case bytes, preview
        case previewBytes = "preview_bytes"
        case previewSHA256 = "preview_sha256"
        case truncated
    }
}

/// One read-only preview of a text, Markdown or code file inside a mission's
/// bound workspace roots. `relativePath` never contains a host parent path.
public struct WorkspaceFilePreview: Codable, Equatable, Sendable {
    public let v: String
    public let missionID: String
    public let workspaceKey: String
    public let displayName: String
    public let relativePath: String
    public let kind: String
    public let language: String
    public let content: String
    public let totalLines: Int
    public let highlightStart: Int
    public let highlightEnd: Int
    public let bytes: Int64
    public let truncated: Bool
    public let modifiedAt: String

    public init(
        v: String = "0.1",
        missionID: String = "",
        workspaceKey: String = "",
        displayName: String = "",
        relativePath: String = "",
        kind: String = "text",
        language: String = "text",
        content: String = "",
        totalLines: Int = 0,
        highlightStart: Int = 0,
        highlightEnd: Int = 0,
        bytes: Int64 = 0,
        truncated: Bool = false,
        modifiedAt: String = ""
    ) {
        self.v = v
        self.missionID = missionID
        self.workspaceKey = workspaceKey
        self.displayName = displayName
        self.relativePath = relativePath
        self.kind = kind
        self.language = language
        self.content = content
        self.totalLines = totalLines
        self.highlightStart = highlightStart
        self.highlightEnd = highlightEnd
        self.bytes = bytes
        self.truncated = truncated
        self.modifiedAt = modifiedAt
    }

    enum CodingKeys: String, CodingKey {
        case v
        case missionID = "mission_id"
        case workspaceKey = "workspace_key"
        case displayName = "display_name"
        case relativePath = "relative_path"
        case kind, language, content
        case totalLines = "total_lines"
        case highlightStart = "highlight_start"
        case highlightEnd = "highlight_end"
        case bytes, truncated
        case modifiedAt = "modified_at"
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        v = try c.decodeIfPresent(String.self, forKey: .v) ?? "0.1"
        missionID = try c.decodeIfPresent(String.self, forKey: .missionID) ?? ""
        workspaceKey = try c.decodeIfPresent(String.self, forKey: .workspaceKey) ?? ""
        displayName = try c.decodeIfPresent(String.self, forKey: .displayName) ?? ""
        relativePath = try c.decodeIfPresent(String.self, forKey: .relativePath) ?? ""
        kind = try c.decodeIfPresent(String.self, forKey: .kind) ?? "text"
        language = try c.decodeIfPresent(String.self, forKey: .language) ?? "text"
        content = try c.decodeIfPresent(String.self, forKey: .content) ?? ""
        totalLines = try c.decodeIfPresent(Int.self, forKey: .totalLines) ?? 0
        highlightStart = try c.decodeIfPresent(Int.self, forKey: .highlightStart) ?? 0
        highlightEnd = try c.decodeIfPresent(Int.self, forKey: .highlightEnd) ?? 0
        bytes = try c.decodeIfPresent(Int64.self, forKey: .bytes) ?? 0
        truncated = try c.decodeIfPresent(Bool.self, forKey: .truncated) ?? false
        modifiedAt = try c.decodeIfPresent(String.self, forKey: .modifiedAt) ?? ""
    }

    public var isMarkdown: Bool { kind == "markdown" }
    public var isCode: Bool { kind == "code" }
    public var isText: Bool { kind == "text" }
}

public struct MessageView: Codable, Equatable, Sendable, Identifiable {
    public let id: String
    public let missionID: String
    public let runID: String?
    public let sessionID: String?
    public let turnID: String?
    public let authorID: String
    public let kind: String
    public let body: JSONValue
    public let entityRef: String?
    public let replyTo: String?
    public let opID: String?
    public let createdAt: String

    enum CodingKeys: String, CodingKey {
        case id
        case missionID = "mission_id"
        case runID = "run_id"
        case sessionID = "session_id"
        case turnID = "turn_id"
        case authorID = "author_id"
        case kind, body
        case entityRef = "entity_ref"
        case replyTo = "reply_to"
        case opID = "op_id"
        case createdAt = "created_at"
    }
}

public struct MessageList: Codable, Equatable, Sendable {
    public let v: String
    public let streamID: String
    public let missionID: String
    public let limit: Int
    public let highWater: Int64
    public let hasMore: Bool
    public let messages: [MessageView]

    enum CodingKeys: String, CodingKey {
        case v
        case streamID = "stream_id"
        case missionID = "mission_id"
        case limit
        case highWater = "high_water"
        case hasMore = "has_more"
        case messages
    }
}

public struct DeviceView: Codable, Equatable, Sendable, Identifiable {
    public let id: String
    public let name: String
    public let platform: String
    public let apnsToken: String?
    public let revokedAt: String?
    public let lastSeenAt: String?
    public let active: Bool

    enum CodingKeys: String, CodingKey {
        case id, name, platform
        case apnsToken = "apns_token"
        case revokedAt = "revoked_at"
        case lastSeenAt = "last_seen_at"
        case active
    }
}

public struct PairingInfo: Codable, Equatable, Sendable {
    public let code: String
    public let expiresAt: String
    public let ttlSeconds: Int64

    enum CodingKeys: String, CodingKey {
        case code
        case expiresAt = "expires_at"
        case ttlSeconds = "ttl_seconds"
    }
}

public struct PairCompleteRequest: Codable, Equatable, Sendable {
    public let code: String
    public let name: String
    public let platform: String
}

public struct PairCompleteResponse: Codable, Equatable, Sendable {
    public let v: String
    public let device: DeviceView
    public let token: String
}

public struct DeviceCommand: Codable, Equatable, Sendable {
    public var v: String?
    public var msgID: String
    public var action: String
    public var expectedRev: Int64
    public var missionID: String?
    public var title: String?
    public var workspaceKey: String?
    public var templateRef: String?
    public var text: String?
    public var gateID: String?
    public var subject: String?
    public var decision: String?
    public var replyText: String?
    public var selectedOption: String?
    public var slot: String?
    public var objectiveRef: String?
    public var expectedEpoch: Int64?
    public var displayName: String?
    public var description: String?
    public var colorToken: String?
    public var providerKind: String?
    public var defaultModel: String?
    public var defaultReasoningEffort: String?
    public var defaultPermission: String?
    public var defaultSessionMode: String?
    public var sortOrder: Int?
    public var enabled: Bool?
    public var permissionTier: String?
    public var nativeRef: String?
    public var model: String?
    public var reasoningEffort: String?
    public var attachmentIDs: [String]?
    public var workspacePrimaryPath: String?
    public var workspaceExtraPaths: [String]?
    public var workspaceProviderHints: [String: String]?
    public var workspaceDefaultPermission: String?

    public init(
        v: String? = "0.1", msgID: String, action: String, expectedRev: Int64,
        missionID: String? = nil, title: String? = nil, workspaceKey: String? = nil,
        templateRef: String? = nil, text: String? = nil, gateID: String? = nil,
        subject: String? = nil, decision: String? = nil, replyText: String? = nil,
        selectedOption: String? = nil, slot: String? = nil,
        objectiveRef: String? = nil, expectedEpoch: Int64? = nil,
        displayName: String? = nil, description: String? = nil,
        colorToken: String? = nil, providerKind: String? = nil,
        sortOrder: Int? = nil, enabled: Bool? = nil,
        permissionTier: String? = nil, nativeRef: String? = nil,
        model: String? = nil, reasoningEffort: String? = nil,
        attachmentIDs: [String]? = nil,
        workspacePrimaryPath: String? = nil,
        workspaceExtraPaths: [String]? = nil,
        workspaceProviderHints: [String: String]? = nil,
        workspaceDefaultPermission: String? = nil,
        defaultModel: String? = nil,
        defaultReasoningEffort: String? = nil,
        defaultPermission: String? = nil,
        defaultSessionMode: String? = nil
    ) {
        self.v = v
        self.msgID = msgID
        self.action = action
        self.expectedRev = expectedRev
        self.missionID = missionID
        self.title = title
        self.workspaceKey = workspaceKey
        self.templateRef = templateRef
        self.text = text
        self.gateID = gateID
        self.subject = subject
        self.decision = decision
        self.replyText = replyText
        self.selectedOption = selectedOption
        self.slot = slot
        self.objectiveRef = objectiveRef
        self.expectedEpoch = expectedEpoch
        self.displayName = displayName
        self.description = description
        self.colorToken = colorToken
        self.providerKind = providerKind
        self.sortOrder = sortOrder
        self.enabled = enabled
        self.permissionTier = permissionTier
        self.nativeRef = nativeRef
        self.model = model
        self.reasoningEffort = reasoningEffort
        self.attachmentIDs = attachmentIDs
        self.workspacePrimaryPath = workspacePrimaryPath
        self.workspaceExtraPaths = workspaceExtraPaths
        self.workspaceProviderHints = workspaceProviderHints
        self.workspaceDefaultPermission = workspaceDefaultPermission
        self.defaultModel = defaultModel
        self.defaultReasoningEffort = defaultReasoningEffort
        self.defaultPermission = defaultPermission
        self.defaultSessionMode = defaultSessionMode
    }

    enum CodingKeys: String, CodingKey {
        case v, msgID = "msg_id", action
        case expectedRev = "expected_rev"
        case missionID = "mission_id"
        case title
        case workspaceKey = "workspace_key"
        case templateRef = "template_ref"
        case text
        case gateID = "gate_id"
        case subject, decision
        case replyText = "reply_text"
        case selectedOption = "selected_option"
        case slot
        case objectiveRef = "objective_ref"
        case expectedEpoch = "expected_epoch"
        case displayName = "display_name"
        case description
        case colorToken = "color_token"
        case providerKind = "provider_kind"
        case sortOrder = "sort_order"
        case enabled
        case permissionTier = "permission_tier"
        case nativeRef = "native_ref"
        case model
        case reasoningEffort = "reasoning_effort"
        case attachmentIDs = "attachment_ids"
        case workspacePrimaryPath = "workspace_primary_path"
        case workspaceExtraPaths = "workspace_extra_paths"
        case workspaceProviderHints = "workspace_provider_hints"
        case workspaceDefaultPermission = "workspace_default_permission"
        case defaultModel = "default_model"
        case defaultReasoningEffort = "default_reasoning_effort"
        case defaultPermission = "default_permission"
        case defaultSessionMode = "default_session_mode"
    }
}

public enum CommandAction {
    public static let createMission = "create_mission"
    public static let renameMission = "rename_mission"
    public static let post = "post"
    public static let dispatch = "dispatch"
    public static let decide = "decide"
    public static let rearm = "rearm"
    public static let archiveMission = "archive_mission"
    public static let deleteMission = "delete_mission"
    public static let upsertRole = "upsert_role"
    public static let deleteRole = "delete_role"
    public static let upsertWorkspace = "upsert_workspace"
    public static let deleteWorkspace = "delete_workspace"
    public static let bindSession = "bind_session"
    public static let unbindSession = "unbind_session"
}

/// Receipt result and `mission.deleted` event projection for a permanently
/// deleted mission. It deliberately carries identity only.
public struct MissionDeletedResult: Codable, Equatable, Sendable {
    public let missionID: String
    public let rev: Int64
    public let deleted: Bool

    enum CodingKeys: String, CodingKey {
        case missionID = "mission_id"
        case rev, deleted
    }
}

/// Receipt result and `session.detached` event projection for a control-plane
/// session detach. `rev` is the new mission revision after the detach.
public struct SessionDetachedResult: Codable, Equatable, Sendable {
    public let missionID: String
    public let slot: String
    public let detached: Bool
    public let rev: Int64

    public init(missionID: String, slot: String, detached: Bool, rev: Int64) {
        self.missionID = missionID
        self.slot = slot
        self.detached = detached
        self.rev = rev
    }

    enum CodingKeys: String, CodingKey {
        case missionID = "mission_id"
        case slot, detached, rev
    }
}

public struct CommandResponse: Codable, Equatable, Sendable {
    public let v: String?
    public let msgID: String?
    public let status: String
    public let result: JSONValue?
    public let error: PigeonError?
    public let eventSeq: Int64?
    public let replay: Bool?

    enum CodingKeys: String, CodingKey {
        case v
        case msgID = "msg_id"
        case status, result, error
        case eventSeq = "event_seq"
        case replay
    }
}

public struct StopResponse: Codable, Equatable, Sendable {
    public let v: String
    public let status: String
    public let streamID: String
    public let epoch: Int64
    public let stopped: Bool
    public let rev: Int64
    public let eventSeq: Int64?

    enum CodingKeys: String, CodingKey {
        case v, status
        case streamID = "stream_id"
        case epoch, stopped, rev
        case eventSeq = "event_seq"
    }
}

public struct QuotaWindow: Codable, Equatable, Sendable {
    public let name: String
    public let id: String?
    public let group: String?
    public let remainingPercent: Double
    public let resetsAt: String?

    enum CodingKeys: String, CodingKey {
        case name, id, group
        case remainingPercent = "remaining_percent"
        case resetsAt = "resets_at"
    }
}

public struct QuotaSnapshot: Codable, Equatable, Sendable {
    public let slot: String
    public let provider: String
    public let status: String
    public let windows: [QuotaWindow]
    public let balance: Double?
    public let currency: String?
    public let sampledAt: String?
    public let expiresAt: String?
    public let source: String
    public let note: String?

    enum CodingKeys: String, CodingKey {
        case slot, provider, status, windows, balance, currency
        case sampledAt = "sampled_at"
        case expiresAt = "expires_at"
        case source, note
    }
}

public struct QuotaList: Codable, Equatable, Sendable {
    public let v: String
    public let generatedAt: String
    public let quotas: [QuotaSnapshot]

    enum CodingKeys: String, CodingKey {
        case v
        case generatedAt = "generated_at"
        case quotas
    }
}

// MARK: - Read-only local telemetry (internal/protocol/telemetry.go)

public enum TelemetryHealthTier: String, Codable, Equatable, Sendable {
    case healthy
    case attention
    case recommended
    case unknown

    public init(wire: String) {
        self = TelemetryHealthTier(rawValue: wire) ?? .unknown
    }
}

/// Read-only per-slot context health, explicit compaction count and token
/// usage. These values are hints only: the client never switches a session
/// automatically and never invents a context window percentage.
public struct SessionTelemetry: Codable, Equatable, Sendable {
    public let slot: String
    public let sessionID: String?
    public let provider: String
    public let status: String
    public let nativeRef: String?
    public let inputTokens: Int64
    public let outputTokens: Int64
    public let cacheReadTokens: Int64
    public let totalTokens: Int64
    public let contextUsedTokens: Int64
    public let contextWindow: Int64
    public let contextUsedPercent: Double?
    public let compactionCount: Int
    public let lastCompactedAt: String?
    public let healthTier: String
    public let healthReason: String?
    public let activeSessionsScanned: Int
    public let sampledAt: String?
    public let expiresAt: String?
    public let source: String
    public let note: String?

    public init(
        slot: String, provider: String, status: String, nativeRef: String? = nil,
        inputTokens: Int64 = 0, outputTokens: Int64 = 0, cacheReadTokens: Int64 = 0,
        totalTokens: Int64 = 0, contextUsedTokens: Int64 = 0, contextWindow: Int64 = 0,
        contextUsedPercent: Double? = nil, compactionCount: Int = 0,
        lastCompactedAt: String? = nil, healthTier: String = TelemetryHealthTier.unknown.rawValue,
        healthReason: String? = nil, activeSessionsScanned: Int = 0,
        sampledAt: String? = nil, expiresAt: String? = nil, source: String = "",
        note: String? = nil, sessionID: String? = nil
    ) {
        self.slot = slot
        self.sessionID = sessionID
        self.provider = provider
        self.status = status
        self.nativeRef = nativeRef
        self.inputTokens = inputTokens
        self.outputTokens = outputTokens
        self.cacheReadTokens = cacheReadTokens
        self.totalTokens = totalTokens
        self.contextUsedTokens = contextUsedTokens
        self.contextWindow = contextWindow
        self.contextUsedPercent = contextUsedPercent
        self.compactionCount = compactionCount
        self.lastCompactedAt = lastCompactedAt
        self.healthTier = healthTier
        self.healthReason = healthReason
        self.activeSessionsScanned = activeSessionsScanned
        self.sampledAt = sampledAt
        self.expiresAt = expiresAt
        self.source = source
        self.note = note
    }

    enum CodingKeys: String, CodingKey {
        case slot, provider, status
        case sessionID = "session_id"
        case nativeRef = "native_ref"
        case inputTokens = "input_tokens"
        case outputTokens = "output_tokens"
        case cacheReadTokens = "cache_read_tokens"
        case totalTokens = "total_tokens"
        case contextUsedTokens = "context_used_tokens"
        case contextWindow = "context_window"
        case contextUsedPercent = "context_used_percent"
        case compactionCount = "compaction_count"
        case lastCompactedAt = "last_compacted_at"
        case healthTier = "health_tier"
        case healthReason = "health_reason"
        case activeSessionsScanned = "active_sessions_scanned"
        case sampledAt = "sampled_at"
        case expiresAt = "expires_at"
        case source, note
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        slot = try c.decodeIfPresent(String.self, forKey: .slot) ?? ""
        sessionID = try c.decodeIfPresent(String.self, forKey: .sessionID)
        provider = try c.decodeIfPresent(String.self, forKey: .provider) ?? ""
        status = try c.decodeIfPresent(String.self, forKey: .status) ?? "unavailable"
        nativeRef = try c.decodeIfPresent(String.self, forKey: .nativeRef)
        inputTokens = try c.decodeIfPresent(Int64.self, forKey: .inputTokens) ?? 0
        outputTokens = try c.decodeIfPresent(Int64.self, forKey: .outputTokens) ?? 0
        cacheReadTokens = try c.decodeIfPresent(Int64.self, forKey: .cacheReadTokens) ?? 0
        totalTokens = try c.decodeIfPresent(Int64.self, forKey: .totalTokens) ?? 0
        contextUsedTokens = try c.decodeIfPresent(Int64.self, forKey: .contextUsedTokens) ?? 0
        contextWindow = try c.decodeIfPresent(Int64.self, forKey: .contextWindow) ?? 0
        contextUsedPercent = try c.decodeIfPresent(Double.self, forKey: .contextUsedPercent)
        compactionCount = try c.decodeIfPresent(Int.self, forKey: .compactionCount) ?? 0
        lastCompactedAt = try c.decodeIfPresent(String.self, forKey: .lastCompactedAt)
        healthTier = try c.decodeIfPresent(String.self, forKey: .healthTier)
            ?? TelemetryHealthTier.unknown.rawValue
        healthReason = try c.decodeIfPresent(String.self, forKey: .healthReason)
        activeSessionsScanned = try c.decodeIfPresent(Int.self, forKey: .activeSessionsScanned) ?? 0
        sampledAt = try c.decodeIfPresent(String.self, forKey: .sampledAt)
        expiresAt = try c.decodeIfPresent(String.self, forKey: .expiresAt)
        source = try c.decodeIfPresent(String.self, forKey: .source) ?? ""
        note = try c.decodeIfPresent(String.self, forKey: .note)
    }

    /// True only for a fresh or cached-but-valid sample.
    public var isUsable: Bool { status == "ok" || status == "stale" }
    public var isUnconfigured: Bool { status == "unconfigured" }
    public var health: TelemetryHealthTier { TelemetryHealthTier(wire: healthTier) }

    /// Clamped progress fraction for a context window that was actually
    /// observed. Nil when the window or percentage is unknown.
    public var contextFraction: Double? {
        guard contextWindow > 0, let contextUsedPercent else { return nil }
        return min(max(contextUsedPercent / 100, 0), 1)
    }
}

public struct TelemetryList: Codable, Equatable, Sendable {
    public let v: String
    public let generatedAt: String
    public let telemetry: [SessionTelemetry]
    public let scope: String?
    public let workspaceKey: String?
    public let fallbackReason: String?

    public init(
        v: String, generatedAt: String, telemetry: [SessionTelemetry],
        scope: String? = nil, workspaceKey: String? = nil, fallbackReason: String? = nil
    ) {
        self.v = v
        self.generatedAt = generatedAt
        self.telemetry = telemetry
        self.scope = scope
        self.workspaceKey = workspaceKey
        self.fallbackReason = fallbackReason
    }

    public static let empty = TelemetryList(v: "0.1", generatedAt: "", telemetry: [])

    enum CodingKeys: String, CodingKey {
        case v
        case generatedAt = "generated_at"
        case telemetry
        case scope
        case workspaceKey = "workspace_key"
        case fallbackReason = "fallback_reason"
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        v = try c.decodeIfPresent(String.self, forKey: .v) ?? "0.1"
        generatedAt = try c.decodeIfPresent(String.self, forKey: .generatedAt) ?? ""
        telemetry = try c.decodeIfPresent([SessionTelemetry].self, forKey: .telemetry) ?? []
        scope = try c.decodeIfPresent(String.self, forKey: .scope)
        workspaceKey = try c.decodeIfPresent(String.self, forKey: .workspaceKey)
        fallbackReason = try c.decodeIfPresent(String.self, forKey: .fallbackReason)
    }
}

/// Read-only per-mission envelope served by `GET /v0/missions/{id}/telemetry`.
/// Every item maps to one currently active session of this exact mission; no
/// global or cross-mission data is ever merged into this list.
public struct MissionTelemetryList: Codable, Equatable, Sendable {
    public let v: String
    public let missionID: String
    public let generatedAt: String
    public let telemetry: [SessionTelemetry]

    public init(v: String, missionID: String, generatedAt: String, telemetry: [SessionTelemetry]) {
        self.v = v
        self.missionID = missionID
        self.generatedAt = generatedAt
        self.telemetry = telemetry
    }

    public static func empty(missionID: String = "") -> MissionTelemetryList {
        MissionTelemetryList(v: "0.1", missionID: missionID, generatedAt: "", telemetry: [])
    }

    enum CodingKeys: String, CodingKey {
        case v
        case missionID = "mission_id"
        case generatedAt = "generated_at"
        case telemetry
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        v = try c.decodeIfPresent(String.self, forKey: .v) ?? "0.1"
        missionID = try c.decodeIfPresent(String.self, forKey: .missionID) ?? ""
        generatedAt = try c.decodeIfPresent(String.self, forKey: .generatedAt) ?? ""
        telemetry = try c.decodeIfPresent([SessionTelemetry].self, forKey: .telemetry) ?? []
    }
}

// MARK: - Errors and frozen common card

public struct PigeonError: Codable, Equatable, Sendable, Error, LocalizedError {
    public let code: String
    public let message: String
    public let retryable: Bool

    public var errorDescription: String? { "\(code): \(message)" }
}

public struct CardField: Codable, Equatable, Sendable {
    public let label: String
    public let value: String
}

public struct CardAction: Codable, Equatable, Sendable {
    public let kind: String
    public let label: String
}

public struct PigeonCard: Codable, Equatable, Sendable {
    public let kind: String
    public let title: String
    public let fields: [CardField]
    public let artifactRefs: [String]
    public let actions: [CardAction]
    public let entityRef: String
    public let rev: Int64

    enum CodingKeys: String, CodingKey {
        case kind, title, fields
        case artifactRefs = "artifact_refs"
        case actions
        case entityRef = "entity_ref"
        case rev
    }
}


public struct ControlView: Codable, Equatable, Sendable {
    public let streamID: String
    public let epoch: Int64
    public let stopped: Bool
    public let rev: Int64
    public let eventSeq: Int64?

    enum CodingKeys: String, CodingKey {
        case streamID = "stream_id"
        case epoch, stopped, rev
        case eventSeq = "event_seq"
    }
}

public struct PostMessageResult: Codable, Equatable, Sendable {
    public let message: MessageView
    public let rev: Int64
    public let eventSeq: Int64

    enum CodingKeys: String, CodingKey {
        case message, rev
        case eventSeq = "event_seq"
    }
}

public extension GateSnapshot {
    /// GateView projections omit mission_id; attach the mission known from the
    /// event/message envelope.
    func withMissionID(_ missionID: String) -> GateSnapshot {
        guard self.missionID.isEmpty, !missionID.isEmpty else { return self }
        var copy = self
        copy.missionID = missionID
        return copy
    }
}
