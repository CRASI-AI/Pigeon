import XCTest
@testable import PigeonKit

final class MessageBodyCollapsePolicyTests: XCTestCase {
    private let policy = MessageBodyCollapsePolicy.standard

    // MARK: Helpers

    private func assertCountsConsistent(
        _ preview: MessageBodyCollapsePreview,
        file: StaticString = #filePath,
        line: UInt = #line
    ) {
        XCTAssertEqual(
            preview.previewCharacters,
            preview.previewText.count,
            "previewCharacters must match previewText",
            file: file,
            line: line
        )
        XCTAssertEqual(
            preview.previewLines,
            preview.previewText.components(separatedBy: "\n").count,
            "previewLines must match previewText",
            file: file,
            line: line
        )
        XCTAssertEqual(
            preview.omittedCharacters,
            preview.totalCharacters - preview.previewCharacters,
            file: file,
            line: line
        )
        XCTAssertEqual(
            preview.omittedLines,
            preview.totalLines - preview.previewLines,
            file: file,
            line: line
        )
        if preview.isCollapsible {
            XCTAssertLessThanOrEqual(
                preview.previewCharacters,
                preview.totalCharacters,
                file: file,
                line: line
            )
            XCTAssertLessThanOrEqual(
                preview.previewLines,
                preview.totalLines,
                file: file,
                line: line
            )
        } else {
            XCTAssertEqual(preview.omittedCharacters, 0, file: file, line: line)
            XCTAssertEqual(preview.omittedLines, 0, file: file, line: line)
            XCTAssertEqual(
                preview.previewCharacters,
                preview.totalCharacters,
                file: file,
                line: line
            )
            XCTAssertEqual(preview.previewLines, preview.totalLines, file: file, line: line)
            XCTAssertFalse(preview.closesOpenCodeFence, file: file, line: line)
        }
    }

    private func fixedLine(_ index: Int, width: Int) -> String {
        let prefix = "行\(index)-"
        return prefix + String(repeating: "文", count: max(0, width - prefix.count))
    }

    private func longBody(lineCount: Int = 40, width: Int = 60) -> String {
        (0..<lineCount)
            .map { index in "第 \(index) 行：\(String(repeating: "文", count: width))" }
            .joined(separator: "\n")
    }

    private func allText(in blocks: [MarkdownBlock]) -> [String] {
        var texts: [String] = []
        for block in blocks {
            switch block {
            case .heading(_, let text):
                texts.append(text)
            case .paragraph(let text):
                texts.append(text)
            case .codeBlock(_, let code):
                texts.append(code)
            case .dispatchProposal(_, let raw):
                texts.append(raw)
            case .table(let header, _, let rows):
                texts.append(contentsOf: header)
                for row in rows {
                    texts.append(contentsOf: row)
                }
            case .quote(let inner):
                texts.append(contentsOf: allText(in: inner))
            case .list(let items):
                texts.append(contentsOf: allText(in: items))
            case .divider:
                break
            }
        }
        return texts
    }

    private func allText(in items: [MarkdownListItem]) -> [String] {
        var texts: [String] = []
        for item in items {
            texts.append(item.text)
            texts.append(contentsOf: allText(in: item.blocks))
            texts.append(contentsOf: allText(in: item.children))
        }
        return texts
    }

    private func codeBlocks(in blocks: [MarkdownBlock]) -> [(language: String?, code: String)] {
        var result: [(language: String?, code: String)] = []
        for block in blocks {
            switch block {
            case .codeBlock(let language, let code):
                result.append((language, code))
            case .quote(let inner):
                result.append(contentsOf: codeBlocks(in: inner))
            case .list(let items):
                for item in items {
                    result.append(contentsOf: codeBlocks(in: item.blocks))
                }
            default:
                break
            }
        }
        return result
    }

    private func fencedBody(
        fence: String = "```",
        language: String = "swift",
        codeLineCount: Int = 30,
        heading: String? = "# 构建记录"
    ) -> String {
        var lines: [String] = []
        if let heading {
            lines.append(heading)
            lines.append("")
        }
        lines.append("\(fence)\(language)")
        for index in 0..<codeLineCount {
            lines.append(
                "let value\(index) = \"条目\(index)\" // \(String(repeating: "说明", count: 12))"
            )
        }
        lines.append(fence)
        return lines.joined(separator: "\n")
    }

