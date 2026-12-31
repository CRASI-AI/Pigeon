import SwiftUI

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
