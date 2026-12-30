import Foundation
import SwiftUI

/// Identifiable wrapper used by presenting views so clicking the same file
/// with a different line anchor always opens a fresh preview sheet.
struct WorkspaceFilePreviewRequest: Identifiable, Equatable {
    let id = UUID()
    let target: WorkspaceFileLinkTarget
}

enum WorkspaceCodeTokenKind: Equatable, Sendable {
    case plain
    case keyword
    case comment
    case string
    case number
}

struct WorkspaceCodeToken: Equatable, Sendable {
    let text: String
    let kind: WorkspaceCodeTokenKind
}

struct WorkspaceHighlightedLine: Equatable, Sendable {
    let number: Int
    let tokens: [WorkspaceCodeToken]
}

/// Lightweight, dependency-free line tokenizer used by the code preview.
/// It recognizes keywords, line/block comments, string literals and numeric
/// constants for the common languages the Hub can classify.
enum WorkspaceCodeHighlighter {
    private struct CommentSyntax {
        let line: String?
        let blockStart: String?
        let blockEnd: String?
    }

    private static let swiftKeywords: Set<String> = [
        "actor", "any", "as", "async", "await", "break", "case", "catch",
        "class", "continue", "default", "defer", "deinit", "do", "else",
        "enum", "extension", "fallthrough", "false", "fileprivate", "final",
        "for", "func", "get", "guard", "if", "import", "in", "init", "inout",
        "internal", "is", "let", "mutating", "nil", "nonisolated", "open",
        "operator", "override", "private", "protocol", "public", "repeat",
        "required", "rethrows", "return", "self", "set", "some", "static",
        "struct", "subscript", "super", "switch", "throw", "throws", "true",
        "try", "typealias", "var", "where", "while",
    ]

    private static let goKeywords: Set<String> = [
        "break", "case", "chan", "const", "continue", "default", "defer",
        "else", "fallthrough", "false", "for", "func", "go", "goto", "if",
        "import", "interface", "map", "nil", "package", "range", "return",
        "select", "struct", "switch", "true", "type", "var",
    ]

    private static let pythonKeywords: Set<String> = [
        "and", "as", "assert", "async", "await", "break", "class", "continue",
        "def", "del", "elif", "else", "except", "False", "finally", "for",
        "from", "global", "if", "import", "in", "is", "lambda", "None",
        "nonlocal", "not", "or", "pass", "raise", "return", "True", "try",
        "while", "with", "yield",
    ]

    private static let javascriptKeywords: Set<String> = [
        "as", "async", "await", "break", "case", "catch", "class", "const",
        "continue", "debugger", "default", "delete", "do", "else", "enum",
        "export", "extends", "false", "finally", "for", "from", "function",
        "if", "implements", "import", "in", "instanceof", "interface", "let",
        "new", "null", "of", "private", "protected", "public", "readonly",
        "return", "static", "super", "switch", "this", "throw", "true", "try",
        "type", "typeof", "undefined", "var", "void", "while", "with", "yield",
    ]

    private static let shellKeywords: Set<String> = [
        "case", "do", "done", "elif", "else", "esac", "export", "fi", "for",
        "function", "if", "in", "local", "readonly", "return", "select",
        "then", "until", "while",
    ]

    private static let sqlKeywords: Set<String> = [
        "ALL", "ALTER", "AND", "AS", "ASC", "BETWEEN", "BY", "CASE", "CREATE",
        "DELETE", "DESC", "DISTINCT", "DROP", "ELSE", "END", "EXISTS", "FROM",
        "GROUP", "HAVING", "IN", "INDEX", "INSERT", "INTO", "IS", "JOIN",
        "LEFT", "LIKE", "LIMIT", "NOT", "NULL", "ON", "OR", "ORDER", "OUTER",
        "PRIMARY", "SELECT", "SET", "TABLE", "THEN", "UNION", "UPDATE", "VALUES",
        "VIEW", "WHEN", "WHERE",
    ]

    private static let rustKeywords: Set<String> = [
        "as", "async", "await", "break", "const", "continue", "crate", "dyn",
        "else", "enum", "extern", "false", "fn", "for", "if", "impl", "in",
        "let", "loop", "match", "mod", "move", "mut", "pub", "ref", "return",
        "self", "Self", "static", "struct", "super", "trait", "true", "type",
        "unsafe", "use", "where", "while",
    ]

