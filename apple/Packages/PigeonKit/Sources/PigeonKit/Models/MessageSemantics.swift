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

public struct ReportDoneBody: Codable, Equatable, Sendable {
    public let kind: String
    public let outcome: String
    public let artifactIDs: [String]

    enum CodingKeys: String, CodingKey {
        case kind, outcome
        case artifactIDs = "artifact_ids"
    }
}

public struct DispatchMessageBody: Codable, Equatable, Sendable {
    public let runID: String
    public let operationID: String
    public let slot: String
    public let objectiveRef: String

    enum CodingKeys: String, CodingKey {
        case runID = "run_id"
        case operationID = "operation_id"
        case slot
        case objectiveRef = "objective_ref"
    }
}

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

    var artifactID: String? {
        kind == PigeonMessageKind.reportArtifact ? entityRef : nil
    }
}

/// Presentation helpers shared by the SwiftUI screens and their unit tests.
public enum MessagePresentation {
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

    /// Whether a `report.done` outcome already states execution failure.
    public static func isFailedReportDone(_ message: MessageView) -> Bool {
        guard message.kind == PigeonMessageKind.reportDone,
              let outcome = message.reportDoneBody?.outcome else { return false }
        return outcome.hasPrefix("执行失败")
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
}
