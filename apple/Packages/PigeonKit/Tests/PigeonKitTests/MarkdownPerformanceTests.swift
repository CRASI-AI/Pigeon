import XCTest
@testable import PigeonKit

final class MarkdownPerformanceTests: XCTestCase {
    // MARK: Helpers

    private func renderedBodies(for messages: [MessageView]) -> [PigeonRenderedMessageBody] {
        messages.map { message in MessagePresentation.renderedBody(for: message) }
    }

    private func previews(
        for messages: [MessageView],
        renderedBodies: [PigeonRenderedMessageBody]
    ) -> [MessageBodyCollapsePreview] {
        messages.indices.map { index in
            MessageBodyCollapsePolicy.standard.preview(
                for: renderedBodies[index].text,
                kind: messages[index].kind
            )
        }
    }

    private func eligibleIndices(for messages: [MessageView]) -> [Int] {
        messages.indices.filter { index in
            MessageBodyCollapsePolicy.isEligible(kind: messages[index].kind)
        }
    }

    private func clearMarkdownCaches() {
        MarkdownDocument.parseCache.removeAllObjects()
        MarkdownInlineFormatter.cache.removeAllObjects()
        MarkdownDocument.resetCacheStatistics()
    }

    private func milliseconds(_ duration: Duration) -> Double {
        let components = duration.components
        return Double(components.seconds) * 1_000.0
            + Double(components.attoseconds) / 1_000_000_000_000_000.0
    }

    private func format(_ value: Double, decimals: Int = 1) -> String {
        String(
            format: "%.\(decimals)f",
            locale: Locale(identifier: "en_US_POSIX"),
            value
        )
    }