    private static let javaKeywords: Set<String> = [
        "abstract", "boolean", "break", "byte", "case", "catch", "char",
        "class", "const", "continue", "default", "do", "double", "else",
        "enum", "extends", "false", "final", "finally", "float", "for",
        "if", "implements", "import", "instanceof", "int", "interface",
        "long", "native", "new", "null", "package", "private", "protected",
        "public", "return", "short", "static", "super", "switch", "this",
        "throw", "throws", "true", "try", "void", "while",
    ]

    private static let fallbackKeywords: Set<String> = [
        "break", "case", "class", "const", "continue", "default", "def",
        "else", "enum", "export", "false", "fn", "for", "func", "function",
        "if", "import", "in", "interface", "let", "match", "nil", "null",
        "package", "private", "public", "return", "static", "struct",
        "switch", "true", "type", "var", "while",
    ]

    static func keywords(for language: String) -> Set<String> {
        switch language.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() {
        case "swift":
            return swiftKeywords
        case "go":
            return goKeywords
        case "python":
            return pythonKeywords
        case "typescript", "javascript":
            return javascriptKeywords
        case "shell":
            return shellKeywords
        case "sql":
            return sqlKeywords
        case "rust":
            return rustKeywords
        case "java", "kotlin", "csharp", "scala":
            return javaKeywords
        case "json":
            return ["true", "false", "null"]
        case "yaml", "toml", "ini":
            return ["true", "false", "null", "yes", "no", "on", "off"]
        case "markdown", "text":
            return []
        default:
            return fallbackKeywords
        }
    }

    private static func commentSyntax(for language: String) -> CommentSyntax {
        switch language.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() {
        case "python", "shell", "ruby", "yaml", "toml", "ini", "makefile",
             "dockerfile", "r":
            return CommentSyntax(line: "#", blockStart: nil, blockEnd: nil)
        case "sql":
            return CommentSyntax(line: "--", blockStart: "/*", blockEnd: "*/")
        case "html", "xml":
            return CommentSyntax(line: nil, blockStart: "<!--", blockEnd: "-->")
        case "css", "scss", "sass", "less":
            return CommentSyntax(line: nil, blockStart: "/*", blockEnd: "*/")
        case "json":
            return CommentSyntax(line: nil, blockStart: nil, blockEnd: nil)
        case "markdown", "text":
            return CommentSyntax(line: nil, blockStart: nil, blockEnd: nil)
        default:
            return CommentSyntax(line: "//", blockStart: "/*", blockEnd: "*/")
        }
    }

    static func highlightLines(_ code: String, language: String) -> [WorkspaceHighlightedLine] {
        let normalized = code
            .replacingOccurrences(of: "\r\n", with: "\n")
            .replacingOccurrences(of: "\r", with: "\n")
        var sourceLines = normalized.components(separatedBy: "\n")
        if sourceLines.count > 1, sourceLines.last == "" {
            sourceLines.removeLast()
        }
        if sourceLines.isEmpty {
            sourceLines = [""]
        }
        let normalizedLanguage = language
            .trimmingCharacters(in: .whitespacesAndNewlines)
            .lowercased()
        if normalizedLanguage == "text" {
            return sourceLines.enumerated().map { index, line in
                WorkspaceHighlightedLine(
                    number: index + 1,
                    tokens: line.isEmpty
                        ? []
                        : [WorkspaceCodeToken(text: line, kind: .plain)]
                )
            }
        }
        let keywords = keywords(for: language)
        let syntax = commentSyntax(for: language)
        var inBlockComment = false
        var result: [WorkspaceHighlightedLine] = []
        result.reserveCapacity(sourceLines.count)
        for (index, line) in sourceLines.enumerated() {
            let (tokens, nextBlockState) = tokenizeLine(
                line,
                keywords: keywords,
                syntax: syntax,
                inBlockComment: inBlockComment
            )
            inBlockComment = nextBlockState
            result.append(
                WorkspaceHighlightedLine(number: index + 1, tokens: tokens)
            )
        }
        return result
    }

