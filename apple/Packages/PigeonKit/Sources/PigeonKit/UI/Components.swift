import SwiftUI
#if os(macOS)
import AppKit
#elseif os(iOS)
import UIKit
#endif

#if os(macOS)
typealias PigeonPlatformImage = NSImage
#else
typealias PigeonPlatformImage = UIImage
#endif

extension Image {
    init(pigeonImage image: PigeonPlatformImage) {
        #if os(macOS)
        self.init(nsImage: image)
        #else
        self.init(uiImage: image)
        #endif
    }
}

func pigeonPlatformImage(from data: Data) -> PigeonPlatformImage? {
    #if os(macOS)
    return NSImage(data: data)
    #else
    return UIImage(data: data)
    #endif
}

/// Shared top-right close control for every sheet. Sheets keep native
/// swipe-down / click-outside dismissal enabled without any dismissal blocker.
struct SheetCloseButton: View {
    let action: () -> Void

    private var hitSide: CGFloat {
        #if os(iOS)
        return 44
        #else
        return 32
        #endif
    }

    var body: some View {
        Button(action: action) {
            Image(systemName: "xmark")
                .font(.system(size: 12, weight: .bold))
                .foregroundStyle(.primary)
                .frame(width: 26, height: 26)
                .background(Color.secondary.opacity(0.12), in: Circle())
                .frame(width: hitSide, height: hitSide)
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityLabel("关闭")
        .keyboardShortcut(.cancelAction)
    }
}

#if os(macOS)
/// Native-style top header for macOS sheets. Keeps the title, optional back
/// control, optional trailing tools and the shared close button in one row at
/// the top of the sheet, with a divider underneath.
struct MacSheetHeaderBar<Trailing: View>: View {
    let title: String
    let onClose: () -> Void
    let onBack: (() -> Void)?
    let backAccessibilityLabel: String
    let trailing: Trailing

    init(
        title: String,
        onClose: @escaping () -> Void,
        onBack: (() -> Void)? = nil,
        backAccessibilityLabel: String = "返回",
        @ViewBuilder trailing: () -> Trailing
    ) {
        self.title = title
        self.onClose = onClose
        self.onBack = onBack
        self.backAccessibilityLabel = backAccessibilityLabel
        self.trailing = trailing()
    }

