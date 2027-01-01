import XCTest
import SwiftUI
@testable import PigeonKit

final class MarkdownMessageTests: XCTestCase {
    private func blocks(_ text: String) -> [MarkdownBlock] {
        MarkdownDocument.parse(text).blocks
    }

    private func maxBlockquoteDepth(in blocks: [MarkdownBlock]) -> Int {
        blocks.map { block in
            switch block {
            case .quote(let inner):
                return 1 + maxBlockquoteDepth(in: inner)
            case .list(let items):
                return maxBlockquoteDepth(in: items)
            default:
                return 0
            }
        }.max() ?? 0
    }

    private func maxBlockquoteDepth(in items: [MarkdownListItem]) -> Int {
        items.map { item in
            max(
                maxBlockquoteDepth(in: item.blocks),
                maxBlockquoteDepth(in: item.children)
            )
        }.max() ?? 0
    }

    private func paragraphTexts(in blocks: [MarkdownBlock]) -> [String] {
        blocks.flatMap { block -> [String] in
            switch block {
            case .paragraph(let text):
                return [text]
            case .quote(let inner):
                return paragraphTexts(in: inner)
            case .list(let items):
                return paragraphTexts(in: items)
            default:
                return []
            }
        }
    }

    private func paragraphTexts(in items: [MarkdownListItem]) -> [String] {
        items.flatMap { item in
            paragraphTexts(in: item.blocks) + paragraphTexts(in: item.children)
        }
    }

    private func makeMessage(kind: String, body: JSONValue) -> MessageView {
        MessageView(
            id: "msg_test",
            missionID: "mis_test",
            runID: nil,
            sessionID: nil,
            turnID: nil,
            authorID: "actor-executor",
            kind: kind,
            body: body,
            entityRef: nil,
            replyTo: nil,
            opID: nil,
            createdAt: "2026-12-29T08:00:00Z"
        )
    }

    func testHeadingsParseLevelsOneThroughFour() {
        let parsed = blocks("""
        # 一级标题
        ## 二级标题
        ### 三级标题
        #### 四级标题
        ##### 五级不识别
        """)
        XCTAssertEqual(parsed.count, 5)
        guard case .heading(let level1, let text1) = parsed[0],
              case .heading(let level2, let text2) = parsed[1],
              case .heading(let level3, let text3) = parsed[2],
              case .heading(let level4, let text4) = parsed[3],
              case .paragraph(let notHeading) = parsed[4] else {
            return XCTFail("unexpected heading parse result: \(parsed)")
        }
        XCTAssertEqual(level1, 1)
        XCTAssertEqual(text1, "一级标题")
        XCTAssertEqual(level2, 2)
        XCTAssertEqual(text2, "二级标题")
        XCTAssertEqual(level3, 3)
        XCTAssertEqual(text3, "三级标题")
        XCTAssertEqual(level4, 4)
        XCTAssertEqual(text4, "四级标题")
        XCTAssertEqual(notHeading, "##### 五级不识别")
    }

    func testFencedCodeBlockKeepsLanguageAndLines() {
        let parsed = blocks("""
        ```swift
        let value = 1

        print(value)
        ```
        """)
        XCTAssertEqual(parsed, [
            .codeBlock(language: "swift", code: "let value = 1\n\nprint(value)"),
        ])
    }

    func testUnclosedFenceFallsBackToCodeBlock() {
        let parsed = blocks("""
        ```json
        {"a": 1}

        {"b": 2}
        """)
        XCTAssertEqual(parsed, [
            .codeBlock(language: "json", code: "{\"a\": 1}\n\n{\"b\": 2}"),
        ])
    }

    func testTableParsesHeaderAlignmentsAndRows() {
        let parsed = blocks("""
        | 名称 | 状态 | 数量 |
        | :--- | :---: | ---: |
        | 苹果 | 正常 | 3 |
        | 香蕉 | 待定 | 12 |
        """)
        guard parsed.count == 1,
              case .table(let header, let alignments, let rows) = parsed[0] else {
            return XCTFail("unexpected table parse result: \(parsed)")
        }
        XCTAssertEqual(header, ["名称", "状态", "数量"])
        XCTAssertEqual(alignments, [.left, .center, .right])
        XCTAssertEqual(rows, [["苹果", "正常", "3"], ["香蕉", "待定", "12"]])
    }

    func testQuoteKeepsNestedParagraphAndList() {
        let parsed = blocks("""
        > 引用第一段
        >
        > - 子项一
        > - 子项二
        """)
        guard parsed.count == 1,
              case .quote(let inner) = parsed[0] else {
            return XCTFail("unexpected quote parse result: \(parsed)")
        }
        XCTAssertEqual(inner.count, 2)
        guard case .paragraph(let text) = inner[0],
              case .list(let items) = inner[1] else {
            return XCTFail("unexpected quoted blocks: \(inner)")
        }
        XCTAssertEqual(text, "引用第一段")
        XCTAssertEqual(items.map(\.text), ["子项一", "子项二"])
        XCTAssertEqual(items.map(\.ordered), [false, false])
    }