    private func quotedFenceBody(codeLineCount: Int = 30) -> String {
        var lines = ["> 说明文字", ">", "> ```swift"]
        for index in 0..<codeLineCount {
            lines.append(
                "> let value\(index) = \"条目\(index)\" // \(String(repeating: "说明", count: 12))"
            )
        }
        lines.append("> ```")
        return lines.joined(separator: "\n")
    }

    private func nestedQuotedFenceBody(codeLineCount: Int = 30) -> String {
        var lines = ["> > ```swift"]
        for index in 0..<codeLineCount {
            lines.append(
                "> > let value\(index) = \"条目\(index)\" // \(String(repeating: "说明", count: 12))"
            )
        }
        lines.append("> > ```")
        return lines.joined(separator: "\n")
    }

    private func listIndentedFenceBody(codeLineCount: Int = 30) -> String {
        var lines = ["- 施工单如下：", "  ```markdown"]
        for index in 0..<codeLineCount {
            lines.append(
                "  let value\(index) = \"条目\(index)\" // \(String(repeating: "说明", count: 12))"
            )
        }
        lines.append("  ```")
        lines.append("- 后续条目")
        return lines.joined(separator: "\n")
    }

    // MARK: Configuration

    func testStandardConfigurationMatchesFrozenContract() {
        XCTAssertEqual(policy.characterLimit, 1_500)
        XCTAssertEqual(policy.lineLimit, 18)
        XCTAssertEqual(policy.minimumSavedCharacters, 300)
        XCTAssertEqual(policy.minimumSavedLines, 6)
        XCTAssertEqual(MessageBodyCollapsePolicy.standard, MessageBodyCollapsePolicy())

        let custom = MessageBodyCollapsePolicy(
            characterLimit: 100,
            lineLimit: 5,
            minimumSavedCharacters: 20,
            minimumSavedLines: 2
        )
        XCTAssertEqual(custom.characterLimit, 100)
        XCTAssertEqual(custom.lineLimit, 5)
        XCTAssertEqual(custom.minimumSavedCharacters, 20)
        XCTAssertEqual(custom.minimumSavedLines, 2)
        XCTAssertNotEqual(custom, MessageBodyCollapsePolicy.standard)
    }

    // MARK: Eligibility

    func testEligibilityMatrixForAllListedKinds() {
        let ineligibleKinds = [
            PigeonMessageKind.chatHuman,
            PigeonMessageKind.gateCard,
            PigeonMessageKind.reportArtifact,
            PigeonMessageKind.commandDispatch,
            PigeonMessageKind.reportProgress,
        ]
        let eligibleKinds = [
            PigeonMessageKind.reportDone,
            PigeonMessageKind.reportReady,
            PigeonMessageKind.reportUnknown,
            "chat.ai",
            "report.summary",
            "assistant.markdown",
        ]
        let body = longBody()

        for kind in ineligibleKinds {
            XCTAssertFalse(
                MessageBodyCollapsePolicy.isEligible(kind: kind),
                "\(kind) must not collapse"
            )
            let result = policy.preview(for: body, kind: kind)
            XCTAssertFalse(result.isCollapsible, "\(kind) must never collapse")
            XCTAssertEqual(result.previewText, body, "\(kind) must keep its exact original body")
            XCTAssertEqual(result.totalCharacters, body.count)
            XCTAssertEqual(result.totalLines, body.components(separatedBy: "\n").count)
            XCTAssertEqual(result.previewCharacters, result.totalCharacters)
            XCTAssertEqual(result.previewLines, result.totalLines)
            XCTAssertEqual(result.omittedCharacters, 0)
            XCTAssertEqual(result.omittedLines, 0)
            XCTAssertFalse(result.closesOpenCodeFence)
            assertCountsConsistent(result)
        }

        for kind in eligibleKinds {
            XCTAssertTrue(
                MessageBodyCollapsePolicy.isEligible(kind: kind),
                "\(kind) must be eligible to collapse"
            )
            let result = policy.preview(for: body, kind: kind)
            XCTAssertTrue(result.isCollapsible, "\(kind) with a long body must collapse")
            XCTAssertLessThan(result.previewText.count, body.count)
            assertCountsConsistent(result)
        }
    }

    // MARK: Character boundaries

