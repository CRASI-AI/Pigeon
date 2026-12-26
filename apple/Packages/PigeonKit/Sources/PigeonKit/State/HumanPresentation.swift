import Foundation

/// Stable, presentation-only tones for role avatars. New roles can
/// deterministically receive one of these without changing the enum.
public enum RoleTone: String, CaseIterable, Sendable {
    case indigo
    case purple
    case orange
    case teal
    case blue
    case pink
    case green
}

/// Pure helpers that turn wire-level Pigeon values into human-facing text.
/// Nothing here reads or changes protocol state.
public enum HumanPresentation {
    private struct BuiltInRole {
        let name: String
        let tone: RoleTone
    }

    private static let builtInRoles: [String: BuiltInRole] = [
        "orchestrator": BuiltInRole(name: "大脑", tone: .indigo),
        "reviewer": BuiltInRole(name: "评审", tone: .purple),
        "executor": BuiltInRole(name: "执行官", tone: .orange),
        "mapper": BuiltInRole(name: "测绘", tone: .teal),
    ]

    private static func trimmed(_ value: String) -> String {
        value.trimmingCharacters(in: .whitespacesAndNewlines)
    }

    // MARK: - Time

    /// Today is `HH:mm`, yesterday is `昨天 HH:mm`, and anything older is
    /// `MM/dd HH:mm`. Unparseable input is returned unchanged for diagnosis.
    public static func shortTimestamp(_ rfc3339: String, now: Date = Date()) -> String {
        guard let date = QuotaPresentation.parseRFC3339(rfc3339) else { return rfc3339 }
        let calendar = Calendar.current
        let clockComponents = calendar.dateComponents([.hour, .minute], from: date)
        let clock = String(format: "%02d:%02d", clockComponents.hour ?? 0, clockComponents.minute ?? 0)

        if calendar.isDate(date, inSameDayAs: now) {
            return clock
        }
        if let yesterday = calendar.date(byAdding: .day, value: -1, to: now),
           calendar.isDate(date, inSameDayAs: yesterday) {
            return "昨天 \(clock)"
        }

        let dayComponents = calendar.dateComponents([.month, .day], from: date)
        let day = String(format: "%02d/%02d", dayComponents.month ?? 0, dayComponents.day ?? 0)
        return "\(day) \(clock)"
    }

    // MARK: - Roles and authors

    /// Built-in seats get friendly Chinese names. Any custom slot is kept
    /// verbatim (trimmed) so a dynamic role table needs no enum update.
    public static func roleDisplayName(slot: String) -> String {
        let value = trimmed(slot)
        if let builtIn = builtInRoles[value.lowercased()] {
            return builtIn.name
        }
        return value.isEmpty ? "未知角色" : value
    }

    /// Prefer the durable role table's display name, then fall back to the
    /// built-in friendly name and finally the raw custom slot.
    public static func roleDisplayName(slot: String, roles: [RoleProfile]) -> String {
        if let role = dynamicRole(slot: slot, roles: roles) {
            let name = trimmed(role.displayName)
            if !name.isEmpty { return name }
        }
        return roleDisplayName(slot: slot)
    }

    public static func roleBadgeLetter(slot: String) -> String {
        guard let first = roleDisplayName(slot: slot).first else { return "?" }
        return String(first).uppercased()
    }

    public static func roleBadgeLetter(slot: String, roles: [RoleProfile]) -> String {
        guard let first = roleDisplayName(slot: slot, roles: roles).first else { return "?" }
        return String(first).uppercased()
    }

    /// Built-in roles keep a stable, distinct tone. Custom roles get a
    /// deterministic tone from their name, so the palette is never limited to
    /// the four seeded roles.
    public static func roleTone(slot: String) -> RoleTone {
        let value = trimmed(slot)
        if let builtIn = builtInRoles[value.lowercased()] {
            return builtIn.tone
        }
        guard !value.isEmpty else { return .blue }

        var hash: UInt64 = 1_469_598_103_934_665_603
        for scalar in value.lowercased().unicodeScalars {
            hash ^= UInt64(scalar.value)
            hash = hash &* 1_099_511_628_211
        }
        let tones = RoleTone.allCases
        return tones[Int(hash % UInt64(tones.count))]
    }

    /// A dynamic role's chosen color token wins over every built-in tone.
    /// Unknown tokens fall back to the stable built-in/hash behavior.
    public static func roleTone(slot: String, roles: [RoleProfile]) -> RoleTone {
        if let role = dynamicRole(slot: slot, roles: roles),
           let tone = RoleTone(rawValue: trimmed(role.colorToken).lowercased()) {
            return tone
        }
        return roleTone(slot: slot)
    }

    private static func dynamicRole(slot: String, roles: [RoleProfile]) -> RoleProfile? {
        let value = trimmed(slot)
        guard !value.isEmpty else { return nil }
        return roles.first { role in trimmed(role.slot) == value }
    }