    func testNestedListsBuildTwoAndFourSpaceHierarchy() {
        let parsed = blocks("""
        - 顶层
          - 二级无序
            1. 三级有序
            2. 三级第二
          - 二级另一项
        - 顶层二
        """)
        guard parsed.count == 1,
              case .list(let roots) = parsed[0] else {
            return XCTFail("unexpected list parse result: \(parsed)")
        }
        XCTAssertEqual(roots.count, 2)
        XCTAssertEqual(roots[0].text, "顶层")
        XCTAssertEqual(roots[0].children.count, 2)
        XCTAssertEqual(roots[0].children[0].text, "二级无序")
        XCTAssertEqual(roots[0].children[0].ordered, false)
        XCTAssertEqual(roots[0].children[0].children.count, 2)
        XCTAssertEqual(roots[0].children[0].children[0].ordered, true)
        XCTAssertEqual(roots[0].children[0].children[0].ordinal, 1)
        XCTAssertEqual(roots[0].children[0].children[0].text, "三级有序")
        XCTAssertEqual(roots[0].children[0].children[1].ordinal, 2)
        XCTAssertEqual(roots[0].children[1].text, "二级另一项")
        XCTAssertTrue(roots[0].children[1].children.isEmpty)
        XCTAssertEqual(roots[1].text, "顶层二")
        XCTAssertTrue(roots[1].children.isEmpty)
    }

    func testOrderedListKeepsOrdinalsAtTopLevel() {
        let parsed = blocks("""
        3. 第三步
        4. 第四步
        """)
        guard parsed.count == 1,
              case .list(let items) = parsed[0] else {
            return XCTFail("unexpected ordered list result: \(parsed)")
        }
        XCTAssertEqual(items.map(\.ordered), [true, true])
        XCTAssertEqual(items.map(\.ordinal), [3, 4])
        XCTAssertEqual(items.map(\.text), ["第三步", "第四步"])
    }

    func testDividerParses() {
        XCTAssertEqual(blocks("---\n***\n___"), [.divider, .divider, .divider])
    }

    func testInlineFormatterPreservesStylesLinksAndNewlines() {
        let source = "**粗体** 与 *斜体* 与 `let x = 1` 与 [Pigeon](https://example.com)\n第二行"
        let attributed = MarkdownInlineFormatter.attributedString(from: source)
        let plain = String(attributed.characters)
        XCTAssertFalse(plain.contains("**"))
        XCTAssertFalse(plain.contains("](https://"))
        XCTAssertTrue(plain.contains("粗体"))
        XCTAssertTrue(plain.contains("斜体"))
        XCTAssertTrue(plain.contains("let x = 1"))
        XCTAssertTrue(plain.contains("Pigeon"))
        XCTAssertTrue(plain.contains("第二行"))
        XCTAssertTrue(plain.contains("\n"))

        var sawStrong = false
        var sawEmphasis = false
        var sawCode = false
        var links: [String] = []
        for run in attributed.runs {
            if let intent = run.inlinePresentationIntent {
                if intent.contains(.stronglyEmphasized) { sawStrong = true }
                if intent.contains(.emphasized) { sawEmphasis = true }
                if intent.contains(.code) { sawCode = true }
            }
            if let link = run.link {
                links.append(link.absoluteString)
            }
        }
        XCTAssertTrue(sawStrong)
        XCTAssertTrue(sawEmphasis)
        XCTAssertTrue(sawCode)
        XCTAssertEqual(links, ["https://example.com"])
    }

    func testInlineFormatterHandlesSpecialSymbolsAndPlainFallback() {
        let source = "含特殊符号 <tag> & [未闭合\n第二行保持完整"
        let formatted = MarkdownInlineFormatter.attributedString(from: source)
        let formattedText = String(formatted.characters)
        XCTAssertTrue(formattedText.contains("第二行保持完整"))
        XCTAssertTrue(formattedText.contains("\n"))

        let fallback = MarkdownInlineFormatter.plainFallback("第一行\n**保留原文**")
        XCTAssertEqual(String(fallback.characters), "第一行\n**保留原文**")
    }

    func testExternalSyncPrefixIsStrippedFromReportDone() {
        let message = makeMessage(
            kind: PigeonMessageKind.reportDone,
            body: .object([
                "kind": .string("done"),
                "outcome": .string("【外部会话同步】\n来自外部回复\n**第二行**"),
                "artifact_ids": .array([]),
            ])
        )
        let rendered = MessagePresentation.renderedBody(for: message)
        XCTAssertTrue(rendered.isExternalSync)
        XCTAssertEqual(rendered.text, "来自外部回复\n**第二行**")
        XCTAssertFalse(rendered.text.hasPrefix("【外部会话同步】"))
        XCTAssertEqual(
            MessagePresentation.rawBodyText(for: message),
            "【外部会话同步】\n来自外部回复\n**第二行**"
        )
    }

