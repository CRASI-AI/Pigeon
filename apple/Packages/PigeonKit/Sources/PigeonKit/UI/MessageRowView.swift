import SwiftUI

/// Resolves a role/provider key against the read-only engine catalog: direct
/// catalog key first, then the canonical engine id for legacy aliases.
enum EngineCatalogLookup {
    static func entry(
        for providerKind: String?,
        catalog: [String: EngineCatalogEntry]
    ) -> EngineCatalogEntry? {
        let key = (providerKind ?? "")
            .trimmingCharacters(in: .whitespacesAndNewlines)
            .lowercased()
        guard !key.isEmpty else { return nil }
        if let direct = catalog[key] { return direct }
        guard let spec = EngineRegistry.lookup(key) else { return nil }
        return catalog[spec.id]
    }
}

/// Immutable presentation snapshot for one chat row. Every value the row
/// renders is derived once by the timeline from pure presentation helpers, so
/// the row itself holds no mutable state, no observation, and no per-row
/// filters.
struct MessageRowDisplayModel: Equatable, Identifiable {
    let message: MessageView
    let authorName: String
    let authorSlot: String?
    let isHuman: Bool
    let roleTone: RoleTone
    let renderedBody: PigeonRenderedMessageBody
    /// Presentation-only collapsed preview of `renderedBody.text`. Copy and
    /// quick-forward keep using the full raw text regardless of this state.
    let bodyCollapse: MessageBodyCollapsePreview
    let isBodyExpanded: Bool
    let isExternalSync: Bool
    let isRunningProgress: Bool
    let runningProgressText: String
    let isWideCard: Bool
    let reportDoneArtifactIDs: [String]
    let dispatchModelTag: String?
    let dispatchEffortTag: String?
    let statusBadgeLabel: String
    let isFailedReportDone: Bool
    let quickForwardRoles: [RoleProfile]
    let quickForwardBody: String?
    let copyText: String
    let plainText: String
    let isArchivedMission: Bool
    let canWrite: Bool
    let roles: [RoleProfile]

    var id: String { message.id }
    var canQuickForward: Bool { quickForwardBody != nil && !quickForwardRoles.isEmpty }
    var canCopyMessage: Bool { !copyText.isEmpty }
    var avatarLookup: String { authorSlot ?? authorName }
    var isBodyCollapsible: Bool { bodyCollapse.isCollapsible }
    var isBodyCollapsed: Bool { bodyCollapse.isCollapsible && !isBodyExpanded }
    var displayBodyText: String {
        isBodyCollapsed ? bodyCollapse.previewText : renderedBody.text
    }
    var bodyToggleTitle: String {
        isBodyCollapsed ? bodyCollapse.expandButtonTitle : bodyCollapse.collapseButtonTitle
    }