    /// A human chat is always "我". Other messages prefer the slot resolved
    /// by `sessionID`; an unmatched author ID is still shown as-is, never "".
    public static func authorDisplay(
        for message: MessageView,
        sessions: [SessionSnapshot]
    ) -> (name: String, slot: String?, isHuman: Bool) {
        authorDisplay(for: message, sessions: sessions, roles: [])
    }

    /// The roles-aware variant keeps the dynamic role table in the same
    /// display-name lookup used by chat bubbles and the seat pills.
    public static func authorDisplay(
        for message: MessageView,
        sessions: [SessionSnapshot],
        roles: [RoleProfile]
    ) -> (name: String, slot: String?, isHuman: Bool) {
        if message.kind == PigeonMessageKind.chatHuman {
            return (name: "我", slot: nil, isHuman: true)
        }

        if let sessionID = message.sessionID,
           let session = sessions.first(where: { session in session.id == sessionID }) {
            let slot = trimmed(session.slot)
            if !slot.isEmpty {
                return (name: roleDisplayName(slot: slot, roles: roles), slot: slot, isHuman: false)
            }
        }

        let author = trimmed(message.authorID)
        return (name: author.isEmpty ? "未知角色" : author, slot: nil, isHuman: false)
    }

    // MARK: - Quota presentation

    public static func windowDisplayName(name: String, group: String?) -> String {
        let rawName = trimmed(name)
        let friendlyName: String
        switch rawName.lowercased() {
        case "weekly":
            friendlyName = "周额度"
        case "5h":
            friendlyName = "5 小时窗口"
        default:
            friendlyName = rawName.isEmpty ? "额度窗口" : rawName
        }

        guard let group = group.map(trimmed), !group.isEmpty else {
            return friendlyName
        }
        return "\(group) · \(friendlyName)"
    }

    /// Translate common English quota diagnostics, while preserving any
    /// unrecognised note so connection problems remain debuggable.
    public static func friendlyQuotaNote(_ note: String?) -> String? {
        guard let note else { return nil }
        let value = trimmed(note)
        guard !value.isEmpty else { return nil }
        let lower = value.lowercased()

        if lower.contains("warming up") || lower.contains("warming-up") {
            return "正在首次同步额度…"
        }
        if lower.contains("timed out") || lower.contains("timeout") {
            return "本次拉取超时，稍后自动重试"
        }
        if lower.contains("not integrated") {
            return "该引擎额度暂未接入"
        }
        if lower.contains("expired") {
            return "缓存已过期，后台正在刷新"
        }
        if lower.contains("not configured") {
            return "尚未配置额度来源"
        }
        if lower.contains("no quota windows") || lower.contains("no windows") {
            return "暂未读取到额度窗口"
        }
        if lower.contains("not valid json") || lower.contains("invalid json") {
            return "额度数据格式异常，稍后自动重试"
        }
        if lower.contains("unsuccessful status") {
            return "额度服务返回异常，稍后自动重试"
        }
        if lower.contains("unavailable") {
            return "额度来源暂不可用，稍后自动重试"
        }
        if lower.contains("failed") {
            return "本次拉取失败，稍后自动重试"
        }
        return value
    }

    public static func quotaProviderDisplayName(_ provider: String) -> String {
        let value = trimmed(provider)
        switch value.lowercased() {
        case "agy", "antigravity":
            return "Antigravity"
        case "codex":
            return "Codex"
        case "dsf", "deepseek", "deepseek-flash":
            return "DSF"
        case "m4", "minimax", "minimax-code":
            return "MiniMax"
        default:
            return value.isEmpty ? "未知引擎" : value
        }
    }

    // MARK: - Artifact helpers

    public static func mediaTypeDisplayName(_ mediaType: String?) -> String {
        guard let mediaType else { return "文本产物" }
        let value = trimmed(mediaType).lowercased()
        if value.isEmpty || value == "unknown" { return "文本产物" }
        if value.contains("markdown") { return "Markdown 文本" }
        if value.contains("json") { return "JSON 文本" }
        if value.contains("diff") || value.contains("patch") { return "代码差异" }
        if value == "text/plain" { return "纯文本" }
        if value.hasPrefix("text/") { return "文本产物" }
        if value.hasPrefix("image/") { return "图片产物" }
        if value.contains("pdf") { return "PDF 文件" }
        return "文件产物"
    }

    public static func byteCountText(_ bytes: Int64) -> String {
        let clamped = max(bytes, 0)
        guard clamped >= 1024 else { return "\(clamped) B" }

        let units = ["KB", "MB", "GB", "TB"]
        var value = Double(clamped)
        var unitIndex = -1
        while value >= 1024, unitIndex < units.count - 1 {
            value /= 1024
            unitIndex += 1
        }
        let number = String(
            format: "%.1f", locale: Locale(identifier: "en_US_POSIX"), value
        )
        return "\(number) \(units[max(unitIndex, 0)])"
    }
}