    /// Convenience helper used by tests and callers that only need token kinds.
    static func tokens(in line: String, language: String) -> [WorkspaceCodeToken] {
        if language.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() == "text" {
            return line.isEmpty ? [] : [WorkspaceCodeToken(text: line, kind: .plain)]
        }
        return tokenizeLine(
            line,
            keywords: keywords(for: language),
            syntax: commentSyntax(for: language),
            inBlockComment: false
        ).0
    }

    private static func tokenizeLine(
        _ line: String,
        keywords: Set<String>,
        syntax: CommentSyntax,
        inBlockComment: Bool
    ) -> ([WorkspaceCodeToken], Bool) {
        let characters = Array(line)
        let lineMarker = syntax.line.map(Array.init)
        let blockStart = syntax.blockStart.map(Array.init)
        let blockEnd = syntax.blockEnd.map(Array.init)
        var index = 0
        var inBlock = inBlockComment
        var tokens: [WorkspaceCodeToken] = []

        func append(_ text: String, _ kind: WorkspaceCodeTokenKind) {
            guard !text.isEmpty else { return }
            if let last = tokens.last, last.kind == kind {
                tokens[tokens.count - 1] = WorkspaceCodeToken(
                    text: last.text + text, kind: kind
                )
            } else {
                tokens.append(WorkspaceCodeToken(text: text, kind: kind))
            }
        }

        while index < characters.count {
            if inBlock {
                guard let blockEnd else { break }
                if let endIndex = find(blockEnd, in: characters, from: index) {
                    let stop = endIndex + blockEnd.count
                    append(String(characters[index..<stop]), .comment)
                    index = stop
                    inBlock = false
                } else {
                    append(String(characters[index...]), .comment)
                    index = characters.count
                }
                continue
            }
            if let lineMarker, matches(lineMarker, in: characters, at: index) {
                append(String(characters[index...]), .comment)
                index = characters.count
                continue
            }
            if let blockStart, let blockEnd,
               matches(blockStart, in: characters, at: index) {
                if let endIndex = find(
                    blockEnd, in: characters, from: index + blockStart.count
                ) {
                    let stop = endIndex + blockEnd.count
                    append(String(characters[index..<stop]), .comment)
                    index = stop
                } else {
                    append(String(characters[index...]), .comment)
                    index = characters.count
                    inBlock = true
                }
                continue
            }
            let character = characters[index]
            if character == "\"" || character == "'" || character == "`" {
                var cursor = index + 1
                while cursor < characters.count {
                    if characters[cursor] == "\\" {
                        cursor += 2
                        continue
                    }
                    if characters[cursor] == character {
                        cursor += 1
                        break
                    }
                    cursor += 1
                }
                let stop = min(cursor, characters.count)
                append(String(characters[index..<stop]), .string)
                index = stop
                continue
            }
            if character.isNumber {
                var cursor = index + 1
                while cursor < characters.count {
                    let next = characters[cursor]
                    if next.isNumber || next.isLetter || next == "_" || next == "." {
                        cursor += 1
                    } else {
                        break
                    }
                }
                append(String(characters[index..<cursor]), .number)
                index = cursor
                continue
            }
            if character.isLetter || character == "_" {
                var cursor = index + 1
                while cursor < characters.count {
                    let next = characters[cursor]
                    if next.isLetter || next.isNumber || next == "_" {
                        cursor += 1
                    } else {
                        break
                    }
                }
                let word = String(characters[index..<cursor])
                append(word, keywords.contains(word) ? .keyword : .plain)
                index = cursor
                continue
            }
            append(String(character), .plain)
            index += 1
        }
        return (tokens, inBlock)
    }

    private static func matches(
        _ pattern: [Character], in characters: [Character], at index: Int
    ) -> Bool {
        guard !pattern.isEmpty, index + pattern.count <= characters.count else {
            return false
        }
        for offset in 0..<pattern.count where characters[index + offset] != pattern[offset] {
            return false
        }
        return true
    }

    private static func find(
        _ pattern: [Character], in characters: [Character], from start: Int
    ) -> Int? {
        guard !pattern.isEmpty, start + pattern.count <= characters.count else {
            return nil
        }
        var index = max(start, 0)
        while index + pattern.count <= characters.count {
            if matches(pattern, in: characters, at: index) {
                return index
            }
            index += 1
        }
        return nil
    }
}