    /// Build the row snapshot from already-scoped mission data. The caller
    /// builds `sessionsByID` once from ALL sessions of this mission (including
    /// inactive ones) so the author resolution matches the legacy per-row
    /// filter over the mission's sessions.
    static func make(
        message: MessageView,
        sessionsByID: [String: SessionSnapshot],
        roles: [RoleProfile],
        engineCatalog: [String: EngineCatalogEntry],
        isArchivedMission: Bool,
        canWrite: Bool,
        isExpanded: Bool = false
    ) -> MessageRowDisplayModel {
        let author = HumanPresentation.authorDisplay(
            for: message,
            sessionsByID: sessionsByID,
            roles: roles
        )
        let renderedBody = MessagePresentation.renderedBody(for: message)
        let bodyCollapse = MessageBodyCollapsePolicy.standard.preview(
            for: renderedBody.text,
            kind: message.kind
        )
        let plainText = makePlainText(for: message, roles: roles)
        return MessageRowDisplayModel(
            message: message,
            authorName: author.name,
            authorSlot: author.slot,
            isHuman: author.isHuman,
            roleTone: HumanPresentation.roleTone(
                slot: author.slot ?? author.name,
                roles: roles
            ),
            renderedBody: renderedBody,
            bodyCollapse: bodyCollapse,
            isBodyExpanded: isExpanded && bodyCollapse.isCollapsible,
            isExternalSync: renderedBody.isExternalSync,
            isRunningProgress: message.kind == PigeonMessageKind.reportProgress,
            runningProgressText: makeRunningProgressText(
                for: message, renderedBody: renderedBody
            ),
            isWideCard: message.kind == PigeonMessageKind.gateCard
                || message.kind == PigeonMessageKind.reportArtifact,
            reportDoneArtifactIDs: ReportDoneArtifacts.normalizedIDs(for: message),
            dispatchModelTag: makeDispatchModelTag(
                for: message, engineCatalog: engineCatalog
            ),
            dispatchEffortTag: makeDispatchEffortTag(for: message),
            statusBadgeLabel: MessagePresentation.statusBadgeLabel(for: message),
            isFailedReportDone: MessagePresentation.isFailedReportDone(message),
            quickForwardRoles: HandoffQuickForward.eligibleRoles(roles),
            quickForwardBody: HandoffQuickForward.bodyText(for: message),
            copyText: message.kind == PigeonMessageKind.commandDispatch
                ? plainText
                : MessagePresentation.rawBodyText(for: message),
            plainText: plainText,
            isArchivedMission: isArchivedMission,
            canWrite: canWrite,
            roles: roles
        )
    }

    private static func makeRunningProgressText(
        for message: MessageView,
        renderedBody: PigeonRenderedMessageBody
    ) -> String {
        let raw = message.reportProgressBody?.text ?? renderedBody.text
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        return trimmed.isEmpty ? "正在处理…" : trimmed
    }

    private static func makeDispatchModelTag(
        for message: MessageView,
        engineCatalog: [String: EngineCatalogEntry]
    ) -> String? {
        guard let raw = message.dispatchBody?.model?
            .trimmingCharacters(in: .whitespacesAndNewlines), !raw.isEmpty else {
            return nil
        }
        if let provider = message.dispatchDisplayDetails?.providerKind,
           let option = EngineCatalogLookup.entry(
               for: provider, catalog: engineCatalog
           )?.models.first(where: { candidate in candidate.id == raw }) {
            return option.displayName
        }
        return raw
    }

    private static func makeDispatchEffortTag(for message: MessageView) -> String? {
        guard let raw = message.dispatchBody?.reasoningEffort?
            .trimmingCharacters(in: .whitespacesAndNewlines), !raw.isEmpty else {
            return nil
        }
        return HumanPresentation.reasoningEffortDisplayName(raw)
    }

    /// Same dispatch-heading text the legacy row produced: roles-aware seat
    /// name, engine/permission/objective tags, a 12-character native-session
    /// prefix, and the prompt lines; non-dispatch messages fall back to the
    /// shared plain-text presentation.
    private static func makePlainText(
        for message: MessageView,
        roles: [RoleProfile]
    ) -> String {
        if message.kind == PigeonMessageKind.commandDispatch,
           let dispatch = message.dispatchBody {
            let slot = HumanPresentation.roleDisplayName(slot: dispatch.slot, roles: roles)
            let details = message.dispatchDisplayDetails
            var lines: [String] = []
            let engine = details?.providerKind.map { kind in
                HumanPresentation.quotaProviderDisplayName(kind)
            }
            let permission = details?.permissionTier.map { tier in
                HumanPresentation.workspacePermissionDisplayName(tier)
            }
            let tags = [
                engine,
                permission,
                MessagePresentation.dispatchObjectiveLabel(dispatch.objectiveRef),
            ].compactMap { value in value }
            let heading = tags.isEmpty ? "" : " · " + tags.joined(separator: " · ")
            lines.append("派发给 \(slot)" + heading)
            if let nativeID = details?.nativeSessionID, !nativeID.isEmpty {
                lines.append("续接会话 · \(String(nativeID.prefix(12)))")
            }
            if let prompt = details?.prompt, !prompt.isEmpty {
                lines.append(prompt)
            }
            return lines.joined(separator: "\n")
        }
        return MessagePresentation.fallbackText(for: message)
    }
}