    func testSplitExternalSyncPrefixLeavesNormalTextUntouchedAndHandlesCRLF() {
        let normal = MessagePresentation.splitExternalSyncPrefix("普通消息\n第二行")
        XCTAssertFalse(normal.isExternal)
        XCTAssertEqual(normal.body, "普通消息\n第二行")

        let external = MessagePresentation.splitExternalSyncPrefix("【外部会话同步】\r\n正文\r\n第二行")
        XCTAssertTrue(external.isExternal)
        XCTAssertEqual(external.body, "正文\r\n第二行")
    }

    func testPigeonDispatchFenceBecomesStructuredProposal() {
        let text = """
        前面说明

        ```pigeon-dispatch
        {"target_slot":"executor","permission_tier":"workspace","title":"补齐测试","prompt":"请补齐 Markdown 单测并运行 swift test"}
        ```

        后面说明
        """
        let parsed = blocks(text)
        XCTAssertEqual(parsed.count, 3)
        guard case .dispatchProposal(let proposal, let raw) = parsed[1] else {
            return XCTFail("expected structured dispatch proposal, got \(parsed[1])")
        }
        XCTAssertEqual(proposal.targetSlot, "executor")
        XCTAssertEqual(proposal.permissionTier, "workspace")
        XCTAssertEqual(proposal.permissionDisplayName, "读写")
        XCTAssertEqual(proposal.sessionMode, "resume")
        XCTAssertEqual(proposal.sessionModeDisplayName, "续接会话")
        XCTAssertEqual(proposal.title, "补齐测试")
        XCTAssertEqual(proposal.prompt, "请补齐 Markdown 单测并运行 swift test")
        XCTAssertTrue(raw.contains("\"target_slot\""))
        XCTAssertEqual(proposal.summary, "请补齐 Markdown 单测并运行 swift test")

        let proposals = MessagePresentation.dispatchProposals(in: text)
        XCTAssertEqual(proposals, [proposal])
    }

    func testMalformedPigeonDispatchFenceStaysReadableCodeBlock() {
        let parsed = blocks("""
        ```pigeon-dispatch
        {"target_slot":"executor"}
        ```
        """)
        XCTAssertEqual(parsed, [
            .codeBlock(
                language: "pigeon-dispatch",
                code: "{\"target_slot\":\"executor\"}"
            ),
        ])
        XCTAssertTrue(MessagePresentation.dispatchProposals(in: "```pigeon-dispatch\nnot json\n```").isEmpty)
        XCTAssertTrue(
            MessagePresentation.dispatchProposals(
                in: "```pigeon-dispatch\n{\"target_slot\":\"executor\",\"prompt\":\"unterminated\"}"
            ).isEmpty
        )
    }

    func testQuotedMarkdownFenceExtractsOnlyPureCodeBodyForForwarding() {
        let parsed = blocks("""
        外层聊天说明不能进入施工单。

        > 引用说明也不能进入。
        > ```markdown
        > @执行官
        > 修复围栏代码块转派
        > ```

        结尾聊天说明。
        """)
        guard parsed.count == 3,
              case .quote(let quoted) = parsed[1] else {
            return XCTFail("unexpected quoted fence parse result: \(parsed)")
        }
        XCTAssertTrue(quoted.contains { block in
            if case .codeBlock(let language, _) = block {
                return language == "markdown"
            }
            return false
        })
        let bodies = parsed.flatMap { block in
            block.containedForwardableCodeBodies
        }
        XCTAssertEqual(bodies, ["@执行官\n修复围栏代码块转派"])
        let body = bodies[0]
        XCTAssertFalse(body.contains("```"))
        XCTAssertFalse(body.contains("外层聊天"))
        XCTAssertFalse(body.contains("引用说明"))
        XCTAssertFalse(body.contains("结尾聊天"))
    }

    func testListNestedMarkdownFenceExtractsOnlyPureCodeBodyForForwarding() {
        let parsed = blocks("""
        外层聊天说明。
        - 施工单如下：
          ```markdown
          @评审
          检查列表内嵌代码块
          ```
        - 普通条目
        """)
        guard parsed.count == 2,
              case .list(let items) = parsed[1],
              items.count == 2 else {
            return XCTFail("unexpected list fence parse result: \(parsed)")
        }
        guard case .codeBlock(let language, let code) = items[0].blocks.first else {
            return XCTFail("expected a nested code block in list item: \(items[0])")
        }
        XCTAssertEqual(language, "markdown")
        XCTAssertEqual(code, "@评审\n检查列表内嵌代码块")
        let bodies = parsed.flatMap { block in
            block.containedForwardableCodeBodies
        }
        XCTAssertEqual(bodies, ["@评审\n检查列表内嵌代码块"])
        XCTAssertFalse(bodies[0].contains("```"))
        XCTAssertFalse(bodies[0].contains("外层聊天"))
        XCTAssertFalse(bodies[0].contains("施工单如下"))
        XCTAssertTrue(items[1].blocks.isEmpty)
        XCTAssertEqual(items[1].text, "普通条目")
    }

