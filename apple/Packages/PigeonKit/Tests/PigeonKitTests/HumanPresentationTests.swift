import XCTest
@testable import PigeonKit

final class HumanPresentationTests: XCTestCase {
    private let calendar = Calendar.current
    private let iso8601 = ISO8601DateFormatter()

    private func localDate(
        _ year: Int, _ month: Int, _ day: Int, _ hour: Int, _ minute: Int
    ) -> Date {
        var components = DateComponents()
        components.calendar = calendar
        components.timeZone = calendar.timeZone
        components.year = year
        components.month = month
        components.day = day
        components.hour = hour
        components.minute = minute
        return calendar.date(from: components)!
    }

    private func message(
        kind: String,
        sessionID: String? = nil,
        authorID: String
    ) -> MessageView {
        MessageView(
            id: "msg_1",
            missionID: "mis_1",
            runID: nil,
            sessionID: sessionID,
            turnID: nil,
            authorID: authorID,
            kind: kind,
            body: .object([:]),
            entityRef: nil,
            replyTo: nil,
            opID: nil,
            createdAt: "2026-12-26T09:05:00Z"
        )
    }

    private func session(id: String = "ses_1", slot: String = "reviewer") -> SessionSnapshot {
        SessionSnapshot(
            id: id,
            missionID: "mis_1",
            slot: slot,
            generation: 1,
            active: true,
            actorID: "actor",
            state: "active",
            runID: nil,
            activeTurnID: nil,
            rev: 1,
            updatedAt: "2026-12-26T09:05:00Z"
        )
    }

    func testShortTimestampToday() {
        let now = localDate(2026, 12, 26, 18, 40)
        let today = localDate(2026, 12, 26, 9, 5)
        XCTAssertEqual(
            HumanPresentation.shortTimestamp(iso8601.string(from: today), now: now),
            "09:05"
        )
    }

    func testShortTimestampYesterday() {
        let now = localDate(2026, 12, 26, 0, 10)
        let yesterday = localDate(2026, 12, 25, 23, 59)
        XCTAssertEqual(
            HumanPresentation.shortTimestamp(iso8601.string(from: yesterday), now: now),
            "昨天 23:59"
        )
    }

    func testShortTimestampOlderThanYesterdayAndInvalidFallback() {
        let now = localDate(2026, 12, 26, 18, 40)
        let older = localDate(2026, 12, 20, 8, 7)
        XCTAssertEqual(
            HumanPresentation.shortTimestamp(iso8601.string(from: older), now: now),
            "12/20 08:07"
        )
        XCTAssertEqual(
            HumanPresentation.shortTimestamp("not-a-time", now: now),
            "not-a-time"
        )
    }

    func testRoleDisplayNamesSupportBuiltinsAndCustomSlots() {
        XCTAssertEqual(HumanPresentation.roleDisplayName(slot: "orchestrator"), "大脑")
        XCTAssertEqual(HumanPresentation.roleDisplayName(slot: "reviewer"), "评审")
        XCTAssertEqual(HumanPresentation.roleDisplayName(slot: "executor"), "执行官")
        XCTAssertEqual(HumanPresentation.roleDisplayName(slot: "mapper"), "测绘")
        XCTAssertEqual(HumanPresentation.roleDisplayName(slot: "  reviewer \n"), "评审")
        XCTAssertEqual(HumanPresentation.roleDisplayName(slot: "  security-auditor "), "security-auditor")
        XCTAssertEqual(HumanPresentation.roleDisplayName(slot: "  "), "未知角色")
    }

