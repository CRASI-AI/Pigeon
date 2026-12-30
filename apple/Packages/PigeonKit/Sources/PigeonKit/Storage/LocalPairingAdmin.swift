import Foundation

/// A one-time pairing code issued by the local `pigeond admin pair` command.
/// The plaintext code only lives in memory; callers must never persist or log it.
public struct LocalPairingCode: Equatable, Sendable {
    public let code: String
    public let expiresAt: String
    public let expiresAtDate: Date?
    public let ttlSeconds: Int

    public init(
        code: String,
        expiresAt: String,
        expiresAtDate: Date?,
        ttlSeconds: Int
    ) {
        self.code = code
        self.expiresAt = expiresAt
        self.expiresAtDate = expiresAtDate
        self.ttlSeconds = ttlSeconds
    }
}

/// Device metadata returned by `pigeond admin devices` / `revoke-device`.
/// It never contains bearer tokens or token digests.
public struct LocalPairedDevice: Equatable, Sendable, Identifiable {
    public let id: String
    public let name: String
    public let platform: String
    public let active: Bool
    public let lastSeenAt: String?
    public let revokedAt: String?

    public init(
        id: String,
        name: String,
        platform: String,
        active: Bool,
        lastSeenAt: String? = nil,
        revokedAt: String? = nil
    ) {
        self.id = id
        self.name = name
        self.platform = platform
        self.active = active
        self.lastSeenAt = lastSeenAt
        self.revokedAt = revokedAt
    }
}

public enum LocalPairingAdminError: Error, LocalizedError, Equatable, Sendable {
    case invalidResponse
    case invalidTTL(Int)
    case invalidPlatform(String)
    case invalidDeviceID
    case binaryUnavailable
    case processLaunchFailed
    case commandFailed(exitCode: Int32, message: String)
    case server(code: String, message: String)

    public var errorDescription: String? {
        switch self {
        case .invalidResponse:
            return "本机配对管理返回了无法识别的响应"
        case .invalidTTL:
            return "有效期必须是 1 到 180 秒之间的整数"
        case .invalidPlatform:
            return "平台仅支持 ios 或 macos"
        case .invalidDeviceID:
            return "设备 ID 不能为空"
        case .binaryUnavailable:
            return "未找到本机 pigeond，请确认本机管理命令可用"
        case .processLaunchFailed:
            return "无法启动本机配对管理进程"
        case .commandFailed(let exitCode, let message):
            return "本机配对管理命令失败（退出码 \(exitCode)）：\(message)"
        case .server(let code, let message):
            let detail = message.isEmpty ? "本机配对管理命令失败" : message
            return code.isEmpty ? detail : "\(detail)（\(code)）"
        }
    }
}

/// Pure, cross-platform decoding of the local admin JSON envelopes and the
/// Tailscale Serve status text. No process launching lives here.
public enum LocalPairingAdminParser {
    public static let minTTLSeconds = 1
    public static let maxTTLSeconds = 180

    public static func isValidTTL(_ ttlSeconds: Int) -> Bool {
        (minTTLSeconds...maxTTLSeconds).contains(ttlSeconds)
    }

    @discardableResult
    public static func validateTTL(_ ttlSeconds: Int) throws -> Int {
        guard isValidTTL(ttlSeconds) else {
            throw LocalPairingAdminError.invalidTTL(ttlSeconds)
        }
        return ttlSeconds
    }

    public static func parsePairing(_ data: Data) throws -> LocalPairingCode {
        let payload = try decodeResult(PairingPayload.self, from: data)
        guard !payload.code.isEmpty else {
            throw LocalPairingAdminError.invalidResponse
        }
        try validateTTL(payload.ttlSeconds)
        return LocalPairingCode(
            code: payload.code,
            expiresAt: payload.expiresAt,
            expiresAtDate: parseDate(payload.expiresAt),
            ttlSeconds: payload.ttlSeconds
        )
    }

    public static func parseDevices(_ data: Data) throws -> [LocalPairedDevice] {
        let payloads = try decodeResult([DevicePayload].self, from: data)
        return try payloads.map { payload in try payload.model() }
    }

    public static func parseRevokedDevice(_ data: Data) throws -> LocalPairedDevice {
        let payload = try decodeResult(DevicePayload.self, from: data)
        return try payload.model()
    }

    public static func parseDeleteDevice(from data: Data) throws -> String {
        let payload = try decodeResult(DeleteDevicePayload.self, from: data)
        let trimmedID = payload.id.trimmingCharacters(in: .whitespacesAndNewlines)
        guard payload.deleted, !trimmedID.isEmpty else {
            throw LocalPairingAdminError.invalidResponse
        }
        return trimmedID
    }

