import SwiftUI

enum ArtifactPreviewMarkdownMode: String, CaseIterable, Identifiable {
    case rendered = "渲染"
    case source = "原文"

    var id: String { rawValue }
}

enum ArtifactPreviewPresentation {
    static func supportsMarkdownRendering(
        mediaType: String,
        content: String
    ) -> Bool {
        let normalizedType = mediaType
            .split(separator: ";", maxSplits: 1)
            .first
            .map(String.init)?
            .trimmingCharacters(in: .whitespacesAndNewlines)
            .lowercased() ?? ""
        if normalizedType.contains("markdown") { return true }
        return MarkdownDocument.parse(content).blocks.contains { block in
            containsFencedCodeBlock(in: block)
        }
    }

    private static func containsFencedCodeBlock(in block: MarkdownBlock) -> Bool {
        switch block {
        case .codeBlock, .dispatchProposal:
            return true
        case .quote(let blocks):
            return blocks.contains { nested in
                containsFencedCodeBlock(in: nested)
            }
        case .list(let items):
            return containsFencedCodeBlock(in: items)
        default:
            return false
        }
    }

    private static func containsFencedCodeBlock(
        in items: [MarkdownListItem]
    ) -> Bool {
        items.contains { item in
            item.blocks.contains { block in
                containsFencedCodeBlock(in: block)
            } || containsFencedCodeBlock(in: item.children)
        }
    }
}

/// Inline artifact card. Tapping it asks the server for the bounded preview
/// (GET /v0/artifacts/{id}); the app never fetches the original path or opens
/// a web view.
struct ArtifactCardView: View {
    @ObservedObject var store: PigeonStore
    let message: MessageView
    let forwardRoles: [RoleProfile]
    let canForward: Bool
    let onForwardCode: ((RoleProfile, String) -> Void)?
    @State private var showingPreview = false

    init(
        store: PigeonStore,
        message: MessageView,
        forwardRoles: [RoleProfile] = [],
        canForward: Bool = false,
        onForwardCode: ((RoleProfile, String) -> Void)? = nil
    ) {
        self._store = ObservedObject(wrappedValue: store)
        self.message = message
        self.forwardRoles = forwardRoles
        self.canForward = canForward
        self.onForwardCode = onForwardCode
        self._showingPreview = State(initialValue: false)
    }

    private var artifactID: String { message.entityRef ?? "" }
    private var bodyMeta: ReportArtifactBody? { message.reportArtifactBody }

    var body: some View {
        Button {
            showingPreview = true
        } label: {
            VStack(alignment: .leading, spacing: 6) {
                HStack {
                    Image(systemName: "doc.text")
                        .foregroundStyle(.blue)
                    Text("产物卡").font(.caption.weight(.bold))
                    Spacer()
                    Image(systemName: "chevron.right").foregroundStyle(.tertiary)
                }
                Text(HumanPresentation.mediaTypeDisplayName(bodyMeta?.mediaType))
                    .font(.callout.weight(.semibold))
                if let digest = bodyMeta?.digest {
                    Text("SHA-256 \(digest.prefix(20))…")
                        .font(.caption.monospaced())
                        .foregroundStyle(.secondary)
                }
                if let size = bodyMeta?.size {
                    Text("文件大小 \(HumanPresentation.byteCountText(size))")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                }
                Text("点击查看只读预览")
                    .font(.caption)
                    .foregroundStyle(.secondary)
            }
            .padding(10)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(Color.blue.opacity(0.06), in: RoundedRectangle(cornerRadius: 10))
            .overlay(RoundedRectangle(cornerRadius: 10).stroke(Color.blue.opacity(0.25)))
        }
        .buttonStyle(.plain)
        .disabled(artifactID.isEmpty)
        .sheet(isPresented: $showingPreview) {
            ArtifactPreviewSheet(
                store: store,
                artifactID: artifactID,
                metadata: bodyMeta,
                forwardRoles: forwardRoles,
                canForward: canForward,
                onForwardCode: onForwardCode
            )
        }
    }
}

struct ArtifactPreviewSheet: View {
    @ObservedObject var store: PigeonStore
    let artifactID: String
    let metadata: ReportArtifactBody?
    let forwardRoles: [RoleProfile]
    let canForward: Bool
    let onForwardCode: ((RoleProfile, String) -> Void)?
    @Environment(\.dismiss) private var dismiss
    @State private var preview: ArtifactPreview?
    @State private var loading = true
    @State private var errorText: String?
    @State private var markdownMode: ArtifactPreviewMarkdownMode = .rendered

