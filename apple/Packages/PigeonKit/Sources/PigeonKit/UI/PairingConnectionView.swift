import Foundation
import SwiftUI
#if os(macOS)
import AppKit
#endif

/// Pairing + connection page shared by both platforms. It is also the
/// destination the app returns to after any 401 revocation cleared the token.
struct PairingConnectionView: View {
    @ObservedObject var store: PigeonStore
    let showWorkspaceAndRoleNavigation: Bool
    @State private var serverURLText = ""
    @State private var code = ""
    @State private var deviceName = PairingConnectionView.defaultDeviceName
    @State private var submitting = false
    @State private var prefilled = false
    @State private var showingDiagnostics = false
    #if os(macOS)
    @State private var localAdminClient = LocalPairingAdminClient()
    @State private var localDeviceName = ""
    @State private var localPlatform = "ios"
    @State private var localTTLSeconds = 180
    @State private var generatedPairing: LocalPairingCode?
    @State private var generatedServerURL = ""
    @State private var pairingRemainingSeconds = 0
    @State private var pairingExpired = false
    @State private var isGeneratingLocalPairing = false
    @State private var localPairingError: String?
    @State private var localDevices: [LocalPairedDevice] = []
    @State private var isLoadingLocalDevices = false
    @State private var localDevicesError: String?
    @State private var revokingDeviceIDs: Set<String> = []
    @State private var pendingRevokeDevice: LocalPairedDevice?
    @State private var deletingDeviceIDs: Set<String> = []
    @State private var showingRevokedLocalDevices = false
    @State private var isPruningRevokedDevices = false
    @State private var showingPruneRevokedConfirmation = false
    @State private var copiedHint: String?
    @State private var countdownTask: Task<Void, Never>?
    #endif

    init(store: PigeonStore, showWorkspaceAndRoleNavigation: Bool = false) {
        self.store = store
        self.showWorkspaceAndRoleNavigation = showWorkspaceAndRoleNavigation
    }

    private static var defaultDeviceName: String {
        #if os(macOS)
        return "Mac 客户端"
        #else
        return "iOS 客户端"
        #endif
    }

    private static var platform: String {
        #if os(macOS)
        return "macos"
        #else
        return "ios"
        #endif
    }

    private var isPaired: Bool {
        store.pairedDevice != nil
    }