    func testCharacterBoundariesAtLimitAndSavingsFloor() {
        let atLimit = String(repeating: "界", count: 1_500)
        let atLimitPreview = policy.preview(for: atLimit, kind: PigeonMessageKind.reportDone)
        XCTAssertFalse(atLimitPreview.isCollapsible, "1500 characters must not trigger")
        XCTAssertEqual(atLimitPreview.previewText, atLimit)
        XCTAssertEqual(atLimitPreview.totalCharacters, 1_500)
        XCTAssertEqual(atLimitPreview.totalLines, 1)
        XCTAssertEqual(atLimitPreview.previewCharacters, 1_500)
        XCTAssertEqual(atLimitPreview.previewLines, 1)
        XCTAssertEqual(atLimitPreview.omittedCharacters, 0)
        XCTAssertEqual(atLimitPreview.omittedLines, 0)
        XCTAssertFalse(atLimitPreview.closesOpenCodeFence)
        assertCountsConsistent(atLimitPreview)

        let barelyOver = String(repeating: "界", count: 1_501)
        let barelyOverPreview = policy.preview(for: barelyOver, kind: PigeonMessageKind.reportDone)
        XCTAssertFalse(
            barelyOverPreview.isCollapsible,
            "1501 characters only saves 1 character, below the 300 minimum"
        )
        XCTAssertEqual(barelyOverPreview.previewText, barelyOver, "fallback must be exact original")
        XCTAssertEqual(barelyOverPreview.totalCharacters, 1_501)
        XCTAssertEqual(barelyOverPreview.previewCharacters, 1_501)
        XCTAssertEqual(barelyOverPreview.omittedCharacters, 0)
        XCTAssertEqual(barelyOverPreview.omittedLines, 0)
        assertCountsConsistent(barelyOverPreview)

        let collapsible = String(repeating: "界", count: 1_800)
        let collapsiblePreview = policy.preview(for: collapsible, kind: PigeonMessageKind.reportDone)
        XCTAssertTrue(collapsiblePreview.isCollapsible, "1800 characters saves 300 characters")
        XCTAssertEqual(collapsiblePreview.totalCharacters, 1_800)
        XCTAssertEqual(collapsiblePreview.totalLines, 1)
        XCTAssertEqual(collapsiblePreview.previewText, String(collapsible.prefix(1_500)))
        XCTAssertEqual(collapsiblePreview.previewCharacters, 1_500)
        XCTAssertEqual(collapsiblePreview.previewLines, 1)
        XCTAssertEqual(collapsiblePreview.omittedCharacters, 300)
        XCTAssertEqual(collapsiblePreview.omittedLines, 0)
        XCTAssertFalse(collapsiblePreview.closesOpenCodeFence)
        assertCountsConsistent(collapsiblePreview)
        XCTAssertEqual(collapsiblePreview.expandButtonTitle, "展开全文（约 1.8 千字）")
    }

    // MARK: Line boundaries

    func testLineBoundariesAtLimitAndSavingsFloor() {
        let atLimit = (0..<18).map { index in "第 \(index) 行短句" }.joined(separator: "\n")
        let atLimitPreview = policy.preview(for: atLimit, kind: PigeonMessageKind.reportDone)
        XCTAssertFalse(atLimitPreview.isCollapsible, "18 lines must not trigger")
        XCTAssertEqual(atLimitPreview.previewText, atLimit)
        XCTAssertEqual(atLimitPreview.totalLines, 18)
        XCTAssertEqual(atLimitPreview.previewLines, 18)
        XCTAssertEqual(atLimitPreview.totalCharacters, atLimit.count)
        assertCountsConsistent(atLimitPreview)

        let nineteen = (0..<19).map { index in "第 \(index) 行短句" }.joined(separator: "\n")
        let nineteenPreview = policy.preview(for: nineteen, kind: PigeonMessageKind.reportDone)
        XCTAssertFalse(
            nineteenPreview.isCollapsible,
            "19 short lines save only 1 line and far fewer than 300 characters"
        )
        XCTAssertEqual(nineteenPreview.previewText, nineteen, "fallback must be exact original")
        XCTAssertEqual(nineteenPreview.totalLines, 19)
        XCTAssertEqual(nineteenPreview.previewLines, 19)
        XCTAssertEqual(nineteenPreview.omittedLines, 0)
        XCTAssertEqual(nineteenPreview.omittedCharacters, 0)
        assertCountsConsistent(nineteenPreview)

        let twentyFour = (0..<24).map { index in "第 \(index) 行短句" }.joined(separator: "\n")
        let twentyFourPreview = policy.preview(for: twentyFour, kind: PigeonMessageKind.reportDone)
        XCTAssertTrue(twentyFourPreview.isCollapsible, "24 short lines saves 6 lines")
        let expectedExcerpt = twentyFour.components(separatedBy: "\n").prefix(18).joined(separator: "\n")
        XCTAssertEqual(twentyFourPreview.previewText, expectedExcerpt)
        XCTAssertEqual(twentyFourPreview.totalLines, 24)
        XCTAssertEqual(twentyFourPreview.previewLines, 18)
        XCTAssertEqual(twentyFourPreview.omittedLines, 6)
        XCTAssertEqual(twentyFourPreview.totalCharacters, twentyFour.count)
        XCTAssertEqual(
            twentyFourPreview.omittedCharacters,
            twentyFour.count - expectedExcerpt.count
        )
        XCTAssertFalse(twentyFourPreview.closesOpenCodeFence)
        assertCountsConsistent(twentyFourPreview)
    }