    func testRoleBadgesAndTonesAreStableAndExtensible() {
        XCTAssertEqual(HumanPresentation.roleBadgeLetter(slot: "orchestrator"), "大")
        XCTAssertEqual(HumanPresentation.roleBadgeLetter(slot: "reviewer"), "评")
        XCTAssertEqual(HumanPresentation.roleBadgeLetter(slot: "executor"), "执")
        XCTAssertEqual(HumanPresentation.roleBadgeLetter(slot: "mapper"), "测")
        XCTAssertEqual(HumanPresentation.roleBadgeLetter(slot: "  ops-lead "), "O")

        XCTAssertEqual(HumanPresentation.roleTone(slot: "orchestrator"), .indigo)
        XCTAssertEqual(HumanPresentation.roleTone(slot: "reviewer"), .purple)
        XCTAssertEqual(HumanPresentation.roleTone(slot: "executor"), .orange)
        XCTAssertEqual(HumanPresentation.roleTone(slot: "mapper"), .teal)
        XCTAssertEqual(
            HumanPresentation.roleTone(slot: "custom-role"),
            HumanPresentation.roleTone(slot: " custom-role ")
        )
        XCTAssertTrue(RoleTone.allCases.contains(HumanPresentation.roleTone(slot: "custom-role")))
    }

    func testAuthorDisplayPrefersHumanAndSessionSlotThenAuthorFallback() {
        let human = HumanPresentation.authorDisplay(
            for: message(kind: PigeonMessageKind.chatHuman, authorID: "device:mac"),
            sessions: [session()]
        )
        XCTAssertEqual(human.name, "我")
        XCTAssertNil(human.slot)
        XCTAssertTrue(human.isHuman)

        let matched = HumanPresentation.authorDisplay(
            for: message(kind: PigeonMessageKind.reportProgress, sessionID: "ses_1", authorID: "actor"),
            sessions: [session()]
        )
        XCTAssertEqual(matched.name, "评审")
        XCTAssertEqual(matched.slot, "reviewer")
        XCTAssertFalse(matched.isHuman)

        let unmatched = HumanPresentation.authorDisplay(
            for: message(kind: PigeonMessageKind.chatHuman, authorID: "local-smoke"),
            sessions: []
        )
        XCTAssertEqual(unmatched.name, "我")
        XCTAssertTrue(unmatched.isHuman)

        let systemFallback = HumanPresentation.authorDisplay(
            for: message(kind: PigeonMessageKind.reportProgress, authorID: " local-smoke "),
            sessions: []
        )
        XCTAssertEqual(systemFallback.name, "local-smoke")
        XCTAssertNil(systemFallback.slot)
        XCTAssertFalse(systemFallback.isHuman)

        let emptyFallback = HumanPresentation.authorDisplay(
            for: message(kind: PigeonMessageKind.reportProgress, authorID: "  "),
            sessions: []
        )
        XCTAssertEqual(emptyFallback.name, "未知角色")
    }

    func testWindowDisplayNamesTranslateAndDisambiguateGroups() {
        XCTAssertEqual(HumanPresentation.windowDisplayName(name: "weekly", group: nil), "周额度")
        XCTAssertEqual(HumanPresentation.windowDisplayName(name: "5h", group: nil), "5 小时窗口")
        XCTAssertEqual(
            HumanPresentation.windowDisplayName(name: "weekly", group: "Gemini Models"),
            "Gemini Models · 周额度"
        )
        XCTAssertEqual(
            HumanPresentation.windowDisplayName(name: "5h", group: "Claude and GPT models"),
            "Claude and GPT models · 5 小时窗口"
        )
        XCTAssertEqual(
            HumanPresentation.windowDisplayName(name: "window_300", group: "  "),
            "window_300"
        )
    }