    func testBlankCodeBlockDoesNotOfferForwarding() {
        let parsed = blocks("```\n   \n```")
        guard parsed.count == 1,
              case .codeBlock(_, let code) = parsed[0] else {
            return XCTFail("unexpected blank code block parse result: \(parsed)")
        }
        XCTAssertNil(MarkdownCodeForwarding.normalizedBody(code))
        XCTAssertFalse(
            MarkdownCodeForwarding.isForwardAvailable(
                code: code, hasRoles: true, hasHandler: true
            )
        )
        XCTAssertTrue(
            MarkdownCodeForwarding.isForwardAvailable(
                code: "@执行官\n补齐单测", hasRoles: true, hasHandler: true
            )
        )
        XCTAssertFalse(
            MarkdownCodeForwarding.isForwardAvailable(
                code: "@执行官\n补齐单测", hasRoles: false, hasHandler: true
            )
        )
        XCTAssertFalse(
            MarkdownCodeForwarding.isForwardAvailable(
                code: "@执行官\n补齐单测", hasRoles: true, hasHandler: false
            )
        )
    }

    func testMarkdownAndMdLanguagesAreRecognizedCaseInsensitively() {
        XCTAssertEqual(maxMarkdownNestingDepth, 2)
        XCTAssertTrue(
            MarkdownCodeForwarding.isRenderableMarkdown(
                language: "markdown", code: "# 标题", markdownDepth: 0
            )
        )
        XCTAssertTrue(
            MarkdownCodeForwarding.isRenderableMarkdown(
                language: "  MD\n", code: "- 条目", markdownDepth: 1
            )
        )
        XCTAssertTrue(
            MarkdownCodeForwarding.isRenderableMarkdown(
                language: "MarkDown ", code: "**粗体**", markdownDepth: 1
            )
        )
        XCTAssertFalse(
            MarkdownCodeForwarding.isRenderableMarkdown(
                language: "swift", code: "let value = 1", markdownDepth: 0
            )
        )
        XCTAssertFalse(
            MarkdownCodeForwarding.isRenderableMarkdown(
                language: "markdown", code: "  \n\t", markdownDepth: 0
            )
        )
        XCTAssertFalse(
            MarkdownCodeForwarding.isRenderableMarkdown(
                language: nil, code: "# 标题", markdownDepth: 0
            )
        )
    }

    func testMarkdownNestingStopsAtMaximumDepth() {
        let source = "# 外层\n\n```markdown\n# 内层\n```"
        let outer = MarkdownCodeBlockState(
            language: "markdown", code: source, markdownDepth: 0
        )
        let inner = MarkdownCodeBlockState(
            language: "markdown", code: source, markdownDepth: 1
        )
        let stopped = MarkdownCodeBlockState(
            language: "markdown", code: source, markdownDepth: maxMarkdownNestingDepth
        )
        XCTAssertTrue(outer.showsRichPreview)
        XCTAssertTrue(inner.showsRichPreview)
        XCTAssertFalse(stopped.isRenderableMarkdown)
        XCTAssertFalse(stopped.showsRichPreview)
        XCTAssertEqual(
            stopped.forwardText,
            source,
            "giving up rich rendering must never drop code forward fidelity"
        )
    }

    func testPreviewAndRawStateKeepOriginalCodeForCopyAndForward() {
        let source = """
        # 标题

        ```swift
        let value = 1 // **不丢符号**
        ```

        - [链接](https://example.com)
        """
        let preview = MarkdownCodeBlockState(
            language: "markdown",
            code: source,
            markdownDepth: 0
        )
        XCTAssertFalse(preview.showingRawSource, "rich preview must be the default")
        XCTAssertTrue(preview.showsRichPreview)
        XCTAssertEqual(preview.copyText, source)
        XCTAssertEqual(preview.forwardText, source)

        let raw = MarkdownCodeBlockState(
            language: "md",
            code: source,
            markdownDepth: 0,
            showingRawSource: true
        )
        XCTAssertTrue(raw.showingRawSource)
        XCTAssertFalse(raw.showsRichPreview)
        XCTAssertTrue(raw.isRenderableMarkdown)
        XCTAssertEqual(raw.copyText, source)
        XCTAssertEqual(raw.forwardText, source)
        XCTAssertTrue(source.contains("```swift"))
        XCTAssertTrue(source.contains("**不丢符号**"))
    }

    func testWorkspaceFileLinkParserDecodesChinesePathAndLineAnchors() {
        let chineseURL = URL(
            string: "file:///tmp/%E4%B8%AD%E6%96%87%E7%9B%AE%E5%BD%95/README.md#L10-L25"
        )!
        XCTAssertEqual(
            WorkspaceFileLinkParser.parse(chineseURL),
            WorkspaceFileLinkTarget(
                path: "/tmp/中文目录/README.md",
                startLine: 10,
                endLine: 25
            )
        )

        let shortRange = URL(string: "file:///tmp/app.swift#L10-25")!
        XCTAssertEqual(
            WorkspaceFileLinkParser.parse(shortRange),
            WorkspaceFileLinkTarget(path: "/tmp/app.swift", startLine: 10, endLine: 25)
        )

        let singleLine = URL(string: "file:///tmp/app.swift#L10")!
        XCTAssertEqual(
            WorkspaceFileLinkParser.parse(singleLine),
            WorkspaceFileLinkTarget(path: "/tmp/app.swift", startLine: 10, endLine: 10)
        )

        let noAnchor = URL(string: "file:///tmp/notes.txt")!
        XCTAssertEqual(
            WorkspaceFileLinkParser.parse(noAnchor),
            WorkspaceFileLinkTarget(path: "/tmp/notes.txt", startLine: nil, endLine: nil)
        )

        let reversed = URL(string: "file:///tmp/app.swift#L25-L10")!
        XCTAssertEqual(
            WorkspaceFileLinkParser.parse(reversed),
            WorkspaceFileLinkTarget(path: "/tmp/app.swift", startLine: 25, endLine: 25)
        )
    }

