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
                    Text("服务端地址通常是你自己的 Tailscale Serve HTTPS 地址；配对码来自 pigeond admin pair，一码一次、短时有效。")
                        .font(.callout)
                        .foregroundStyle(.secondary)
                }

                if store.connectionState == .revoked {
                    Label(
                        store.lastErrorMessage ?? "设备已被撤销或未授权（401）：本地令牌已清除，请重新配对。",
                        systemImage: "exclamationmark.triangle.fill"
                    )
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
                } else {
                    pairingForm
                }

                connectionDetails
            }
            .padding(20)
            .frame(maxWidth: 620, alignment: .leading)
        }
        .navigationTitle("配对与连接")
        .onAppear(perform: prefill)
    }

    private var pairingForm: some View {
        VStack(alignment: .leading, spacing: 10) {
            Text("一台设备一次配对")
                .font(.headline)
            TextField("服务端地址  https://<tailnet-host> 或 http://127.0.0.1:<port>", text: $serverURLText)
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
            Text("配对调用 POST /v0/pair/complete；返回的设备 Bearer Token 直接写入 Keychain（ThisDeviceOnly），不会写入 UserDefaults 或日志。")
                .font(.caption)
                .foregroundStyle(.secondary)
        }
        .padding(14)
        .background(Color.secondary.opacity(0.05), in: RoundedRectangle(cornerRadius: 12))
    }

    private func pairedSection(_ device: DeviceView) -> some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack(spacing: 8) {
                Image(systemName: "checkmark.seal.fill").foregroundStyle(.green)
                Text("已配对设备：\(device.name)")
                    .font(.headline)
            }
            Text("平台 \(device.platform)  ·  设备 ID \(device.id)")
                .font(.caption)
                .foregroundStyle(.secondary)
                .textSelection(.enabled)
            if let lastSeenAt = device.lastSeenAt, !lastSeenAt.isEmpty {
                Text("最后在线 \(lastSeenAt)").font(.caption).foregroundStyle(.secondary)
            }
            Button("解除本地连接", role: .destructive) {
                store.unpairLocal()
            }
            .buttonStyle(.bordered)
            Text("解除本地连接会清空 Keychain 中的设备令牌和内存快照，但不会在服务端撤销这台设备。需要服务端撤销时，在本机运行 pigeond admin revoke-device --device-id \(device.id)；被撤销设备的下一次 401 会立即清空令牌并回到此页。")
                .font(.caption)
                .foregroundStyle(.secondary)
        }
        .padding(14)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Color.green.opacity(0.06), in: RoundedRectangle(cornerRadius: 12))
    }

    private var connectionDetails: some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack(spacing: 8) {
                ConnectionLight(state: store.connectionState)
                Text(store.connectionLabel).font(.callout.weight(.semibold))
            }
            if let serverURL = store.serverURL {
                Text("服务端 \(serverURL.absoluteString)").font(.caption).foregroundStyle(.secondary)
            }
            Text("最后同步 \(store.lastSyncedText)")
                .font(.caption)
                .foregroundStyle(.secondary)
            if let offline = store.offlineSummary {
                OfflineBanner(text: offline)
            }
            Text("客户端的写操作只有在线且未急停时才可用；离线不会缓存补发。")
                .font(.caption2)
                .foregroundStyle(.tertiary)
        }
        .padding(.top, 4)
    }

    private func prefill() {
        guard !prefilled else { return }
        prefilled = true
        if serverURLText.isEmpty, let serverURL = store.serverURL {
            serverURLText = serverURL.absoluteString
        }
    }
}
