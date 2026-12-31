import Foundation

public enum PigeonMessageKind {
    public static let chatHuman = "chat.human"
    public static let gateCard = "gate.card"
    public static let reportArtifact = "report.artifact"
    public static let reportProgress = "report.progress"
    public static let reportReady = "report.ready"
    public static let reportDone = "report.done"
    public static let reportUnknown = "report.unknown"
    public static let commandDispatch = "command.dispatch"
}

/// One valid `pigeon-dispatch` proposal parsed from an AI reply body. Unknown
/// JSON keys are ignored and malformed blocks make initialization fail so the
/// caller can fall back to a readable code block.
public struct PigeonDispatchProposal: Equatable, Sendable {
    public let targetSlot: String
    public let sessionMode: String
    public let permissionTier: String
    public let title: String
    public let prompt: String
    public let nativeSessionID: String

    public init?(
        json: String,
        targetSlot: String,
        sessionMode: String = "resume",
        permissionTier: String = "readonly",
        title: String = "",
        prompt: String,
        nativeSessionID: String = ""
    ) {
        let slot = targetSlot.trimmingCharacters(in: .whitespacesAndNewlines)
        let instruction = prompt.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !slot.isEmpty, !instruction.isEmpty else { return nil }
        self.targetSlot = slot
        let mode = sessionMode.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        self.sessionMode = mode.isEmpty ? "resume" : mode
        let permission = permissionTier.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        self.permissionTier = permission.isEmpty ? "readonly" : permission
        self.title = title.trimmingCharacters(in: .whitespacesAndNewlines)
        self.prompt = instruction
        self.nativeSessionID = nativeSessionID.trimmingCharacters(in: .whitespacesAndNewlines)
        _ = json
    }

    public init?(json: String) {
        guard let data = json.data(using: .utf8),
              let raw = try? JSONDecoder().decode(RawProposal.self, from: data) else {
            return nil
        }
        guard let proposal = PigeonDispatchProposal(
            json: json,
            targetSlot: raw.targetSlot ?? "",
            sessionMode: raw.sessionMode ?? "",
            permissionTier: raw.permissionTier ?? "",
            title: raw.title ?? "",
            prompt: raw.prompt ?? "",
            nativeSessionID: (raw.nativeSessionID?.isEmpty == false)
                ? (raw.nativeSessionID ?? "")
                : (raw.nativeRef ?? "")
        ) else {
            return nil
        }
        self = proposal
    }

    public var permissionDisplayName: String {
        switch permissionTier {
        case "readonly":
            return "只读"
        case "workspace":
            return "读写"
        case "elevated_once":
            return "单次提权"
        default:
            return permissionTier
        }
    }

    public var sessionModeDisplayName: String {
        switch sessionMode {
        case "new":
            return "新开会话"
        case "resume":
            return "续接会话"
        default:
            return sessionMode
        }
    }

    /// Collapsed prompt preview for the compact proposal card.
    public var summary: String {
        let normalized = prompt
            .split(whereSeparator: { character in character.isWhitespace })
            .joined(separator: " ")
        return normalized.count > 96 ? String(normalized.prefix(96)) + "…" : normalized
    }

    private struct RawProposal: Decodable {
        let targetSlot: String?
        let sessionMode: String?
        let permissionTier: String?
        let title: String?
        let prompt: String?
        let nativeSessionID: String?
        let nativeRef: String?

        enum CodingKeys: String, CodingKey {
            case targetSlot = "target_slot"
            case sessionMode = "session_mode"
            case permissionTier = "permission_tier"
            case title
            case prompt
            case nativeSessionID = "native_session_id"
            case nativeRef = "native_ref"
        }
    }
}

public struct PigeonRenderedMessageBody: Equatable, Sendable {
    public let text: String
    public let isExternalSync: Bool

    public init(text: String, isExternalSync: Bool) {
        self.text = text
        self.isExternalSync = isExternalSync
    }
}

public enum GateKind: String, Codable, CaseIterable, Sendable {
    case question
    case plan
    case scopeChange = "scope_change"
    case risk

    public var displayName: String {
        switch self {
        case .question: return "提问"
        case .plan: return "方案"
        case .scopeChange: return "范围变更"
        case .risk: return "风险"
        }
    }
}

public enum GateDecision: String, Codable, Sendable {
    case approve
    case reject

    public var displayName: String {
        switch self {
        case .approve: return "批准"
        case .reject: return "拒绝"
        }
    }
}

public extension GateSnapshot {
    var isPending: Bool { state == "pending_human" }
    var isResolved: Bool { !isPending }

    var kindDisplayName: String {
        GateKind(rawValue: kind)?.displayName ?? kind
    }

    var stateDisplayName: String {
        switch state {
        case "pending_human": return "待拍板"
        case "approved": return "已批准"
        case "rejected": return "已拒绝"
        case "consumed": return "已消费"
        case "expired": return "已过期"
        case "invalidated": return "已作废"
        default: return state
        }
    }

