import Foundation
import SwiftUI

// Pure Markdown parsing/model/presentation types live here (not under UI/) so
// the block parser, depth guard and caches can be reasoned about and tested
// without views. `UI/MarkdownMessageView.swift` contains only SwiftUI views.

/// One parsed `file://` link target inside a Markdown message. `path` is the
/// percent-decoded filesystem path; the optional line range comes from a
/// `#L123`, `#L123-L145` or `#L123-145` fragment.
public struct WorkspaceFileLinkTarget: Equatable, Sendable {
    public let path: String
    public let startLine: Int?
    public let endLine: Int?

    public init(path: String, startLine: Int? = nil, endLine: Int? = nil) {
        self.path = path
        self.startLine = startLine
        self.endLine = endLine
    }
}

/// Pure value-type parser for workspace file links. Ordinary web links and
/// mailto URLs are deliberately ignored so the system can open them normally.
public enum WorkspaceFileLinkParser {
    public static func parse(_ url: URL) -> WorkspaceFileLinkTarget? {
        guard url.scheme?.lowercased() == "file" else { return nil }
        let decodedPath = url.path
        let path: String
        if !decodedPath.isEmpty, decodedPath != "/" {
            path = decodedPath
        } else if let host = url.host, !host.isEmpty, host.lowercased() != "localhost" {
            path = host.removingPercentEncoding ?? host
        } else {
            return nil
        }
        guard !path.isEmpty else { return nil }
        let lines = parseLineFragment(url.fragment)
        return WorkspaceFileLinkTarget(
            path: path,
            startLine: lines?.start,
            endLine: lines?.end
        )
    }

    private static func parseLineFragment(_ fragment: String?) -> (start: Int, end: Int)? {
        guard let raw = fragment?.trimmingCharacters(in: .whitespacesAndNewlines),
              !raw.isEmpty else { return nil }
        var body = raw
        guard body.first == "L" || body.first == "l" else { return nil }
        body.removeFirst()
        let pieces = body.split(separator: "-", maxSplits: 1, omittingEmptySubsequences: false)
        guard let first = pieces.first,
              let start = Int(first), start > 0 else { return nil }
        guard pieces.count == 2 else {
            return (start, start)
        }
        var endText = String(pieces[1])
        if endText.first == "L" || endText.first == "l" {
            endText.removeFirst()
        }
        guard let parsedEnd = Int(endText), parsedEnd > 0 else {
            return (start, start)
        }
        return (start, max(start, parsedEnd))
    }
}

enum MarkdownTableAlignment: Equatable, Sendable {
    case left
    case center
    case right
}

struct MarkdownListItem: Equatable, Sendable {
    let ordered: Bool
    let ordinal: Int?
    let text: String
    let children: [MarkdownListItem]
    let blocks: [MarkdownBlock]

    init(
        ordered: Bool,
        ordinal: Int?,
        text: String,
        children: [MarkdownListItem],
        blocks: [MarkdownBlock] = []
    ) {
        self.ordered = ordered
        self.ordinal = ordinal
        self.text = text
        self.children = children
        self.blocks = blocks
    }

    var marker: String {
        ordered ? "\(ordinal ?? 1)." : "•"
    }
}

indirect enum MarkdownBlock: Equatable, Sendable {
    case heading(level: Int, text: String)
    case paragraph(String)
    case codeBlock(language: String?, code: String)
    case dispatchProposal(PigeonDispatchProposal, raw: String)
    case table(
        header: [String],
        alignments: [MarkdownTableAlignment],
        rows: [[String]]
    )
    case quote([MarkdownBlock])
    case list([MarkdownListItem])
    case divider
}

enum MarkdownCodeForwarding {
    static func normalizedBody(_ code: String) -> String? {
        let trimmed = code.trimmingCharacters(in: .whitespacesAndNewlines)
        return trimmed.isEmpty ? nil : trimmed
    }

    static func isForwardAvailable(
        code: String,
        hasRoles: Bool,
        hasHandler: Bool
    ) -> Bool {
        hasHandler && hasRoles && normalizedBody(code) != nil
    }