    init(
        store: PigeonStore,
        artifactID: String,
        metadata: ReportArtifactBody?,
        forwardRoles: [RoleProfile] = [],
        canForward: Bool = false,
        onForwardCode: ((RoleProfile, String) -> Void)? = nil
    ) {
        self._store = ObservedObject(wrappedValue: store)
        self.artifactID = artifactID
        self.metadata = metadata
        self.forwardRoles = forwardRoles
        self.canForward = canForward
        self.onForwardCode = onForwardCode
        self._preview = State(initialValue: nil)
        self._loading = State(initialValue: true)
        self._errorText = State(initialValue: nil)
        self._markdownMode = State(initialValue: .rendered)
    }

    var body: some View {
        NavigationStack {
            Group {
                if loading {
                    ProgressView("正在加载只读预览…")
                        .frame(maxWidth: .infinity, maxHeight: .infinity)
                } else if let preview {
                    previewContent(preview)
                } else {
                    VStack(spacing: 8) {
                        Image(systemName: "exclamationmark.triangle")
                            .foregroundStyle(.orange)
                        Text(errorText ?? store.lastArtifactError ?? "无法加载产物预览")
                            .multilineTextAlignment(.center)
                    }
                    .padding()
                }
            }
            .navigationTitle("产物预览")
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("关闭") { dismiss() }
                }
            }
        }
        .task(id: artifactID) { await load() }
    }

    private func load() async {
        loading = true
        errorText = nil
        markdownMode = .rendered
        preview = await store.loadArtifactPreview(artifactID: artifactID, maxBytes: 64 * 1024)
        if preview == nil { errorText = store.lastArtifactError ?? "无法加载产物预览" }
        loading = false
    }

    @ViewBuilder
    private func previewContent(_ preview: ArtifactPreview) -> some View {
        let markdownCapable = ArtifactPreviewPresentation.supportsMarkdownRendering(
            mediaType: preview.mediaType,
            content: preview.preview
        )
        ScrollView {
            VStack(alignment: .leading, spacing: 12) {
                HStack {
                    Text(HumanPresentation.mediaTypeDisplayName(preview.mediaType))
                        .font(.caption.monospaced())
                        .padding(.horizontal, 8)
                        .padding(.vertical, 3)
                        .background(Color.secondary.opacity(0.12), in: Capsule())
                    Spacer()
                    Text("只读").font(.caption.weight(.semibold)).foregroundStyle(.secondary)
                }
                if markdownCapable {
                    HStack(spacing: 8) {
                        Picker("显示方式", selection: $markdownMode) {
                            ForEach(ArtifactPreviewMarkdownMode.allCases) { mode in
                                Text(mode.rawValue).tag(mode)
                            }
                        }
                        .pickerStyle(.segmented)
                        .labelsHidden()
                        .frame(maxWidth: 150)
                        .accessibilityLabel("预览显示方式")
                        Spacer(minLength: 8)
                        PigeonCopyButton(
                            text: preview.preview,
                            title: "复制",
                            copiedTitle: "已复制"
                        )
                    }
                }
                Group {
                    Text("完整 SHA-256").font(.caption.weight(.bold))
                    Text(preview.digest)
                        .font(.caption.monospaced())
                        .textSelection(.enabled)
                    Text(
                        "文件大小 \(HumanPresentation.byteCountText(preview.bytes))"
                            + " · 预览 \(HumanPresentation.byteCountText(Int64(preview.previewBytes)))"
                    )
                        .font(.caption)
                        .foregroundStyle(.secondary)
                }
                if preview.truncated {
                    Label("预览已截断 · 仅显示服务端返回的开头部分", systemImage: "scissors")
                        .font(.callout)
                        .foregroundStyle(.orange)
                }
                Divider()
                // Markdown rendering uses Pigeon's safe value-type parser;
                // HTML, scripts and remote resources are never evaluated.
                if markdownCapable && markdownMode == .rendered {
                    MarkdownMessageView(
                        preview.preview,
                        roleDisplayName: { slot in
                            HumanPresentation.roleDisplayName(slot: slot, roles: store.roles)
                        },
                        forwardRoles: forwardRoles,
                        canForward: canForward,
                        onForwardCode: { role, codeBody in
                            dismiss()
                            onForwardCode?(role, codeBody)
                        }
                    )
                    .textSelection(.enabled)
                    .frame(maxWidth: .infinity, alignment: .leading)
                } else {
                    Text(preview.preview)
                        .font(.system(.body, design: .monospaced))
                        .textSelection(.enabled)
                        .frame(maxWidth: .infinity, alignment: .leading)
                }
                Divider()
                Text("预览 SHA-256：\(preview.previewSHA256)")
                    .font(.caption2.monospaced())
                    .foregroundStyle(.secondary)
                    .textSelection(.enabled)
            }
            .padding()
        }
        #if os(macOS)
        .frame(minWidth: 520, minHeight: 420)
        #endif
    }
}