    // MARK: Line-boundary preview safety

    func testPreviewCutsAtLastNewlineInsteadOfHalfLine() {
        let lines = (0..<25).map { index in fixedLine(index, width: 100) }
        let body = lines.joined(separator: "\n")
        let preview = policy.preview(for: body, kind: PigeonMessageKind.reportDone)

        XCTAssertTrue(preview.isCollapsible)
        let expectedExcerpt = lines.prefix(14).joined(separator: "\n")
        XCTAssertEqual(preview.previewText, expectedExcerpt)
        XCTAssertEqual(preview.previewCharacters, 1_413)
        XCTAssertEqual(preview.previewLines, 14)
        XCTAssertEqual(preview.totalCharacters, body.count)
        XCTAssertEqual(preview.totalLines, 25)
        XCTAssertEqual(
            preview.omittedCharacters,
            body.count - expectedExcerpt.count
        )
        XCTAssertEqual(preview.omittedLines, 11)
        XCTAssertFalse(preview.closesOpenCodeFence)

        let excerptLines = preview.previewText.components(separatedBy: "\n")
        XCTAssertEqual(excerptLines.count, 14)
        for line in excerptLines {
            XCTAssertEqual(line.count, 100, "no line may be cut mid-way")
        }
        XCTAssertFalse(
            preview.previewText.contains(String(lines[14])),
            "the 15th line must not be partially included"
        )
        XCTAssertLessThanOrEqual(preview.previewCharacters, policy.characterLimit)
        XCTAssertLessThanOrEqual(preview.previewLines, policy.lineLimit)
        assertCountsConsistent(preview)
    }

    func testSingleLongLineFallsBackToCharacterPrefix() {
        let body = String(repeating: "长", count: 2_000)
        let preview = policy.preview(for: body, kind: PigeonMessageKind.reportDone)
        XCTAssertTrue(preview.isCollapsible)
        XCTAssertEqual(preview.previewText, String(body.prefix(1_500)))
        XCTAssertEqual(preview.previewCharacters, 1_500)
        XCTAssertEqual(preview.previewLines, 1)
        XCTAssertEqual(preview.totalCharacters, 2_000)
        XCTAssertEqual(preview.totalLines, 1)
        XCTAssertEqual(preview.omittedCharacters, 500)
        XCTAssertEqual(preview.omittedLines, 0)
        XCTAssertFalse(preview.closesOpenCodeFence)
        assertCountsConsistent(preview)

        // A newline at index 0 is the only newline in the clipped prefix, so
        // the clipped prefix is kept whole instead of being cut to empty.
        let leadingNewlineBody = "\n" + String(repeating: "长", count: 2_000)
        let leadingNewlinePreview = policy.preview(
            for: leadingNewlineBody,
            kind: PigeonMessageKind.reportDone
        )
        XCTAssertTrue(leadingNewlinePreview.isCollapsible)
        XCTAssertEqual(
            leadingNewlinePreview.previewText,
            String(leadingNewlineBody.prefix(1_500))
        )
        XCTAssertEqual(leadingNewlinePreview.previewCharacters, 1_500)
        XCTAssertEqual(leadingNewlinePreview.previewLines, 2)
        XCTAssertEqual(leadingNewlinePreview.totalCharacters, 2_001)
        XCTAssertEqual(leadingNewlinePreview.totalLines, 2)
        XCTAssertEqual(leadingNewlinePreview.omittedCharacters, 501)
        XCTAssertEqual(leadingNewlinePreview.omittedLines, 0)
        assertCountsConsistent(leadingNewlinePreview)
    }