    func testWorkspaceFileLinkParserLeavesExternalLinksAlone() {
        XCTAssertNil(WorkspaceFileLinkParser.parse(URL(string: "https://example.com/README.md#L10")!))
        XCTAssertNil(WorkspaceFileLinkParser.parse(URL(string: "http://example.com/app.swift")!))
        XCTAssertNil(WorkspaceFileLinkParser.parse(URL(string: "mailto:someone%40example.com")!))
        XCTAssertNil(WorkspaceFileLinkParser.parse(URL(string: "docs/README.md#L10")!))
    }

    func testInlineMarkdownKeepsWorkspaceFileLinksForParser() {
        let source = "[文档](file:///tmp/%E4%B8%AD%E6%96%87.md#L10)"
        let attributed = MarkdownInlineFormatter.attributedString(from: source)
        let link = attributed.runs.compactMap(\.link).first
        XCTAssertNotNil(link)
        guard let link else { return }
        let target = WorkspaceFileLinkParser.parse(link)
        XCTAssertEqual(target?.path, "/tmp/中文.md")
        XCTAssertEqual(target?.startLine, 10)
        XCTAssertEqual(target?.endLine, 10)
    }

    private func longMarkdownText(prefix: String) -> String {
        var lines: [String] = ["# \(prefix) 长消息标题"]
        for index in 0..<120 {
            lines.append(
                "第 \(index) 段 \(prefix) 正文，包含 **粗体**、`let value = \(index)` 与 [链接](https://example.com/\(index))。"
            )
            lines.append("")
        }
        return lines.joined(separator: "\n")
    }

    func testParseCacheReturnsConsistentResultForSameLongText() {
        let source = longMarkdownText(prefix: "缓存一致")
        let first = MarkdownDocument.parse(source)
        let second = MarkdownDocument.parse(source)
        let third = MarkdownDocument.parse(source)
        XCTAssertEqual(first, second)
        XCTAssertEqual(second, third)
        XCTAssertEqual(first.blocks.count, 121)
        XCTAssertEqual(first.blocks.first, .heading(level: 1, text: "缓存一致 长消息标题"))
    }

    func testParseCacheSeparatesDifferentTexts() {
        let sourceA = longMarkdownText(prefix: "文本甲")
        let sourceB = longMarkdownText(prefix: "文本乙")
        let firstA = MarkdownDocument.parse(sourceA)
        let firstB = MarkdownDocument.parse(sourceB)
        let secondA = MarkdownDocument.parse(sourceA)
        let secondB = MarkdownDocument.parse(sourceB)
        XCTAssertNotEqual(firstA, firstB)
        XCTAssertEqual(firstA, secondA)
        XCTAssertEqual(firstB, secondB)
        XCTAssertEqual(firstA.blocks.first, .heading(level: 1, text: "文本甲 长消息标题"))
        XCTAssertEqual(firstB.blocks.first, .heading(level: 1, text: "文本乙 长消息标题"))
    }

    func testParseHandlesTextLargerThanCacheCostLimit() {
        let hugeCode = String(
            repeating: "x",
            count: MarkdownDocument.parseCacheTotalCostLimit + 512
        )
        let source = "```text\n\(hugeCode)\n```"
        XCTAssertGreaterThan(
            source.utf8.count,
            MarkdownDocument.parseCacheTotalCostLimit
        )
        let document = MarkdownDocument.parse(source)
        XCTAssertEqual(document.blocks, [.codeBlock(language: "text", code: hugeCode)])
    }

    // MARK: Parse cache bounds and statistics

