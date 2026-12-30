import Foundation
import SwiftUI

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

/// Pure value-type block parser. It handles the small, predictable Markdown
/// subset used by Pigeon replies, never evaluates HTML or remote content and
/// falls back to readable text for malformed input.
private final class MarkdownDocumentCacheEntry {
    let document: MarkdownDocument

    init(_ document: MarkdownDocument) {
        self.document = document
    }
}

struct MarkdownDocument: Equatable, Sendable {
    let blocks: [MarkdownBlock]

    init(blocks: [MarkdownBlock]) {
        self.blocks = blocks
    }

    static func parse(_ text: String) -> MarkdownDocument {
        let key = text as NSString
        if let cached = parseCache.object(forKey: key) {
            return cached.document
        }
        let document = parseUncached(text)
        parseCache.setObject(
            MarkdownDocumentCacheEntry(document),
            forKey: key,
            cost: text.utf8.count
        )
        return document
    }

    private static let parseCache: NSCache<NSString, MarkdownDocumentCacheEntry> = {
        let cache = NSCache<NSString, MarkdownDocumentCacheEntry>()
        cache.countLimit = 128
        cache.totalCostLimit = 2 * 1024 * 1024
        return cache
    }()

    private static func parseUncached(_ text: String) -> MarkdownDocument {
        let normalized = text
            .replacingOccurrences(of: "\r\n", with: "\n")
            .replacingOccurrences(of: "\r", with: "\n")
        let lines = normalized.components(separatedBy: "\n")
        var blocks: [MarkdownBlock] = []
        var index = 0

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
            if stripQuotePrefix(line) != nil {
                var quoteLines: [String] = []
                var quoteIndex = index
                while quoteIndex < lines.count,
                      let stripped = stripQuotePrefix(lines[quoteIndex]) {
                    quoteLines.append(stripped)
                    quoteIndex += 1
                }
                let nested = parseUncached(quoteLines.joined(separator: "\n")).blocks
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
                    || stripQuotePrefix(candidate) != nil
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

struct MarkdownInlineFormatter {
    static func attributedString(from text: String) -> AttributedString {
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

public struct MarkdownMessageView: View {
    private let document: MarkdownDocument
    private let roleDisplayName: (String) -> String
    private let forwardRoles: [RoleProfile]
    private let canForward: Bool
    private let onForwardCode: ((RoleProfile, String) -> Void)?
    private let onOpenFileLink: ((WorkspaceFileLinkTarget) -> Void)?
    private let markdownDepth: Int

    public init(
        _ markdown: String,
        roleDisplayName: @escaping (String) -> String = { slot in slot },
        forwardRoles: [RoleProfile] = [],
        canForward: Bool = false,
        onForwardCode: ((RoleProfile, String) -> Void)? = nil,
        onOpenFileLink: ((WorkspaceFileLinkTarget) -> Void)? = nil,
        markdownDepth: Int = 0
    ) {
        self.document = MarkdownDocument.parse(markdown)
        self.roleDisplayName = roleDisplayName
        self.forwardRoles = forwardRoles
        self.canForward = canForward
        self.onForwardCode = onForwardCode
        self.onOpenFileLink = onOpenFileLink
        self.markdownDepth = markdownDepth
    }

    public var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            ForEach(Array(document.blocks.enumerated()), id: \.offset) { _, block in
                MarkdownBlockView(
                    block: block,
                    roleDisplayName: roleDisplayName,
                    forwardRoles: forwardRoles,
                    canForward: canForward,
                    onForwardCode: onForwardCode,
                    onOpenFileLink: onOpenFileLink,
                    markdownDepth: markdownDepth
                )
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .textSelection(.enabled)
        .environment(\.openURL, OpenURLAction { url in
            guard let onOpenFileLink,
                  let target = WorkspaceFileLinkParser.parse(url) else {
                return .systemAction
            }
            onOpenFileLink(target)
            return .handled
        })
    }
}

private struct MarkdownInlineText: View {
    let text: String
    var font: Font = .callout

    var body: some View {
        Text(MarkdownInlineFormatter.attributedString(from: text))
            .font(font)
            .fixedSize(horizontal: false, vertical: true)
    }
}

private struct MarkdownBlockView: View {
    let block: MarkdownBlock
    let roleDisplayName: (String) -> String
    let forwardRoles: [RoleProfile]
    let canForward: Bool
    let onForwardCode: ((RoleProfile, String) -> Void)?
    let onOpenFileLink: ((WorkspaceFileLinkTarget) -> Void)?
    var markdownDepth: Int = 0

    @ViewBuilder
    var body: some View {
        switch block {
        case .heading(let level, let text):
            MarkdownInlineText(text: text, font: headingFont(level))
                .frame(maxWidth: .infinity, alignment: .leading)
        case .paragraph(let text):
            MarkdownInlineText(text: text, font: .callout)
                .frame(maxWidth: .infinity, alignment: .leading)
        case .codeBlock(let language, let code):
            MarkdownCodeBlockView(
                language: language,
                code: code,
                roleDisplayName: roleDisplayName,
                forwardRoles: forwardRoles,
                canForward: canForward,
                onForwardCode: onForwardCode,
                onOpenFileLink: onOpenFileLink,
                markdownDepth: markdownDepth
            )
        case .dispatchProposal(let proposal, let raw):
            MarkdownDispatchProposalView(
                proposal: proposal,
                raw: raw,
                roleDisplayName: roleDisplayName
            )
        case .table(let header, let alignments, let rows):
            MarkdownTableView(header: header, alignments: alignments, rows: rows)
        case .quote(let blocks):
            MarkdownQuoteView(
                blocks: blocks,
                roleDisplayName: roleDisplayName,
                forwardRoles: forwardRoles,
                canForward: canForward,
                onForwardCode: onForwardCode,
                onOpenFileLink: onOpenFileLink,
                markdownDepth: markdownDepth
            )
        case .list(let items):
            MarkdownListBlockView(
                items: items,
                depth: 0,
                roleDisplayName: roleDisplayName,
                forwardRoles: forwardRoles,
                canForward: canForward,
                onForwardCode: onForwardCode,
                onOpenFileLink: onOpenFileLink,
                markdownDepth: markdownDepth
            )
        case .divider:
            Rectangle()
                .fill(Color.secondary.opacity(0.25))
                .frame(height: 1)
                .frame(maxWidth: .infinity)
                .padding(.vertical, 2)
        }
    }

    private func headingFont(_ level: Int) -> Font {
        switch level {
        case 1: return .title3.bold()
        case 2: return .headline.bold()
        case 3: return .subheadline.bold()
        default: return .callout.bold()
        }
    }
}

private struct MarkdownCodeBlockView: View {
    let language: String?
    let code: String
    let roleDisplayName: (String) -> String
    let forwardRoles: [RoleProfile]
    let canForward: Bool
    let onForwardCode: ((RoleProfile, String) -> Void)?
    let onOpenFileLink: ((WorkspaceFileLinkTarget) -> Void)?
    var markdownDepth: Int = 0

    @State private var showingRawSource = false

    private var displayLanguage: String {
        guard let language else { return "代码" }
        let trimmed = language.trimmingCharacters(in: .whitespacesAndNewlines)
        return trimmed.isEmpty ? "代码" : trimmed
    }

    private var blockState: MarkdownCodeBlockState {
        MarkdownCodeBlockState(
            language: language,
            code: code,
            markdownDepth: markdownDepth,
            showingRawSource: showingRawSource
        )
    }

    private var isRenderableMarkdown: Bool {
        blockState.isRenderableMarkdown
    }

    private var showsForward: Bool {
        MarkdownCodeForwarding.isForwardAvailable(
            code: code,
            hasRoles: !forwardRoles.isEmpty,
            hasHandler: onForwardCode != nil
        )
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            HStack(spacing: 6) {
                Image(
                    systemName: isRenderableMarkdown
                        ? "doc.richtext"
                        : "chevron.left.forwardslash.chevron.right"
                )
                    .font(.caption2.weight(.semibold))
                    .foregroundStyle(.secondary)
                Text(displayLanguage)
                    .font(.caption2.weight(.semibold))
                    .foregroundStyle(.secondary)
                    .lineLimit(1)
                    .truncationMode(.tail)
                Spacer(minLength: 4)
                HStack(spacing: 5) {
                    if isRenderableMarkdown {
                        Button {
                            showingRawSource.toggle()
                        } label: {
                            HStack(spacing: 3) {
                                Text(showingRawSource ? "预览" : "原文")
                            }
                            .font(.caption2.weight(.semibold))
                            .lineLimit(1)
                            .fixedSize(horizontal: true, vertical: false)
                            .foregroundStyle(.secondary)
                            .padding(.horizontal, 7)
                            .padding(.vertical, 4)
                            .background(Color.secondary.opacity(0.10), in: Capsule())
                            .overlay(
                                Capsule().stroke(
                                    Color.secondary.opacity(0.18), lineWidth: 1
                                )
                            )
                        }
                        .buttonStyle(.plain)
                        .fixedSize(horizontal: true, vertical: false)
                        .accessibilityLabel(
                            showingRawSource ? "切换到富文本预览" : "切换到原文"
                        )
                        .help(showingRawSource ? "切回富文本预览" : "查看 Markdown 原文")
                    }
                    PigeonCopyButton(
                        text: blockState.copyText,
                        title: "复制",
                        copiedTitle: "已复制"
                    )
                    if showsForward {
                        forwardMenu
                    }
                }
            }
            .padding(.horizontal, 10)
            .padding(.vertical, 7)

            Divider().opacity(0.35)

            if blockState.showsRichPreview {
                MarkdownMessageView(
                    code,
                    roleDisplayName: roleDisplayName,
                    forwardRoles: forwardRoles,
                    canForward: canForward,
                    onForwardCode: onForwardCode,
                    onOpenFileLink: onOpenFileLink,
                    markdownDepth: markdownDepth + 1
                )
                .padding(10)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(
                    Color.primary.opacity(0.03),
                    in: RoundedRectangle(cornerRadius: 8, style: .continuous)
                )
                .padding(8)
                .accessibilityIdentifier("markdown-code-rich-preview")
            } else {
                ScrollView(.horizontal, showsIndicators: true) {
                    Text(code.isEmpty ? " " : code)
                        .font(.system(.callout, design: .monospaced))
                        .textSelection(.enabled)
                        .fixedSize(horizontal: true, vertical: true)
                        .padding(10)
                }
                .accessibilityIdentifier("markdown-code-raw-source")
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(
            Color.primary.opacity(0.05),
            in: RoundedRectangle(cornerRadius: 10, style: .continuous)
        )
        .overlay(
            RoundedRectangle(cornerRadius: 10, style: .continuous)
                .stroke(Color.secondary.opacity(0.18), lineWidth: 1)
        )
    }

    private var forwardMenu: some View {
        Menu {
            ForEach(forwardRoles) { role in
                Button {
                    guard let body = blockState.forwardText else { return }
                    onForwardCode?(role, body)
                } label: {
                    Label(
                        "@\(roleDisplayName(role.slot))",
                        systemImage: "person.crop.circle"
                    )
                }
            }
        } label: {
            HStack(spacing: 4) {
                Image(systemName: "arrowshape.turn.up.right")
                Text("转派给…")
            }
            .font(.caption2.weight(.semibold))
            .lineLimit(1)
            .fixedSize(horizontal: true, vertical: false)
            .foregroundStyle(.secondary)
            .padding(.horizontal, 8)
            .padding(.vertical, 4)
            .background(Color.secondary.opacity(0.10), in: Capsule())
            .overlay(Capsule().stroke(Color.secondary.opacity(0.18), lineWidth: 1))
        }
        .menuIndicator(.hidden)
        .fixedSize(horizontal: true, vertical: false)
        .disabled(!canForward)
        .help("把这段代码填入底部输入栏并选择转派角色，不会直接发送")
        .accessibilityLabel("转派代码给其他角色")
    }
}

private struct MarkdownTableView: View {
    let header: [String]
    let alignments: [MarkdownTableAlignment]
    let rows: [[String]]

    var body: some View {
        ScrollView(.horizontal, showsIndicators: true) {
            Grid(alignment: .leading, horizontalSpacing: 0, verticalSpacing: 0) {
                GridRow {
                    ForEach(Array(header.enumerated()), id: \.offset) { index, cell in
                        MarkdownTableCell(
                            text: cell,
                            alignment: alignment(at: index),
                            isHeader: true
                        )
                    }
                }
                ForEach(Array(rows.enumerated()), id: \.offset) { _, row in
                    GridRow {
                        ForEach(Array(header.indices), id: \.self) { index in
                            MarkdownTableCell(
                                text: index < row.count ? row[index] : "",
                                alignment: alignment(at: index),
                                isHeader: false
                            )
                        }
                    }
                }
            }
            .clipShape(RoundedRectangle(cornerRadius: 8))
            .overlay(
                RoundedRectangle(cornerRadius: 8)
                    .stroke(Color.secondary.opacity(0.25), lineWidth: 1)
            )
        }
    }

    private func alignment(at index: Int) -> MarkdownTableAlignment {
        alignments.indices.contains(index) ? alignments[index] : .left
    }
}

private struct MarkdownTableCell: View {
    let text: String
    let alignment: MarkdownTableAlignment
    let isHeader: Bool

    var body: some View {
        Text(MarkdownInlineFormatter.attributedString(from: text))
            .font(isHeader ? .caption.weight(.semibold) : .caption)
            .multilineTextAlignment(textAlignment)
            .frame(minWidth: 72, maxWidth: 260, alignment: frameAlignment)
            .padding(.horizontal, 10)
            .padding(.vertical, 6)
            .background(isHeader ? Color.secondary.opacity(0.12) : Color.clear)
            .overlay(
                Rectangle().stroke(Color.secondary.opacity(0.16), lineWidth: 0.5)
            )
    }

    private var frameAlignment: Alignment {
        switch alignment {
        case .left: return .leading
        case .center: return .center
        case .right: return .trailing
        }
    }

    private var textAlignment: TextAlignment {
        switch alignment {
        case .left: return .leading
        case .center: return .center
        case .right: return .trailing
        }
    }
}

private struct MarkdownQuoteView: View {
    let blocks: [MarkdownBlock]
    let roleDisplayName: (String) -> String
    let forwardRoles: [RoleProfile]
    let canForward: Bool
    let onForwardCode: ((RoleProfile, String) -> Void)?
    let onOpenFileLink: ((WorkspaceFileLinkTarget) -> Void)?
    var markdownDepth: Int = 0

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            ForEach(Array(blocks.enumerated()), id: \.offset) { _, block in
                MarkdownBlockView(
                    block: block,
                    roleDisplayName: roleDisplayName,
                    forwardRoles: forwardRoles,
                    canForward: canForward,
                    onForwardCode: onForwardCode,
                    onOpenFileLink: onOpenFileLink,
                    markdownDepth: markdownDepth
                )
            }
        }
        .padding(.leading, 12)
        .padding(.trailing, 10)
        .padding(.vertical, 8)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(
            Color.secondary.opacity(0.07),
            in: RoundedRectangle(cornerRadius: 8, style: .continuous)
        )
        .overlay(alignment: .leading) {
            Rectangle()
                .fill(Color.accentColor.opacity(0.45))
                .frame(width: 3)
        }
        .clipShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
    }
}

private struct MarkdownListBlockView: View {
    let items: [MarkdownListItem]
    let depth: Int
    let roleDisplayName: (String) -> String
    let forwardRoles: [RoleProfile]
    let canForward: Bool
    let onForwardCode: ((RoleProfile, String) -> Void)?
    let onOpenFileLink: ((WorkspaceFileLinkTarget) -> Void)?
    var markdownDepth: Int = 0

    var body: some View {
        VStack(alignment: .leading, spacing: 4) {
            ForEach(Array(items.enumerated()), id: \.offset) { _, item in
                MarkdownListItemView(
                    item: item,
                    depth: depth,
                    roleDisplayName: roleDisplayName,
                    forwardRoles: forwardRoles,
                    canForward: canForward,
                    onForwardCode: onForwardCode,
                    onOpenFileLink: onOpenFileLink,
                    markdownDepth: markdownDepth
                )
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
    }
}

private struct MarkdownListItemView: View {
    let item: MarkdownListItem
    let depth: Int
    let roleDisplayName: (String) -> String
    let forwardRoles: [RoleProfile]
    let canForward: Bool
    let onForwardCode: ((RoleProfile, String) -> Void)?
    let onOpenFileLink: ((WorkspaceFileLinkTarget) -> Void)?
    var markdownDepth: Int = 0

    private var markerText: String {
        if item.ordered { return "\(item.ordinal ?? 1)." }
        switch depth % 3 {
        case 1: return "◦"
        case 2: return "▪"
        default: return "•"
        }
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 4) {
            HStack(alignment: .firstTextBaseline, spacing: 6) {
                Text(markerText)
                    .font(.callout.weight(.semibold))
                    .foregroundStyle(.secondary)
                    .frame(minWidth: 18, alignment: .trailing)
                MarkdownInlineText(text: item.text, font: .callout)
                    .frame(maxWidth: .infinity, alignment: .leading)
            }
            if !item.blocks.isEmpty {
                VStack(alignment: .leading, spacing: 6) {
                    ForEach(Array(item.blocks.enumerated()), id: \.offset) { _, block in
                        MarkdownBlockView(
                            block: block,
                            roleDisplayName: roleDisplayName,
                            forwardRoles: forwardRoles,
                            canForward: canForward,
                            onForwardCode: onForwardCode,
                            onOpenFileLink: onOpenFileLink,
                            markdownDepth: markdownDepth
                        )
                    }
                }
                .padding(.leading, 24)
            }
            if !item.children.isEmpty {
                MarkdownListBlockView(
                    items: item.children,
                    depth: depth + 1,
                    roleDisplayName: roleDisplayName,
                    forwardRoles: forwardRoles,
                    canForward: canForward,
                    onForwardCode: onForwardCode,
                    onOpenFileLink: onOpenFileLink,
                    markdownDepth: markdownDepth
                )
                .padding(.leading, 18)
            }
        }
    }
}

private struct MarkdownDispatchBadge: View {
    let title: String
    let value: String

    var body: some View {
        HStack(spacing: 3) {
            Text(title)
                .font(.caption2)
                .foregroundStyle(.secondary)
            Text(value)
                .font(.caption2.weight(.semibold))
                .lineLimit(1)
        }
        .padding(.horizontal, 7)
        .padding(.vertical, 3)
        .background(Color.secondary.opacity(0.10), in: Capsule())
        .fixedSize(horizontal: true, vertical: false)
    }
}

private struct MarkdownDispatchProposalView: View {
    let proposal: PigeonDispatchProposal
    let raw: String
    let roleDisplayName: (String) -> String

    @State private var expanded = false

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack(spacing: 6) {
                Image(systemName: "arrowshape.turn.up.right.2")
                    .font(.caption.weight(.semibold))
                    .foregroundStyle(Color.accentColor)
                Text("跨角色派发提案")
                    .font(.caption.weight(.bold))
                Spacer(minLength: 6)
                Button {
                    withAnimation(.easeInOut(duration: 0.15)) {
                        expanded.toggle()
                    }
                } label: {
                    HStack(spacing: 3) {
                        Text(expanded ? "收起原文" : "查看原文")
                        Image(systemName: expanded ? "chevron.up" : "chevron.down")
                    }
                    .font(.caption2.weight(.semibold))
                    .foregroundStyle(.secondary)
                    .padding(.horizontal, 7)
                    .padding(.vertical, 3)
                    .background(Color.secondary.opacity(0.10), in: Capsule())
                }
                .buttonStyle(.plain)
                .fixedSize(horizontal: true, vertical: false)
            }

            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 6) {
                    MarkdownDispatchBadge(
                        title: "目标",
                        value: roleDisplayName(proposal.targetSlot)
                    )
                    MarkdownDispatchBadge(
                        title: "权限",
                        value: proposal.permissionDisplayName
                    )
                    MarkdownDispatchBadge(
                        title: "会话",
                        value: proposal.sessionModeDisplayName
                    )
                }
            }

            if !proposal.title.isEmpty {
                Text(proposal.title)
                    .font(.callout.weight(.semibold))
                    .fixedSize(horizontal: false, vertical: true)
            }
            if !proposal.summary.isEmpty {
                Text(proposal.summary)
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    .lineLimit(3)
                    .fixedSize(horizontal: false, vertical: true)
            }

            if expanded {
                Divider().opacity(0.5)
                ScrollView([.horizontal, .vertical]) {
                    Text(raw)
                        .font(.system(.caption, design: .monospaced))
                        .textSelection(.enabled)
                        .fixedSize(horizontal: true, vertical: true)
                }
                .frame(maxHeight: 220)
            }
        }
        .padding(10)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(
            Color.accentColor.opacity(0.06),
            in: RoundedRectangle(cornerRadius: 10, style: .continuous)
        )
        .overlay(
            RoundedRectangle(cornerRadius: 10, style: .continuous)
                .stroke(Color.accentColor.opacity(0.22), lineWidth: 1)
        )
    }
}