    private func allBlockText(in blocks: [MarkdownBlock]) -> [String] {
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
                texts.append(contentsOf: allBlockText(in: inner))
            case .list(let items):
                texts.append(contentsOf: allBlockText(in: items))
            case .divider:
                break
            }
        }
        return texts
    }

    private func allBlockText(in items: [MarkdownListItem]) -> [String] {
        var texts: [String] = []
        for item in items {
            texts.append(item.text)
            texts.append(contentsOf: allBlockText(in: item.blocks))
            texts.append(contentsOf: allBlockText(in: item.children))
        }
        return texts
    }

    // MARK: Volume and preview-only parsing

    func testFirstFrameVolumeReductionAndPreviewOnlyParsing() {
        let messages = MarkdownPayloadFixture.makeMessages()
        XCTAssertEqual(messages.count, MarkdownPayloadFixture.messageCount)
        let bodies = renderedBodies(for: messages)
        let previews = previews(for: messages, renderedBodies: bodies)
        let eligible = eligibleIndices(for: messages)
        let newestStart = messages.count - MarkdownPayloadFixture.newestWindowSize

        var fullCharacters = 0
        var previewCharacters = 0
        var fullBytes = 0
        var previewBytes = 0
        var windowFullCharacters = 0
        var windowPreviewCharacters = 0
        var windowFullBytes = 0
        var windowPreviewBytes = 0
        var parseInputs: [String] = []
        var longReportBytes: [Int: Int] = [:]
        var longReportCount = 0
        var longReportsOverFiveKB = 0
        var shortMessageCount = 0

        for index in messages.indices {
            let message = messages[index]
            let renderedBody = bodies[index]
            let preview = previews[index]
            if let reportNumber = MarkdownPayloadFixture.reportNumber(for: message) {
                longReportCount += 1
                XCTAssertTrue(preview.isCollapsible, "long report \(reportNumber) must collapse")
                XCTAssertGreaterThan(
                    renderedBody.text.utf8.count,
                    5 * 1024,
                    "long report \(reportNumber) must exceed 5 KB"
                )
                if renderedBody.text.utf8.count > 5 * 1024 {
                    longReportsOverFiveKB += 1
                }
                let longBytes = renderedBody.text.utf8.count
                longReportBytes[reportNumber] = longBytes
                XCTAssertEqual(preview.totalCharacters, renderedBody.text.count)
                XCTAssertLessThanOrEqual(
                    preview.previewCharacters,
                    MessageBodyCollapsePolicy.standard.characterLimit + 8
                )
                XCTAssertLessThanOrEqual(
                    preview.previewLines,
                    MessageBodyCollapsePolicy.standard.lineLimit + 1
                )
                if reportNumber == 25 {
                    XCTAssertTrue(
                        preview.closesOpenCodeFence,
                        "the code-first report preview must close its open fence"
                    )
                    XCTAssertTrue(preview.previewText.hasSuffix("\n```"))
                } else {
                    XCTAssertFalse(preview.closesOpenCodeFence)
                }

                // The hidden tail must never reach the preview or a parsed document.
                let tailMarker = MarkdownPayloadFixture.tailMarker(forReportNumber: reportNumber)
                XCTAssertFalse(
                    preview.previewText.contains(tailMarker),
                    "report \(reportNumber) preview must not contain its hidden tail"
                )
                XCTAssertFalse(
                    preview.previewText.contains("复核补充（报告 \(reportNumber)）"),
                    "report \(reportNumber) preview must not contain the filler tail"
                )
                // Full-fidelity helpers still carry the complete original body.
                XCTAssertTrue(MessagePresentation.rawBodyText(for: message).contains(tailMarker))
                XCTAssertTrue(MessagePresentation.fallbackText(for: message).contains(tailMarker))
            } else {
                shortMessageCount += 1
                XCTAssertFalse(
                    preview.isCollapsible,
                    "short message \(index + 1) must stay expanded"
                )
                XCTAssertEqual(preview.previewText, renderedBody.text)
                XCTAssertLessThanOrEqual(renderedBody.text.count, 1_500)
                XCTAssertLessThanOrEqual(
                    renderedBody.text.components(separatedBy: "\n").count,
                    18
                )
            }

            guard MessageBodyCollapsePolicy.isEligible(kind: message.kind) else {
                XCTAssertFalse(preview.isCollapsible)
                continue
            }
            fullCharacters += renderedBody.text.count
            previewCharacters += preview.previewText.count
            fullBytes += renderedBody.text.utf8.count
            previewBytes += preview.previewText.utf8.count
            parseInputs.append(preview.previewText)
            if index >= newestStart {
                windowFullCharacters += renderedBody.text.count
                windowPreviewCharacters += preview.previewText.count
                windowFullBytes += renderedBody.text.utf8.count
                windowPreviewBytes += preview.previewText.utf8.count
            }
        }

        // Fixture shape: 11 long reports (one 58.7 KB, one 36.0 KB, nine more
        // over 5 KB) inside the newest 12 messages, plus 14 short messages.
        XCTAssertEqual(longReportCount, MarkdownPayloadFixture.longReportMessageCount)
        XCTAssertEqual(longReportCount, 11)
        XCTAssertEqual(longReportsOverFiveKB, 11)
        XCTAssertEqual(shortMessageCount, 14)
        let newestMessages = Array(messages[newestStart...])
        XCTAssertEqual(newestMessages.count, 12)
        let newestLongReports = newestMessages.filter { message in
            MarkdownPayloadFixture.reportNumber(for: message) != nil
        }
        XCTAssertEqual(newestLongReports.count, 11, "all long reports must sit in the newest window")

        let totalRenderedBytes = bodies.reduce(0) { total, body in
            total + body.text.utf8.count
        }
        let totalLongBytes = longReportBytes.values.reduce(0) { total, bytes in
            total + bytes
        }
        let bigReportBytes = longReportBytes[15] ?? 0
        let secondReportBytes = longReportBytes[18] ?? 0
        XCTAssertEqual(bigReportBytes, MarkdownPayloadFixture.bigReportBytes)
        XCTAssertEqual(secondReportBytes, MarkdownPayloadFixture.secondReportBytes)
        XCTAssertGreaterThanOrEqual(totalLongBytes, 190_000)
        XCTAssertGreaterThanOrEqual(totalRenderedBytes, 196_000)
        XCTAssertLessThanOrEqual(totalRenderedBytes, 206_000)
        print(
            "[perf-switch] fixture bytes=\(totalRenderedBytes) longBytes=\(totalLongBytes) "
                + "report15Bytes=\(bigReportBytes) report18Bytes=\(secondReportBytes) "
                + "longReportsOver5KB=\(longReportsOverFiveKB) newestWindow=\(newestMessages.count)"
        )

        // Full eligible body characters versus the collapsed preview volume.
        XCTAssertGreaterThan(fullCharacters, 0)
        XCTAssertGreaterThan(fullBytes, 0)
        let exactRatio = Double(previewCharacters) / Double(fullCharacters)
        let characterReduction = 1.0 - exactRatio
        let byteReduction = 1.0 - Double(previewBytes) / Double(fullBytes)
        print(
            "[perf-switch] volume fullChars=\(fullCharacters) previewChars=\(previewCharacters) "
                + "ratio=\(format(exactRatio, decimals: 4)) reduction=\(format(characterReduction * 100, decimals: 2))% "
                + "fullBytes=\(fullBytes) previewBytes=\(previewBytes) "
                + "byteReduction=\(format(byteReduction * 100, decimals: 2))%"
        )
        let windowCharacterReduction = 1.0 - Double(windowPreviewCharacters) / Double(windowFullCharacters)
        let windowByteReduction = 1.0 - Double(windowPreviewBytes) / Double(windowFullBytes)
        print(
            "[perf-switch] windowVolume window=\(newestMessages.count) "
                + "fullChars=\(windowFullCharacters) previewChars=\(windowPreviewCharacters) "
                + "reduction=\(format(windowCharacterReduction * 100, decimals: 2))% "
                + "fullBytes=\(windowFullBytes) previewBytes=\(windowPreviewBytes) "
                + "byteReduction=\(format(windowByteReduction * 100, decimals: 2))%"
        )
        XCTAssertLessThanOrEqual(exactRatio, 0.20)
        XCTAssertGreaterThanOrEqual(characterReduction, 0.80)
        XCTAssertGreaterThanOrEqual(byteReduction, 0.80)
        XCTAssertGreaterThanOrEqual(windowCharacterReduction, 0.80)
        XCTAssertGreaterThanOrEqual(windowByteReduction, 0.80)

        // Inline chunk inventory of the collapsed previews: more than the old
        // 256-entry cache, comfortably fewer than the new 2048-entry cache.
        var allChunks: [String] = []
        var windowChunks: [String] = []
        for index in eligible {
            let chunks = MarkdownPayloadFixture.inlineChunks(
                inText: previews[index].previewText
            )
            allChunks.append(contentsOf: chunks)
            if index >= newestStart {
                windowChunks.append(contentsOf: chunks)
            }
        }
        let uniqueChunks = Set(allChunks)
        let uniqueWindowChunks = Set(windowChunks)
        print(
            "[perf-switch] previewChunks total=\(allChunks.count) unique=\(uniqueChunks.count) "
                + "newestWindowUnique=\(uniqueWindowChunks.count)"
        )
        XCTAssertEqual(
            uniqueChunks.count,
            allChunks.count,
            "preview inline chunks must be unique so the cold pass is all misses"
        )
        XCTAssertGreaterThan(uniqueChunks.count, 256, "the old 256-entry cache must thrash")
        XCTAssertLessThanOrEqual(uniqueChunks.count, 2048, "the new cache must hold every preview chunk")
        XCTAssertGreaterThan(uniqueWindowChunks.count, 256)
        XCTAssertLessThanOrEqual(uniqueWindowChunks.count, 2048)

        // Simulate the collapsed first frame: clear the caches, then parse
        // exactly the display text each Markdown row hands to the renderer.
        clearMarkdownCaches()
        var parseIndexByMessage: [Int: Int] = [:]
        var parsedDocuments: [MarkdownDocument] = []
        var parsedCharacters = 0
        var parsedBytes = 0
        for parsePosition in parseInputs.indices {
            let input = parseInputs[parsePosition]
            parseIndexByMessage[eligible[parsePosition]] = parsePosition
            parsedCharacters += input.count
            parsedBytes += input.utf8.count
            parsedDocuments.append(MarkdownDocument.parse(input))
        }
        let parseStats = MarkdownDocument.cacheStatistics()
        XCTAssertEqual(parseStats.parseMisses, parseInputs.count)
        XCTAssertEqual(parseStats.parseHits, 0)
        XCTAssertEqual(parsedCharacters, previewCharacters)
        XCTAssertEqual(parsedBytes, previewBytes)
        let parseCharacterReduction = 1.0 - Double(parsedCharacters) / Double(fullCharacters)
        let parseByteReduction = 1.0 - Double(parsedBytes) / Double(fullBytes)
        print(
            "[perf-switch] parseVolume fullChars=\(fullCharacters) parsedChars=\(parsedCharacters) "
                + "reduction=\(format(parseCharacterReduction * 100, decimals: 2))% "
                + "fullBytes=\(fullBytes) parsedBytes=\(parsedBytes) "
                + "byteReduction=\(format(parseByteReduction * 100, decimals: 2))%"
        )
        XCTAssertGreaterThanOrEqual(parseCharacterReduction, 0.80)
        XCTAssertGreaterThanOrEqual(parseByteReduction, 0.80)

        // Collapsed long reports were parsed from their preview text only; no
        // hidden tail ever appears in a parsed document.
        for index in eligible {
            let message = messages[index]
            guard let reportNumber = MarkdownPayloadFixture.reportNumber(for: message),
                  let parsePosition = parseIndexByMessage[index] else {
                continue
            }
            let preview = previews[index]
            XCTAssertEqual(parseInputs[parsePosition], preview.previewText)
            XCTAssertNotEqual(parseInputs[parsePosition], bodies[index].text)
            let document = parsedDocuments[parsePosition]
            XCTAssertLessThan(document.blocks.count, 20)
            let parsedText = allBlockText(in: document.blocks).joined(separator: "\n")
            let tailMarker = MarkdownPayloadFixture.tailMarker(forReportNumber: reportNumber)
            XCTAssertFalse(
                parsedText.contains(tailMarker),
                "report \(reportNumber) parse must never see the hidden tail"
            )
            XCTAssertFalse(parsedText.contains("复核补充（报告 \(reportNumber)）"))
        }
    }

    // MARK: Cold timings

    func testColdFullBodyVersusCollapsedPreviewTimings() {
        let messages = MarkdownPayloadFixture.makeMessages()
        let bodies = renderedBodies(for: messages)
        let eligible = eligibleIndices(for: messages)
        let newestStart = messages.count - MarkdownPayloadFixture.newestWindowSize
        let windowEligible = eligible.filter { index in index >= newestStart }

        let clock = ContinuousClock()

        // Policy planning for all 25 rows (one preview call per row).
        var previews: [MessageBodyCollapsePreview] = []
        let planningDuration = clock.measure {
            previews = messages.indices.map { index in
                MessageBodyCollapsePolicy.standard.preview(
                    for: bodies[index].text,
                    kind: messages[index].kind
                )
            }
        }

        // Cold full-body pass: parse every eligible full body, then
        // inline-format every chunk the renderer would format.
        clearMarkdownCaches()
        var fullDocuments: [MarkdownDocument] = []
        let fullParseDuration = clock.measure {
            for index in eligible {
                fullDocuments.append(MarkdownDocument.parse(bodies[index].text))
            }
        }
        var fullChunkCount = 0
        let fullInlineDuration = clock.measure {
            for document in fullDocuments {
                let chunks = MarkdownPayloadFixture.inlineChunks(in: document)
                fullChunkCount += chunks.count
                for chunk in chunks {
                    _ = MarkdownInlineFormatter.attributedString(from: chunk)
                }
            }
        }
        let fullStats = MarkdownInlineFormatter.cacheStatistics()

        // Cold collapsed-preview pass: the same pipeline over preview text.
        clearMarkdownCaches()
        var previewDocuments: [MarkdownDocument] = []
        let previewParseDuration = clock.measure {
            for index in eligible {
                previewDocuments.append(
                    MarkdownDocument.parse(previews[index].previewText)
                )
            }
        }
        var previewChunkCount = 0
        let previewInlineDuration = clock.measure {
            for document in previewDocuments {
                let chunks = MarkdownPayloadFixture.inlineChunks(in: document)
                previewChunkCount += chunks.count
                for chunk in chunks {
                    _ = MarkdownInlineFormatter.attributedString(from: chunk)
                }
            }
        }
        let previewStats = MarkdownInlineFormatter.cacheStatistics()

        // End-to-end first frame for the newest-12 window: policy planning +
        // cold preview parse + cold preview inline formatting.
        var windowPreviews: [MessageBodyCollapsePreview] = []
        let windowPlanningDuration = clock.measure {
            windowPreviews = windowEligible.map { index in
                MessageBodyCollapsePolicy.standard.preview(
                    for: bodies[index].text,
                    kind: messages[index].kind
                )
            }
        }
        XCTAssertEqual(
            windowPreviews,
            windowEligible.map { index in previews[index] }
        )

        clearMarkdownCaches()
        var windowPreviewDocuments: [MarkdownDocument] = []
        let windowPreviewParseDuration = clock.measure {
            for index in windowEligible {
                windowPreviewDocuments.append(
                    MarkdownDocument.parse(previews[index].previewText)
                )
            }
        }
        let windowPreviewInlineDuration = clock.measure {
            for document in windowPreviewDocuments {
                for chunk in MarkdownPayloadFixture.inlineChunks(in: document) {
                    _ = MarkdownInlineFormatter.attributedString(from: chunk)
                }
            }
        }

        // Full-body first frame for the same window (the pre-collapse path).
        clearMarkdownCaches()
        var windowFullDocuments: [MarkdownDocument] = []
        let windowFullParseDuration = clock.measure {
            for index in windowEligible {
                windowFullDocuments.append(
                    MarkdownDocument.parse(bodies[index].text)
                )
            }
        }
        let windowFullInlineDuration = clock.measure {
            for document in windowFullDocuments {
                for chunk in MarkdownPayloadFixture.inlineChunks(in: document) {
                    _ = MarkdownInlineFormatter.attributedString(from: chunk)
                }
            }
        }

        let fullParseMs = milliseconds(fullParseDuration)
        let previewParseMs = milliseconds(previewParseDuration)
        let fullInlineMs = milliseconds(fullInlineDuration)
        let previewInlineMs = milliseconds(previewInlineDuration)
        let planningMs = milliseconds(planningDuration)
        let windowPlanMs = milliseconds(windowPlanningDuration)
        let windowPreviewParseMs = milliseconds(windowPreviewParseDuration)
        let windowPreviewInlineMs = milliseconds(windowPreviewInlineDuration)
        let windowFullParseMs = milliseconds(windowFullParseDuration)
        let windowFullInlineMs = milliseconds(windowFullInlineDuration)
        let windowPreviewFirstFrameMs = windowPlanMs + windowPreviewParseMs + windowPreviewInlineMs
        let windowFullFirstFrameMs = windowPlanMs + windowFullParseMs + windowFullInlineMs

        let fullChars = eligible.reduce(0) { total, index in
            total + bodies[index].text.count
        }
        let previewChars = eligible.reduce(0) { total, index in
            total + previews[index].previewText.count
        }
        let reduction = 1.0 - Double(previewChars) / Double(fullChars)
        print(
            "[perf-switch] fullChars=\(fullChars) previewChars=\(previewChars) "
                + "reduction=\(format(reduction * 100, decimals: 2))% "
                + "fullParseMs=\(format(fullParseMs, decimals: 2)) previewParseMs=\(format(previewParseMs, decimals: 2)) "
                + "fullInlineMs=\(format(fullInlineMs, decimals: 2)) previewInlineMs=\(format(previewInlineMs, decimals: 2)) "
                + "previewPlanMs=\(format(planningMs, decimals: 2))"
        )
        print(
            "[perf-switch] window=\(MarkdownPayloadFixture.newestWindowSize) "
                + "fullFirstFrameMs=\(format(windowFullFirstFrameMs, decimals: 2)) "
                + "previewFirstFrameMs=\(format(windowPreviewFirstFrameMs, decimals: 2)) "
                + "windowPlanMs=\(format(windowPlanMs, decimals: 2)) "
                + "windowFullParseMs=\(format(windowFullParseMs, decimals: 2)) "
                + "windowFullInlineMs=\(format(windowFullInlineMs, decimals: 2)) "
                + "windowPreviewParseMs=\(format(windowPreviewParseMs, decimals: 2)) "
                + "windowPreviewInlineMs=\(format(windowPreviewInlineMs, decimals: 2))"
        )
        print(
            "[perf-switch] chunks fullInlineChunks=\(fullChunkCount) previewInlineChunks=\(previewChunkCount) "
                + "fullColdMisses=\(fullStats.inlineMisses) previewColdMisses=\(previewStats.inlineMisses)"
        )

        // Volume assertions, independent of timing noise.
        XCTAssertGreaterThan(fullChars, previewChars)
        XCTAssertLessThanOrEqual(Double(previewChars) / Double(fullChars), 0.20)
        XCTAssertEqual(previewStats.inlineMisses, previewChunkCount)
        XCTAssertEqual(previewStats.inlineHits, 0)

        // Generous timing assertions only: preview work is several times
        // smaller than full-body work on every run.
        XCTAssertLessThan(previewParseMs, fullParseMs)
        XCTAssertLessThan(previewInlineMs, fullInlineMs)
        XCTAssertLessThan(windowPreviewFirstFrameMs, windowFullFirstFrameMs)
    }

    // MARK: Warm second switch

    func testWarmSecondSwitchInlineCacheHitRate() {
        let messages = MarkdownPayloadFixture.makeMessages()
        let bodies = renderedBodies(for: messages)
        let previews = previews(for: messages, renderedBodies: bodies)
        let eligible = eligibleIndices(for: messages)
        let clock = ContinuousClock()

        clearMarkdownCaches()

        // Cold first pass over every collapsed preview.
        var coldChunks: [String] = []
        for index in eligible {
            let document = MarkdownDocument.parse(previews[index].previewText)
            coldChunks.append(contentsOf: MarkdownPayloadFixture.inlineChunks(in: document))
        }
        XCTAssertEqual(
            Set(coldChunks).count,
            coldChunks.count,
            "fixture preview chunks must be unique so the cold pass is all misses"
        )
        for chunk in coldChunks {
            _ = MarkdownInlineFormatter.attributedString(from: chunk)
        }
        let coldStats = MarkdownInlineFormatter.cacheStatistics()
        XCTAssertEqual(coldStats.inlineHits, 0, "first pass must be entirely cold")
        XCTAssertEqual(coldStats.inlineMisses, coldChunks.count)
        XCTAssertEqual(coldStats.parseHits, 0)
        XCTAssertEqual(coldStats.parseMisses, eligible.count)
        XCTAssertGreaterThan(coldChunks.count, 256, "old cache capacity must be exceeded")
        XCTAssertLessThanOrEqual(
            coldChunks.count,
            MarkdownInlineFormatter.inlineCacheCountLimit,
            "new cache must hold every warm preview chunk"
        )

        // Reset statistics only; the caches stay warm.
        MarkdownDocument.resetCacheStatistics()

        // Warm second pass: parse the same previews and format the same chunks.
        var warmChunks: [String] = []
        var warmDocuments: [MarkdownDocument] = []
        let warmParseDuration = clock.measure {
            for index in eligible {
                warmDocuments.append(
                    MarkdownDocument.parse(previews[index].previewText)
                )
            }
        }
        for document in warmDocuments {
            warmChunks.append(
                contentsOf: MarkdownPayloadFixture.inlineChunks(in: document)
            )
        }
        XCTAssertEqual(warmChunks, coldChunks)

        var sampleResults: [(chunk: String, formatted: AttributedString)] = []
        let warmInlineDuration = clock.measure {
            for chunkIndex in warmChunks.indices {
                let chunk = warmChunks[chunkIndex]
                let formatted = MarkdownInlineFormatter.attributedString(from: chunk)
                if chunkIndex % 40 == 0 {
                    sampleResults.append((chunk: chunk, formatted: formatted))
                }
            }
        }
        let warmStats = MarkdownInlineFormatter.cacheStatistics()
        let hitRate = warmStats.inlineHitRate
        print(
            "[perf-switch] warmHits=\(warmStats.inlineHits) warmMisses=\(warmStats.inlineMisses) "
                + "hitRate=\(format(hitRate, decimals: 4)) "
                + "parseWarmHits=\(warmStats.parseHits) parseWarmMisses=\(warmStats.parseMisses) "
                + "warmChunks=\(warmChunks.count) "
                + "warmParseMs=\(format(milliseconds(warmParseDuration), decimals: 2)) "
                + "warmInlineMs=\(format(milliseconds(warmInlineDuration), decimals: 2))"
        )
        XCTAssertEqual(warmStats.inlineMisses, 0, "no preview chunk should re-format on the warm pass")
        XCTAssertEqual(warmStats.inlineHits, warmChunks.count)
        XCTAssertGreaterThanOrEqual(hitRate, 0.9)
        XCTAssertEqual(warmStats.parseHits, eligible.count)
        XCTAssertEqual(warmStats.parseMisses, 0)

        // Warm cached output must equal a fresh uncached computation.
        XCTAssertGreaterThan(sampleResults.count, 0)
        for sample in sampleResults {
            XCTAssertEqual(
                sample.formatted,
                MarkdownInlineFormatter.uncachedAttributedString(from: sample.chunk),
                "warm cached formatting must equal fresh uncached output"
            )
        }
    }
}