    /// Final human-readable conclusion for a closed gate. Pending gates show nil.
    var outcomeText: String? {
        guard isResolved else { return nil }
        var parts = [stateDisplayName]
        if let decision, !decision.isEmpty {
            let label = decision == "approve" ? "批准" : (decision == "reject" ? "拒绝" : decision)
            parts.append("结论：\(label)")
        }
        if !selectedOption.isEmpty { parts.append("选项：\(selectedOption)") }
        if !replyText.isEmpty { parts.append("回复：\(replyText)") }
        return parts.joined(separator: " · ")
    }
}

public struct ReportProgressBody: Codable, Equatable, Sendable {
    public let kind: String
    public let phase: String
    public let text: String
}

public struct ReportArtifactBody: Codable, Equatable, Sendable {
    public let kind: String
    public let digest: String?
    public let mediaType: String?
    public let size: Int64?

    enum CodingKeys: String, CodingKey {
        case kind, digest
        case mediaType = "media_type"
        case size
    }
}

public struct ReportReadyBody: Codable, Equatable, Sendable {
    public let kind: String
    public let packDigest: String
    public let scopeRef: String
    public let nextRef: String

    enum CodingKeys: String, CodingKey {
        case kind
        case packDigest = "pack_digest"
        case scopeRef = "scope_ref"
        case nextRef = "next_ref"
    }
}

/// Structured `report.done` body. Wave 7e adds optional `outcome_status`,
/// `origin` and `truncated`; legacy rows and clients omit them and decode as
/// `nil`, so the textual prefix fallbacks below keep working.
public struct ReportDoneBody: Codable, Equatable, Sendable {
    public let kind: String
    public let outcome: String
    public let artifactIDs: [String]
    public let outcomeStatus: String?
    public let origin: String?
    public let truncated: Bool?

    enum CodingKeys: String, CodingKey {
        case kind, outcome
        case artifactIDs = "artifact_ids"
        case outcomeStatus = "outcome_status"
        case origin, truncated
    }

    /// Whether this report presents as an execution failure. A recognized
    /// structured status wins over legacy outcome text (`interrupted` counts
    /// as failure); an absent, empty or unknown status falls back to the
    /// legacy `执行失败` prefix.
    public var isFailure: Bool {
        let status = normalized(outcomeStatus)
        if !status.isEmpty {
            if status == "failed" || status == "interrupted" { return true }
            if status == "done" { return false }
        }
        return outcome.hasPrefix("执行失败")
    }

    /// Whether this report came from external session sync. A non-empty
    /// structured origin always decides; only an absent or blank origin falls
    /// back to the legacy `【外部会话同步】` prefix.
    public var isExternalSync: Bool {
        let normalizedOrigin = normalized(origin)
        if !normalizedOrigin.isEmpty { return normalizedOrigin == "external_sync" }
        return outcome.hasPrefix(MessagePresentation.externalSyncPrefix)
    }

    /// Only the explicit structured flag marks a report truncated. Legacy rows
    /// never infer truncation from their outcome text.
    public var isTruncated: Bool { truncated ?? false }

    private func normalized(_ value: String?) -> String {
        (value ?? "").trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
    }
}

public struct DispatchMessageBody: Codable, Equatable, Sendable {
    public let runID: String
    public let operationID: String
    public let slot: String
    public let objectiveRef: String
    public let model: String?
    public let reasoningEffort: String?
    public let attachmentIDs: [String]?

    public init(
        runID: String, operationID: String, slot: String, objectiveRef: String,
        model: String? = nil, reasoningEffort: String? = nil,
        attachmentIDs: [String]? = nil
    ) {
        self.runID = runID
        self.operationID = operationID
        self.slot = slot
        self.objectiveRef = objectiveRef
        self.model = model
        self.reasoningEffort = reasoningEffort
        self.attachmentIDs = attachmentIDs
    }

    enum CodingKeys: String, CodingKey {
        case runID = "run_id"
        case operationID = "operation_id"
        case slot
        case objectiveRef = "objective_ref"
        case model
        case reasoningEffort = "reasoning_effort"
        case attachmentIDs = "attachment_ids"
    }
}

public typealias CommandDispatchBody = DispatchMessageBody

public extension MessageView {
    var chatText: String? {
        body["text"]?.stringValue
    }

    var gateBody: GateSnapshot? {
        body.decoded(GateSnapshot.self)
    }

    var reportProgressBody: ReportProgressBody? {
        body.decoded(ReportProgressBody.self)
    }

    var reportArtifactBody: ReportArtifactBody? {
        body.decoded(ReportArtifactBody.self)
    }

    var reportReadyBody: ReportReadyBody? {
        body.decoded(ReportReadyBody.self)
    }

