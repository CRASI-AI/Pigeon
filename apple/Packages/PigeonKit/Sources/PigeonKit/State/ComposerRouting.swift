import Foundation

/// Where one group-chat composer submission goes. `noteOnly` posts a human
/// message into the group without waking any AI; `role` dispatches to exactly
/// one enabled seat through the server's dispatch command.
enum ComposerTarget: Equatable, Hashable, Sendable {
    case noteOnly
    case role(slot: String)
}

/// How a role-targeted dispatch picks its native session. The default resumes
/// the session already bound to that seat for this mission; `.newSession`
/// deliberately starts a clean session and passes no native reference.
enum ComposerSessionPreference: Equatable, Hashable, Sendable {
    case resumeBound
    case newSession
}

struct ComposerSubmission: Equatable, Sendable {
    let target: ComposerTarget
    let text: String
}

enum ComposerRoutingError: Error, Equatable, Sendable, LocalizedError {
    case emptyText
    case engineNotReady

    var message: String {
        switch self {
        case .emptyText:
            return "请补充要发送的内容"
        case .engineNotReady:
            return ComposerRouting.engineNotReadyMentionMessage
        }
    }

    var errorDescription: String? { message }
}

/// Pure composer routing rules shared by the chat UI and its unit tests. It
/// never touches the network, store, or engine processes.
enum ComposerRouting {
    static let engineNotReadyMentionMessage =
        "该角色引擎暂未接入执行器"

    static let engineNotReadyCapsuleHint =
        "该角色引擎暂未接入执行器"

    /// Codex, Antigravity, DSF/DSH and MiniMax/MCode all have downlink
    /// executors. Unknown or missing engines stay disabled.
    static func isExecutionEngineReady(_ providerKind: String?) -> Bool {
        let value = (providerKind ?? "")
            .trimmingCharacters(in: .whitespacesAndNewlines)
            .lowercased()
        switch value {
        case "codex", "agy", "antigravity", "dsh", "dsf", "mcode", "m4":
            return true
        default:
            return false
        }
    }

    /// Resolve an explicit leading @mention before falling back to the target
    /// selected in the capsule bar. A recognized but not-yet-ready role is an
    /// error, never a silently downgraded group note.
    static func resolveSubmission(
        rawText: String,
        selectedTarget: ComposerTarget,
        roles: [RoleProfile]
    ) throws -> ComposerSubmission {
        let trimmed = rawText.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { throw ComposerRoutingError.emptyText }

        if trimmed.hasPrefix("@") {
            for candidate in mentionCandidates(from: roles) {
                let prefix = "@" + candidate.token
                guard trimmed.hasPrefix(prefix) else { continue }
                let remainder = trimmed.dropFirst(prefix.count)
                guard remainder.isEmpty || isMentionBoundary(remainder.first!) else { continue }

                guard isExecutionEngineReady(candidate.role.providerKind) else {
                    throw ComposerRoutingError.engineNotReady
                }

                var body = String(remainder)
                if body.hasPrefix(":") || body.hasPrefix("：") {
                    body.removeFirst()
                }
                body = body.trimmingCharacters(in: .whitespacesAndNewlines)
                guard !body.isEmpty else { throw ComposerRoutingError.emptyText }
                return ComposerSubmission(
                    target: .role(slot: candidate.role.slot),
                    text: body
                )
            }
        }

        return ComposerSubmission(target: selectedTarget, text: trimmed)
    }

    /// Default the composer to the first ready seat (by sort order) that has
    /// an active session with a native_ref in a workspace-bound mission.
    /// Everything else stays on the safe group-note target.
    static func defaultTarget(
        for missionID: String,
        sessions: [SessionSnapshot],
        roles: [RoleProfile],
        workspaceBinding: WorkspaceBinding?
    ) -> ComposerTarget {
        guard workspaceBinding != nil else { return .noteOnly }
        let orderedRoles = roles.enumerated().filter { entry in
            entry.element.enabled
        }.sorted { lhs, rhs in
            if lhs.element.sortOrder != rhs.element.sortOrder {
                return lhs.element.sortOrder < rhs.element.sortOrder
            }
            if lhs.element.slot != rhs.element.slot {
                return lhs.element.slot < rhs.element.slot
            }
            return lhs.offset < rhs.offset
        }
        for entry in orderedRoles {
            let role = entry.element
            guard isExecutionEngineReady(role.providerKind) else { continue }
            let hasBoundSession = sessions.contains { session in
                guard session.missionID == missionID, session.active,
                      session.slot == role.slot else { return false }
                let reference = session.nativeRef?
                    .trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
                return !reference.isEmpty
            }
            if hasBoundSession {
                return .role(slot: role.slot)
            }
        }
        return .noteOnly
    }

    /// Compact display form used by the session-mode capsule. The full native
    /// reference is still what gets sent to the server.
    static func shortSessionReference(_ raw: String?) -> String {
        let value = (raw ?? "")
            .trimmingCharacters(in: .whitespacesAndNewlines)
        guard !value.isEmpty else { return "" }
        let withoutPrefix = value.hasPrefix("session-")
            ? String(value.dropFirst("session-".count)) : value
        return String(withoutPrefix.prefix(12))
    }

    private struct MentionCandidate {
        let token: String
        let role: RoleProfile
        let order: Int
    }

    private static func mentionCandidates(from roles: [RoleProfile]) -> [MentionCandidate] {
        var candidates: [MentionCandidate] = []
        for (order, role) in roles.enumerated() where role.enabled {
            let displayedName = HumanPresentation.roleDisplayName(
                slot: role.slot, roles: roles
            )
            let tokens = [displayedName, role.displayName, role.slot].map { token in
                token.trimmingCharacters(in: .whitespacesAndNewlines)
            }
            for token in tokens where !token.isEmpty {
                candidates.append(MentionCandidate(token: token, role: role, order: order))
            }
        }
        return candidates.sorted { lhs, rhs in
            if lhs.token.count != rhs.token.count {
                return lhs.token.count > rhs.token.count
            }
            if lhs.role.sortOrder != rhs.role.sortOrder {
                return lhs.role.sortOrder < rhs.role.sortOrder
            }
            if lhs.order != rhs.order { return lhs.order < rhs.order }
            return lhs.role.slot < rhs.role.slot
        }
    }

    private static func isMentionBoundary(_ character: Character) -> Bool {
        character.isWhitespace || character == ":" || character == "："
    }
}

// File-level entry points keep the routing API usable without naming the
// namespace, and mirror the pure functions that the tests exercise directly.
func isExecutionEngineReady(_ providerKind: String?) -> Bool {
    ComposerRouting.isExecutionEngineReady(providerKind)
}

func resolveSubmission(
    rawText: String,
    selectedTarget: ComposerTarget,
    roles: [RoleProfile]
) throws -> ComposerSubmission {
    try ComposerRouting.resolveSubmission(
        rawText: rawText,
        selectedTarget: selectedTarget,
        roles: roles
    )
}

func defaultTarget(
    for missionID: String,
    sessions: [SessionSnapshot],
    roles: [RoleProfile],
    workspaceBinding: WorkspaceBinding?
) -> ComposerTarget {
    ComposerRouting.defaultTarget(
        for: missionID,
        sessions: sessions,
        roles: roles,
        workspaceBinding: workspaceBinding
    )
}