/// One chat message bubble/card. Renders only the immutable `model`; all
/// data-backed work (gate/artifact cards, artifact images, preview sheets,
/// forwarding) arrives through narrow closures owned by the parent page.
///
/// Equatable compares only the rendered snapshot and layout width so a parent
/// timeline re-render does not rebuild every row for fresh closure instances.
struct MessageRow: View, Equatable {
    let model: MessageRowDisplayModel
    let containerWidth: CGFloat
    let onForward: (RoleProfile, String) -> Void
    let onOpenFileLink: (WorkspaceFileLinkTarget) -> Void
    let onOpenArtifact: (String) -> Void
    let onOpenImage: (String) -> Void
    let onOpenCard: (MessageView) -> AnyView
    let attachmentImage: (String) -> AnyView
    let onToggleBodyExpansion: () -> Void

    private static let avatarSize: CGFloat = 26
    private static let avatarGap: CGFloat = 8

    static func == (lhs: MessageRow, rhs: MessageRow) -> Bool {
        lhs.model == rhs.model && lhs.containerWidth == rhs.containerWidth
    }

    private var roleColor: Color {
        model.roleTone.color
    }

    private var maxContentWidth: CGFloat {
        let available = max(containerWidth, 0)
        if model.isHuman {
            return min(available * 0.78, 560)
        }
        let reservedForAvatar = Self.avatarSize + Self.avatarGap
        let ratio: CGFloat = model.isWideCard ? 0.88 : 0.82
        let cap: CGFloat = model.isWideCard ? 680 : 640
        return min(available * ratio, cap, max(available - reservedForAvatar, 0))
    }

    @ViewBuilder
    private var dispatchMetaTags: some View {
        if let dispatchModelTag = model.dispatchModelTag {
            Text("· \(dispatchModelTag)")
                .font(.caption2)
                .foregroundStyle(.secondary)
                .lineLimit(1)
        }
        if let dispatchEffortTag = model.dispatchEffortTag {
            Text("· \(dispatchEffortTag)")
                .font(.caption2)
                .foregroundStyle(.secondary)
                .lineLimit(1)
        }
    }