    var reportDoneBody: ReportDoneBody? {
        body.decoded(ReportDoneBody.self)
    }

    var dispatchBody: DispatchMessageBody? {
        body.decoded(DispatchMessageBody.self)
    }

    var dispatchAttachmentIDs: [String] {
        dispatchBody?.attachmentIDs ?? []
    }

    var artifactID: String? {
        kind == PigeonMessageKind.reportArtifact ? entityRef : nil
    }
}

/// Presentation helpers shared by the SwiftUI screens and their unit tests.
public enum MessagePresentation {
    public static let externalSyncPrefix = "【外部会话同步】"

    private static let defaultDispatchObjectiveRefs: Set<String> = [
        "objective:dispatch",
        "objective:handoff-dispatch",
    ]

    public static func kindLabel(_ kind: String) -> String {
        switch kind {
        case PigeonMessageKind.chatHuman: return "人类"
        case PigeonMessageKind.gateCard: return "审批卡"
        case PigeonMessageKind.reportArtifact: return "产物"
        case PigeonMessageKind.reportProgress: return "进度"
        case PigeonMessageKind.reportReady: return "就绪"
        case PigeonMessageKind.reportDone: return "完成"
        case PigeonMessageKind.commandDispatch: return "派发"
        default: return kind
        }
    }

    /// Whether a `report.done` outcome already states execution failure. The
    /// structured `outcome_status` wins over the legacy `执行失败` prefix.
    public static func isFailedReportDone(_ message: MessageView) -> Bool {
        guard message.kind == PigeonMessageKind.reportDone,
              let body = message.reportDoneBody else { return false }
        return body.isFailure
    }

    /// Whether a `report.done` was produced by external session sync. The
    /// structured `origin` wins over the legacy `【外部会话同步】` prefix.
    public static func isExternalSyncReportDone(_ message: MessageView) -> Bool {
        guard message.kind == PigeonMessageKind.reportDone,
              let body = message.reportDoneBody else { return false }
        return body.isExternalSync
    }

    /// Whether a `report.done` was explicitly marked truncated by the sender.
    public static func isTruncatedReportDone(_ message: MessageView) -> Bool {
        guard message.kind == PigeonMessageKind.reportDone,
              let body = message.reportDoneBody else { return false }
        return body.isTruncated
    }

    /// Header badge text: failed `report.done` messages read "失败", never "完成".
    public static func statusBadgeLabel(for message: MessageView) -> String {
        if isFailedReportDone(message) { return "失败" }
        return kindLabel(message.kind)
    }

    /// Default dispatch objective refs are machine identifiers with no
    /// user-facing meaning, so summaries omit them. Custom refs are kept.
    public static func dispatchObjectiveLabel(_ objectiveRef: String) -> String? {
        let value = objectiveRef.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !value.isEmpty, !defaultDispatchObjectiveRefs.contains(value) else { return nil }
        return value
    }

    /// Short plain-text fallback for message kinds without a dedicated card.
    /// No HTML, Markdown evaluation, remote resources or links are loaded.
    public static func fallbackText(for message: MessageView) -> String {
        switch message.kind {
        case PigeonMessageKind.chatHuman:
            return message.chatText ?? ""
        case PigeonMessageKind.reportProgress:
            if let body = message.reportProgressBody {
                return "\(body.phase)：\(body.text)"
            }
        case PigeonMessageKind.reportReady:
            if let body = message.reportReadyBody {
                return "产物包就绪 · \(body.packDigest.prefix(12))…"
            }
        case PigeonMessageKind.reportDone:
            if let body = message.reportDoneBody {
                if isFailedReportDone(message) { return body.outcome }
                return "已完成：\(body.outcome)"
            }
        case PigeonMessageKind.commandDispatch:
            if let body = message.dispatchBody {
                var summary = "派发给 \(body.slot)"
                if let objective = dispatchObjectiveLabel(body.objectiveRef) {
                    summary += " · \(objective)"
                }
                return summary
            }
        default:
            break
        }
        if let text = message.chatText, !text.isEmpty { return text }
        return message.kind
    }

    /// Strip the hard prefix on line one of an observed external reply while
    /// preserving the rest of the body verbatim (including every newline).
    public static func splitExternalSyncPrefix(_ text: String) -> (isExternal: Bool, body: String) {
        guard text.hasPrefix(externalSyncPrefix) else { return (false, text) }
        var body = String(text.dropFirst(externalSyncPrefix.count))
        if body.hasPrefix("\r\n") {
            // Swift treats CRLF as one extended grapheme cluster.
            body.removeFirst()
        } else if body.hasPrefix("\n") || body.hasPrefix("\r") {
            body.removeFirst()
        }
        return (true, body)
    }

