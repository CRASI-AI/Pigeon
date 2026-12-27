import SwiftUI

/// Pairing + connection page shared by both platforms. It is also the
/// destination the app returns to after any 401 revocation cleared the token.
struct PairingConnectionView: View {
    @ObservedObject var store: PigeonStore
    @State private var serverURLText = ""
    @State private var code = ""
    @State private var deviceName = PairingConnectionView.defaultDeviceName
    @State private var submitting = false
    @State private var prefilled = false
    @State private var showingDiagnostics = false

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

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 18) {
                VStack(alignment: .leading, spacing: 6) {
                    Text("Pigeon 配对与连接")
                        .font(.title2.weight(.semibold))
                    Text("让这台设备安全地连接到你的 Pigeon 服务。")
                        .font(.callout)
                        .foregroundStyle(.secondary)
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
                    pairedSection(device)
                    notificationSection
                } else {
                    pairingForm
                }

                diagnostics
            }
            .padding(20)
            .frame(maxWidth: 620, alignment: .leading)
        }
        .navigationTitle("配对与连接")
        .onAppear(perform: prefill)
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
            HStack(alignment: .top, spacing: 10) {
                Image(systemName: "checkmark.seal.fill")
                    .foregroundStyle(store.connectionState == .online ? .green : .secondary)
                VStack(alignment: .leading, spacing: 3) {
                    Text("已配对设备：\(device.name)")
                        .font(.headline)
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
        DisclosureGroup("诊断与高级说明", isExpanded: $showingDiagnostics) {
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
                    OfflineBanner(text: offline)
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
}
