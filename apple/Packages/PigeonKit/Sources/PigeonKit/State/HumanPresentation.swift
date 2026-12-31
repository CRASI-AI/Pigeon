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
        var byID: [String: SessionSnapshot] = [:]
        byID.reserveCapacity(sessions.count)
        for session in sessions where byID[session.id] == nil {
            byID[session.id] = session
        }
        return authorDisplay(for: message, sessionsByID: byID, roles: roles)
    }

    /// Dictionary-indexed variant for chat rows that already built the
    /// mission-scoped session index. Author resolution is a direct O(1) lookup
    /// instead of scanning every session on each row render. When duplicate
    /// ids exist, the indexed value wins; callers build the index so that it
    /// matches the legacy first-match behavior of the array variant.
    public static func authorDisplay(
        for message: MessageView,
        sessionsByID: [String: SessionSnapshot],
        roles: [RoleProfile]
    ) -> (name: String, slot: String?, isHuman: Bool) {
        let author = trimmed(message.authorID)
        if message.kind == PigeonMessageKind.chatHuman ||
            (message.kind == PigeonMessageKind.commandDispatch && author.hasPrefix("device:")) {
            return (name: "我", slot: nil, isHuman: true)
        }

        if let sessionID = message.sessionID,
           let session = sessionsByID[sessionID] {
            let slot = trimmed(session.slot)
            if !slot.isEmpty {
                return (name: roleDisplayName(slot: slot, roles: roles), slot: slot, isHuman: false)
            }
        }

        if let role = roles.first(where: { candidate in trimmed(candidate.slot) == author }) {
            return (name: roleDisplayName(slot: role.slot, roles: roles), slot: role.slot, isHuman: false)
        }
        return (name: author.isEmpty ? "未知角色" : author, slot: nil, isHuman: false)
    }

    // MARK: - Quota presentation

    /// Formats an official API balance with its reported currency. Two decimal
    /// places match the providers' balance strings; unknown currencies keep
    /// their uppercase ISO code so the amount is never mislabelled.
    public static func quotaBalanceText(_ value: Double, currency: String?) -> String {
        let amount = String(
            format: "%.2f",
            locale: Locale(identifier: "en_US_POSIX"),
            abs(value)
        )
        let sign = value < 0 ? "-" : ""
        let code = trimmed(currency ?? "").uppercased()
        switch code {
        case "CNY":
            return "\(sign)¥\(amount)"
        case "USD":
            return "\(sign)$\(amount)"
        case "EUR":
            return "\(sign)€\(amount)"
        case "HKD":
            return "\(sign)HK$\(amount)"
        case "JPY":
            return "\(sign)JP¥\(amount)"
        case "":
            return "\(sign)\(amount)"
        default:
            return "\(code) \(sign)\(amount)"
        }
    }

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
        if lower.contains("login expired") || lower.contains("sign in again") {
            return "MiniMax 登录已过期，请重新登录"
        }
        if lower.contains("expired") {
            return "缓存已过期，后台正在刷新"
        }
        if lower.contains("not configured") {
            return "尚未配置额度来源"
        }
        if lower.contains("no valid balance information") || lower.contains("no balance information") {
            return "暂未读取到官方余额"
        }
        if lower.contains("did not include a status code") || lower.contains("returned error status") {
            return "额度服务返回异常，稍后自动重试"
        }
        if lower.contains("no quota windows") || lower.contains("no windows") {
            return "暂未读取到额度窗口"
        }
        if lower.contains("not valid json") || lower.contains("invalid json") {
            return "额度数据格式异常，稍后自动重试"
        }
        if lower.contains("auth file") || lower.contains("credentials file") {
            return "无法读取额度凭证文件"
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
        if let spec = EngineRegistry.lookup(provider) {
            return spec.displayName
        }
        let value = trimmed(provider)
        return value.isEmpty ? "未知引擎" : value
    }

    // MARK: - Workspace and dispatch presentation

    /// Chinese label for one neutral reasoning-effort token. Unknown tokens
    /// are shown verbatim rather than silently mapped to a different level.
    public static func reasoningEffortDisplayName(_ raw: String) -> String {
        let value = trimmed(raw)
        switch value.lowercased() {
        case "none": return "不思考"
        case "low": return "低推理"
        case "medium": return "中推理"
        case "high": return "高推理"
        case "xhigh": return "超高推理"
        case "max": return "极致推理"
        case "ultra": return "极深推理"
        default: return value.isEmpty ? "默认推理" : value
        }
    }

    public static func reasoningEffortLabel(_ raw: String) -> String {
        reasoningEffortDisplayName(raw)
    }

    public static func workspacePermissionDisplayName(_ raw: String) -> String {
        switch trimmed(raw).lowercased() {
        case "readonly": return "只读调研"
        case "workspace": return "工作区读写"
        case "elevated_once": return "单次提权（需审批）"
        default: return trimmed(raw).isEmpty ? "只读调研" : trimmed(raw)
        }
    }

    public static func workspaceTelemetryScopeLabel(_ scope: String?) -> String {
        trimmed(scope ?? "").lowercased() == "workspace" ? "工作区" : "全局"
    }

    // MARK: - Context health and local usage

    /// Chinese label for a server-issued health tier. Unknown or unrecognised
    /// tiers are shown honestly rather than being folded into a healthy state.
    public static func contextHealthLabel(_ tier: String) -> String {
        switch trimmed(tier).lowercased() {
        case TelemetryHealthTier.healthy.rawValue: return "状态良好"
        case TelemetryHealthTier.attention.rawValue: return "注意衰减"
        case TelemetryHealthTier.recommended.rawValue: return "建议续接"
        default: return "暂未采集"
        }
    }

    /// Soft, explanatory copy. This is only a reminder: nothing here can
    /// switch, restart or otherwise mutate a session.
    public static func contextHealthExplanation(_ tier: String) -> String {
        switch trimmed(tier).lowercased() {
        case TelemetryHealthTier.healthy.rawValue:
            return "上下文健康度良好，可继续当前会话（仅提醒）。"
        case TelemetryHealthTier.attention.rawValue:
            return "已发生压缩或上下文占用偏高，请留意上下文健康度（仅提醒，不会自动切换）。"
        case TelemetryHealthTier.recommended.rawValue:
            return "建议新建续接会话（仅提醒，不会自动切换）。"
        default:
            return "暂未采集到上下文健康度。"
        }
    }

    public static func contextPercentText(_ value: Double) -> String {
        let clamped = min(max(value, 0), 100)
        if clamped.rounded() == clamped {
            return "\(Int(clamped))%"
        }
        return String(format: "%.1f%%", locale: Locale(identifier: "en_US_POSIX"), clamped)
    }

    /// Compact token count for a single line: 940, 12.4K, 1.05M.
    public static func compactTokenCount(_ value: Int64) -> String {
        let clamped = max(value, 0)
        guard clamped >= 1_000 else { return "\(clamped)" }
        let units = ["K", "M", "B", "T"]
        var scaled = Double(clamped)
        var unitIndex = -1
        while scaled >= 1_000, unitIndex < units.count - 1 {
            scaled /= 1_000
            unitIndex += 1
        }
        let decimals = unitIndex == 0 ? 1 : 2
        var number = String(
            format: "%.\(decimals)f", locale: Locale(identifier: "en_US_POSIX"), scaled
        )
        while number.hasSuffix("0") { number.removeLast() }
        if number.hasSuffix(".") { number.removeLast() }
        return "\(number)\(units[max(unitIndex, 0)])"
    }

    private static func groupedTokenCount(_ value: Int64) -> String {
        let formatter = NumberFormatter()
        formatter.numberStyle = .decimal
        formatter.locale = Locale(identifier: "en_US_POSIX")
        formatter.usesGroupingSeparator = true
        formatter.groupingSeparator = ","
        return formatter.string(from: NSNumber(value: max(value, 0))) ?? "\(value)"
    }

    public static func contextUsageSummary(for telemetry: SessionTelemetry) -> String {
        if telemetry.contextWindow > 0, let percent = telemetry.contextUsedPercent {
            return "\(compactTokenCount(telemetry.contextUsedTokens)) / \(compactTokenCount(telemetry.contextWindow)) · \(contextPercentText(percent))"
        }
        if telemetry.contextUsedTokens > 0 {
            return "\(compactTokenCount(telemetry.contextUsedTokens)) · 上下文窗口未知"
        }
        return "上下文用量暂未采集"
    }

    public static func tokenUsageSummary(for telemetry: SessionTelemetry) -> String {
        "输入 \(groupedTokenCount(telemetry.inputTokens)) · 输出 \(groupedTokenCount(telemetry.outputTokens)) · 缓存读取 \(groupedTokenCount(telemetry.cacheReadTokens)) · 总计 \(groupedTokenCount(telemetry.totalTokens))"
    }

    public static func compactionSummary(for telemetry: SessionTelemetry) -> String {
        guard telemetry.compactionCount > 0 else { return "显式压缩 0 次" }
        if let at = telemetry.lastCompactedAt, !trimmed(at).isEmpty {
            return "显式压缩 \(telemetry.compactionCount) 次 · 最近 \(shortTimestamp(at))"
        }
        return "显式压缩 \(telemetry.compactionCount) 次"
    }

    /// Ultra-compact top-bar capsule text: "64% · 压1". Returns nil when
    /// neither a context percentage nor a compaction count is available.
    public static func telemetryCapsuleText(for telemetry: SessionTelemetry) -> String? {
        guard telemetry.isUsable else { return nil }
        var parts: [String] = []
        if let percent = telemetry.contextUsedPercent {
            parts.append(contextPercentText(percent))
        }
        if telemetry.compactionCount > 0 {
            parts.append("压\(telemetry.compactionCount)")
        }
        return parts.isEmpty ? nil : parts.joined(separator: " · ")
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