    public static func parsePruneRevokedDevices(from data: Data) throws -> Int {
        let payload = try decodeResult(PruneRevokedDevicesPayload.self, from: data)
        guard payload.deleted >= 0 else {
            throw LocalPairingAdminError.invalidResponse
        }
        return payload.deleted
    }

    /// Parses an `ok: false` admin envelope into a typed error. Returns nil
    /// when the data is not an error envelope.
    public static func parseFailure(_ data: Data) throws -> LocalPairingAdminError? {
        guard let envelope = try? JSONDecoder().decode(FailureEnvelope.self, from: data) else {
            return nil
        }
        guard envelope.ok == false, let error = envelope.error else {
            return nil
        }
        return .server(code: error.code ?? "", message: error.message ?? "")
    }

    /// Returns the first valid `https://` URL found in `tailscale serve status`
    /// output, ignoring surrounding punctuation.
    public static func extractTailscaleServeURL(from output: String) -> URL? {
        guard let regex = try? NSRegularExpression(pattern: #"https://[^\s]+"#) else {
            return nil
        }
        let text = output as NSString
        let matches = regex.matches(in: output, range: NSRange(location: 0, length: text.length))
        let trailingPunctuation: Set<Character> = [".", ",", ";", ":", ")", "]", "}", ">", "\"", "'"]
        for match in matches {
            var candidate = text.substring(with: match.range)
            while let last = candidate.last, trailingPunctuation.contains(last) {
                candidate.removeLast()
            }
            guard let url = URL(string: candidate),
                  url.scheme?.lowercased() == "https",
                  let host = url.host,
                  !host.isEmpty
            else {
                continue
            }
            return url
        }
        return nil
    }

    private static func decodeResult<T: Decodable>(_ type: T.Type, from data: Data) throws -> T {
        let decoder = JSONDecoder()
        let envelope: AdminEnvelope<T>
        do {
            envelope = try decoder.decode(AdminEnvelope<T>.self, from: data)
        } catch {
            throw LocalPairingAdminError.invalidResponse
        }
        if !envelope.ok {
            let code = envelope.error?.code ?? ""
            let message = envelope.error?.message ?? "本机配对管理命令失败"
            throw LocalPairingAdminError.server(code: code, message: message)
        }
        guard let result = envelope.result else {
            throw LocalPairingAdminError.invalidResponse
        }
        return result
    }

    private static func parseDate(_ raw: String) -> Date? {
        guard !raw.isEmpty else { return nil }
        let plain = ISO8601DateFormatter()
        plain.formatOptions = [.withInternetDateTime]
        if let date = plain.date(from: raw) {
            return date
        }
        let fractional = ISO8601DateFormatter()
        fractional.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        return fractional.date(from: raw)
    }
}

private struct AdminEnvelope<T: Decodable>: Decodable {
    let ok: Bool
    let result: T?
    let error: ServerErrorPayload?
}

private struct FailureEnvelope: Decodable {
    let ok: Bool?
    let error: ServerErrorPayload?
}

private struct ServerErrorPayload: Decodable {
    let code: String?
    let message: String?
}

private struct PairingPayload: Decodable {
    let code: String
    let expiresAt: String
    let ttlSeconds: Int

    enum CodingKeys: String, CodingKey {
        case code
        case expiresAt = "expires_at"
        case ttlSeconds = "ttl_seconds"
    }
}

private struct DevicePayload: Decodable {
    let id: String
    let name: String?
    let platform: String?
    let active: Bool?
    let lastSeenAt: String?
    let revokedAt: String?

    enum CodingKeys: String, CodingKey {
        case id
        case name
        case platform
        case active
        case lastSeenAt = "last_seen_at"
        case revokedAt = "revoked_at"
    }

    func model() throws -> LocalPairedDevice {
        let trimmedID = id.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmedID.isEmpty else {
            throw LocalPairingAdminError.invalidResponse
        }
        return LocalPairedDevice(
            id: trimmedID,
            name: name ?? "",
            platform: platform ?? "",
            active: active ?? false,
            lastSeenAt: normalizedOptional(lastSeenAt),
            revokedAt: normalizedOptional(revokedAt)
        )
    }
}

private struct DeleteDevicePayload: Decodable {
    let id: String
    let deleted: Bool
}

private struct PruneRevokedDevicesPayload: Decodable {
    let deleted: Int
}

private func normalizedOptional(_ value: String?) -> String? {
    guard let value else { return nil }
    let trimmed = value.trimmingCharacters(in: .whitespacesAndNewlines)
    return trimmed.isEmpty ? nil : trimmed
}

