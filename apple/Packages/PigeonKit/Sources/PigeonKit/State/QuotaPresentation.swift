import Foundation

public enum QuotaStatusText {
    public static func label(for status: String) -> String {
        switch status {
        case "ok": return "最新"
        case "stale": return "缓存"
        case "unavailable": return "暂不可用"
        case "unconfigured": return "暂未接入"
        default: return status
        }
    }
}

public extension QuotaSnapshot {
    var isUnconfigured: Bool { status == "unconfigured" }
    var statusLabel: String { QuotaStatusText.label(for: status) }
    var sourceLabel: String { source.isEmpty ? "未知来源" : source }
}

/// Formatting helpers that keep the quota page honest: an unconfigured slot
/// says "暂未接入" and never fabricates a window or a balance.
public enum QuotaPresentation {
    public static func statusLabel(for snapshot: QuotaSnapshot) -> String {
        snapshot.statusLabel
    }

    public static func remainingPercentText(_ value: Double) -> String {
        let clamped = min(max(value, 0), 100)
        if clamped.rounded() == clamped {
            return "\(Int(clamped))%"
        }
        return String(format: "%.1f%%", clamped)
    }

    public static func progressFraction(_ value: Double) -> Double {
        min(max(value / 100, 0), 1)
    }

    public static func parseRFC3339(_ value: String) -> Date? {
        let withFraction = ISO8601DateFormatter()
        withFraction.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        if let date = withFraction.date(from: value) { return date }
        let plain = ISO8601DateFormatter()
        plain.formatOptions = [.withInternetDateTime]
        return plain.date(from: value)
    }

    public static func resetCountdown(resetsAt: String?, now: Date = Date()) -> String {
        guard let resetsAt, !resetsAt.isEmpty else { return "重置时间未知" }
        guard let date = parseRFC3339(resetsAt) else { return "重置时间未知" }
        let seconds = Int(date.timeIntervalSince(now))
        if seconds <= 0 { return "即将重置" }
        let days = seconds / 86_400
        let hours = (seconds % 86_400) / 3_600
        let minutes = (seconds % 3_600) / 60
        let remainingSeconds = seconds % 60
        if days > 0 { return "\(days) 天 \(hours) 小时" }
        if hours > 0 { return "\(hours) 小时 \(minutes) 分" }
        if minutes > 0 { return "\(minutes) 分 \(remainingSeconds) 秒" }
        return "\(remainingSeconds) 秒"
    }

    public static func sampleLine(for snapshot: QuotaSnapshot) -> String {
        if snapshot.isUnconfigured { return "暂未接入" }
        guard let sampledAt = snapshot.sampledAt, !sampledAt.isEmpty else { return "" }
        return "采样 \(sampledAt)"
    }
}