    var body: some View {
        HStack(spacing: 10) {
            if let onBack {
                Button(action: onBack) {
                    Label("返回", systemImage: "chevron.left")
                        .labelStyle(.titleAndIcon)
                        .font(.callout)
                }
                .buttonStyle(.borderless)
                .accessibilityLabel(backAccessibilityLabel)
            }
            Text(title)
                .font(.headline)
                .lineLimit(1)
                .truncationMode(.tail)
            Spacer(minLength: 8)
            trailing
                .buttonStyle(.borderless)
            SheetCloseButton(action: onClose)
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 8)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(.bar)
        .overlay(alignment: .bottom) { Divider() }
    }
}

extension MacSheetHeaderBar where Trailing == EmptyView {
    init(
        title: String,
        onClose: @escaping () -> Void,
        onBack: (() -> Void)? = nil,
        backAccessibilityLabel: String = "返回"
    ) {
        self.init(
            title: title,
            onClose: onClose,
            onBack: onBack,
            backAccessibilityLabel: backAccessibilityLabel
        ) {
            EmptyView()
        }
    }
}
#endif

private func resizedPigeonImage(
    _ image: PigeonPlatformImage, maxDimension: CGFloat, quality: CGFloat
) -> (Data, PigeonPlatformImage)? {
    #if os(macOS)
    let representedWidth = CGFloat(image.representations.map(\.pixelsWide).max() ?? 0)
    let representedHeight = CGFloat(image.representations.map(\.pixelsHigh).max() ?? 0)
    let sourceWidth = max(image.size.width, representedWidth)
    let sourceHeight = max(image.size.height, representedHeight)
    guard sourceWidth > 0, sourceHeight > 0 else { return nil }
    let scale = min(1, maxDimension / max(sourceWidth, sourceHeight))
    let width = max(1, Int((sourceWidth * scale).rounded()))
    let height = max(1, Int((sourceHeight * scale).rounded()))
    guard let bitmap = NSBitmapImageRep(
        bitmapDataPlanes: nil, pixelsWide: width, pixelsHigh: height,
        bitsPerSample: 8, samplesPerPixel: 4, hasAlpha: true, isPlanar: false,
        colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0
    ) else { return nil }
    bitmap.size = NSSize(width: width, height: height)
    NSGraphicsContext.saveGraphicsState()
    guard let context = NSGraphicsContext(bitmapImageRep: bitmap) else {
        NSGraphicsContext.restoreGraphicsState()
        return nil
    }
    NSGraphicsContext.current = context
    NSColor.white.setFill()
    NSRect(x: 0, y: 0, width: width, height: height).fill()
    image.draw(
        in: NSRect(x: 0, y: 0, width: width, height: height),
        from: NSRect(origin: .zero, size: image.size),
        operation: .sourceOver, fraction: 1
    )
    NSGraphicsContext.restoreGraphicsState()
    guard let data = bitmap.representation(
        using: .jpeg, properties: [.compressionFactor: quality]
    ), let output = NSImage(data: data) else { return nil }
    return (data, output)
    #else
    let sourceWidth = image.size.width * image.scale
    let sourceHeight = image.size.height * image.scale
    guard sourceWidth > 0, sourceHeight > 0 else { return nil }
    let scale = min(1, maxDimension / max(sourceWidth, sourceHeight))
    let target = CGSize(
        width: max(1, (sourceWidth * scale).rounded()),
        height: max(1, (sourceHeight * scale).rounded())
    )
    let format = UIGraphicsImageRendererFormat()
    format.scale = 1
    format.opaque = true
    let renderer = UIGraphicsImageRenderer(size: target, format: format)
    let resized = renderer.image { context in
        UIColor.white.setFill()
        context.fill(CGRect(origin: .zero, size: target))
        image.draw(in: CGRect(origin: .zero, size: target))
    }
    guard let data = resized.jpegData(compressionQuality: quality),
          let output = UIImage(data: data) else { return nil }
    return (data, output)
    #endif
}

/// Normalize any user-selected image to a bounded JPEG so the wire contract
/// only sees the allowed MIME set and never receives an oversized file.
func preparePigeonImageForUpload(
    _ data: Data, maxDimension: CGFloat = 2048, maxBytes: Int = 10 << 20
) -> (data: Data, image: PigeonPlatformImage)? {
    guard !data.isEmpty, let image = pigeonPlatformImage(from: data) else { return nil }
    let dimensions: [CGFloat] = [maxDimension, 1536, 1024, 768, 512]
    let qualities: [CGFloat] = [0.85, 0.65, 0.45, 0.3]
    for dimension in dimensions where dimension <= maxDimension {
        for quality in qualities {
            guard let candidate = resizedPigeonImage(
                image, maxDimension: dimension, quality: quality
            ) else { continue }
            if candidate.0.count <= maxBytes { return candidate }
        }
    }
    return nil
}

/// Loads one immutable image artifact through PigeonStore's memory cache and
/// renders a placeholder while unavailable.
struct PigeonArtifactImage: View {
    @ObservedObject var store: PigeonStore
    let artifactID: String
    var contentMode: ContentMode = .fill
    @State private var data: Data?

    var body: some View {
        Group {
            if let data, let image = pigeonPlatformImage(from: data) {
                Image(pigeonImage: image)
                    .resizable()
                    .aspectRatio(contentMode: contentMode)
            } else {
                ZStack {
                    Color.secondary.opacity(0.12)
                    Image(systemName: "photo")
                        .font(.title3)
                        .foregroundStyle(.secondary)
                }
            }
        }
        .task(id: artifactID) {
            data = await store.loadImageData(artifactID: artifactID)
        }
    }
}

struct PigeonImagePreviewSheet: View {
    @ObservedObject var store: PigeonStore
    let artifactID: String
    @Environment(\.dismiss) private var dismiss
    @State private var data: Data?
    @State private var isLoading = true