    // MARK: Fenced code blocks

    func testPreviewEndingInsideBacktickFenceClosesIt() {
        let body = fencedBody()
        let preview = policy.preview(for: body, kind: PigeonMessageKind.reportDone)
        XCTAssertTrue(preview.isCollapsible)
        XCTAssertTrue(preview.closesOpenCodeFence)
        XCTAssertTrue(preview.previewText.hasSuffix("\n```"))
        XCTAssertEqual(preview.previewLines, 19)
        XCTAssertLessThanOrEqual(
            preview.previewCharacters,
            policy.characterLimit + 4,
            "only the synthetic closing fence may exceed the character cap"
        )
        XCTAssertLessThanOrEqual(preview.previewLines, policy.lineLimit + 1)
        assertCountsConsistent(preview)

        let document = MarkdownDocument.parse(preview.previewText)
        XCTAssertEqual(document.blocks.count, 2)
        guard case .heading(let level, let headingText) = document.blocks.first,
              case .codeBlock(let language, let code) = document.blocks.last else {
            return XCTFail("unexpected preview parse: \(document.blocks)")
        }
        XCTAssertEqual(level, 1)
        XCTAssertEqual(headingText, "构建记录")
        XCTAssertEqual(language, "swift")
        XCTAssertEqual(code.components(separatedBy: "\n").count, 15)
        XCTAssertFalse(code.contains("```"))
        XCTAssertTrue(
            allText(in: document.blocks).allSatisfy { text in !text.contains("```") },
            "the synthetic closing fence must not leak into visible content"
        )
    }

    func testPreviewEndingInsideTildeFenceClosesWithMatchingRun() {
        for fence in ["~~~", "~~~~"] {
            let body = fencedBody(fence: fence, language: "text")
            let preview = policy.preview(for: body, kind: PigeonMessageKind.reportDone)
            XCTAssertTrue(preview.isCollapsible)
            XCTAssertTrue(preview.closesOpenCodeFence, "\(fence) fence must be detected")
            XCTAssertTrue(
                preview.previewText.hasSuffix("\n\(fence)"),
                "closing fence must repeat the opening run count for \(fence)"
            )
            XCTAssertEqual(preview.previewLines, 19)
            assertCountsConsistent(preview)

            let document = MarkdownDocument.parse(preview.previewText)
            let parsedCode = codeBlocks(in: document.blocks)
            XCTAssertEqual(parsedCode.count, 1)
            XCTAssertEqual(parsedCode.first?.language, "text")
            XCTAssertEqual(
                parsedCode.first?.code.components(separatedBy: "\n").count,
                15
            )
            XCTAssertTrue(
                allText(in: document.blocks).allSatisfy { text in !text.contains(fence) },
                "the synthetic closing fence must not leak into visible content"
            )
        }
    }

    func testAlreadyClosedFenceDoesNotAppendAnotherClosure() {
        var lines = ["# 已闭合代码块", "", "```swift", "let first = 1", "let second = 2", "```", ""]
        for index in 0..<24 {
            lines.append("第 \(index) 段说明：\(String(repeating: "文", count: 20))")
        }
        let body = lines.joined(separator: "\n")
        let preview = policy.preview(for: body, kind: PigeonMessageKind.reportDone)
        XCTAssertTrue(preview.isCollapsible)
        XCTAssertFalse(preview.closesOpenCodeFence)
        XCTAssertEqual(preview.previewLines, 18)

        let expectedExcerpt = lines.prefix(18).joined(separator: "\n")
        XCTAssertEqual(preview.previewText, expectedExcerpt)
        XCTAssertFalse(preview.previewText.hasSuffix("```"))
        assertCountsConsistent(preview)

        let document = MarkdownDocument.parse(preview.previewText)
        XCTAssertEqual(document.blocks.first, .heading(level: 1, text: "已闭合代码块"))
        let parsedCode = codeBlocks(in: document.blocks)
        XCTAssertEqual(parsedCode.count, 1, "a closed fence must not gain an extra code block")
        XCTAssertEqual(parsedCode.first?.language, "swift")
        XCTAssertEqual(parsedCode.first?.code, "let first = 1\nlet second = 2")
        XCTAssertTrue(
            allText(in: document.blocks).allSatisfy { text in !text.contains("```") }
        )
    }

