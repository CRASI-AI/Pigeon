import Foundation
import Dispatch
import CryptoKit
#if canImport(Darwin)
import Darwin
#endif

enum HarnessError: Error, LocalizedError {
    case message(String)

    var errorDescription: String? {
        switch self {
        case .message(let text): return text
        }
    }
}

struct CommandOutput {
    let status: Int32
    let stdout: Data
    let stderr: Data

    var stdoutText: String { String(decoding: stdout, as: UTF8.self) }
    var stderrText: String { String(decoding: stderr, as: UTF8.self) }
}

func runProcess(
    executable: URL, arguments: [String], cwd: URL? = nil, environment: [String: String]? = nil
) throws -> CommandOutput {
    let process = Process()
    process.executableURL = executable
    process.arguments = arguments
    if let cwd { process.currentDirectoryURL = cwd }
    if let environment { process.environment = environment }
    let outPipe = Pipe()
    let errPipe = Pipe()
    process.standardOutput = outPipe
    process.standardError = errPipe
    try process.run()

    let group = DispatchGroup()
    final class DataBox: @unchecked Sendable { var data = Data() }
    let outBox = DataBox()
    let errBox = DataBox()
    group.enter()
    DispatchQueue.global().async {
        outBox.data = outPipe.fileHandleForReading.readDataToEndOfFile()
        group.leave()
    }
    group.enter()
    DispatchQueue.global().async {
        errBox.data = errPipe.fileHandleForReading.readDataToEndOfFile()
        group.leave()
    }
    group.wait()
    process.waitUntilExit()
    return CommandOutput(status: process.terminationStatus, stdout: outBox.data, stderr: errBox.data)
}