    var body: some View {
        Group {
            if model.isRunningProgress {
                HStack(alignment: .center, spacing: Self.avatarGap) {
                    RoleAvatar(slot: model.avatarLookup, roles: model.roles)
                    HStack(spacing: 7) {
                        ProgressView()
                            .controlSize(.small)
                        Text(model.authorName)
                            .font(.caption.weight(.semibold))
                        Text("·")
                            .foregroundStyle(.secondary)
                        Text(model.runningProgressText)
                            .font(.callout)
                            .foregroundStyle(.secondary)
                            .lineLimit(2)
                            .fixedSize(horizontal: false, vertical: true)
                    }
                    .padding(.horizontal, 12)
                    .padding(.vertical, 8)
                    .background(
                        roleColor.opacity(0.07),
                        in: RoundedRectangle(cornerRadius: 12, style: .continuous)
                    )
                    .overlay(
                        RoundedRectangle(cornerRadius: 12, style: .continuous)
                            .stroke(roleColor.opacity(0.18), lineWidth: 1)
                    )
                    .frame(maxWidth: maxContentWidth, alignment: .leading)
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                .accessibilityElement(children: .combine)
                .accessibilityLabel("\(model.authorName) · \(model.runningProgressText)")
            } else if model.isHuman {
                VStack(alignment: .trailing, spacing: 5) {
                    header
                    bubbleSurface
                }
                .frame(width: maxContentWidth, alignment: .trailing)
                .frame(maxWidth: .infinity, alignment: .trailing)
            } else {
                HStack(alignment: .top, spacing: Self.avatarGap) {
                    RoleAvatar(slot: model.avatarLookup, roles: model.roles)
                    VStack(alignment: .leading, spacing: 5) {
                        header
                        bubbleSurface
                    }
                    .frame(width: maxContentWidth, alignment: .leading)
                }
                .frame(maxWidth: .infinity, alignment: .leading)
            }
        }
    }

    private func shortArtifactReference(_ artifactID: String) -> String {
        guard artifactID.count > 24 else { return artifactID }
        return "\(artifactID.prefix(12))…\(artifactID.suffix(8))"
    }

    private var reportDoneArtifactSection: some View {
        VStack(alignment: .leading, spacing: 6) {
            Divider()
            HStack(spacing: 5) {
                Image(systemName: "doc.text")
                Text("只读产物")
                    .font(.caption.weight(.bold))
                Spacer(minLength: 0)
            }
            .foregroundStyle(.blue)
            ForEach(
                Array(model.reportDoneArtifactIDs.enumerated()), id: \.offset
            ) { index, artifactID in
                Button {
                    onOpenArtifact(artifactID)
                } label: {
                    HStack(spacing: 8) {
                        Image(systemName: "doc.text")
                            .foregroundStyle(.blue)
                        VStack(alignment: .leading, spacing: 1) {
                            Text(
                                model.reportDoneArtifactIDs.count > 1
                                    ? "只读产物卡 \(index + 1)"
                                    : "只读产物卡"
                            )
                            .font(.callout.weight(.semibold))
                            Text(shortArtifactReference(artifactID))
                                .font(.caption2.monospaced())
                                .foregroundStyle(.secondary)
                                .lineLimit(1)
                                .truncationMode(.middle)
                        }
                        Spacer(minLength: 4)
                        Text("只读")
                            .font(.caption2.weight(.semibold))
                            .foregroundStyle(.secondary)
                        Image(systemName: "chevron.right")
                            .font(.caption2.weight(.semibold))
                            .foregroundStyle(.tertiary)
                    }
                    .padding(.horizontal, 9)
                    .padding(.vertical, 7)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .background(
                        Color.blue.opacity(0.08),
                        in: RoundedRectangle(cornerRadius: 9, style: .continuous)
                    )
                    .overlay(
                        RoundedRectangle(cornerRadius: 9, style: .continuous)
                            .stroke(Color.blue.opacity(0.24), lineWidth: 1)
                    )
                    .contentShape(RoundedRectangle(cornerRadius: 9, style: .continuous))
                }
                .buttonStyle(.plain)
                .accessibilityLabel(
                    model.reportDoneArtifactIDs.count > 1
                        ? "查看只读产物卡 \(index + 1)"
                        : "查看只读产物卡"
                )
                .help("打开只读产物预览")
            }
        }
    }

    private var header: some View {
        HStack(spacing: 6) {
            if model.isHuman {
                Text(model.authorName)
                    .font(.caption.weight(.semibold))
                if model.isExternalSync {
                    externalSyncBadge
                }
                Text(HumanPresentation.shortTimestamp(model.message.createdAt))
                    .font(.caption2)
                    .foregroundStyle(.secondary)
                    .lineLimit(1)
                dispatchMetaTags
            } else {
                Text(model.authorName)
                    .font(.caption.weight(.semibold))
                    .lineLimit(1)
                Text(model.statusBadgeLabel)
                    .font(.caption2.weight(.semibold))
                    .foregroundStyle(messageBadgeColor)
                    .padding(.horizontal, 6)
                    .padding(.vertical, 2)
                    .background(messageBadgeColor.opacity(0.12), in: Capsule())
                if model.isExternalSync {
                    externalSyncBadge
                }
                Text(HumanPresentation.shortTimestamp(model.message.createdAt))
                    .font(.caption2)
                    .foregroundStyle(.secondary)
                    .lineLimit(1)
                dispatchMetaTags
            }
        }
        .frame(
            maxWidth: .infinity,
            alignment: model.isHuman ? .trailing : .leading
        )
    }

    private var externalSyncBadge: some View {
        Text("外部同步")
            .font(.caption2.weight(.semibold))
            .foregroundStyle(Color.blue)
            .padding(.horizontal, 6)
            .padding(.vertical, 2)
            .background(Color.blue.opacity(0.12), in: Capsule())
            .fixedSize(horizontal: true, vertical: false)
    }

    private var messageBadgeColor: Color {
        model.isFailedReportDone ? .orange : roleColor
    }

    @ViewBuilder
    private var bubbleSurface: some View {
        if model.isWideCard {
            messageContent
                .frame(maxWidth: .infinity, alignment: .leading)
        } else {
            VStack(alignment: .leading, spacing: 6) {
                messageContent
                if model.canQuickForward || model.canCopyMessage {
                    messageActionRow
                }
            }
            .padding(.horizontal, 12)
            .padding(.vertical, 9)
            .background(
                bubbleColor,
                in: RoundedRectangle(cornerRadius: 14, style: .continuous)
            )
            .overlay(
                RoundedRectangle(cornerRadius: 14, style: .continuous)
                    .stroke(bubbleStroke, lineWidth: 1)
            )
        }
    }

    private var bubbleColor: Color {
        model.isHuman
            ? Color.accentColor.opacity(0.14)
            : roleColor.opacity(0.08)
    }

    private var bubbleStroke: Color {
        model.isHuman
            ? Color.accentColor.opacity(0.28)
            : roleColor.opacity(0.20)
    }

    private var messageActionRow: some View {
        HStack(spacing: 8) {
            Spacer(minLength: 0)
            if model.canCopyMessage {
                PigeonCopyButton(text: model.copyText)
            }
            if model.canQuickForward {
                quickForwardControl
            }
        }
    }

    private var quickForwardControl: some View {
        let choices = model.quickForwardRoles.map { role in
            PigeonMenuChoice(
                title: "@\(HumanPresentation.roleDisplayName(slot: role.slot, roles: model.roles))",
                systemImage: "person.crop.circle"
            ) {
                if let body = model.quickForwardBody {
                    onForward(role, body)
                }
            }
        }
        return PigeonCapsuleMenu(
            choices: choices,
            menuAccessibilityLabel: "转派给其他角色",
            helpText: "把这条回复填入底部输入栏并选择转派角色，不会直接发送"
        ) {
            Label("转派给…", systemImage: "arrowshape.turn.up.right")
                .font(.caption2.weight(.semibold))
                .foregroundStyle(.secondary)
                .padding(.horizontal, 8)
                .padding(.vertical, 4)
                .background(Color.secondary.opacity(0.10), in: Capsule())
                .overlay(Capsule().stroke(Color.secondary.opacity(0.18), lineWidth: 1))
        }
        .disabled(!model.canWrite || model.isArchivedMission)
    }

    @ViewBuilder
    private var messageContent: some View {
        switch model.message.kind {
        case PigeonMessageKind.gateCard, PigeonMessageKind.reportArtifact:
            onOpenCard(model.message)
        default:
            if model.message.kind == PigeonMessageKind.reportDone,
               !model.reportDoneArtifactIDs.isEmpty {
                VStack(alignment: .leading, spacing: 10) {
                    messageBody
                    reportDoneArtifactSection
                }
            } else {
                messageBody
            }
        }
    }

    @ViewBuilder
    private var messageBody: some View {
        if model.message.kind == PigeonMessageKind.commandDispatch {
            VStack(alignment: .leading, spacing: 8) {
                Text(model.plainText)
                    .textSelection(.enabled)
                    .fixedSize(horizontal: false, vertical: true)
                if !model.message.dispatchAttachmentIDs.isEmpty {
                    dispatchAttachmentGrid
                }
            }
        } else if model.isHuman {
            Text(model.renderedBody.text)
                .textSelection(.enabled)
                .fixedSize(horizontal: false, vertical: true)
        } else {
            VStack(alignment: .leading, spacing: 8) {
                MarkdownMessageView(
                    model.displayBodyText,
                    roleDisplayName: { slot in
                        HumanPresentation.roleDisplayName(slot: slot, roles: model.roles)
                    },
                    forwardRoles: model.quickForwardRoles,
                    canForward: model.canWrite && !model.isArchivedMission,
                    onForwardCode: { role, codeBody in
                        onForward(role, codeBody)
                    },
                    onOpenFileLink: onOpenFileLink
                )
                .textSelection(.enabled)
                if model.isBodyCollapsible {
                    bodyExpansionButton
                }
            }
        }
    }

    private var bodyExpansionButton: some View {
        Button {
            onToggleBodyExpansion()
        } label: {
            HStack(spacing: 4) {
                Image(systemName: model.isBodyCollapsed ? "chevron.down" : "chevron.up")
                    .font(.caption2.weight(.semibold))
                Text(model.bodyToggleTitle)
                    .font(.caption2.weight(.semibold))
            }
            .foregroundStyle(.secondary)
            .padding(.horizontal, 10)
            .padding(.vertical, 5)
            .background(Color.secondary.opacity(0.10), in: Capsule())
            .overlay(Capsule().stroke(Color.secondary.opacity(0.18), lineWidth: 1))
            .contentShape(Capsule())
        }
        .buttonStyle(.plain)
        .accessibilityLabel(model.bodyToggleTitle)
        .help(model.isBodyCollapsed ? "展开完整消息正文" : "收起到预览正文")
    }

    private var dispatchAttachmentGrid: some View {
        let ids = model.message.dispatchAttachmentIDs
        return LazyVGrid(
            columns: [
                GridItem(.adaptive(minimum: 82, maximum: 82), spacing: 6, alignment: .leading)
            ],
            alignment: .leading,
            spacing: 6
        ) {
            ForEach(Array(ids.enumerated()), id: \.offset) { _, artifactID in
                Button {
                    onOpenImage(artifactID)
                } label: {
                    attachmentImage(artifactID)
                        .frame(width: 82, height: 82)
                        .clipShape(RoundedRectangle(cornerRadius: 9, style: .continuous))
                        .overlay(
                            RoundedRectangle(cornerRadius: 9, style: .continuous)
                                .stroke(Color.secondary.opacity(0.25), lineWidth: 1)
                        )
                }
                .buttonStyle(.plain)
                .accessibilityLabel("查看附图")
            }
        }
        .frame(maxWidth: 260, alignment: .leading)
    }
}

enum HandoffQuickForward {
    /// Enabled seats whose engine has a registered downlink executor, in the
    /// same display order used by the composer capsules.
    static func eligibleRoles(_ roles: [RoleProfile]) -> [RoleProfile] {
        roles.filter { role in
            role.enabled && ComposerRouting.isExecutionEngineReady(role.providerKind)
        }.sorted { lhs, rhs in
            if lhs.sortOrder != rhs.sortOrder { return lhs.sortOrder < rhs.sortOrder }
            if lhs.slot != rhs.slot { return lhs.slot < rhs.slot }
            return lhs.displayName < rhs.displayName
        }
    }

    /// The reply body that should become the next dispatch prompt. Progress
    /// uses its text, done uses its outcome; other kinds (including human
    /// messages and gate cards) are not quick-forward sources.
    static func bodyText(for message: MessageView) -> String? {
        let raw: String?
        switch message.kind {
        case PigeonMessageKind.reportDone:
            raw = message.reportDoneBody?.outcome
        case PigeonMessageKind.reportProgress:
            raw = message.reportProgressBody?.text
        default:
            raw = nil
        }
        guard let raw else { return nil }
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        return trimmed.isEmpty ? nil : trimmed
    }
}

enum ReportDoneArtifacts {
    static func normalizedIDs(for message: MessageView) -> [String] {
        guard message.kind == PigeonMessageKind.reportDone,
              let body = message.reportDoneBody else { return [] }
        var seen = Set<String>()
        var ids: [String] = []
        for rawID in body.artifactIDs {
            let id = rawID.trimmingCharacters(in: .whitespacesAndNewlines)
            guard !id.isEmpty, seen.insert(id).inserted else { continue }
            ids.append(id)
        }
        return ids
    }
}