    func testParseCacheLimitsAreExactAndEvictionStaysCorrect() {
        XCTAssertEqual(MarkdownDocument.parseCacheCountLimit, 256)
        XCTAssertEqual(MarkdownDocument.parseCacheTotalCostLimit, 8 * 1024 * 1024)
        XCTAssertEqual(
            MarkdownDocument.parseCache.countLimit,
            MarkdownDocument.parseCacheCountLimit
        )
        XCTAssertEqual(
            MarkdownDocument.parseCache.totalCostLimit,
            MarkdownDocument.parseCacheTotalCostLimit
        )
        MarkdownDocument.parseCache.removeAllObjects()
        MarkdownDocument.resetCacheStatistics()

        let total = MarkdownDocument.parseCacheCountLimit + 60
        func source(_ index: Int) -> String {
            "## 缓存文档 \(index)\n\n正文 \(index) 包含 **粗体** 与 `code \(index)`。"
        }
        var expected: [MarkdownDocument] = []
        for index in 0..<total {
            let document = MarkdownDocument.parse(source(index))
            expected.append(document)
            XCTAssertEqual(
                document.blocks,
                [
                    .heading(level: 2, text: "缓存文档 \(index)"),
                    .paragraph("正文 \(index) 包含 **粗体** 与 `code \(index)`。"),
                ]
            )
        }
        let coldStats = MarkdownDocument.cacheStatistics()
        XCTAssertEqual(coldStats.parseHits, 0)
        XCTAssertEqual(coldStats.parseMisses, total)
        XCTAssertNotNil(
            MarkdownDocument.parseCache.object(forKey: source(total - 1) as NSString),
            "the most recent document must be resident after the fill pass"
        )

        // Read in reverse order: the newest entries are still cached, so they
        // must hit; the oldest entries were evicted and must recompute. A
        // forward scan would thrash (each miss evicts the next cached entry),
        // which would make every read a miss and hide the eviction boundary.
        var hits = 0
        var misses = 0
        for index in (0..<total).reversed() {
            let before = MarkdownDocument.cacheStatistics()
            let document = MarkdownDocument.parse(source(index))
            let after = MarkdownDocument.cacheStatistics()
            if after.parseHits > before.parseHits { hits += 1 }
            if after.parseMisses > before.parseMisses { misses += 1 }
            XCTAssertEqual(document, expected[index])
            XCTAssertEqual(
                document.blocks.first,
                .heading(level: 2, text: "缓存文档 \(index)")
            )
        }
        print("[perf-switch] parseEviction total=\(total) hits=\(hits) misses=\(misses)")
        XCTAssertEqual(hits + misses, total)
        XCTAssertLessThanOrEqual(hits, MarkdownDocument.parseCacheCountLimit)
        XCTAssertGreaterThanOrEqual(misses, total - MarkdownDocument.parseCacheCountLimit)
        XCTAssertGreaterThan(
            hits,
            0,
            "unchanged recent documents must still be served from the cache"
        )
    }

    func testCacheStatisticsTrackInlineAndParseHitsMissesAndReset() {
        MarkdownDocument.parseCache.removeAllObjects()
        MarkdownInlineFormatter.cache.removeAllObjects()
        MarkdownDocument.resetCacheStatistics()

        let documentText = "## 统计\n\n**条目** 与 `code`"
        let inlineText = "**统计** 与 `code`"
        XCTAssertEqual(
            MarkdownDocument.cacheStatistics(),
            MarkdownCacheStatistics(
                inlineHits: 0,
                inlineMisses: 0,
                parseHits: 0,
                parseMisses: 0
            )
        )

        _ = MarkdownDocument.parse(documentText)
        _ = MarkdownDocument.parse(documentText)
        _ = MarkdownInlineFormatter.attributedString(from: inlineText)
        _ = MarkdownInlineFormatter.attributedString(from: inlineText)

        let stats = MarkdownInlineFormatter.cacheStatistics()
        XCTAssertEqual(stats, MarkdownDocument.cacheStatistics())
        XCTAssertEqual(stats.parseHits, 1)
        XCTAssertEqual(stats.parseMisses, 1)
        XCTAssertEqual(stats.inlineHits, 1)
        XCTAssertEqual(stats.inlineMisses, 1)
        XCTAssertEqual(stats.parseHitRate, 0.5, accuracy: 0.0001)
        XCTAssertEqual(stats.inlineHitRate, 0.5, accuracy: 0.0001)

        MarkdownDocument.resetCacheStatistics()
        let reset = MarkdownDocument.cacheStatistics()
        XCTAssertEqual(
            reset,
            MarkdownCacheStatistics(
                inlineHits: 0,
                inlineMisses: 0,
                parseHits: 0,
                parseMisses: 0
            )
        )
        XCTAssertEqual(reset.parseHitRate, 0)
        XCTAssertEqual(reset.inlineHitRate, 0)
    }

    // MARK: Blockquote depth guard

    func testDeepBlockquoteNestingStopsAtMaximumDepthAndTerminates() {
        let levels = 100
        let body = "深引用正文仍然可见"
        let source = String(repeating: "> ", count: levels) + body

        let start = Date()
        let parsed = MarkdownDocument.parse(source).blocks
        let elapsed = Date().timeIntervalSince(start)

        XCTAssertLessThan(elapsed, 2.0, "deep blockquote parse must terminate quickly")
        XCTAssertLessThanOrEqual(maxBlockquoteDepth(in: parsed), maxMarkdownNestingDepth)
        XCTAssertEqual(maxBlockquoteDepth(in: parsed), maxMarkdownNestingDepth)
        XCTAssertEqual(parsed.count, 1)

        let visibleTexts = paragraphTexts(in: parsed)
        XCTAssertEqual(visibleTexts.count, 1)
        let visible = visibleTexts.joined(separator: "\n")
        XCTAssertTrue(visible.contains(body), "deep quote content must stay visible")
        XCTAssertEqual(
            visible,
            String(repeating: "> ", count: levels - maxMarkdownNestingDepth) + body,
            "markers beyond the nesting limit must stay visible instead of nesting further"
        )

        guard case .quote(let levelOne) = parsed[0], levelOne.count == 1,
              case .quote(let levelTwo) = levelOne[0], levelTwo.count == 1,
              case .paragraph = levelTwo[0] else {
            return XCTFail("expected exactly two nested quote levels, got: \(parsed)")
        }
    }