    func testBlockquoteFenceClosurePreservesQuotePrefix() {
        let body = quotedFenceBody()
        let preview = policy.preview(for: body, kind: PigeonMessageKind.reportDone)
        XCTAssertTrue(preview.isCollapsible)
        XCTAssertTrue(preview.closesOpenCodeFence)
        XCTAssertTrue(preview.previewText.hasSuffix("\n> ```"))
        XCTAssertEqual(preview.previewLines, 19)
        assertCountsConsistent(preview)

        let document = MarkdownDocument.parse(preview.previewText)
        guard document.blocks.count == 1, case .quote(let quoted) = document.blocks[0] else {
            return XCTFail("unexpected quoted preview parse: \(document.blocks)")
        }
        let parsedCode = codeBlocks(in: quoted)
        XCTAssertEqual(parsedCode.count, 1)
        XCTAssertEqual(parsedCode.first?.language, "swift")
        XCTAssertEqual(parsedCode.first?.code.components(separatedBy: "\n").count, 15)
        XCTAssertFalse(
            allText(in: quoted).contains { text in text.contains("```") },
            "no stray fence text may remain in the quoted preview"
        )
    }

    func testNestedBlockquoteFenceClosurePreservesBothQuoteMarkers() {
        let body = nestedQuotedFenceBody()
        let preview = policy.preview(for: body, kind: PigeonMessageKind.reportDone)
        XCTAssertTrue(preview.isCollapsible)
        XCTAssertTrue(preview.closesOpenCodeFence)
        XCTAssertTrue(preview.previewText.hasSuffix("\n> > ```"))
        assertCountsConsistent(preview)

        let document = MarkdownDocument.parse(preview.previewText)
        guard document.blocks.count == 1,
              case .quote(let outer) = document.blocks[0],
              outer.count == 1,
              case .quote(let inner) = outer[0] else {
            return XCTFail("unexpected nested quote preview parse: \(document.blocks)")
        }
        let parsedCode = codeBlocks(in: inner)
        XCTAssertEqual(parsedCode.count, 1)
        XCTAssertEqual(parsedCode.first?.language, "swift")
        XCTAssertFalse(
            allText(in: inner).contains { text in text.contains("```") }
        )
    }

    func testListIndentedFenceClosurePreservesIndentPrefix() {
        let body = listIndentedFenceBody()
        let preview = policy.preview(for: body, kind: PigeonMessageKind.reportDone)
        XCTAssertTrue(preview.isCollapsible)
        XCTAssertTrue(preview.closesOpenCodeFence)
        XCTAssertTrue(preview.previewText.hasSuffix("\n  ```"))
        XCTAssertEqual(preview.previewLines, 19)
        assertCountsConsistent(preview)

        let document = MarkdownDocument.parse(preview.previewText)
        guard document.blocks.count == 1, case .list(let items) = document.blocks[0] else {
            return XCTFail("unexpected list preview parse: \(document.blocks)")
        }
        XCTAssertEqual(items.count, 1)
        XCTAssertEqual(items[0].text, "施工单如下：")
        let parsedCode = codeBlocks(in: items[0].blocks)
        XCTAssertEqual(parsedCode.count, 1)
        XCTAssertEqual(parsedCode.first?.language, "markdown")
        XCTAssertEqual(
            parsedCode.first?.code.components(separatedBy: "\n").count,
            16
        )
        XCTAssertFalse(
            allText(in: document.blocks).contains { text in text.contains("```") },
            "list-indented closing fence must not leave a stray paragraph"
        )
    }