/// Read-only preview sheet for a workspace text/Markdown/code file. Markdown
/// renders through the shared rich Markdown view (with rendered/raw toggle),
/// code gets line numbers, lightweight syntax colors and line-anchor highlight,
/// and plain text stays a clear selectable monospaced read.
struct WorkspaceFilePreviewSheet: View {
    @ObservedObject var store: PigeonStore
    let missionID: String
    let forwardRoles: [RoleProfile]
    let canForward: Bool
    let onForwardCode: (RoleProfile, String) -> Void

    @Environment(\.dismiss) private var dismiss
    @State private var target: WorkspaceFileLinkTarget
    @State private var backStack: [WorkspaceFileLinkTarget] = []
    @State private var preview: WorkspaceFilePreview?
    @State private var loading = true
    @State private var errorText: String?
    @State private var markdownShowsRaw = false

    init(
        store: PigeonStore,
        missionID: String,
        target: WorkspaceFileLinkTarget,
        forwardRoles: [RoleProfile] = [],
        canForward: Bool = false,
        onForwardCode: @escaping (RoleProfile, String) -> Void = { _, _ in }
    ) {
        self._store = ObservedObject(wrappedValue: store)
        self.missionID = missionID
        self.forwardRoles = forwardRoles
        self.canForward = canForward
        self.onForwardCode = onForwardCode
        self._target = State(initialValue: target)
    }

    private var loadKey: String {
        "\(target.path)|\(target.startLine ?? 0)|\(target.endLine ?? 0)"
    }

    private var fallbackName: String {
        let components = target.path.split(separator: "/").map(String.init)
        return components.last ?? target.path
    }

    var body: some View {
        Group {
            #if os(macOS)
            VStack(spacing: 0) {
                MacSheetHeaderBar(
                    title: preview?.displayName ?? fallbackName,
                    onClose: { dismiss() },
                    onBack: backStack.isEmpty ? nil : { goBack() },
                    backAccessibilityLabel: "返回到上一个文件"
                ) {
                    copyButton
                }
                previewBody
            }
            #else
            NavigationStack {
                previewBody
                    .navigationTitle(preview?.displayName ?? fallbackName)
                    .navigationBarTitleDisplayMode(.inline)
                    .toolbar {
                        ToolbarItem(placement: .topBarLeading) {
                            if !backStack.isEmpty {
                                backButton
                            }
                        }
                        ToolbarItemGroup(placement: .topBarTrailing) {
                            copyButton
                            SheetCloseButton(action: { dismiss() })
                        }
                    }
            }
            #endif
        }
        .task(id: loadKey) {
            await loadTarget()
        }
    }

    private var previewBody: some View {
        VStack(spacing: 0) {
            header
            if preview?.truncated == true {
                truncatedBanner
            }
            Divider().opacity(0.4)
            content
        }
    }

    private var copyButton: some View {
        PigeonCopyButton(
            text: preview?.content ?? "",
            title: "复制",
            copiedTitle: "已复制"
        )
        .disabled(preview == nil)
    }

    private var backButton: some View {
        Button {
            goBack()
        } label: {
            Label("返回", systemImage: "chevron.left")
        }
        .accessibilityLabel("返回到上一个文件")
    }

