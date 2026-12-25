import SwiftUI

/// Inline artifact card. Tapping it asks the server for the bounded preview
/// (GET /v0/artifacts/{id}); the app never fetches the original path or opens
/// a web view.
struct ArtifactCardView: View {
    @ObservedObject var store: PigeonStore
    let message: MessageView
    @State private var showingPreview = false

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
                Text(bodyMeta?.mediaType ?? "未知媒体类型")
                    .font(.callout.weight(.semibold))
                if let digest = bodyMeta?.digest {
                    Text("SHA-256 \(digest.prefix(20))…")
                        .font(.caption.monospaced())
                        .foregroundStyle(.secondary)
                }
                if let size = bodyMeta?.size {
                    Text("\(size) 字节").font(.caption).foregroundStyle(.secondary)
                }
                Text("点击查看受控只读预览（纯文本 / Markdown / diff）")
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
            ArtifactPreviewSheet(store: store, artifactID: artifactID, metadata: bodyMeta)
        }
    }
}

struct ArtifactPreviewSheet: View {
    @ObservedObject var store: PigeonStore
    let artifactID: String
    let metadata: ReportArtifactBody?
    @Environment(\.dismiss) private var dismiss
    @State private var preview: ArtifactPreview?
    @State private var loading = true
    @State private var errorText: String?

    var body: some View {
        NavigationStack {
            Group {
                if loading {
                    ProgressView("加载受控读取预览…")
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
        preview = await store.loadArtifactPreview(artifactID: artifactID, maxBytes: 64 * 1024)
        if preview == nil { errorText = store.lastArtifactError ?? "无法加载产物预览" }
        loading = false
    }

    @ViewBuilder
    private func previewContent(_ preview: ArtifactPreview) -> some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 12) {
                HStack {
                    Text(preview.mediaType)
                        .font(.caption.monospaced())
                        .padding(.horizontal, 8)
                        .padding(.vertical, 3)
                        .background(Color.secondary.opacity(0.12), in: Capsule())
                    Spacer()
                    Text("只读").font(.caption.weight(.semibold)).foregroundStyle(.secondary)
                }
                Group {
                    Text("完整 SHA-256").font(.caption.weight(.bold))
                    Text(preview.digest)
                        .font(.caption.monospaced())
                        .textSelection(.enabled)
                    Text("字节数 \(preview.bytes) · 预览 \(preview.previewBytes) 字节")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                }
                if preview.truncated {
                    Label("预览已截断 · 仅显示服务端返回的受控纯文本前缀", systemImage: "scissors")
                        .font(.callout)
                        .foregroundStyle(.orange)
                }
                Divider()
                // Plain Text only: no HTML, Markdown evaluation, script or
                // remote resource is ever rendered in this preview.
                Text(preview.preview)
                    .font(.system(.body, design: .monospaced))
                    .textSelection(.enabled)
                    .frame(maxWidth: .infinity, alignment: .leading)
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