    func testDeepMultiLineBlockquoteKeepsEveryLineAndTerminates() {
        let levels = 60
        let lines = ["第一行正文", "第二行正文", "第三行正文"]
        let source = lines
            .map { line in String(repeating: "> ", count: levels) + line }
            .joined(separator: "\n")

        let start = Date()
        let parsed = MarkdownDocument.parse(source).blocks
        let elapsed = Date().timeIntervalSince(start)

        XCTAssertLessThan(elapsed, 2.0, "deep multi-line blockquote parse must finish quickly")
        XCTAssertLessThanOrEqual(maxBlockquoteDepth(in: parsed), maxMarkdownNestingDepth)

        let markers = String(repeating: "> ", count: levels - maxMarkdownNestingDepth)
        XCTAssertEqual(
            paragraphTexts(in: parsed),
            [lines.map { line in markers + line }.joined(separator: "\n")],
            "every deep quote line must stay visible in one bounded paragraph"
        )
    }

    func testOneAndTwoLevelBlockquotesKeepExistingOutput() {
        let oneLevel = blocks("> 第一层\n>\n> - 子项一\n> - 子项二")
        guard oneLevel.count == 1,
              case .quote(let inner) = oneLevel[0],
              inner.count == 2,
              case .list(let items) = inner[1] else {
            return XCTFail("unexpected one-level quote output: \(oneLevel)")
        }
        XCTAssertEqual(inner[0], .paragraph("第一层"))
        XCTAssertEqual(items.map(\.text), ["子项一", "子项二"])
        XCTAssertEqual(maxBlockquoteDepth(in: oneLevel), 1)

        let twoLevels = blocks("""
        > 第一层
        > > 第二层
        > >
        > > ```swift
        > > let value = 1
        > > ```
        """)
        XCTAssertEqual(
            twoLevels,
            [
                .quote([
                    .paragraph("第一层"),
                    .quote([
                        .paragraph("第二层"),
                        .codeBlock(language: "swift", code: "let value = 1"),
                    ]),
                ]),
            ]
        )
        XCTAssertEqual(maxBlockquoteDepth(in: twoLevels), 2)
    }

    func testThirdLevelBlockquoteKeepsMarkersVisibleWithoutDeepening() {
        let parsed = blocks("> > > 三层文本")
        XCTAssertEqual(
            parsed,
            [.quote([.quote([.paragraph("> 三层文本")])])],
            "only the first two levels may become nested quotes"
        )
        XCTAssertEqual(maxBlockquoteDepth(in: parsed), maxMarkdownNestingDepth)
        XCTAssertEqual(paragraphTexts(in: parsed), ["> 三层文本"])
    }

    func testBlockquoteParagraphBoundaryRespectsDepthLimit() {
        let parsed = blocks("> > 第一行\n> > > 第二行")
        XCTAssertEqual(
            parsed,
            [.quote([.quote([.paragraph("第一行\n> 第二行")])])],
            "at the depth limit a `>` line must continue the paragraph, not split or recurse"
        )
        XCTAssertEqual(maxBlockquoteDepth(in: parsed), maxMarkdownNestingDepth)
    }

    // MARK: Inline formatter cache

    func testInlineFormatterRepeatedCallsReturnEquivalentCachedOutput() {
        let source = "**粗体** 与 *斜体* 与 `let x = 1` 与 [Pigeon](https://example.com)\n第二行"
        let first = MarkdownInlineFormatter.attributedString(from: source)
        let second = MarkdownInlineFormatter.attributedString(from: source)
        let third = MarkdownInlineFormatter.attributedString(from: source)
        let fresh = MarkdownInlineFormatter.uncachedAttributedString(from: source)

        XCTAssertEqual(first, fresh, "cached output must equal a fresh computation")
        XCTAssertEqual(second, first)
        XCTAssertEqual(third, first)
        XCTAssertEqual(String(first.characters), String(fresh.characters))

        var sawStrong = false
        var sawEmphasis = false
        var sawCodeStyle = false
        var sawLinkStyle = false
        var links: [String] = []
        for run in first.runs {
            if let intent = run.inlinePresentationIntent {
                if intent.contains(.stronglyEmphasized) { sawStrong = true }
                if intent.contains(.emphasized) { sawEmphasis = true }
                if intent.contains(.code) {
                    XCTAssertEqual(run.font, Font.system(.footnote, design: .monospaced))
                    sawCodeStyle = true
                }
            }
            if let link = run.link {
                links.append(link.absoluteString)
                XCTAssertEqual(run.foregroundColor, Color.accentColor)
                sawLinkStyle = true
            }
        }
        XCTAssertTrue(sawStrong)
        XCTAssertTrue(sawEmphasis)
        XCTAssertTrue(sawCodeStyle)
        XCTAssertTrue(sawLinkStyle)
        XCTAssertEqual(links, ["https://example.com"])
        XCTAssertTrue(String(first.characters).contains("\n"))
    }