    private var header: some View {
        VStack(alignment: .leading, spacing: 5) {
            HStack(spacing: 8) {
                Image(systemName: fileIcon)
                    .font(.callout.weight(.semibold))
                    .foregroundStyle(.secondary)
                Text(preview?.relativePath ?? target.path)
                    .font(.system(.caption, design: .monospaced))
                    .foregroundStyle(.secondary)
                    .lineLimit(1)
                    .truncationMode(.middle)
                Spacer(minLength: 4)
            }
            if let preview {
                HStack(spacing: 6) {
                    badge(preview.language)
                    badge("\(preview.totalLines) 行")
                    if preview.highlightStart > 0 {
                        let end = max(preview.highlightEnd, preview.highlightStart)
                        badge(
                            preview.highlightStart == end
                                ? "L\(preview.highlightStart)"
                                : "L\(preview.highlightStart)-L\(end)"
                        )
                    }
                    Spacer(minLength: 0)
                }
            }
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 9)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Color.secondary.opacity(0.04))
    }

    private var fileIcon: String {
        switch preview?.kind {
        case "markdown": return "doc.richtext"
        case "code": return "chevron.left.forwardslash.chevron.right"
        default: return "doc.text"
        }
    }

    private func badge(_ text: String) -> some View {
        Text(text)
            .font(.caption2.weight(.semibold))
            .foregroundStyle(.secondary)
            .lineLimit(1)
            .padding(.horizontal, 7)
            .padding(.vertical, 3)
            .background(Color.secondary.opacity(0.10), in: Capsule())
    }

    private var truncatedBanner: some View {
        HStack(spacing: 6) {
            Image(systemName: "info.circle")
            Text("文件较长，当前显示前 128 KB")
                .fixedSize(horizontal: false, vertical: true)
            Spacer(minLength: 0)
        }
        .font(.caption)
        .foregroundStyle(.secondary)
        .padding(.horizontal, 14)
        .padding(.vertical, 7)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Color.secondary.opacity(0.06))
        .accessibilityElement(children: .combine)
    }

    @ViewBuilder
    private var content: some View {
        if loading {
            VStack(spacing: 10) {
                ProgressView()
                Text("正在读取文件…")
                    .font(.callout)
                    .foregroundStyle(.secondary)
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        } else if let preview {
            previewBody(preview)
        } else {
            VStack(spacing: 12) {
                Image(systemName: "exclamationmark.triangle")
                    .font(.title2)
                    .foregroundStyle(.orange)
                Text(errorText ?? "无法读取文件")
                    .font(.callout)
                    .multilineTextAlignment(.center)
                    .fixedSize(horizontal: false, vertical: true)
                Button("重试") {
                    Task { await loadTarget() }
                }
                .buttonStyle(.borderedProminent)
            }
            .padding(24)
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        }
    }

    @ViewBuilder
    private func previewBody(_ preview: WorkspaceFilePreview) -> some View {
        switch preview.kind {
        case "markdown":
            markdownPreview(preview)
        case "code":
            WorkspaceCodeContentView(
                preview: preview,
                syntaxHighlight: true
            )
        default:
            WorkspaceCodeContentView(
                preview: preview,
                syntaxHighlight: false
            )
        }
    }

    @ViewBuilder
    private func markdownPreview(_ preview: WorkspaceFilePreview) -> some View {
        VStack(spacing: 0) {
            HStack(spacing: 10) {
                Picker("显示方式", selection: $markdownShowsRaw) {
                    Text("渲染").tag(false)
                    Text("原文").tag(true)
                }
                .pickerStyle(.segmented)
                .labelsHidden()
                .frame(maxWidth: 180)
                .accessibilityLabel("Markdown 显示方式")
                Spacer(minLength: 0)
            }
            .padding(.horizontal, 14)
            .padding(.vertical, 8)
            Divider().opacity(0.35)
            if markdownShowsRaw {
                ScrollView([.horizontal, .vertical]) {
                    Text(preview.content.isEmpty ? " " : preview.content)
                        .font(.system(.callout, design: .monospaced))
                        .textSelection(.enabled)
                        .fixedSize(horizontal: true, vertical: true)
                        .padding(14)
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
            } else {
                ScrollView {
                    MarkdownMessageView(
                        preview.content,
                        roleDisplayName: { slot in
                            HumanPresentation.roleDisplayName(
                                slot: slot, roles: store.roles
                            )
                        },
                        forwardRoles: forwardRoles,
                        canForward: canForward,
                        onForwardCode: { role, code in
                            onForwardCode(role, code)
                            dismiss()
                        },
                        onOpenFileLink: { nextTarget in
                            open(nextTarget)
                        }
                    )
                    .padding(14)
                    .frame(maxWidth: .infinity, alignment: .leading)
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
            }
        }
    }

    @MainActor
    private func loadTarget() async {
        let requested = target
        loading = true
        preview = nil
        errorText = nil
        markdownShowsRaw = false
        let result = await store.loadWorkspaceFile(
            missionID: missionID,
            path: requested.path,
            startLine: requested.startLine,
            endLine: requested.endLine
        )
        guard !Task.isCancelled, requested == target else { return }
        preview = result
        if result == nil {
            errorText = store.lastWorkspaceFileError ?? "无法读取文件"
        }
        loading = false
    }

    private func open(_ nextTarget: WorkspaceFileLinkTarget) {
        backStack.append(target)
        preview = nil
        loading = true
        target = nextTarget
    }

    private func goBack() {
        guard let previous = backStack.popLast() else { return }
        preview = nil
        loading = true
        target = previous
    }
}

private struct WorkspaceCodeContentView: View {
    let preview: WorkspaceFilePreview
    let lines: [WorkspaceHighlightedLine]
    private let highlightRange: ClosedRange<Int>?
    private let scrollTarget: Int?

    init(preview: WorkspaceFilePreview, syntaxHighlight: Bool) {
        self.preview = preview
        let highlighted = WorkspaceCodeHighlighter.highlightLines(
            preview.content,
            language: syntaxHighlight ? preview.language : "text"
        )
        self.lines = highlighted
        let maxLine = max(highlighted.count, 1)
        if preview.highlightStart > 0 {
            let start = min(max(preview.highlightStart, 1), maxLine)
            let rawEnd = preview.highlightEnd > 0
                ? preview.highlightEnd
                : preview.highlightStart
            let end = min(max(rawEnd, start), maxLine)
            self.highlightRange = start...end
            self.scrollTarget = start
        } else {
            self.highlightRange = nil
            self.scrollTarget = nil
        }
    }

    private var lineNumberWidth: CGFloat {
        let digits = max(2, String(lines.count).count)
        return CGFloat(digits) * 8 + 10
    }

    var body: some View {
        ScrollViewReader { proxy in
            ScrollView([.horizontal, .vertical]) {
                LazyVStack(alignment: .leading, spacing: 0) {
                    ForEach(lines, id: \.number) { line in
                        lineRow(line)
                            .id(line.number)
                    }
                }
                .padding(.vertical, 8)
            }
            .onAppear {
                scrollToTarget(proxy)
            }
            .onChange(of: preview.content) { _, _ in
                scrollToTarget(proxy)
            }
            .onChange(of: preview.highlightStart) { _, _ in
                scrollToTarget(proxy)
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
    }

    @ViewBuilder
    private func lineRow(_ line: WorkspaceHighlightedLine) -> some View {
        let isHighlighted = highlightRange?.contains(line.number) == true
        HStack(alignment: .top, spacing: 0) {
            Text(String(line.number))
                .font(.system(.caption, design: .monospaced))
                .foregroundStyle(isHighlighted ? Color.accentColor : Color.secondary)
                .frame(width: lineNumberWidth, alignment: .trailing)
                .padding(.trailing, 10)
            Text(attributedText(for: line.tokens))
                .font(.system(.callout, design: .monospaced))
                .textSelection(.enabled)
                .fixedSize(horizontal: true, vertical: true)
        }
        .padding(.horizontal, 8)
        .padding(.vertical, 1)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(
            isHighlighted
                ? Color.accentColor.opacity(0.14)
                : Color.clear
        )
        .accessibilityElement(children: .combine)
    }

    private func attributedText(
        for tokens: [WorkspaceCodeToken]
    ) -> AttributedString {
        if tokens.isEmpty {
            return AttributedString(" ")
        }
        var result = AttributedString()
        for token in tokens {
            var piece = AttributedString(token.text)
            piece.foregroundColor = color(for: token.kind)
            result.append(piece)
        }
        return result
    }

    private func color(for kind: WorkspaceCodeTokenKind) -> Color {
        switch kind {
        case .plain: return .primary
        case .keyword: return .purple
        case .comment: return .secondary
        case .string: return .green
        case .number: return .orange
        }
    }

    private func scrollToTarget(_ proxy: ScrollViewProxy) {
        guard let scrollTarget else { return }
        Task { @MainActor in
            try? await Task.sleep(nanoseconds: 80_000_000)
            withAnimation(.easeOut(duration: 0.18)) {
                proxy.scrollTo(scrollTarget, anchor: .center)
            }
        }
    }
}