    var body: some View {
        Group {
            #if os(macOS)
            VStack(spacing: 0) {
                MacSheetHeaderBar(title: "图片预览", onClose: { dismiss() })
                imageContent
            }
            #else
            NavigationStack {
                imageContent
                    .navigationTitle("图片预览")
                    .navigationBarTitleDisplayMode(.inline)
                    .toolbar {
                        ToolbarItem(placement: .topBarTrailing) {
                            SheetCloseButton(action: { dismiss() })
                        }
                    }
            }
            #endif
        }
        .frame(minWidth: 320, minHeight: 380)
        .task(id: artifactID) {
            data = await store.loadImageData(artifactID: artifactID)
            isLoading = false
        }
    }

    private var imageContent: some View {
        ZStack {
            Color.black.opacity(0.92)
            if let data, let image = pigeonPlatformImage(from: data) {
                Image(pigeonImage: image)
                    .resizable()
                    .scaledToFit()
                    .padding(10)
            } else if isLoading {
                ProgressView()
                    .tint(.white)
            } else {
                VStack(spacing: 8) {
                    Image(systemName: "photo.badge.exclamationmark")
                        .font(.largeTitle)
                    Text("图片暂不可用")
                        .font(.callout)
                }
                .foregroundStyle(.white.opacity(0.8))
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }
}

struct PigeonMenuChoice: Identifiable {
    let id = UUID()
    let title: String
    let systemImage: String?
    let isSelected: Bool
    let isEnabled: Bool
    let showsSeparatorBefore: Bool
    let action: () -> Void

    init(
        title: String,
        systemImage: String? = nil,
        isSelected: Bool = false,
        isEnabled: Bool = true,
        showsSeparatorBefore: Bool = false,
        action: @escaping () -> Void
    ) {
        self.title = title
        self.systemImage = systemImage
        self.isSelected = isSelected
        self.isEnabled = isEnabled
        self.showsSeparatorBefore = showsSeparatorBefore
        self.action = action
    }
}

/// A plain capsule button that opens its own popover menu. Unlike SwiftUI's
/// macOS `Menu`, it never paints a second rounded system control behind the
/// custom capsule label.
struct PigeonCapsuleMenu<Label: View>: View {
    let choices: [PigeonMenuChoice]
    let label: Label
    let menuAccessibilityLabel: String
    let helpText: String?
    @State private var isPresented = false

    init(
        choices: [PigeonMenuChoice],
        menuAccessibilityLabel: String,
        helpText: String? = nil,
        @ViewBuilder label: () -> Label
    ) {
        self.choices = choices
        self.menuAccessibilityLabel = menuAccessibilityLabel
        self.helpText = helpText
        self.label = label()
    }

    var body: some View {
        Button {
            isPresented = true
        } label: {
            label
        }
        .buttonStyle(.plain)
        .fixedSize(horizontal: true, vertical: false)
        .help(helpText ?? "")
        .accessibilityLabel(menuAccessibilityLabel)
        .popover(
            isPresented: $isPresented,
            attachmentAnchor: .rect(.bounds),
            arrowEdge: .bottom
        ) {
            Group {
                if choices.count > 8 {
                    ScrollView {
                        choiceList
                    }
                    .frame(width: 240, height: 320)
                } else {
                    choiceList
                        .frame(minWidth: 200, alignment: .leading)
                }
            }
            .presentationCompactAdaptation(.popover)
        }
    }

    private var choiceList: some View {
        VStack(alignment: .leading, spacing: 2) {
            ForEach(choices) { choice in
                if choice.showsSeparatorBefore {
                    Divider().padding(.vertical, 3)
                }
                Button {
                    guard choice.isEnabled else { return }
                    isPresented = false
                    choice.action()
                } label: {
                    HStack(spacing: 8) {
                        Group {
                            if choice.isSelected {
                                Image(systemName: "checkmark")
                                    .font(.caption.weight(.bold))
                                    .foregroundStyle(Color.accentColor)
                            } else if let systemImage = choice.systemImage {
                                Image(systemName: systemImage)
                                    .font(.caption.weight(.semibold))
                                    .foregroundStyle(.secondary)
                            } else {
                                Color.clear
                            }
                        }
                        .frame(width: 16, height: 16)
                        Text(choice.title)
                            .font(.callout)
                            .foregroundStyle(choice.isEnabled ? Color.primary : Color.secondary)
                            .lineLimit(1)
                        Spacer(minLength: 12)
                    }
                    .padding(.horizontal, 8)
                    .padding(.vertical, 6)
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .disabled(!choice.isEnabled)
            }
        }
        .padding(8)
    }
}

/// Cross-platform one-shot plain-text clipboard helper. Message and code
/// copying never parses or evaluates the copied content.
@MainActor
enum PigeonClipboard {
    static func copy(_ text: String) {
        #if os(macOS)
        let pasteboard = NSPasteboard.general
        pasteboard.clearContents()
        pasteboard.setString(text, forType: .string)
        #elseif os(iOS)
        UIPasteboard.general.string = text
        #endif
    }
}

/// Compact copy button that briefly confirms the copy without shifting the
/// surrounding action row. Both icon and title live in one explicit HStack.
struct PigeonCopyButton: View {
    let text: String
    var title: String = "复制"
    var copiedTitle: String = "已复制 ✓"
    var tint: Color = .secondary

    @State private var copied = false
    @State private var resetTask: Task<Void, Never>?

    init(
        text: String,
        title: String = "复制",
        copiedTitle: String = "已复制 ✓",
        tint: Color = .secondary
    ) {
        self.text = text
        self.title = title
        self.copiedTitle = copiedTitle
        self.tint = tint
    }

    var body: some View {
        Button {
            PigeonClipboard.copy(text)
            copied = true
            resetTask?.cancel()
            resetTask = Task { @MainActor in
                try? await Task.sleep(nanoseconds: 1_500_000_000)
                guard !Task.isCancelled else { return }
                copied = false
            }
        } label: {
            HStack(spacing: 3) {
                Image(systemName: copied ? "checkmark" : "doc.on.doc")
                    .font(.caption2.weight(.semibold))
                Text(copied ? copiedTitle : title)
                    .font(.caption2.weight(.semibold))
                    .lineLimit(1)
                    .fixedSize(horizontal: true, vertical: false)
            }
            .foregroundStyle(copied ? Color.green : tint)
            .padding(.horizontal, 8)
            .padding(.vertical, 4)
            .background(
                (copied ? Color.green : tint).opacity(copied ? 0.14 : 0.10),
                in: Capsule()
            )
            .overlay(
                Capsule().stroke(
                    (copied ? Color.green : tint).opacity(0.20),
                    lineWidth: 1
                )
            )
            .contentShape(Capsule())
        }
        .buttonStyle(.plain)
        .fixedSize(horizontal: true, vertical: false)
        .accessibilityLabel(copied ? "已复制" : title)
        .onDisappear { resetTask?.cancel() }
    }
}

struct StatusPill: View {
    let text: String
    let color: Color

    var body: some View {
        Text(text)
            .font(.caption.weight(.semibold))
            .padding(.horizontal, 8)
            .padding(.vertical, 3)
            .foregroundStyle(color)
            .background(color.opacity(0.14), in: Capsule())
    }
}

struct PendingGateBadge: View {
    let count: Int

    var body: some View {
        if count > 0 {
            StatusPill(text: "待拍板 \(count)", color: .orange)
        }
    }
}

struct StoppedBadge: View {
    var body: some View {
        StatusPill(text: "已急停", color: .red)
    }
}

extension RoleTone {
    var color: Color {
        switch self {
        case .indigo: return .indigo
        case .purple: return .purple
        case .orange: return .orange
        case .teal: return .teal
        case .blue: return .blue
        case .pink: return .pink
        case .green: return .green
        }
    }
}

/// Small role avatar used beside incoming messages and quota cards.
struct RoleAvatar: View {
    let slot: String
    var roles: [RoleProfile] = []

    var body: some View {
        Text(HumanPresentation.roleBadgeLetter(slot: slot, roles: roles))
            .font(.system(size: 12, weight: .bold, design: .rounded))
            .foregroundStyle(.white)
            .frame(width: 26, height: 26)
            .background(HumanPresentation.roleTone(slot: slot, roles: roles).color, in: Circle())
            .overlay(Circle().stroke(Color.white.opacity(0.22), lineWidth: 1))
            .accessibilityHidden(true)
    }
}

/// Global pause banner. The server still requires an explicit confirmation
/// before all issues can run again.
struct StoppedBanner: View {
    @ObservedObject var store: PigeonStore
    @State private var confirmingRearm = false

    var body: some View {
        if store.control?.stopped == true {
            HStack(alignment: .center, spacing: 12) {
                Image(systemName: "hand.raised.fill")
                    .foregroundStyle(.red)
                VStack(alignment: .leading, spacing: 2) {
                    Text("全局已急停")
                        .font(.headline)
                    Text("所有议题已暂停；急停前未拍板的审批已自动作废。")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                }
                Spacer(minLength: 8)
                Button("恢复运行") { confirmingRearm = true }
                    .buttonStyle(.borderedProminent)
                    .tint(.orange)
                    .disabled(!store.connectionState.isOnline || store.isRearming)
            }
            .padding(12)
            .background(Color.red.opacity(0.12), in: RoundedRectangle(cornerRadius: 10))
            .overlay(RoundedRectangle(cornerRadius: 10).stroke(Color.red.opacity(0.35)))
            .padding(.horizontal, 12)
            .padding(.vertical, 6)
            .alert("恢复运行？", isPresented: $confirmingRearm) {
                Button("取消", role: .cancel) {}
                Button("恢复运行") {
                    Task { await store.rearm() }
                }
            } message: {
                Text("恢复后，所有议题可以继续运行；之前作废的审批不会重新打开。")
            }
        }
    }
}

struct OfflineBanner: View {
    let text: String
    var isReconnecting: Bool = false
    var onRetry: (() -> Void)? = nil

    private var detail: String {
        let prefix = "离线 · "
        if text.hasPrefix(prefix) {
            return String(text.dropFirst(prefix.count))
        }
        return text
    }

    var body: some View {
        HStack(alignment: .center, spacing: 8) {
            Image(systemName: "wifi.slash")
            VStack(alignment: .leading, spacing: 1) {
                Text("离线中 · 暂不可发送或拍板")
                    .font(.callout.weight(.semibold))
                if !detail.isEmpty {
                    Text(detail)
                        .font(.caption2)
                        .foregroundStyle(.secondary)
                        .lineLimit(1)
                }
            }
            Spacer(minLength: 0)
            if let onRetry {
                Button(action: onRetry) {
                    if isReconnecting {
                        ProgressView()
                            .controlSize(.small)
                    } else {
                        Text("重试")
                            .font(.caption.weight(.semibold))
                    }
                }
                .buttonStyle(.bordered)
                .controlSize(.small)
                .disabled(isReconnecting)
                .accessibilityLabel(isReconnecting ? "正在重连" : "重试")
            }
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 6)
        .background(Color.orange.opacity(0.16))
    }
}

struct ConnectionLight: View {
    let state: PigeonConnectionState

    private var color: Color {
        switch state {
        case .online: return .green
        case .connecting: return .orange
        case .offline: return .orange
        case .revoked: return .red
        case .unpaired: return .gray
        }
    }

    var body: some View {
        Circle().fill(color).frame(width: 9, height: 9)
            .accessibilityLabel(state.isOnline ? "在线" : "离线")
    }
}

struct ErrorLine: View {
    let text: String?
    var onDismiss: (() -> Void)? = nil

    var body: some View {
        if let text, !text.isEmpty {
            HStack(alignment: .firstTextBaseline, spacing: 6) {
                Text(text)
                    .font(.caption)
                    .foregroundStyle(.red)
                    .frame(maxWidth: .infinity, alignment: .leading)
                if let onDismiss {
                    Button(action: onDismiss) {
                        Image(systemName: "xmark.circle.fill")
                            .foregroundStyle(.secondary)
                    }
                    .buttonStyle(.plain)
                    .controlSize(.small)
                    .accessibilityLabel("关闭提示")
                }
            }
        }
    }
}