#if os(macOS)
/// Local-only pairing administration over the private `pigeond admin` CLI.
/// Pairing codes are returned in memory and never written to logs or disk.
public struct LocalPairingAdminClient: Sendable {
    public let binaryURL: URL?
    public let socketURL: URL
    private let environment: [String: String]

    public init(
        environment: [String: String] = ProcessInfo.processInfo.environment,
        homeDirectory: URL? = nil
    ) {
        let home = homeDirectory ?? FileManager.default.homeDirectoryForCurrentUser
        self.environment = environment
        self.binaryURL = Self.resolveBinary(environment: environment, homeDirectory: home)
        let rawSocket = environment["PIGEON_SOCKET"].flatMap { raw -> String? in
            let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
            return trimmed.isEmpty ? nil : trimmed
        } ?? home.appendingPathComponent(".pigeon/pigeond.sock").path
        self.socketURL = URL(fileURLWithPath: Self.expandPath(rawSocket))
    }

    /// True when a local `pigeond` executable and the private socket exist.
    public var isAvailable: Bool {
        guard let binaryURL else { return false }
        let fm = FileManager.default
        return fm.isExecutableFile(atPath: binaryURL.path)
            && fm.fileExists(atPath: socketURL.path)
    }

    public func createPairing(
        name: String? = nil,
        platform: String = "ios",
        ttlSeconds: Int = 180
    ) async throws -> LocalPairingCode {
        try LocalPairingAdminParser.validateTTL(ttlSeconds)
        let normalizedPlatform = platform.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        guard normalizedPlatform == "ios" || normalizedPlatform == "macos" else {
            throw LocalPairingAdminError.invalidPlatform(platform)
        }
        let binary = try requireBinary()
        var arguments = [
            "admin", "pair",
            "--socket", socketURL.path,
            "--ttl-seconds", String(ttlSeconds),
            "--platform", normalizedPlatform,
        ]
        let trimmedName = name?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        if !trimmedName.isEmpty {
            arguments += ["--name", trimmedName]
        }
        let raw = try await runProcess(executable: binary, arguments: arguments)
        return try parseOutput(raw) { data in
            try LocalPairingAdminParser.parsePairing(data)
        }
    }

    public func listDevices() async throws -> [LocalPairedDevice] {
        let binary = try requireBinary()
        let raw = try await runProcess(
            executable: binary,
            arguments: ["admin", "devices", "--socket", socketURL.path]
        )
        return try parseOutput(raw) { data in
            try LocalPairingAdminParser.parseDevices(data)
        }
    }

    public func revokeDevice(id: String) async throws -> LocalPairedDevice {
        let trimmedID = id.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmedID.isEmpty else {
            throw LocalPairingAdminError.invalidDeviceID
        }
        let binary = try requireBinary()
        let raw = try await runProcess(
            executable: binary,
            arguments: [
                "admin", "revoke-device",
                "--socket", socketURL.path,
                "--device-id", trimmedID,
            ]
        )
        return try parseOutput(raw) { data in
            try LocalPairingAdminParser.parseRevokedDevice(data)
        }
    }

    public func deleteDevice(id: String) async throws {
        let trimmedID = id.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmedID.isEmpty else {
            throw LocalPairingAdminError.invalidDeviceID
        }
        let binary = try requireBinary()
        let raw = try await runProcess(
            executable: binary,
            arguments: [
                "admin", "delete-device",
                "--socket", socketURL.path,
                "--device-id", trimmedID,
            ]
        )
        _ = try parseOutput(raw) { data in
            try LocalPairingAdminParser.parseDeleteDevice(from: data)
        }
    }

    public func pruneRevokedDevices() async throws -> Int {
        let binary = try requireBinary()
        let raw = try await runProcess(
            executable: binary,
            arguments: ["admin", "prune-revoked-devices", "--socket", socketURL.path]
        )
        return try parseOutput(raw) { data in
            try LocalPairingAdminParser.parsePruneRevokedDevices(from: data)
        }
    }

    /// Best-effort detection of the first HTTPS Serve URL. Returns nil when
    /// the Tailscale CLI is missing, fails, or prints no URL.
    public func detectTailscaleServeURL() async -> URL? {
        guard let tailscale = resolveExecutable(named: "tailscale") else {
            return nil
        }
        do {
            let raw = try await runProcess(
                executable: tailscale,
                arguments: ["serve", "status"]
            )
            let stdout = String(decoding: raw.stdout, as: UTF8.self)
            if let url = LocalPairingAdminParser.extractTailscaleServeURL(from: stdout) {
                return url
            }
            let stderr = String(decoding: raw.stderr, as: UTF8.self)
            return LocalPairingAdminParser.extractTailscaleServeURL(from: stderr)
        } catch {
            return nil
        }
    }