    static func isRenderableMarkdown(
        language: String?,
        code: String,
        markdownDepth: Int
    ) -> Bool {
        guard markdownDepth < maxMarkdownNestingDepth else { return false }
        let normalizedLanguage = (language ?? "")
            .trimmingCharacters(in: .whitespacesAndNewlines)
            .lowercased()
        guard normalizedLanguage == "markdown" || normalizedLanguage == "md" else {
            return false
        }
        return normalizedBody(code) != nil
    }
}

let maxMarkdownNestingDepth = 2

/// Pure presentation state for one fenced code block. Copy and forward always
/// use the complete original source regardless of the preview/raw toggle.
struct MarkdownCodeBlockState: Equatable, Sendable {
    let language: String?
    let code: String
    let markdownDepth: Int
    var showingRawSource: Bool = false

    init(
        language: String?,
        code: String,
        markdownDepth: Int = 0,
        showingRawSource: Bool = false
    ) {
        self.language = language
        self.code = code
        self.markdownDepth = markdownDepth
        self.showingRawSource = showingRawSource
    }

    var isRenderableMarkdown: Bool {
        MarkdownCodeForwarding.isRenderableMarkdown(
            language: language,
            code: code,
            markdownDepth: markdownDepth
        )
    }

    var showsRichPreview: Bool {
        isRenderableMarkdown && !showingRawSource
    }

    var copyText: String { code }

    var forwardText: String? {
        MarkdownCodeForwarding.normalizedBody(code) == nil ? nil : code
    }
}

extension MarkdownBlock {
    /// Pure body of a fenced code block, excluding the outer chat text and
    /// the fence delimiters. Blank code blocks are not forwardable.
    var forwardableCodeBody: String? {
        guard case .codeBlock(_, let code) = self else { return nil }
        return MarkdownCodeForwarding.normalizedBody(code)
    }

    /// Collects forwardable code bodies at the top level and inside quotes or
    /// list items (including nested lists).
    var containedForwardableCodeBodies: [String] {
        switch self {
        case .codeBlock(_, let code):
            if let body = MarkdownCodeForwarding.normalizedBody(code) {
                return [body]
            }
            return []
        case .quote(let blocks):
            return blocks.flatMap(\.containedForwardableCodeBodies)
        case .list(let items):
            return MarkdownListItem.containedForwardableCodeBodies(in: items)
        default:
            return []
        }
    }
}

extension MarkdownListItem {
    static func containedForwardableCodeBodies(
        in items: [MarkdownListItem]
    ) -> [String] {
        items.flatMap { item in
            item.blocks.flatMap(\.containedForwardableCodeBodies)
                + containedForwardableCodeBodies(in: item.children)
        }
    }
}

// MARK: - Cache statistics

/// Internal snapshot of the Markdown parse/inline cache hit counters. It is
/// used by tests and performance evidence; production callers never depend on
/// it. Counters only — no text or document is retained here.
struct MarkdownCacheStatistics: Equatable, Sendable {
    let inlineHits: Int
    let inlineMisses: Int
    let parseHits: Int
    let parseMisses: Int

    var inlineHitRate: Double {
        let total = inlineHits + inlineMisses
        return total == 0 ? 0 : Double(inlineHits) / Double(total)
    }

    var parseHitRate: Double {
        let total = parseHits + parseMisses
        return total == 0 ? 0 : Double(parseHits) / Double(total)
    }
}

/// Thread-safe hit/miss counters shared by both Markdown caches.
private enum MarkdownCacheStatisticsCenter {
    private static let lock = NSLock()
    private static var inlineHits = 0
    private static var inlineMisses = 0
    private static var parseHits = 0
    private static var parseMisses = 0

    static func recordInlineHit() {
        lock.lock()
        inlineHits += 1
        lock.unlock()
    }

    static func recordInlineMiss() {
        lock.lock()
        inlineMisses += 1
        lock.unlock()
    }

    static func recordParseHit() {
        lock.lock()
        parseHits += 1
        lock.unlock()
    }

    static func recordParseMiss() {
        lock.lock()
        parseMisses += 1
        lock.unlock()
    }