    /// Original textual body used for copying. Unlike `fallbackText`, this
    /// never adds a synthetic "已完成：" label and keeps the external-sync
    /// prefix verbatim so a copy is the complete stored message text.
    public static func rawBodyText(for message: MessageView) -> String {
        switch message.kind {
        case PigeonMessageKind.chatHuman:
            return message.chatText ?? ""
        case PigeonMessageKind.reportProgress:
            if let body = message.reportProgressBody {
                let phase = body.phase.trimmingCharacters(in: .whitespacesAndNewlines)
                if phase.isEmpty { return body.text }
                if body.text.isEmpty { return phase }
                return "\(phase)：\(body.text)"
            }
        case PigeonMessageKind.reportReady:
            if let body = message.reportReadyBody {
                return "产物包就绪 · \(body.packDigest.prefix(12))…"
            }
        case PigeonMessageKind.reportDone:
            if let body = message.reportDoneBody {
                return body.outcome
            }
        case PigeonMessageKind.commandDispatch:
            if let body = message.dispatchBody {
                var summary = "派发给 \(body.slot)"
                if let objective = dispatchObjectiveLabel(body.objectiveRef) {
                    summary += " · \(objective)"
                }
                return summary
            }
        default:
            break
        }
        if let text = message.chatText, !text.isEmpty { return text }
        return fallbackText(for: message)
    }

    /// Body handed to the Markdown renderer plus whether the header should
    /// show the compact external-sync badge. For `report.done`, structured
    /// fields decide external sync: a sync row strips the legacy prefix when
    /// present and stays flagged when it is absent, while a non-sync row keeps
    /// its raw text even if it looks prefixed. Other kinds keep the legacy
    /// prefix-splitting behavior.
    public static func renderedBody(for message: MessageView) -> PigeonRenderedMessageBody {
        let raw = rawBodyText(for: message)
        if message.kind == PigeonMessageKind.reportDone {
            guard isExternalSyncReportDone(message) else {
                return PigeonRenderedMessageBody(text: raw, isExternalSync: false)
            }
            let split = splitExternalSyncPrefix(raw)
            return PigeonRenderedMessageBody(text: split.body, isExternalSync: true)
        }
        let split = splitExternalSyncPrefix(raw)
        return PigeonRenderedMessageBody(text: split.body, isExternalSync: split.isExternal)
    }

    /// Extract up to three valid fenced `pigeon-dispatch` JSON proposals from
    /// free-form AI text. Unterminated and malformed fences are ignored.
    public static func dispatchProposals(in text: String) -> [PigeonDispatchProposal] {
        let normalized = text
            .replacingOccurrences(of: "\r\n", with: "\n")
            .replacingOccurrences(of: "\r", with: "\n")
        let lines = normalized.components(separatedBy: "\n")
        var proposals: [PigeonDispatchProposal] = []
        var index = 0
        while index < lines.count && proposals.count < 3 {
            guard let fence = parseFenceOpen(lines[index]) else {
                index += 1
                continue
            }
            var end = index + 1
            while end < lines.count
                && !isFenceClose(lines[end], character: fence.character, minimumCount: fence.count) {
                end += 1
            }
            guard end < lines.count else { break }
            if fence.language.lowercased() == "pigeon-dispatch" {
                let body = lines[(index + 1)..<end].joined(separator: "\n")
                if let proposal = PigeonDispatchProposal(json: body) {
                    proposals.append(proposal)
                }
            }
            index = end + 1
        }
        return proposals
    }

    private struct FenceOpen {
        let character: Character
        let count: Int
        let language: String
    }

    private static func parseFenceOpen(_ line: String) -> FenceOpen? {
        let characters = Array(line)
        var index = 0
        while index < characters.count && index < 3 && characters[index] == " " {
            index += 1
        }
        guard index < characters.count,
              characters[index] == "`" || characters[index] == "~" else { return nil }
        let fenceCharacter = characters[index]
        let start = index
        while index < characters.count && characters[index] == fenceCharacter { index += 1 }
        let fenceCount = index - start
        guard fenceCount >= 3 else { return nil }
        let rest = String(characters[index...]).trimmingCharacters(in: .whitespaces)
        if fenceCharacter == "`" && rest.contains("`") { return nil }
        let language = rest.split(whereSeparator: { character in
            character == " " || character == "\t"
        }).first
            .map(String.init) ?? ""
        return FenceOpen(character: fenceCharacter, count: fenceCount, language: language)
    }

    private static func isFenceClose(
        _ line: String,
        character: Character,
        minimumCount: Int
    ) -> Bool {
        let characters = Array(line)
        var index = 0
        while index < characters.count && index < 3 && characters[index] == " " {
            index += 1
        }
        let start = index
        while index < characters.count && characters[index] == character { index += 1 }
        guard index - start >= minimumCount else { return false }
        return String(characters[index...]).trimmingCharacters(in: .whitespaces).isEmpty
    }
}