    func testFriendlyQuotaNotesTranslateAndPreserveUnknown() {
        XCTAssertEqual(
            HumanPresentation.friendlyQuotaNote("provider is warming up"),
            "正在首次同步额度…"
        )
        XCTAssertEqual(
            HumanPresentation.friendlyQuotaNote("codex rollout scan timed out"),
            "本次拉取超时，稍后自动重试"
        )
        XCTAssertEqual(
            HumanPresentation.friendlyQuotaNote("native quota for this slot is not integrated in Wave 2"),
            "该引擎额度暂未接入"
        )
        XCTAssertEqual(
            HumanPresentation.friendlyQuotaNote("cache expired"),
            "缓存已过期，后台正在刷新"
        )
        XCTAssertEqual(
            HumanPresentation.friendlyQuotaNote("upstream returned a custom diagnostic"),
            "upstream returned a custom diagnostic"
        )
        XCTAssertEqual(
            HumanPresentation.friendlyQuotaNote("minimax login expired; sign in again"),
            "MiniMax 登录已过期，请重新登录"
        )
        XCTAssertEqual(
            HumanPresentation.friendlyQuotaNote(
                "deepseek balance response contained no valid balance information"
            ),
            "暂未读取到官方余额"
        )
        XCTAssertEqual(
            HumanPresentation.friendlyQuotaNote("minimax auth file is unavailable"),
            "无法读取额度凭证文件"
        )
        XCTAssertEqual(
            HumanPresentation.friendlyQuotaNote(
                "minimax response did not include a status code"
            ),
            "额度服务返回异常，稍后自动重试"
        )
        XCTAssertNil(HumanPresentation.friendlyQuotaNote(nil))
        XCTAssertNil(HumanPresentation.friendlyQuotaNote("   "))
    }

    func testQuotaBalanceTextFormatsCurrencyAndCodeFallback() {
        let amount = 7.5
        let digits = String(
            format: "%.2f",
            locale: Locale(identifier: "en_US_POSIX"),
            amount
        )
        XCTAssertEqual(HumanPresentation.quotaBalanceText(amount, currency: "CNY"), "¥" + digits)
        XCTAssertEqual(HumanPresentation.quotaBalanceText(amount, currency: "USD"), "$" + digits)
        XCTAssertEqual(HumanPresentation.quotaBalanceText(amount, currency: "EUR"), "€" + digits)
        XCTAssertEqual(HumanPresentation.quotaBalanceText(amount, currency: "HKD"), "HK$" + digits)
        XCTAssertEqual(HumanPresentation.quotaBalanceText(amount, currency: "JPY"), "JP¥" + digits)
        XCTAssertEqual(HumanPresentation.quotaBalanceText(amount, currency: " cny "), "¥" + digits)
        XCTAssertEqual(HumanPresentation.quotaBalanceText(amount, currency: nil), digits)
        XCTAssertEqual(HumanPresentation.quotaBalanceText(amount, currency: "   "), digits)
        XCTAssertEqual(HumanPresentation.quotaBalanceText(amount, currency: "chf"), "CHF " + digits)
        let negative = -amount
        XCTAssertEqual(HumanPresentation.quotaBalanceText(negative, currency: "USD"), "-$" + digits)
    }

    func testQuotaSnapshotDecodesOptionalCurrencyAndKeepsLegacyPayloads() throws {
        let amount = 7.5
        let withCurrency = """
        {"v":"0.1","generated_at":"2026-12-29T00:00:00Z","quotas":[
          {"slot":"executor","provider":"deepseek","status":"ok","windows":[],
           "balance": \(amount), "currency": "CNY", "source":"deepseek-api",
           "sampled_at":"2026-12-29T00:00:01Z"}
        ]}
        """
        let list = try JSONDecoder().decode(QuotaList.self, from: Data(withCurrency.utf8))
        let snapshot = try XCTUnwrap(list.quotas.first)
        XCTAssertEqual(snapshot.balance, amount)
        XCTAssertEqual(snapshot.currency, "CNY")
        XCTAssertEqual(snapshot.source, "deepseek-api")
        XCTAssertTrue(snapshot.windows.isEmpty)

        let legacy = """
        {"v":"0.1","generated_at":"2026-12-29T00:00:00Z","quotas":[
          {"slot":"mapper","provider":"m4","status":"unconfigured","windows":[],"source":"unconfigured"}
        ]}
        """
        let old = try JSONDecoder().decode(QuotaList.self, from: Data(legacy.utf8))
        let oldSnapshot = try XCTUnwrap(old.quotas.first)
        XCTAssertNil(oldSnapshot.currency)
        XCTAssertNil(oldSnapshot.balance)
    }