    func testInlineFormatterCachesMalformedInputConsistently() {
        let malformed = "含特殊符号 <tag> & [未闭合\n第二行保持完整"
        let first = MarkdownInlineFormatter.attributedString(from: malformed)
        let second = MarkdownInlineFormatter.attributedString(from: malformed)
        let fresh = MarkdownInlineFormatter.uncachedAttributedString(from: malformed)

        XCTAssertEqual(first, fresh)
        XCTAssertEqual(second, first)
        XCTAssertEqual(String(first.characters), malformed)
        XCTAssertEqual(
            String(MarkdownInlineFormatter.plainFallback(malformed).characters),
            malformed
        )
    }

    func testInlineFormatterCacheSeparatesDistinctTexts() {
        let textA = "**甲** 与 [链接甲](https://example.com/a)"
        let textB = "**乙** 与 [链接乙](https://example.com/b)"
        let firstA = MarkdownInlineFormatter.attributedString(from: textA)
        let firstB = MarkdownInlineFormatter.attributedString(from: textB)
        let secondA = MarkdownInlineFormatter.attributedString(from: textA)
        let secondB = MarkdownInlineFormatter.attributedString(from: textB)

        XCTAssertNotEqual(firstA, firstB)
        XCTAssertEqual(
            firstA,
            MarkdownInlineFormatter.uncachedAttributedString(from: textA)
        )
        XCTAssertEqual(
            firstB,
            MarkdownInlineFormatter.uncachedAttributedString(from: textB)
        )
        XCTAssertEqual(secondA, firstA)
        XCTAssertEqual(secondB, firstB)
        XCTAssertEqual(String(firstA.characters), "甲 与 链接甲")
        XCTAssertEqual(String(firstB.characters), "乙 与 链接乙")
        XCTAssertEqual(
            firstA.runs.compactMap(\.link).map(\.absoluteString),
            ["https://example.com/a"]
        )
        XCTAssertEqual(
            firstB.runs.compactMap(\.link).map(\.absoluteString),
            ["https://example.com/b"]
        )
    }

    func testInlineCacheLimitsAreBoundedAndManyEntriesStayCorrect() {
        XCTAssertEqual(MarkdownInlineFormatter.inlineCacheCountLimit, 2048)
        XCTAssertEqual(MarkdownInlineFormatter.inlineCacheTotalCostLimit, 8 * 1024 * 1024)
        XCTAssertEqual(
            MarkdownInlineFormatter.cache.countLimit,
            MarkdownInlineFormatter.inlineCacheCountLimit
        )
        XCTAssertEqual(
            MarkdownInlineFormatter.cache.totalCostLimit,
            MarkdownInlineFormatter.inlineCacheTotalCostLimit
        )
        MarkdownInlineFormatter.cache.removeAllObjects()
        MarkdownInlineFormatter.resetCacheStatistics()

        // Exceed the configured entry count several times over so evicted
        // entries must recompute instead of returning stale or wrong output.
        let total = MarkdownInlineFormatter.inlineCacheCountLimit * 2 + 50
        func source(_ index: Int) -> String {
            "**条目 \(index)** 与 `code \(index)` 与 [链接](https://example.com/\(index))\n第 \(index) 行"
        }
        func expectedPlain(_ index: Int) -> String {
            "条目 \(index) 与 code \(index) 与 链接\n第 \(index) 行"
        }

        for index in 0..<total {
            let cached = MarkdownInlineFormatter.attributedString(from: source(index))
            XCTAssertEqual(String(cached.characters), expectedPlain(index))
            XCTAssertEqual(
                cached.runs.compactMap(\.link).map(\.absoluteString),
                ["https://example.com/\(index)"]
            )
            // Compare every 250th entry against a fresh uncached pass; the
            // evicted re-reads below compare the rest against fresh output.
            if index % 250 == 0 {
                XCTAssertEqual(
                    cached,
                    MarkdownInlineFormatter.uncachedAttributedString(from: source(index)),
                    "cache entry \(index) must equal fresh output"
                )
            }
        }

        let coldStats = MarkdownInlineFormatter.cacheStatistics()
        XCTAssertEqual(coldStats.inlineHits, 0)
        XCTAssertEqual(coldStats.inlineMisses, total)

        // Re-read entries that must have been evicted by now.
        for index in [0, 1, total - 1] {
            let reread = MarkdownInlineFormatter.attributedString(from: source(index))
            XCTAssertEqual(
                reread,
                MarkdownInlineFormatter.uncachedAttributedString(from: source(index))
            )
            XCTAssertEqual(String(reread.characters), expectedPlain(index))
            XCTAssertEqual(
                reread.runs.compactMap(\.link).map(\.absoluteString),
                ["https://example.com/\(index)"]
            )
        }
        let afterReread = MarkdownInlineFormatter.cacheStatistics()
        XCTAssertEqual(afterReread.inlineHits + afterReread.inlineMisses, total + 3)
    }
}