    func testFenceClosureErodingSavingsFallsBackToExactOriginal() {
        let body = (["```"] + Array(repeating: "a", count: 17) + ["last"]).joined(separator: "\n")
        XCTAssertEqual(body.count, 42)
        let preview = policy.preview(for: body, kind: PigeonMessageKind.reportDone)
        XCTAssertFalse(
            preview.isCollapsible,
            "the closure adds a line and erodes the tiny 1-character saving"
        )
        XCTAssertEqual(preview.previewText, body, "fallback must be the exact original")
        XCTAssertEqual(preview.totalCharacters, 42)
        XCTAssertEqual(preview.totalLines, 19)
        XCTAssertEqual(preview.previewCharacters, 42)
        XCTAssertEqual(preview.previewLines, 19)
        XCTAssertEqual(preview.omittedCharacters, 0)
        XCTAssertEqual(preview.omittedLines, 0)
        XCTAssertFalse(preview.closesOpenCodeFence)
        assertCountsConsistent(preview)
    }

    // MARK: Immutability and newline normalization

    func testOriginalTextIsUntouchedAndCRLFIsNormalized() {
        let lines = (0..<30).map { index in
            "第 \(index) 行：\(String(repeating: "段", count: 50))"
        }
        let crlfBody = lines.joined(separator: "\r\n")
        let snapshot = crlfBody
        let normalized = lines.joined(separator: "\n")
        let preview = policy.preview(for: crlfBody, kind: PigeonMessageKind.reportDone)

        XCTAssertEqual(crlfBody, snapshot, "policy must never mutate its input")
        XCTAssertTrue(preview.isCollapsible)
        XCTAssertEqual(preview.totalCharacters, normalized.count)
        XCTAssertEqual(preview.totalLines, 30)
        XCTAssertFalse(preview.previewText.contains("\r"))
        XCTAssertEqual(
            preview.previewText,
            lines.prefix(18).joined(separator: "\n")
        )
        XCTAssertEqual(preview.previewLines, 18)
        XCTAssertEqual(preview.previewCharacters, preview.previewText.count)
        XCTAssertEqual(
            preview.omittedCharacters,
            preview.totalCharacters - preview.previewCharacters
        )
        XCTAssertEqual(preview.omittedLines, 12)
        assertCountsConsistent(preview)

        let crOnlyPreview = policy.preview(
            for: lines.joined(separator: "\r"),
            kind: PigeonMessageKind.reportDone
        )
        XCTAssertEqual(crOnlyPreview.totalLines, 30)
        XCTAssertFalse(crOnlyPreview.previewText.contains("\r"))
        assertCountsConsistent(crOnlyPreview)

        // A short CRLF body is not triggered and must round-trip byte-for-byte.
        let shortCRLF = ["第一行", "第二行", "第三行"].joined(separator: "\r\n")
        let shortPreview = policy.preview(for: shortCRLF, kind: PigeonMessageKind.reportDone)
        XCTAssertFalse(shortPreview.isCollapsible)
        XCTAssertEqual(shortPreview.previewText, shortCRLF)
        XCTAssertEqual(shortPreview.totalCharacters, 11)
        XCTAssertEqual(shortPreview.totalLines, 3)
        XCTAssertEqual(shortPreview.previewCharacters, shortPreview.totalCharacters)
        XCTAssertEqual(shortPreview.previewLines, 3)
        assertCountsConsistent(shortPreview)
    }

    // MARK: Button titles

    func testExpandAndCollapseButtonTitles() {
        let bigBody = String(repeating: "字", count: 58_700)
        let bigPreview = policy.preview(for: bigBody, kind: PigeonMessageKind.reportDone)
        XCTAssertTrue(bigPreview.isCollapsible)
        XCTAssertEqual(bigPreview.totalCharacters, 58_700)
        XCTAssertEqual(bigPreview.expandButtonTitle, "展开全文（约 58.7 千字）")
        XCTAssertEqual(bigPreview.collapseButtonTitle, "收起")

        let twoThousand = String(repeating: "字", count: 2_000)
        let twoThousandPreview = policy.preview(for: twoThousand, kind: PigeonMessageKind.reportDone)
        XCTAssertTrue(twoThousandPreview.isCollapsible)
        XCTAssertEqual(twoThousandPreview.expandButtonTitle, "展开全文（约 2.0 千字）")

        let atLimit = String(repeating: "字", count: 1_500)
        let atLimitPreview = policy.preview(for: atLimit, kind: PigeonMessageKind.reportDone)
        XCTAssertFalse(atLimitPreview.isCollapsible)
        XCTAssertEqual(atLimitPreview.expandButtonTitle, "展开全文（约 1.5 千字）")
        XCTAssertEqual(atLimitPreview.collapseButtonTitle, "收起")
    }
}
