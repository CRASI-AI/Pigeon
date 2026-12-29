import XCTest
import SwiftUI
@testable import PigeonKit

final class MarkdownMessageTests: XCTestCase {
    private func blocks(_ text: String) -> [MarkdownBlock] {
        MarkdownDocument.parse(text).blocks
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
}