    private func requireBinary() throws -> URL {
        guard let binaryURL, FileManager.default.isExecutableFile(atPath: binaryURL.path) else {
            throw LocalPairingAdminError.binaryUnavailable
        }
        return binaryURL
    }

    private func parseOutput<T>(
        _ raw: RawProcessResult,
        parse: (Data) throws -> T
    ) throws -> T {
        if raw.exitCode == 0 {
            return try parse(raw.stdout)
        }
        let failureData = raw.stderr.isEmpty ? raw.stdout : raw.stderr
        if let failure = try LocalPairingAdminParser.parseFailure(failureData) {
            throw failure
        }
        if let failure = try LocalPairingAdminParser.parseFailure(raw.stdout) {
            throw failure
        }
        let stderrText = String(decoding: raw.stderr, as: UTF8.self)
            .trimmingCharacters(in: .whitespacesAndNewlines)
        let detail = stderrText.isEmpty
            ? "本机管理命令失败"
            : String(stderrText.prefix(500))
        throw LocalPairingAdminError.commandFailed(exitCode: raw.exitCode, message: detail)
    }

    private func runProcess(executable: URL, arguments: [String]) async throws -> RawProcessResult {
        let environment = self.environment
        return try await withCheckedThrowingContinuation { continuation in
            DispatchQueue.global(qos: .userInitiated).async {
                let process = Process()
                process.executableURL = executable
                process.arguments = arguments
                process.environment = environment
                process.standardInput = FileHandle.nullDevice
                let outPipe = Pipe()
                let errPipe = Pipe()
                process.standardOutput = outPipe
                process.standardError = errPipe
                do {
                    try process.run()
                } catch {
                    continuation.resume(throwing: LocalPairingAdminError.processLaunchFailed)
                    return
                }

                final class DataBox: @unchecked Sendable {
                    var data = Data()
                }
                let outBox = DataBox()
                let errBox = DataBox()
                let group = DispatchGroup()
                group.enter()
                DispatchQueue.global(qos: .userInitiated).async {
                    outBox.data = outPipe.fileHandleForReading.readDataToEndOfFile()
                    group.leave()
                }
                group.enter()
                DispatchQueue.global(qos: .userInitiated).async {
                    errBox.data = errPipe.fileHandleForReading.readDataToEndOfFile()
                    group.leave()
                }
                group.wait()
                process.waitUntilExit()
                continuation.resume(returning: RawProcessResult(
                    stdout: outBox.data,
                    stderr: errBox.data,
                    exitCode: process.terminationStatus
                ))
            }
        }
    }

    private func resolveExecutable(named name: String) -> URL? {
        var directories: [String] = []
        if let path = environment["PATH"], !path.isEmpty {
            directories += path.split(separator: ":").map(String.init)
        }
        directories += [
            "/opt/homebrew/bin",
            "/usr/local/bin",
            "/Applications/Tailscale.app/Contents/MacOS",
        ]
        let fm = FileManager.default
        for directory in directories {
            let candidate = URL(fileURLWithPath: directory).appendingPathComponent(name)
            if fm.isExecutableFile(atPath: candidate.path) {
                return candidate
            }
        }
        return nil
    }

    private static func resolveBinary(
        environment: [String: String],
        homeDirectory: URL
    ) -> URL? {
        var candidates: [URL] = []
        if let override = environment["PIGEON_ADMIN_BIN"]?
            .trimmingCharacters(in: .whitespacesAndNewlines),
           !override.isEmpty {
            candidates.append(URL(fileURLWithPath: expandPath(override)))
        }
        candidates.append(homeDirectory.appendingPathComponent(".pigeon/bin/pigeond"))
        if let path = environment["PATH"], !path.isEmpty {
            for directory in path.split(separator: ":") {
                candidates.append(
                    URL(fileURLWithPath: String(directory)).appendingPathComponent("pigeond")
                )
            }
        }
        candidates.append(URL(fileURLWithPath: "/usr/local/bin/pigeond"))
        candidates.append(URL(fileURLWithPath: "/opt/homebrew/bin/pigeond"))
        let fm = FileManager.default
        var seen: Set<String> = []
        for candidate in candidates {
            guard seen.insert(candidate.path).inserted else { continue }
            if fm.isExecutableFile(atPath: candidate.path) {
                return candidate
            }
        }
        return nil
    }

    private static func expandPath(_ raw: String) -> String {
        (raw as NSString).expandingTildeInPath
    }
}

private struct RawProcessResult: Sendable {
    let stdout: Data
    let stderr: Data
    let exitCode: Int32
}
#endif