    static func snapshot() -> MarkdownCacheStatistics {
        lock.lock()
        defer { lock.unlock() }
        return MarkdownCacheStatistics(
            inlineHits: inlineHits,
            inlineMisses: inlineMisses,
            parseHits: parseHits,
            parseMisses: parseMisses
        )
    }

    static func reset() {
        lock.lock()
        defer { lock.unlock() }
        inlineHits = 0
        inlineMisses = 0
        parseHits = 0
        parseMisses = 0
    }
}

/// Pure value-type block parser. It handles the small, predictable Markdown
/// subset used by Pigeon replies, never evaluates HTML or remote content and
/// falls back to readable text for malformed input.
final class MarkdownDocumentCacheEntry {
    let document: MarkdownDocument

    init(_ document: MarkdownDocument) {
        self.document = document
    }
}

struct MarkdownDocument: Equatable, Sendable {
    /// Bounds for parsed documents. The count accommodates a warm window of
    /// previews plus full bodies; the cost cap keeps large reports from
    /// pinning memory indefinitely.
    static let parseCacheCountLimit = 256
    static let parseCacheTotalCostLimit = 8 * 1024 * 1024

    let blocks: [MarkdownBlock]

    init(blocks: [MarkdownBlock]) {
        self.blocks = blocks
    }

    static func parse(_ text: String) -> MarkdownDocument {
        let key = text as NSString
        if let cached = parseCache.object(forKey: key) {
            MarkdownCacheStatisticsCenter.recordParseHit()
            return cached.document
        }
        MarkdownCacheStatisticsCenter.recordParseMiss()
        let document = parseUncached(text)
        parseCache.setObject(
            MarkdownDocumentCacheEntry(document),
            forKey: key,
            cost: text.utf8.count
        )
        return document
    }

    /// Internal so tests can verify the bounded configuration and drive
    /// eviction deterministically; callers always go through `parse(_:)`.
    static let parseCache: NSCache<NSString, MarkdownDocumentCacheEntry> = {
        let cache = NSCache<NSString, MarkdownDocumentCacheEntry>()
        cache.countLimit = parseCacheCountLimit
        cache.totalCostLimit = parseCacheTotalCostLimit
        return cache
    }()

    /// Bounded recursive block parser. `depth` tracks how many blockquote
    /// levels have been entered; at `maxMarkdownNestingDepth` further `>` lines
    /// stay ordinary paragraph text so hostile input cannot nest unboundedly.
    private static func parseUncached(
        _ text: String,
        depth: Int = 0
    ) -> MarkdownDocument {
        let normalized = text
            .replacingOccurrences(of: "\r\n", with: "\n")
            .replacingOccurrences(of: "\r", with: "\n")
        let lines = normalized.components(separatedBy: "\n")
        var blocks: [MarkdownBlock] = []
        var index = 0
        // At the nesting limit, `>` markers stay visible as ordinary text
        // instead of opening another recursive `.quote` level.
        let canOpenQuote = depth < maxMarkdownNestingDepth

        while index < lines.count {
            let line = lines[index]
            if line.trimmingCharacters(in: .whitespaces).isEmpty {
                index += 1
                continue
            }
            if isDivider(line) {
                blocks.append(.divider)
                index += 1
                continue
            }
            if let heading = parseHeading(line) {
                blocks.append(.heading(level: heading.level, text: heading.text))
                index += 1
                continue
            }
            if let fence = parseFenceOpen(line) {
                var end = index + 1
                var codeLines: [String] = []
                while end < lines.count
                    && !isFenceClose(
                        lines[end], character: fence.character, minimumCount: fence.count
                    ) {
                    codeLines.append(lines[end])
                    end += 1
                }
                let code = codeLines.joined(separator: "\n")
                index = end < lines.count ? end + 1 : end
                let language = fence.language
                if language.lowercased() == "pigeon-dispatch",
                   let proposal = PigeonDispatchProposal(json: code) {
                    blocks.append(.dispatchProposal(proposal, raw: code))
                } else {
                    blocks.append(.codeBlock(
                        language: language.isEmpty ? nil : language,
                        code: code
                    ))
                }
                continue
            }
            if canOpenQuote, stripQuotePrefix(line) != nil {
                var quoteLines: [String] = []
                var quoteIndex = index
                while quoteIndex < lines.count,
                      let stripped = stripQuotePrefix(lines[quoteIndex]) {
                    quoteLines.append(stripped)
                    quoteIndex += 1
                }
                let nested = parseUncached(
                    quoteLines.joined(separator: "\n"),
                    depth: depth + 1
                ).blocks
                blocks.append(.quote(nested))
                index = quoteIndex
                continue
            }
            if parseListItem(line) != nil {
                let (items, nextIndex) = parseList(lines: lines, start: index)
                blocks.append(.list(items))
                index = nextIndex
                continue
            }
            if isTableStart(lines: lines, index: index) {
                let (block, nextIndex) = parseTable(lines: lines, start: index)
                blocks.append(block)
                index = nextIndex
                continue
            }

            var paragraphLines = [line]
            index += 1
            while index < lines.count {
                let candidate = lines[index]
                if candidate.trimmingCharacters(in: .whitespaces).isEmpty { break }
                if isDivider(candidate)
                    || parseHeading(candidate) != nil
                    || parseFenceOpen(candidate) != nil
                    || (canOpenQuote && stripQuotePrefix(candidate) != nil)
                    || parseListItem(candidate) != nil
                    || isTableStart(lines: lines, index: index) {
                    break
                }
                paragraphLines.append(candidate)
                index += 1
            }
            blocks.append(.paragraph(paragraphLines.joined(separator: "\n")))
        }

        return MarkdownDocument(blocks: blocks)
    }