    func testQuotaProviderDisplayNames() {
        XCTAssertEqual(HumanPresentation.quotaProviderDisplayName("agy"), "Antigravity")
        XCTAssertEqual(HumanPresentation.quotaProviderDisplayName("codex"), "Codex")
        XCTAssertEqual(HumanPresentation.quotaProviderDisplayName("dsf"), "DSF")
        XCTAssertEqual(HumanPresentation.quotaProviderDisplayName("m4"), "MiniMax")
        XCTAssertEqual(HumanPresentation.quotaProviderDisplayName(" custom-provider "), "custom-provider")
    }

    func testArtifactPresentationHelpers() {
        XCTAssertEqual(HumanPresentation.mediaTypeDisplayName(nil), "文本产物")
        XCTAssertEqual(HumanPresentation.mediaTypeDisplayName("text/markdown"), "Markdown 文本")
        XCTAssertEqual(HumanPresentation.mediaTypeDisplayName("text/plain"), "纯文本")
        XCTAssertEqual(HumanPresentation.mediaTypeDisplayName("text/x-diff"), "代码差异")

        XCTAssertEqual(HumanPresentation.byteCountText(420), "420 B")
        XCTAssertEqual(HumanPresentation.byteCountText(1126), "1.1 KB")
        XCTAssertEqual(HumanPresentation.byteCountText(1234), "1.2 KB")
        XCTAssertEqual(HumanPresentation.byteCountText(1024), "1.0 KB")
        XCTAssertEqual(HumanPresentation.byteCountText(1_048_576), "1.0 MB")
        XCTAssertEqual(HumanPresentation.byteCountText(-1), "0 B")
    }

    func testDynamicRoleTableOverridesDisplayNameAndColorTone() {
        let roles = [
            RoleProfile(
                slot: "reviewer", displayName: "质量守门", colorToken: "green",
                sortOrder: 1
            ),
            RoleProfile(
                slot: "alpha", displayName: "审计员", colorToken: "pink",
                sortOrder: 2
            ),
        ]
        XCTAssertEqual(HumanPresentation.roleDisplayName(slot: "reviewer"), "评审")
        XCTAssertEqual(HumanPresentation.roleDisplayName(slot: "reviewer", roles: roles), "质量守门")
        XCTAssertEqual(HumanPresentation.roleDisplayName(slot: " alpha ", roles: roles), "审计员")
        XCTAssertEqual(HumanPresentation.roleDisplayName(slot: "custom", roles: roles), "custom")

        XCTAssertEqual(HumanPresentation.roleTone(slot: "reviewer", roles: roles), .green)
        XCTAssertEqual(HumanPresentation.roleTone(slot: "alpha", roles: roles), .pink)
        XCTAssertEqual(HumanPresentation.roleTone(slot: "reviewer"), .purple)
        XCTAssertEqual(HumanPresentation.roleBadgeLetter(slot: "reviewer", roles: roles), "质")
        XCTAssertEqual(HumanPresentation.roleBadgeLetter(slot: "alpha", roles: roles), "审")

        XCTAssertEqual(RoleTone.allCases.count, 7)
        XCTAssertTrue(RoleTone.allCases.contains(.pink))
        XCTAssertTrue(RoleTone.allCases.contains(.green))

        let unknownTone = RoleProfile(slot: "reviewer", displayName: "质量守门", colorToken: "not-a-tone")
        XCTAssertEqual(HumanPresentation.roleTone(slot: "reviewer", roles: [unknownTone]), .purple)

        let display = HumanPresentation.authorDisplay(
            for: message(kind: PigeonMessageKind.reportProgress, sessionID: "ses_1", authorID: "actor"),
            sessions: [session()],
            roles: roles
        )
        XCTAssertEqual(display.name, "质量守门")
        XCTAssertEqual(display.slot, "reviewer")
    }
}