func locateRepositoryRoot() -> URL {
    var url = URL(fileURLWithPath: #filePath).deletingLastPathComponent()
    for _ in 0..<12 {
        if FileManager.default.fileExists(atPath: url.appendingPathComponent("go.mod").path) {
            return url
        }
        url = url.deletingLastPathComponent()
    }
    fatalError("could not locate the Pigeon repository root from #filePath")
}

func findGoExecutable() throws -> URL {
    var env = ProcessInfo.processInfo.environment
    var search = env["PATH"] ?? "/usr/bin:/bin:/usr/sbin:/sbin"
    for extra in ["/opt/homebrew/bin", "/usr/local/go/bin", "/usr/local/bin"] where !search.contains(extra) {
        search += ":\(extra)"
    }
    env["PATH"] = search
    for directory in search.split(separator: ":") {
        let candidate = URL(fileURLWithPath: String(directory)).appendingPathComponent("go")
        if FileManager.default.isExecutableFile(atPath: candidate.path) { return candidate }
    }
    throw HarnessError.message("go executable not found in PATH")
}

func goEnvironment() -> [String: String] {
    var env = ProcessInfo.processInfo.environment
    var search = env["PATH"] ?? "/usr/bin:/bin:/usr/sbin:/sbin"
    for extra in ["/opt/homebrew/bin", "/usr/local/go/bin", "/usr/local/bin"] where !search.contains(extra) {
        search += ":\(extra)"
    }
    env["PATH"] = search
    env["GOTOOLCHAIN"] = "local"
    return env
}

func buildPigeond(into directory: URL) throws -> URL {
    let go = try findGoExecutable()
    let binary = directory.appendingPathComponent("pigeond")
    let result = try runProcess(
        executable: go,
        arguments: ["build", "-buildvcs=false", "-o", binary.path, "./cmd/pigeond"],
        cwd: locateRepositoryRoot(),
        environment: goEnvironment()
    )
    guard result.status == 0 else {
        throw HarnessError.message("go build pigeond failed:\n\(result.stdoutText)\n\(result.stderrText)")
    }
    return binary
}

func sha256Hex(_ data: Data) -> String {
    SHA256.hash(data: data).map { byte in String(format: "%02x", byte) }.joined()
}

private func nsNumber(_ value: Any?) -> NSNumber? {
    if let number = value as? NSNumber { return number }
    if let value = value as? Int { return NSNumber(value: value) }
    if let value = value as? Bool { return NSNumber(value: value) }
    return nil
}

func requireString(_ object: [String: Any], _ key: String) throws -> String {
    guard let value = object[key] as? String else {
        throw HarnessError.message("missing string field \(key) in \(object.keys.sorted())")
    }
    return value
}

func requireInt(_ object: [String: Any], _ key: String) throws -> Int {
    guard let value = nsNumber(object[key])?.intValue else {
        throw HarnessError.message("missing integer field \(key) in \(object.keys.sorted())")
    }
    return value
}

func boolField(_ object: [String: Any], _ key: String) -> Bool {
    nsNumber(object[key])?.boolValue ?? false
}

/// Owns a real `pigeond serve --http-addr 127.0.0.1:0` process for one test.
final class PigeonDaemon {
    let binary: URL
    let dataDir: URL
    let socketPath: String
    let baseURL: String
    let port: Int
    private let process: Process
    private let logURL: URL
    private let logHandle: FileHandle

    init(binary: URL, dataDir: URL, extraArguments: [String] = []) throws {
        self.binary = binary
        self.dataDir = dataDir
        self.socketPath = dataDir.appendingPathComponent("pigeond.sock").path
        try FileManager.default.createDirectory(at: dataDir, withIntermediateDirectories: true)
        self.logURL = dataDir.deletingLastPathComponent().appendingPathComponent("serve.log")
        FileManager.default.createFile(atPath: logURL.path, contents: nil)
        self.logHandle = try FileHandle(forWritingTo: logURL)

        let process = Process()
        process.executableURL = binary
        process.arguments = ["serve", "--data-dir", dataDir.path, "--http-addr", "127.0.0.1:0"] + extraArguments
        process.standardInput = FileHandle.nullDevice
        process.standardOutput = logHandle
        process.standardError = logHandle
        try process.run()
        self.process = process

        let deadline = Date().addingTimeInterval(30)
        var found: Int?
        while Date() < deadline {
            if let text = try? String(contentsOf: logURL, encoding: .utf8),
               let parsed = PigeonDaemon.parsePort(from: text) {
                found = parsed
                break
            }
            if !process.isRunning { break }
            Thread.sleep(forTimeInterval: 0.05)
        }
        guard let port = found else {
            let text = (try? String(contentsOf: logURL, encoding: .utf8)) ?? ""
            throw HarnessError.message("pigeond did not report its HTTP port:\n\(text)")
        }
        self.port = port
        self.baseURL = "http://127.0.0.1:\(port)"
    }

    private static func parsePort(from text: String) -> Int? {
        let pattern = #"http api listening on 127\.0\.0\.1:(\d+)"#
        guard let regex = try? NSRegularExpression(pattern: pattern) else { return nil }
        let ns = text as NSString
        guard let match = regex.firstMatch(in: text, range: NSRange(location: 0, length: ns.length)),
              match.numberOfRanges > 1 else { return nil }
        return Int(ns.substring(with: match.range(at: 1)))
    }

    func logText() -> String {
        (try? String(contentsOf: logURL, encoding: .utf8)) ?? ""
    }

    func waitUntilReady() async throws {
        let configuration = URLSessionConfiguration.ephemeral
        configuration.connectionProxyDictionary = [:]
        configuration.timeoutIntervalForRequest = 2
        let session = URLSession(configuration: configuration)
        guard let url = URL(string: baseURL + "/v0/snapshot") else {
            throw HarnessError.message("invalid daemon URL")
        }
        let deadline = Date().addingTimeInterval(30)
        while Date() < deadline {
            do {
                let (_, response) = try await session.data(for: URLRequest(url: url))
                if (response as? HTTPURLResponse)?.statusCode == 401 { return }
            } catch {
                // Server is not accepting yet; retry until the deadline.
            }
            try await Task.sleep(nanoseconds: 100_000_000)
        }
        throw HarnessError.message("pigeond HTTP API never became ready:\n\(logText())")
    }

    @discardableResult
    func admin(_ subcommand: String, _ arguments: [String] = []) throws -> [String: Any] {
        let result = try runProcess(
            executable: binary,
            arguments: ["admin", subcommand, "--socket", socketPath] + arguments,
            environment: goEnvironment()
        )
        guard result.status == 0 else {
            throw HarnessError.message(
                "pigeond admin \(subcommand) failed (\(result.status)):\n\(result.stdoutText)\n\(result.stderrText)"
            )
        }
        guard let object = try JSONSerialization.jsonObject(with: result.stdout) as? [String: Any],
              boolField(object, "ok") else {
            throw HarnessError.message("pigeond admin \(subcommand) returned \(result.stdoutText)")
        }
        return object["result"] as? [String: Any] ?? [:]
    }

    func stop() {
        guard process.isRunning else {
            try? logHandle.close()
            return
        }
        process.terminate()
        let deadline = Date().addingTimeInterval(10)
        while process.isRunning && Date() < deadline {
            Thread.sleep(forTimeInterval: 0.05)
        }
        if process.isRunning {
            kill(process.processIdentifier, SIGKILL)
        }
        try? logHandle.close()
    }
}

/// Minimal newline-delimited JSON-RPC stdio client for the real `pigeond mcp`
/// subcommand. The official Go MCP SDK is driven through its standard stdio
/// transport using the four canonical tools.
final class MCPStdioClient {
    let binary: URL
    let socketPath: String
    let token: String
    private let process = Process()
    private let stdinPipe = Pipe()
    private let stdoutPipe = Pipe()
    private let stderrPipe = Pipe()
    private let condition = NSCondition()
    private var lineBuffer: [UInt8] = []
    private var responses: [Int: [String: Any]] = [:]
    private var nextID = 1
    private var reachedEOF = false
    private var stderrText = ""
    private var started = false

    init(binary: URL, socket: String, token: String) {
        self.binary = binary
        self.socketPath = socket
        self.token = token
    }

    func start() throws {
        process.executableURL = binary
        process.arguments = ["mcp", "--socket", socketPath]
        var env = ProcessInfo.processInfo.environment
        env["PIGEON_TOKEN"] = token
        process.environment = env
        process.standardInput = stdinPipe
        process.standardOutput = stdoutPipe
        process.standardError = stderrPipe
        try process.run()
        started = true

        let outHandle = stdoutPipe.fileHandleForReading
        let errHandle = stderrPipe.fileHandleForReading
        Thread.detachNewThread { [weak self] in self?.readLoop(outHandle) }
        Thread.detachNewThread { [weak self] in self?.drainStderr(errHandle) }

        let params: [String: Any] = [
            "protocolVersion": "2024-11-05",
            "capabilities": [String: Any](),
            "clientInfo": ["name": "pigeonkit-swift-e2e", "version": "0.1.0"],
        ]
        _ = try request(method: "initialize", params: params)
        try notify(method: "notifications/initialized")
    }

    private func drainStderr(_ handle: FileHandle) {
        while true {
            let data = handle.availableData
            if data.isEmpty { break }
            condition.lock()
            stderrText += String(decoding: data, as: UTF8.self)
            condition.unlock()
        }
    }

    private func readLoop(_ handle: FileHandle) {
        while true {
            let data = handle.availableData
            if data.isEmpty { break }
            condition.lock()
            lineBuffer.append(contentsOf: data)
            while let newline = lineBuffer.firstIndex(of: 0x0A) {
                let line = Data(lineBuffer[..<newline])
                lineBuffer.removeFirst(newline + 1)
                if !line.isEmpty,
                   let object = try? JSONSerialization.jsonObject(with: line) as? [String: Any],
                   let id = nsNumber(object["id"])?.intValue {
                    responses[id] = object
                }
            }
            condition.broadcast()
            condition.unlock()
        }
        condition.lock()
        reachedEOF = true
        condition.broadcast()
        condition.unlock()
    }

    private func writeLine(_ object: [String: Any]) throws {
        var data = try JSONSerialization.data(withJSONObject: object)
        data.append(0x0A)
        try stdinPipe.fileHandleForWriting.write(contentsOf: data)
    }

    private func notify(method: String) throws {
        try writeLine(["jsonrpc": "2.0", "method": method])
    }

    private func request(method: String, params: [String: Any])
        throws -> [String: Any] {
        condition.lock()
        let id = nextID
        nextID += 1
        condition.unlock()

        try writeLine(["jsonrpc": "2.0", "id": id, "method": method, "params": params])

        condition.lock()
        let deadline = Date().addingTimeInterval(30)
        while responses[id] == nil && !reachedEOF {
            if !condition.wait(until: deadline) { break }
        }
        let response = responses.removeValue(forKey: id)
        let eof = reachedEOF
        let errorLog = stderrText
        condition.unlock()

        guard let response else {
            throw HarnessError.message(
                "MCP \(method) got no response (eof=\(eof)):\n\(errorLog)"
            )
        }
        if let error = response["error"] {
            throw HarnessError.message("MCP \(method) error: \(error)")
        }
        guard let result = response["result"] as? [String: Any] else {
            throw HarnessError.message("MCP \(method) returned no object result")
        }
        return result
    }

    func callTool(_ name: String, arguments: [String: Any]) throws -> [String: Any] {
        let result = try request(
            method: "tools/call", params: ["name": name, "arguments": arguments]
        )
        if let structured = result["structuredContent"] as? [String: Any] {
            return structured
        }
        if let content = result["content"] as? [[String: Any]],
           let text = content.first?["text"] as? String,
           let data = text.data(using: .utf8),
           let object = try? JSONSerialization.jsonObject(with: data) as? [String: Any] {
            return object
        }
        throw HarnessError.message("MCP tools/call \(name) returned no receipt")
    }

    func stop() {
        guard started else { return }
        try? stdinPipe.fileHandleForWriting.close()
        if process.isRunning { process.terminate() }
        let deadline = Date().addingTimeInterval(5)
        while process.isRunning && Date() < deadline {
            Thread.sleep(forTimeInterval: 0.05)
        }
        if process.isRunning { kill(process.processIdentifier, SIGKILL) }
    }
}