    private var pageTitle: String {
        isPaired ? "设置" : "连接与配对"
    }

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 18) {
                VStack(alignment: .leading, spacing: 6) {
                    if isPaired {
                        Text("管理工作台配置、外观、推送与连接。")
                            .font(.callout)
                            .foregroundStyle(.secondary)
                    } else {
                        Text(pageTitle)
                            .font(.title2.weight(.semibold))
                        Text("让这台设备安全地连接到你的 Pigeon 服务。")
                            .font(.callout)
                            .foregroundStyle(.secondary)
                    }
                }

                if store.connectionState == .revoked {
                    Label("这台设备的连接已失效，请重新配对。", systemImage: "exclamationmark.triangle.fill")
                        .font(.callout)
                        .foregroundStyle(.red)
                        .padding(10)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .background(Color.red.opacity(0.08), in: RoundedRectangle(cornerRadius: 10))
                } else if let error = store.lastErrorMessage, !error.isEmpty {
                    ErrorLine(text: error)
                }

                if let device = store.pairedDevice {
                    pairedContent(device)
                } else {
                    pairingForm
                    appearanceSection
                }
            }
            .padding(20)
            .frame(maxWidth: 620, alignment: .leading)
            .frame(maxWidth: .infinity, alignment: .leading)
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .navigationTitle(pageTitle)
        .onAppear(perform: prefill)
        #if os(macOS)
        .task {
            if localAdminClient.isAvailable {
                await loadLocalDevices()
            }
        }
        .onDisappear {
            clearGeneratedPairing(expired: false)
        }
        #endif
    }

    @ViewBuilder
    private func pairedContent(_ device: DeviceView) -> some View {
        if showWorkspaceAndRoleNavigation {
            workspaceAndRoleSection
        }
        appearanceSection
        pairedSection(device)
        notificationSection
        #if os(macOS)
        if localAdminClient.isAvailable {
            deviceManagementSection
        }
        #endif
        diagnostics
    }

    private var workspaceAndRoleSection: some View {
        VStack(alignment: .leading, spacing: 10) {
            Label("工作台配置", systemImage: "slider.horizontal.3")
                .font(.headline)
            NavigationLink {
                WorkspaceBindingView(store: store)
            } label: {
                settingsNavigationRow(
                    title: "工作区管理",
                    subtitle: "绑定项目工作区标签与主目录",
                    systemImage: "folder.badge.gearshape"
                )
            }
            .buttonStyle(.plain)
            Divider()
            NavigationLink {
                RoleManagementView(store: store)
            } label: {
                settingsNavigationRow(
                    title: "角色管理",
                    subtitle: "调整角色名称、引擎与启用状态",
                    systemImage: "person.2.badge.gearshape"
                )
            }
            .buttonStyle(.plain)
        }
        .padding(14)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Color.secondary.opacity(0.05), in: RoundedRectangle(cornerRadius: 12))
    }

    private func settingsNavigationRow(
        title: String, subtitle: String, systemImage: String
    ) -> some View {
        HStack(spacing: 12) {
            Image(systemName: systemImage)
                .font(.body.weight(.medium))
                .foregroundStyle(Color.accentColor)
                .frame(width: 26)
            VStack(alignment: .leading, spacing: 2) {
                Text(title)
                    .font(.callout.weight(.semibold))
                    .foregroundStyle(.primary)
                Text(subtitle)
                    .font(.caption)
                    .foregroundStyle(.secondary)
            }
            Spacer(minLength: 8)
            Image(systemName: "chevron.right")
                .font(.caption.weight(.semibold))
                .foregroundStyle(.tertiary)
        }
        .padding(.vertical, 4)
        .contentShape(Rectangle())
    }

    private var appearanceSection: some View {
        VStack(alignment: .leading, spacing: 10) {
            Label("外观", systemImage: "circle.lefthalf.filled")
                .font(.headline)
            Picker(
                "外观",
                selection: Binding(
                    get: { store.appearancePreference },
                    set: { preference in store.setAppearance(preference) }
                )
            ) {
                ForEach(PigeonAppearancePreference.allCases) { preference in
                    Text(preference.displayName).tag(preference)
                }
            }
            .labelsHidden()
            .pickerStyle(.segmented)
            Text("选择会立即应用到当前设备的整个 App，并保存在这台设备本机（不跨设备同步）。")
                .font(.caption)
                .foregroundStyle(.secondary)
                .fixedSize(horizontal: false, vertical: true)
        }
        .padding(14)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Color.secondary.opacity(0.05), in: RoundedRectangle(cornerRadius: 12))
    }

    private var pairingForm: some View {
        VStack(alignment: .leading, spacing: 12) {
            Text("配对这台设备")
                .font(.headline)
            Text("一次性配对码由管理员提供，只能使用一次，并在短时间后失效。")
                .font(.caption)
                .foregroundStyle(.secondary)
            TextField("服务端地址，例如 https://pigeon.tailnet.ts.net", text: $serverURLText)
                .textFieldStyle(.roundedBorder)
                .autocorrectionDisabled()
                #if os(iOS)
                .textInputAutocapitalization(.never)
                .keyboardType(.URL)
                #endif
            SecureField("一次性配对码", text: $code)
                .textFieldStyle(.roundedBorder)
            TextField("设备名", text: $deviceName)
                .textFieldStyle(.roundedBorder)
                .autocorrectionDisabled()
            HStack {
                Button {
                    submitting = true
                    Task {
                        let ok = await store.pair(
                            serverURL: serverURLText, code: code,
                            deviceName: deviceName, platform: Self.platform
                        )
                        submitting = false
                        if ok { code = "" }
                    }
                } label: {
                    HStack(spacing: 6) {
                        if submitting { ProgressView().controlSize(.small) }
                        Text("配对并连接")
                    }
                }
                .buttonStyle(.borderedProminent)
                .disabled(submitting || serverURLText.trimmingCharacters(in: .whitespaces).isEmpty
                          || code.trimmingCharacters(in: .whitespaces).isEmpty
                          || deviceName.trimmingCharacters(in: .whitespaces).isEmpty)
                Spacer()
            }
            Text("配对成功后，本机会安全保存连接凭据，不用每次重新输入。")
                .font(.caption)
                .foregroundStyle(.secondary)
        }
        .padding(14)
        .background(Color.secondary.opacity(0.05), in: RoundedRectangle(cornerRadius: 12))
    }

    private func pairedSection(_ device: DeviceView) -> some View {
        VStack(alignment: .leading, spacing: 10) {
            Label("本机连接", systemImage: "link")
                .font(.headline)
            HStack(alignment: .top, spacing: 10) {
                Image(systemName: "checkmark.seal.fill")
                    .foregroundStyle(store.connectionState == .online ? .green : .secondary)
                VStack(alignment: .leading, spacing: 3) {
                    Text("已配对设备：\(device.name)")
                        .font(.subheadline.weight(.semibold))
                    HStack(spacing: 6) {
                        ConnectionLight(state: store.connectionState)
                        Text(store.connectionState == .online ? "已连接" : store.connectionLabel)
                            .font(.callout)
                            .foregroundStyle(.secondary)
                    }
                }
                Spacer(minLength: 0)
            }
            Button("解除本地连接", role: .destructive) {
                store.unpairLocal()
            }
            .buttonStyle(.bordered)
            Text("只解除这台设备，不会在服务端撤销它。")
                .font(.caption)
                .foregroundStyle(.secondary)
        }
        .padding(14)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Color.green.opacity(0.06), in: RoundedRectangle(cornerRadius: 12))
    }

    private var notificationSection: some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack(alignment: .firstTextBaseline) {
                Label("锁屏推送提醒", systemImage: "bell.badge")
                    .font(.headline)
                Spacer()
                Text(store.notificationPermission.label)
                    .font(.caption.weight(.semibold))
                    .foregroundStyle(
                        store.notificationPermission.isAuthorized ? Color.green : Color.secondary
                    )
            }
            Text("新的审批、报告或任务完成时，只推送脱敏摘要与任务标题；点开通知后才从你的 Pigeon 服务拉取最新内容。")
                .font(.caption)
                .foregroundStyle(.secondary)
                .fixedSize(horizontal: false, vertical: true)

            switch store.notificationPermission {
            case .notDetermined:
                Button {
                    Task { await store.enableNotificationPermission() }
                } label: {
                    Label("开启锁屏推送提醒", systemImage: "bell")
                }
                .buttonStyle(.borderedProminent)
            case .denied:
                Text("系统设置里已关闭通知：请允许 Pigeon 发送通知后重试。")
                    .font(.caption)
                    .foregroundStyle(.secondary)
                Button("前往系统设置") { store.openNotificationSettings() }
                    .buttonStyle(.bordered)
            case .authorized:
                Label("已开启", systemImage: "checkmark.circle.fill")
                    .font(.callout)
                    .foregroundStyle(.green)
            }
        }
        .padding(14)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Color.secondary.opacity(0.05), in: RoundedRectangle(cornerRadius: 12))
        .task { await store.refreshNotificationPermission() }
    }

    private var diagnostics: some View {
        CollapsibleCardSection(
            title: "诊断与高级说明",
            isExpanded: $showingDiagnostics
        ) {
            VStack(alignment: .leading, spacing: 10) {
                if let device = store.pairedDevice {
                    diagnosticRow("设备 ID", device.id)
                    diagnosticRow("设备平台", platformLabel(device.platform))
                    if let lastSeenAt = device.lastSeenAt, !lastSeenAt.isEmpty {
                        diagnosticRow("设备最后在线", lastSeenAt)
                    }
                }
                if let serverURL = store.serverURL {
                    diagnosticRow("服务端地址", serverURL.absoluteString)
                }
                diagnosticRow("最后同步", store.lastSyncedText)
                if let offline = store.offlineSummary {
                    OfflineBanner(
                        text: offline,
                        isReconnecting: store.connectionState == .connecting,
                        onRetry: {
                            Task { await store.reconnectNow(resetTransport: true) }
                        }
                    )
                }

                Divider()

                if let device = store.pairedDevice {
                    Text("如需在服务端撤销这台设备，请在本机终端运行：")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                    Text("pigeond admin revoke-device --device-id \(device.id)")
                        .font(.caption.monospaced())
                        .textSelection(.enabled)
                        .fixedSize(horizontal: false, vertical: true)
                    Text("解除本地连接只会清空本机的配对凭据和缓存，不会在服务端撤销设备。")
                        .font(.caption2)
                        .foregroundStyle(.secondary)
                } else {
                    Text("配对后可在这里查看设备 ID、服务端地址与撤销命令。")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                }

                Text("服务端地址通常是你自己的 Tailscale Serve HTTPS 地址；一次性配对码来自 pigeond admin pair，一码一次、短时有效。")
                    .font(.caption2)
                    .foregroundStyle(.secondary)
                    .fixedSize(horizontal: false, vertical: true)
            }
            .padding(.top, 8)
        }
        .padding(14)
        .background(Color.secondary.opacity(0.05), in: RoundedRectangle(cornerRadius: 12))
        .overlay(RoundedRectangle(cornerRadius: 12).stroke(Color.secondary.opacity(0.16)))
    }

    private func diagnosticRow(_ label: String, _ value: String) -> some View {
        VStack(alignment: .leading, spacing: 2) {
            Text(label)
                .font(.caption.weight(.semibold))
                .foregroundStyle(.secondary)
            Text(value)
                .font(.caption)
                .textSelection(.enabled)
                .fixedSize(horizontal: false, vertical: true)
        }
    }

    private func platformLabel(_ platform: String) -> String {
        switch platform.lowercased() {
        case "ios": return "iOS"
        case "macos": return "macOS"
        default: return platform
        }
    }

    private func prefill() {
        guard !prefilled else { return }
        prefilled = true
        if serverURLText.isEmpty, let serverURL = store.serverURL {
            serverURLText = serverURL.absoluteString
        }
    }

    #if os(macOS)
    private var deviceManagementSection: some View {
        VStack(alignment: .leading, spacing: 12) {
            Label("设备配对管理（本机）", systemImage: "laptopcomputer.and.iphone")
                .font(.headline)
            localPairingCard
            localDevicesCard
        }
    }

    private var localPairingCard: some View {
        VStack(alignment: .leading, spacing: 12) {
            Label("添加其他设备（本机签发配对码）", systemImage: "plus.app")
                .font(.headline)
            Text("仅在这台 Mac 本机通过私有 pigeond admin 签发；一次性配对码只在内存中保留，过期或离开页面即清空。")
                .font(.caption)
                .foregroundStyle(.secondary)
                .fixedSize(horizontal: false, vertical: true)
            TextField("设备名（可选，例如 iPad Air / iPhone）", text: $localDeviceName)
                .textFieldStyle(.roundedBorder)
                .autocorrectionDisabled()
            HStack(spacing: 12) {
                Text("平台")
                    .font(.caption.weight(.semibold))
                    .foregroundStyle(.secondary)
                Picker("平台", selection: $localPlatform) {
                    Text("iOS / iPadOS").tag("ios")
                    Text("macOS").tag("macos")
                }
                .labelsHidden()
                .pickerStyle(.segmented)
                .frame(maxWidth: 260)
            }
            HStack(spacing: 12) {
                Text("有效期")
                    .font(.caption.weight(.semibold))
                    .foregroundStyle(.secondary)
                Picker("有效期", selection: $localTTLSeconds) {
                    Text("60 秒").tag(60)
                    Text("180 秒").tag(180)
                }
                .labelsHidden()
                .pickerStyle(.segmented)
                .frame(maxWidth: 200)
            }
            HStack(spacing: 10) {
                Button {
                    generateLocalPairingCode()
                } label: {
                    HStack(spacing: 6) {
                        if isGeneratingLocalPairing {
                            ProgressView().controlSize(.small)
                        }
                        Text("生成一次性配对码")
                    }
                }
                .buttonStyle(.borderedProminent)
                .disabled(isGeneratingLocalPairing)
                if generatedPairing != nil {
                    Button("清除") {
                        clearGeneratedPairing(expired: false)
                    }
                    .buttonStyle(.bordered)
                }
            }
            if let error = localPairingError, !error.isEmpty {
                ErrorLine(text: error)
            }
            if pairingExpired {
                Label("配对码已过期，已从内存清空，请重新生成。", systemImage: "clock.badge.exclamationmark")
                    .font(.caption)
                    .foregroundStyle(.orange)
            }
            if let pairing = generatedPairing {
                localPairingResult(pairing)
            }
            if let copiedHint, !copiedHint.isEmpty {
                Text(copiedHint)
                    .font(.caption2)
                    .foregroundStyle(.secondary)
            }
        }
        .padding(14)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Color.secondary.opacity(0.05), in: RoundedRectangle(cornerRadius: 12))
    }

    private func localPairingResult(_ pairing: LocalPairingCode) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            Divider()
            Text("服务端地址")
                .font(.caption.weight(.semibold))
                .foregroundStyle(.secondary)
            if generatedServerURL.isEmpty {
                Text("未自动检测到服务端地址，请在终端运行 tailscale serve status 查看并填入。")
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    .fixedSize(horizontal: false, vertical: true)
            } else {
                HStack(spacing: 8) {
                    Text(generatedServerURL)
                        .font(.caption.monospaced())
                        .textSelection(.enabled)
                        .lineLimit(1)
                        .truncationMode(.middle)
                    Spacer(minLength: 4)
                    Button("复制地址") {
                        copyLocalPairingText(generatedServerURL, notice: "已复制服务端地址")
                    }
                    .buttonStyle(.bordered)
                    .controlSize(.small)
                }
            }
            Text("一次性配对码")
                .font(.caption.weight(.semibold))
                .foregroundStyle(.secondary)
            HStack(spacing: 8) {
                Text(pairing.code)
                    .font(.callout.monospaced())
                    .textSelection(.enabled)
                    .padding(.horizontal, 8)
                    .padding(.vertical, 5)
                    .background(Color.secondary.opacity(0.1), in: RoundedRectangle(cornerRadius: 6))
                Spacer(minLength: 4)
                Button("复制配对码") {
                    copyLocalPairingText(pairing.code, notice: "已复制配对码到剪贴板")
                }
                .buttonStyle(.borderedProminent)
                .controlSize(.small)
            }
            HStack(spacing: 8) {
                Label(
                    "剩余 \(pairingRemainingSeconds) 秒（有效期 \(pairing.ttlSeconds) 秒）",
                    systemImage: "timer"
                )
                .font(.caption)
                .foregroundStyle(pairingRemainingSeconds <= 30 ? .orange : .secondary)
                Spacer()
                if let expiresAt = pairing.expiresAtDate {
                    Text("过期时间 \(formattedLocalTime(expiresAt))")
                        .font(.caption2)
                        .foregroundStyle(.secondary)
                }
            }
        }
    }

    private var localDevicesCard: some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack(alignment: .firstTextBaseline) {
                Label("已配对设备", systemImage: "list.bullet.rectangle")
                    .font(.headline)
                Spacer()
                Button {
                    Task { await loadLocalDevices() }
                } label: {
                    HStack(spacing: 4) {
                        if isLoadingLocalDevices {
                            ProgressView().controlSize(.small)
                        }
                        Text("刷新")
                    }
                }
                .buttonStyle(.bordered)
                .disabled(isLoadingLocalDevices)
            }
            Text("主列表仅展示活跃设备；已撤销记录默认折叠，可单条删除或一键清空。")
                .font(.caption)
                .foregroundStyle(.secondary)
            if let error = localDevicesError, !error.isEmpty {
                ErrorLine(text: error)
            }
            if activeLocalDevices.isEmpty && !isLoadingLocalDevices {
                Text("暂无活跃设备")
                    .font(.caption)
                    .foregroundStyle(.secondary)
            }
            ForEach(activeLocalDevices) { device in
                localDeviceRow(device)
                if device.id != activeLocalDevices.last?.id {
                    Divider()
                }
            }
            if !revokedLocalDevices.isEmpty {
                Divider()
                CollapsibleCardSection(
                    title: "已撤销记录（\(revokedLocalDevices.count)）",
                    isExpanded: $showingRevokedLocalDevices
                ) {
                    VStack(alignment: .leading, spacing: 10) {
                        HStack {
                            Spacer()
                            Button("清空全部", role: .destructive) {
                                showingPruneRevokedConfirmation = true
                            }
                            .buttonStyle(.bordered)
                            .controlSize(.small)
                            .disabled(isPruningRevokedDevices || !deletingDeviceIDs.isEmpty)
                            .alert(
                                "确认清空已撤销记录？",
                                isPresented: $showingPruneRevokedConfirmation
                            ) {
                                Button("清空全部", role: .destructive) {
                                    Task { await pruneLocalRevokedDevices() }
                                }
                                Button("取消", role: .cancel) {}
                            } message: {
                                Text("将删除 \(revokedLocalDevices.count) 条已撤销设备记录，活跃设备及历史消息、操作记录不受影响。")
                            }
                        }
                        ForEach(revokedLocalDevices) { device in
                            localDeviceRow(device)
                            if device.id != revokedLocalDevices.last?.id {
                                Divider()
                            }
                        }
                    }
                    .padding(.top, 8)
                }
            }
        }
        .padding(14)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Color.secondary.opacity(0.05), in: RoundedRectangle(cornerRadius: 12))
        .alert(
            "确认撤销设备？",
            isPresented: Binding(
                get: { pendingRevokeDevice != nil },
                set: { isPresented in
                    if !isPresented { pendingRevokeDevice = nil }
                }
            ),
            presenting: pendingRevokeDevice
        ) { device in
            Button("撤销", role: .destructive) {
                pendingRevokeDevice = nil
                Task { await revokeLocalDevice(device) }
            }
            Button("取消", role: .cancel) {
                pendingRevokeDevice = nil
            }
        } message: { device in
            Text(revokeConfirmationMessage(for: device))
        }
    }

    private func localDeviceRow(_ device: LocalPairedDevice) -> some View {
        HStack(alignment: .top, spacing: 10) {
            VStack(alignment: .leading, spacing: 4) {
                HStack(spacing: 6) {
                    Text(device.name.isEmpty ? "未命名设备" : device.name)
                        .font(.callout.weight(.semibold))
                    Text(localPlatformLabel(device.platform))
                        .font(.caption2.weight(.semibold))
                        .padding(.horizontal, 6)
                        .padding(.vertical, 2)
                        .background(Color.secondary.opacity(0.14), in: Capsule())
                    if device.id == store.pairedDevice?.id {
                        Text("本机")
                            .font(.caption2.weight(.semibold))
                            .padding(.horizontal, 6)
                            .padding(.vertical, 2)
                            .background(Color.accentColor.opacity(0.16), in: Capsule())
                    }
                    Text(device.active ? "活跃" : "已撤销")
                        .font(.caption2.weight(.semibold))
                        .foregroundStyle(device.active ? Color.green : Color.secondary)
                }
                Text("最后在线：\(formatLocalDeviceTime(device.lastSeenAt))")
                    .font(.caption2)
                    .foregroundStyle(.secondary)
                if let revokedAt = device.revokedAt, !revokedAt.isEmpty {
                    Text("撤销时间：\(formatLocalDeviceTime(revokedAt))")
                        .font(.caption2)
                        .foregroundStyle(.secondary)
                }
            }
            Spacer(minLength: 8)
            if device.active {
                Button("撤销", role: .destructive) {
                    pendingRevokeDevice = device
                }
                .buttonStyle(.bordered)
                .controlSize(.small)
                .disabled(revokingDeviceIDs.contains(device.id))
            } else {
                Button("删除", role: .destructive) {
                    Task { await deleteLocalDevice(device) }
                }
                .buttonStyle(.bordered)
                .controlSize(.small)
                .disabled(
                    deletingDeviceIDs.contains(device.id) || isPruningRevokedDevices
                )
            }
        }
    }

    private var activeLocalDevices: [LocalPairedDevice] {
        localDevices.filter { device in device.active }.sorted { lhs, rhs in
            let lhsIsLocal = lhs.id == store.pairedDevice?.id
            let rhsIsLocal = rhs.id == store.pairedDevice?.id
            if lhsIsLocal != rhsIsLocal {
                return lhsIsLocal
            }
            let lhsSeen = parseLocalDeviceDate(lhs.lastSeenAt) ?? .distantPast
            let rhsSeen = parseLocalDeviceDate(rhs.lastSeenAt) ?? .distantPast
            if lhsSeen != rhsSeen {
                return lhsSeen > rhsSeen
            }
            return lhs.id < rhs.id
        }
    }

    private var revokedLocalDevices: [LocalPairedDevice] {
        localDevices.filter { device in !device.active }.sorted { lhs, rhs in
            let lhsRevoked = parseLocalDeviceDate(lhs.revokedAt) ?? .distantPast
            let rhsRevoked = parseLocalDeviceDate(rhs.revokedAt) ?? .distantPast
            if lhsRevoked != rhsRevoked {
                return lhsRevoked > rhsRevoked
            }
            return lhs.id < rhs.id
        }
    }

    private func revokeConfirmationMessage(for device: LocalPairedDevice) -> String {
        let name = device.name.isEmpty ? "该设备" : device.name
        if device.id == store.pairedDevice?.id {
            return "撤销 \(name) 后将立即断开本机连接，需要重新配对才能继续使用。"
        }
        return "撤销 \(name) 后，该设备需要重新配对才能继续使用。"
    }

    private func generateLocalPairingCode() {
        let client = localAdminClient
        let requestedName = localDeviceName.trimmingCharacters(in: .whitespacesAndNewlines)
        let requestedPlatform = localPlatform
        let requestedTTL = localTTLSeconds
        countdownTask?.cancel()
        countdownTask = nil
        generatedPairing = nil
        generatedServerURL = ""
        pairingRemainingSeconds = 0
        pairingExpired = false
        localPairingError = nil
        copiedHint = nil
        isGeneratingLocalPairing = true
        Task {
            do {
                let pairing = try await client.createPairing(
                    name: requestedName.isEmpty ? nil : requestedName,
                    platform: requestedPlatform,
                    ttlSeconds: requestedTTL
                )
                let detectedURL = await client.detectTailscaleServeURL()
                await MainActor.run {
                    isGeneratingLocalPairing = false
                    startCountdown(for: pairing, detectedURL: detectedURL)
                }
            } catch {
                await MainActor.run {
                    isGeneratingLocalPairing = false
                    localPairingError = error.localizedDescription
                }
            }
        }
    }

    private func startCountdown(for pairing: LocalPairingCode, detectedURL: URL?) {
        countdownTask?.cancel()
        generatedPairing = pairing
        if let serverURL = store.serverURL?.absoluteString, !serverURL.isEmpty {
            generatedServerURL = serverURL
        } else if let detectedURL {
            generatedServerURL = detectedURL.absoluteString
        } else {
            generatedServerURL = ""
        }
        let deadline = pairing.expiresAtDate
            ?? Date().addingTimeInterval(TimeInterval(pairing.ttlSeconds))
        let remaining = max(0, Int(deadline.timeIntervalSinceNow.rounded(.up)))
        pairingRemainingSeconds = remaining
        if remaining <= 0 {
            clearGeneratedPairing(expired: true)
            return
        }
        countdownTask = Task { @MainActor in
            while !Task.isCancelled {
                try? await Task.sleep(nanoseconds: 1_000_000_000)
                if Task.isCancelled { break }
                let current = max(0, Int(deadline.timeIntervalSinceNow.rounded(.up)))
                pairingRemainingSeconds = current
                if current <= 0 {
                    clearGeneratedPairing(expired: true)
                    break
                }
            }
        }
    }

    private func clearGeneratedPairing(expired: Bool) {
        countdownTask?.cancel()
        countdownTask = nil
        generatedPairing = nil
        generatedServerURL = ""
        pairingRemainingSeconds = 0
        pairingExpired = expired
        copiedHint = nil
    }

    private func copyLocalPairingText(_ text: String, notice: String) {
        let pasteboard = NSPasteboard.general
        pasteboard.clearContents()
        pasteboard.setString(text, forType: .string)
        copiedHint = notice
    }

    private func loadLocalDevices() async {
        let client = localAdminClient
        await MainActor.run {
            isLoadingLocalDevices = true
            localDevicesError = nil
        }
        do {
            let devices = try await client.listDevices()
            await MainActor.run {
                localDevices = devices
                isLoadingLocalDevices = false
            }
        } catch {
            await MainActor.run {
                localDevicesError = error.localizedDescription
                isLoadingLocalDevices = false
            }
        }
    }

    private func revokeLocalDevice(_ device: LocalPairedDevice) async {
        let client = localAdminClient
        await MainActor.run {
            revokingDeviceIDs.insert(device.id)
            localDevicesError = nil
        }
        do {
            _ = try await client.revokeDevice(id: device.id)
            await MainActor.run {
                revokingDeviceIDs.remove(device.id)
            }
            await loadLocalDevices()
        } catch {
            await MainActor.run {
                revokingDeviceIDs.remove(device.id)
                localDevicesError = error.localizedDescription
            }
        }
    }

    private func deleteLocalDevice(_ device: LocalPairedDevice) async {
        let client = localAdminClient
        await MainActor.run {
            deletingDeviceIDs.insert(device.id)
            localDevicesError = nil
        }
        do {
            try await client.deleteDevice(id: device.id)
            await MainActor.run {
                deletingDeviceIDs.remove(device.id)
                localDevices.removeAll { existing in existing.id == device.id }
            }
            await loadLocalDevices()
        } catch {
            await MainActor.run {
                deletingDeviceIDs.remove(device.id)
                localDevicesError = error.localizedDescription
            }
        }
    }

    private func pruneLocalRevokedDevices() async {
        let client = localAdminClient
        await MainActor.run {
            isPruningRevokedDevices = true
            localDevicesError = nil
        }
        do {
            _ = try await client.pruneRevokedDevices()
            await MainActor.run {
                isPruningRevokedDevices = false
                localDevices.removeAll { device in !device.active }
            }
            await loadLocalDevices()
        } catch {
            await MainActor.run {
                isPruningRevokedDevices = false
                localDevicesError = error.localizedDescription
            }
        }
    }

    private func localPlatformLabel(_ platform: String) -> String {
        switch platform.lowercased() {
        case "ios": return "iOS / iPadOS"
        case "macos": return "macOS"
        default: return platform.isEmpty ? "未知平台" : platform
        }
    }

    private func formatLocalDeviceTime(_ raw: String?) -> String {
        guard let raw, !raw.isEmpty else { return "—" }
        guard let parsed = parseLocalDeviceDate(raw) else { return raw }
        let formatter = DateFormatter()
        formatter.locale = Locale(identifier: "zh_CN")
        formatter.dateStyle = .short
        formatter.timeStyle = .short
        return formatter.string(from: parsed)
    }

    private func parseLocalDeviceDate(_ raw: String?) -> Date? {
        guard let raw, !raw.isEmpty else { return nil }
        let plain = ISO8601DateFormatter()
        plain.formatOptions = [.withInternetDateTime]
        if let parsed = plain.date(from: raw) {
            return parsed
        }
        let fractional = ISO8601DateFormatter()
        fractional.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        return fractional.date(from: raw)
    }

    private func formattedLocalTime(_ date: Date) -> String {
        let formatter = DateFormatter()
        formatter.locale = Locale(identifier: "zh_CN")
        formatter.dateFormat = "HH:mm:ss"
        return formatter.string(from: date)
    }
    #endif
}

private struct CollapsibleCardSection<Content: View>: View {
    let title: String
    @Binding var isExpanded: Bool
    let content: () -> Content

    init(
        title: String,
        isExpanded: Binding<Bool>,
        @ViewBuilder content: @escaping () -> Content
    ) {
        self.title = title
        self._isExpanded = isExpanded
        self.content = content
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            Button {
                withAnimation(.easeInOut(duration: 0.18)) {
                    isExpanded.toggle()
                }
            } label: {
                HStack(spacing: 8) {
                    Image(systemName: isExpanded ? "chevron.down" : "chevron.right")
                        .font(.caption.weight(.semibold))
                        .foregroundStyle(.secondary)
                        .frame(width: 12)
                    Text(title)
                        .font(.callout.weight(.semibold))
                        .foregroundStyle(.primary)
                    Spacer()
                }
                .padding(.vertical, 6)
                .frame(maxWidth: .infinity, alignment: .leading)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            if isExpanded {
                content()
            }
        }
    }
}