    // MARK: Line classification

    private static func parseHeading(_ line: String) -> (level: Int, text: String)? {
        let characters = Array(line)
        var index = 0
        while index < characters.count && index < 3 && characters[index] == " " {
            index += 1
        }
        let start = index
        while index < characters.count && characters[index] == "#" {
            index += 1
        }
        let level = index - start
        guard (1...4).contains(level),
              index < characters.count,
              characters[index] == " " || characters[index] == "\t" else { return nil }
        var text = String(characters[index...]).trimmingCharacters(in: .whitespaces)
        if let closingHashes = text.range(
            of: #"\s+#+\s*$"#, options: .regularExpression
        ) {
            text.removeSubrange(closingHashes)
        }
        return (level, text.trimmingCharacters(in: .whitespaces))
    }

    private static func isDivider(_ line: String) -> Bool {
        let trimmed = line.trimmingCharacters(in: .whitespaces)
        let characters = Array(trimmed)
        guard characters.count >= 3,
              let first = characters.first,
              first == "-" || first == "*" || first == "_" else { return false }
        var markerCount = 0
        for character in characters {
            if character == first {
                markerCount += 1
            } else if character == " " || character == "\t" {
                continue
            } else {
                return false
            }
        }
        return markerCount >= 3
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
        return FenceOpen(
            character: fenceCharacter, count: fenceCount, language: language
        )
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

    private static func stripQuotePrefix(_ line: String) -> String? {
        let characters = Array(line)
        var index = 0
        while index < characters.count && index < 3 && characters[index] == " " {
            index += 1
        }
        guard index < characters.count, characters[index] == ">" else { return nil }
        index += 1
        if index < characters.count && (characters[index] == " " || characters[index] == "\t") {
            index += 1
        }
        return String(characters[index...])
    }

    // MARK: Lists

    private struct ParsedListItem {
        let indent: Int
        let ordered: Bool
        let ordinal: Int?
        let text: String
    }

    private final class ListBuilderNode {
        let ordered: Bool
        let ordinal: Int?
        var text: String
        var children: [ListBuilderNode] = []
        var blocks: [MarkdownBlock] = []

        init(ordered: Bool, ordinal: Int?, text: String) {
            self.ordered = ordered
            self.ordinal = ordinal
            self.text = text
        }

        func snapshot() -> MarkdownListItem {
            MarkdownListItem(
                ordered: ordered,
                ordinal: ordinal,
                text: text,
                children: children.map { child in child.snapshot() },
                blocks: blocks
            )
        }
    }

    private static func leadingIndent(_ line: String) -> Int {
        var indent = 0
        for character in line {
            if character == " " {
                indent += 1
            } else if character == "\t" {
                indent += 4
            } else {
                break
            }
        }
        return indent
    }

    private static func parseListItem(_ line: String) -> ParsedListItem? {
        let characters = Array(line)
        var index = 0
        var indent = 0
        while index < characters.count {
            if characters[index] == " " {
                indent += 1
                index += 1
            } else if characters[index] == "\t" {
                indent += 4
                index += 1
            } else {
                break
            }
        }
        guard index < characters.count else { return nil }
        let marker = characters[index]

        if marker == "-" || marker == "*" || marker == "+" {
            guard index + 1 < characters.count,
                  characters[index + 1] == " " || characters[index + 1] == "\t" else {
                return nil
            }
            var contentStart = index + 1
            while contentStart < characters.count
                && (characters[contentStart] == " " || characters[contentStart] == "\t") {
                contentStart += 1
            }
            let text = String(characters[contentStart...])
                .trimmingCharacters(in: .whitespaces)
            return ParsedListItem(indent: indent, ordered: false, ordinal: nil, text: text)
        }

        if marker.isNumber {
            var cursor = index
            while cursor < characters.count && characters[cursor].isNumber { cursor += 1 }
            guard cursor > index,
                  cursor < characters.count,
                  characters[cursor] == "." || characters[cursor] == ")",
                  cursor + 1 < characters.count,
                  characters[cursor + 1] == " " || characters[cursor + 1] == "\t" else {
                return nil
            }
            let ordinal = Int(String(characters[index..<cursor])) ?? 1
            var contentStart = cursor + 1
            while contentStart < characters.count
                && (characters[contentStart] == " " || characters[contentStart] == "\t") {
                contentStart += 1
            }
            let text = String(characters[contentStart...])
                .trimmingCharacters(in: .whitespaces)
            return ParsedListItem(
                indent: indent, ordered: true, ordinal: ordinal, text: text
            )
        }

        return nil
    }

    private static func stripLeadingIndent(_ line: String, upTo limit: Int) -> String {
        var index = line.startIndex
        var consumed = 0
        while index < line.endIndex && consumed < limit {
            let character = line[index]
            if character == " " {
                consumed += 1
            } else if character == "\t" {
                consumed += 4
            } else {
                break
            }
            index = line.index(after: index)
        }
        return String(line[index...])
    }

    private static func parseFenceOpenIgnoringIndent(_ line: String) -> FenceOpen? {
        var index = line.startIndex
        while index < line.endIndex,
              line[index] == " " || line[index] == "\t" {
            index = line.index(after: index)
        }
        return parseFenceOpen(String(line[index...]))
    }

    private static func parseList(
        lines: [String],
        start: Int
    ) -> ([MarkdownListItem], Int) {
        let root = ListBuilderNode(ordered: false, ordinal: nil, text: "")
        struct Frame {
            let indent: Int
            let node: ListBuilderNode
        }
        var stack: [Frame] = []
        var index = start

        while index < lines.count {
            let line = lines[index]
            if line.trimmingCharacters(in: .whitespaces).isEmpty {
                var next = index + 1
                while next < lines.count
                    && lines[next].trimmingCharacters(in: .whitespaces).isEmpty {
                    next += 1
                }
                if next < lines.count,
                   !isDivider(lines[next]),
                   parseListItem(lines[next]) != nil {
                    index = next
                    continue
                }
                if next < lines.count,
                   let top = stack.last,
                   leadingIndent(lines[next]) > top.indent,
                   parseFenceOpenIgnoringIndent(lines[next]) != nil {
                    index = next
                    continue
                }
                break
            }
            if isDivider(line) { break }
            if let item = parseListItem(line) {
                let node = ListBuilderNode(
                    ordered: item.ordered, ordinal: item.ordinal, text: item.text
                )
                if stack.isEmpty {
                    root.children.append(node)
                    stack = [Frame(indent: item.indent, node: node)]
                } else if item.indent > stack[stack.count - 1].indent {
                    stack[stack.count - 1].node.children.append(node)
                    stack.append(Frame(indent: item.indent, node: node))
                } else {
                    while stack.count > 1 && item.indent < stack[stack.count - 1].indent {
                        stack.removeLast()
                    }
                    if item.indent > stack[stack.count - 1].indent {
                        stack[stack.count - 1].node.children.append(node)
                        stack.append(Frame(indent: item.indent, node: node))
                    } else if item.indent == stack[stack.count - 1].indent {
                        let parent = stack.count >= 2
                            ? stack[stack.count - 2].node
                            : root
                        parent.children.append(node)
                        stack[stack.count - 1] = Frame(indent: item.indent, node: node)
                    } else {
                        root.children.append(node)
                        stack = [Frame(indent: item.indent, node: node)]
                    }
                }
                index += 1
                continue
            }

            if let top = stack.last,
               leadingIndent(line) > top.indent,
               let fence = parseFenceOpenIgnoringIndent(line) {
                let baseIndent = leadingIndent(line)
                var end = index + 1
                var codeLines: [String] = []
                while end < lines.count {
                    let candidate = stripLeadingIndent(
                        lines[end], upTo: baseIndent
                    )
                    if isFenceClose(
                        candidate,
                        character: fence.character,
                        minimumCount: fence.count
                    ) {
                        break
                    }
                    codeLines.append(candidate)
                    end += 1
                }
                let code = codeLines.joined(separator: "\n")
                if fence.language.lowercased() == "pigeon-dispatch",
                   let proposal = PigeonDispatchProposal(json: code) {
                    top.node.blocks.append(
                        .dispatchProposal(proposal, raw: code)
                    )
                } else {
                    top.node.blocks.append(
                        .codeBlock(
                            language: fence.language.isEmpty
                                ? nil
                                : fence.language,
                            code: code
                        )
                    )
                }
                index = end < lines.count ? end + 1 : end
                continue
            }

            if let top = stack.last,
               leadingIndent(line) > top.indent,
               !isBlockStarter(lines: lines, index: index) {
                let continuation = line.trimmingCharacters(in: .whitespaces)
                if !continuation.isEmpty {
                    top.node.text += (top.node.text.isEmpty ? "" : "\n") + continuation
                }
                index += 1
                continue
            }
            break
        }

        return (root.children.map { node in node.snapshot() }, index)
    }

    private static func isBlockStarter(lines: [String], index: Int) -> Bool {
        let line = lines[index]
        if isDivider(line)
            || parseHeading(line) != nil
            || parseFenceOpen(line) != nil
            || stripQuotePrefix(line) != nil {
            return true
        }
        return false
    }

    // MARK: Tables

    private static func splitTableRow(_ line: String) -> [String] {
        var row = line.trimmingCharacters(in: .whitespaces)
        if row.hasPrefix("|") { row.removeFirst() }
        if row.hasSuffix("|") && !row.hasSuffix("\\|") { row.removeLast() }
        var cells: [String] = []
        var current = ""
        var escaped = false
        for character in row {
            if escaped {
                current.append(character)
                escaped = false
            } else if character == "\\" {
                escaped = true
            } else if character == "|" {
                cells.append(current.trimmingCharacters(in: .whitespaces))
                current = ""
            } else {
                current.append(character)
            }
        }
        if escaped { current.append("\\") }
        cells.append(current.trimmingCharacters(in: .whitespaces))
        return cells
    }

    private static func parseAlignment(_ cell: String) -> MarkdownTableAlignment? {
        let trimmed = cell.trimmingCharacters(in: .whitespaces)
        guard !trimmed.isEmpty else { return nil }
        let leading = trimmed.hasPrefix(":")
        let trailing = trimmed.hasSuffix(":")
        var middle = trimmed
        if leading { middle.removeFirst() }
        if trailing && !middle.isEmpty { middle.removeLast() }
        guard !middle.isEmpty, middle.allSatisfy({ character in character == "-" }) else {
            return nil
        }
        if leading && trailing { return .center }
        if trailing { return .right }
        return .left
    }

    private static func isTableStart(lines: [String], index: Int) -> Bool {
        guard index + 1 < lines.count else { return false }
        let headerLine = lines[index]
        guard headerLine.contains("|") else { return false }
        let header = splitTableRow(headerLine)
        guard !header.isEmpty else { return false }
        let separator = splitTableRow(lines[index + 1])
        guard separator.count == header.count, !separator.isEmpty else { return false }
        return separator.allSatisfy { cell in parseAlignment(cell) != nil }
    }

    private static func parseTable(
        lines: [String],
        start: Int
    ) -> (MarkdownBlock, Int) {
        let header = splitTableRow(lines[start])
        let separator = splitTableRow(lines[start + 1])
        let alignments = separator.map { cell in
            parseAlignment(cell) ?? .left
        }
        var rows: [[String]] = []
        var index = start + 2
        while index < lines.count {
            let line = lines[index]
            if line.trimmingCharacters(in: .whitespaces).isEmpty { break }
            guard line.contains("|") else { break }
            var cells = splitTableRow(line)
            if cells.count < header.count {
                cells.append(contentsOf: Array(repeating: "", count: header.count - cells.count))
            } else if cells.count > header.count {
                cells = Array(cells.prefix(header.count))
            }
            rows.append(cells)
            index += 1
        }
        return (
            .table(header: header, alignments: alignments, rows: rows),
            index
        )
    }
}

extension MarkdownDocument {
    static func resetCacheStatistics() {
        MarkdownCacheStatisticsCenter.reset()
    }

    static func cacheStatistics() -> MarkdownCacheStatistics {
        MarkdownCacheStatisticsCenter.snapshot()
    }
}

/// Immutable payload for the inline formatting cache. `NSCache` may return the
/// same entry to concurrent callers, so entries are never mutated after init.
final class MarkdownInlineCacheEntry {
    let attributed: AttributedString

    init(_ attributed: AttributedString) {
        self.attributed = attributed
    }
}

struct MarkdownInlineFormatter {
    /// Bounds for formatted inline chunks. A 200 KB mission with collapsed
    /// previews needs a few hundred entries; 2048 keeps a warm conversation
    /// window resident so switching back to a topic is a cache hit.
    static let inlineCacheCountLimit = 2048
    static let inlineCacheTotalCostLimit = 8 * 1024 * 1024

    /// Internal so tests can verify the bounded configuration; callers always
    /// go through `attributedString(from:)`.
    static let cache: NSCache<NSString, MarkdownInlineCacheEntry> = {
        let cache = NSCache<NSString, MarkdownInlineCacheEntry>()
        cache.countLimit = inlineCacheCountLimit
        cache.totalCostLimit = inlineCacheTotalCostLimit
        return cache
    }()

    static func attributedString(from text: String) -> AttributedString {
        let key = text as NSString
        if let cached = cache.object(forKey: key) {
            MarkdownCacheStatisticsCenter.recordInlineHit()
            return cached.attributed
        }
        MarkdownCacheStatisticsCenter.recordInlineMiss()
        let attributed = uncachedAttributedString(from: text)
        cache.setObject(
            MarkdownInlineCacheEntry(attributed),
            forKey: key,
            cost: text.utf8.count
        )
        return attributed
    }

    /// Pure formatting pass shared by cache misses and by callers that need a
    /// fresh, uncached result to compare cached output against.
    static func uncachedAttributedString(from text: String) -> AttributedString {
        let options = AttributedString.MarkdownParsingOptions(
            interpretedSyntax: .inlineOnlyPreservingWhitespace
        )
        do {
            var attributed = try AttributedString(markdown: text, options: options)
            for run in attributed.runs {
                if run.inlinePresentationIntent?.contains(.code) == true {
                    attributed[run.range].font = .system(.footnote, design: .monospaced)
                }
                if run.link != nil {
                    attributed[run.range].foregroundColor = .accentColor
                }
            }
            return attributed
        } catch {
            // Malformed inline syntax must never crash or drop line breaks.
            return plainFallback(text)
        }
    }

    static func plainFallback(_ text: String) -> AttributedString {
        AttributedString(text)
    }
}

extension MarkdownInlineFormatter {
    static func resetCacheStatistics() {
        MarkdownCacheStatisticsCenter.reset()
    }

    static func cacheStatistics() -> MarkdownCacheStatistics {
        MarkdownCacheStatisticsCenter.snapshot()
    }
}
