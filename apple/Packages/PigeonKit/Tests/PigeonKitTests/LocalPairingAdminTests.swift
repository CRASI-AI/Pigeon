import XCTest
@testable import PigeonKit

final class LocalPairingAdminParserTests: XCTestCase {
    private let fixtureCode = "fixture-pairing-value"

    func testParsePairingSuccess() throws {
        let json = """
        {"ok":true,"result":{"code":"\(fixtureCode)","expires_at":"2026-12-30T08:00:00Z","ttl_seconds":180}}
        """
        let pairing = try LocalPairingAdminParser.parsePairing(Data(json.utf8))
        XCTAssertEqual(pairing.code, fixtureCode)
        XCTAssertEqual(pairing.expiresAt, "2026-12-30T08:00:00Z")
        XCTAssertEqual(pairing.ttlSeconds, 180)
        XCTAssertNotNil(pairing.expiresAtDate)
        XCTAssertEqual(pairing.expiresAtDate?.timeIntervalSince1970 ?? 0, 1_798_617_600, accuracy: 0.001)
    }

    func testParsePairingErrorEnvelope() {
        let json = """
        {"ok":false,"error":{"code":"INVALID_ARGUMENT","message":"ttl_seconds must be between 1 and 180","retryable":false}}
        """
        XCTAssertThrowsError(try LocalPairingAdminParser.parsePairing(Data(json.utf8))) { error in
            XCTAssertEqual(
                error as? LocalPairingAdminError,
                .server(
                    code: "INVALID_ARGUMENT",
                    message: "ttl_seconds must be between 1 and 180"
                )
            )
        }
    }

    func testParsePairingRejectsOutOfRangeTTL() {
        let json = """
        {"ok":true,"result":{"code":"\(fixtureCode)","expires_at":"2026-12-30T08:00:00Z","ttl_seconds":181}}
        """
        XCTAssertThrowsError(try LocalPairingAdminParser.parsePairing(Data(json.utf8))) { error in
            XCTAssertEqual(error as? LocalPairingAdminError, .invalidTTL(181))
        }
    }

    func testParsePairingInvalidJSON() {
        XCTAssertThrowsError(try LocalPairingAdminParser.parsePairing(Data("not-json".utf8))) { error in
            XCTAssertEqual(error as? LocalPairingAdminError, .invalidResponse)
        }
    }

    func testParseDevicesSuccess() throws {
        let json = """
        {"ok":true,"result":[
          {"id":"dev_fixture_1","name":"Test iPad","platform":"ios","last_seen_at":"2026-12-30T07:00:00Z","active":true},
          {"id":"dev_fixture_2","name":"Old Mac","platform":"macos","active":false,"revoked_at":"2026-12-29T07:00:00Z"}
        ]}
        """
        let devices = try LocalPairingAdminParser.parseDevices(Data(json.utf8))
        XCTAssertEqual(devices.count, 2)
        XCTAssertEqual(devices[0].id, "dev_fixture_1")
        XCTAssertEqual(devices[0].name, "Test iPad")
        XCTAssertEqual(devices[0].platform, "ios")
        XCTAssertTrue(devices[0].active)
        XCTAssertEqual(devices[0].lastSeenAt, "2026-12-30T07:00:00Z")
        XCTAssertNil(devices[0].revokedAt)
        XCTAssertEqual(devices[1].id, "dev_fixture_2")
        XCTAssertFalse(devices[1].active)
        XCTAssertNil(devices[1].lastSeenAt)
        XCTAssertEqual(devices[1].revokedAt, "2026-12-29T07:00:00Z")
    }

    func testParseEmptyDevicesAndError() throws {
        let empty = try LocalPairingAdminParser.parseDevices(
            Data(#"{"ok":true,"result":[]}"#.utf8)
        )
        XCTAssertTrue(empty.isEmpty)

        let errorJSON = """
        {"ok":false,"error":{"code":"UNAVAILABLE","message":"device list unavailable","retryable":false}}
        """
        XCTAssertThrowsError(try LocalPairingAdminParser.parseDevices(Data(errorJSON.utf8))) { error in
            XCTAssertEqual(
                error as? LocalPairingAdminError,
                .server(code: "UNAVAILABLE", message: "device list unavailable")
            )
        }
    }

    func testParseRevokeDeviceSuccessAndError() throws {
        let success = """
        {"ok":true,"result":{"id":"dev_fixture_1","name":"Test iPad","platform":"ios","active":false,"revoked_at":"2026-12-30T08:01:00Z"}}
        """
        let device = try LocalPairingAdminParser.parseRevokedDevice(Data(success.utf8))
        XCTAssertEqual(device.id, "dev_fixture_1")
        XCTAssertFalse(device.active)
        XCTAssertEqual(device.revokedAt, "2026-12-30T08:01:00Z")

        let failure = """
        {"ok":false,"error":{"code":"NOT_FOUND","message":"device not found","retryable":false}}
        """
        XCTAssertThrowsError(try LocalPairingAdminParser.parseRevokedDevice(Data(failure.utf8))) { error in
            XCTAssertEqual(
                error as? LocalPairingAdminError,
                .server(code: "NOT_FOUND", message: "device not found")
            )
        }
    }

    func testParseDeleteDeviceSuccessAndError() throws {
        let success = """
        {"ok":true,"result":{"id":"dev_fixture_2","deleted":true}}
        """
        let deletedID = try LocalPairingAdminParser.parseDeleteDevice(
            from: Data(success.utf8)
        )
        XCTAssertEqual(deletedID, "dev_fixture_2")

        let conflict = """
        {"ok":false,"error":{"code":"CONFLICT","message":"active device must be revoked before deletion","retryable":false}}
        """
        XCTAssertThrowsError(
            try LocalPairingAdminParser.parseDeleteDevice(from: Data(conflict.utf8))
        ) { error in
            XCTAssertEqual(
                error as? LocalPairingAdminError,
                .server(
                    code: "CONFLICT",
                    message: "active device must be revoked before deletion"
                )
            )
        }

        let notDeleted = """
        {"ok":true,"result":{"id":"dev_fixture_2","deleted":false}}
        """
        XCTAssertThrowsError(
            try LocalPairingAdminParser.parseDeleteDevice(from: Data(notDeleted.utf8))
        ) { error in
            XCTAssertEqual(error as? LocalPairingAdminError, .invalidResponse)
        }
    }

    func testParsePruneRevokedDevicesSuccessAndError() throws {
        let success = """
        {"ok":true,"result":{"deleted":3}}
        """
        XCTAssertEqual(
            try LocalPairingAdminParser.parsePruneRevokedDevices(from: Data(success.utf8)),
            3
        )

        let empty = """
        {"ok":true,"result":{"deleted":0}}
        """
        XCTAssertEqual(
            try LocalPairingAdminParser.parsePruneRevokedDevices(from: Data(empty.utf8)),
            0
        )

        let failure = """
        {"ok":false,"error":{"code":"UNAVAILABLE","message":"device state unavailable","retryable":false}}
        """
        XCTAssertThrowsError(
            try LocalPairingAdminParser.parsePruneRevokedDevices(from: Data(failure.utf8))
        ) { error in
            XCTAssertEqual(
                error as? LocalPairingAdminError,
                .server(code: "UNAVAILABLE", message: "device state unavailable")
            )
        }

        let negative = """
        {"ok":true,"result":{"deleted":-1}}
        """
        XCTAssertThrowsError(
            try LocalPairingAdminParser.parsePruneRevokedDevices(from: Data(negative.utf8))
        ) { error in
            XCTAssertEqual(error as? LocalPairingAdminError, .invalidResponse)
        }
    }

    func testExtractTailscaleServeURL() {
        let output = """
        https://pigeon-host.example.invalid (tailnet only)
        |-- / proxy http://127.0.0.1:8787
        """
        XCTAssertEqual(
            LocalPairingAdminParser.extractTailscaleServeURL(from: output)?.absoluteString,
            "https://pigeon-host.example.invalid"
        )
        XCTAssertNil(
            LocalPairingAdminParser.extractTailscaleServeURL(
                from: "http://127.0.0.1:8787\nno https url here"
            )
        )
        XCTAssertEqual(
            LocalPairingAdminParser.extractTailscaleServeURL(
                from: "first https://pigeon.example.invalid, second https://other.example.invalid"
            )?.absoluteString,
            "https://pigeon.example.invalid"
        )
    }

    func testTTLBoundaryValidation() throws {
        XCTAssertEqual(try LocalPairingAdminParser.validateTTL(1), 1)
        XCTAssertEqual(try LocalPairingAdminParser.validateTTL(180), 180)
        XCTAssertTrue(LocalPairingAdminParser.isValidTTL(60))
        for invalid in [0, -1, 181, 999] {
            XCTAssertThrowsError(try LocalPairingAdminParser.validateTTL(invalid)) { error in
                XCTAssertEqual(error as? LocalPairingAdminError, .invalidTTL(invalid))
            }
        }
    }
}

#if os(macOS)
final class LocalPairingAdminClientTests: XCTestCase {
    private let fixtureCode = "fixture-pairing-value"

    private func makeTemporaryDirectory() throws -> URL {
        let directory = FileManager.default.temporaryDirectory
            .appendingPathComponent("pigeon-local-admin-\(UUID().uuidString)", isDirectory: true)
        try FileManager.default.createDirectory(
            at: directory,
            withIntermediateDirectories: true
        )
        return directory
    }

    private func writeExecutableScript(_ content: String, to url: URL) throws {
        try content.write(to: url, atomically: true, encoding: .utf8)
        try FileManager.default.setAttributes(
            [.posixPermissions: 0o755],
            ofItemAtPath: url.path
        )
    }

    func testClientInvokesLocalAdminAndDecodesResponses() async throws {
        let root = try makeTemporaryDirectory()
        defer { try? FileManager.default.removeItem(at: root) }
        let bin = root.appendingPathComponent("bin", isDirectory: true)
        try FileManager.default.createDirectory(at: bin, withIntermediateDirectories: true)
        let script = bin.appendingPathComponent("pigeond")
        let socket = root.appendingPathComponent("mock.sock")
        let capture = root.appendingPathComponent("args.log")
        try Data().write(to: socket)

        let scriptBody = """
        #!/bin/sh
        set -e
        sub="${2:-}"
        printf '%s\\n' "CALL:$sub" >> "$PIGEON_TEST_CAPTURE"
        printf '%s\\n' "$@" >> "$PIGEON_TEST_CAPTURE"
        case "$sub" in
          pair)
            printf '%s\\n' '{"ok":true,"result":{"code":"fixture-pairing-value","expires_at":"2026-12-30T08:00:00Z","ttl_seconds":60}}'
            ;;
          devices)
            printf '%s\\n' '{"ok":true,"result":[{"id":"dev_fixture_1","name":"Test iPad","platform":"ios","last_seen_at":"2026-12-30T07:00:00Z","active":true},{"id":"dev_fixture_2","name":"Old Mac","platform":"macos","active":false,"revoked_at":"2026-12-29T07:00:00Z"}]}'
            ;;
          revoke-device)
            printf '%s\\n' '{"ok":true,"result":{"id":"dev_fixture_1","name":"Test iPad","platform":"ios","active":false,"revoked_at":"2026-12-30T08:01:00Z"}}'
            ;;
          delete-device)
            printf '%s\\n' '{"ok":true,"result":{"id":"dev_fixture_2","deleted":true}}'
            ;;
          prune-revoked-devices)
            printf '%s\\n' '{"ok":true,"result":{"deleted":2}}'
            ;;
          *)
            printf '%s\\n' '{"ok":false,"error":{"code":"INVALID_ARGUMENT","message":"unknown admin command","retryable":false}}' >&2
            exit 1
            ;;
        esac
        """
        try writeExecutableScript(scriptBody, to: script)

        let tailscale = bin.appendingPathComponent("tailscale")
        let tailscaleBody = """
        #!/bin/sh
        printf '%s\\n' 'https://pigeon-local.example.invalid (tailnet only)'
        printf '%s\\n' '|-- / proxy http://127.0.0.1:8787'
        """
        try writeExecutableScript(tailscaleBody, to: tailscale)

        let environment = [
            "PATH": "\(bin.path):/usr/bin:/bin",
            "PIGEON_ADMIN_BIN": script.path,
            "PIGEON_SOCKET": socket.path,
            "PIGEON_TEST_CAPTURE": capture.path,
        ]
        let client = LocalPairingAdminClient(environment: environment, homeDirectory: root)
        XCTAssertTrue(client.isAvailable)

        let pairing = try await client.createPairing(
            name: "Test Device",
            platform: "macos",
            ttlSeconds: 60
        )
        XCTAssertEqual(pairing.code, fixtureCode)
        XCTAssertEqual(pairing.ttlSeconds, 60)
        XCTAssertNotNil(pairing.expiresAtDate)

        let devices = try await client.listDevices()
        XCTAssertEqual(devices.map(\.id), ["dev_fixture_1", "dev_fixture_2"])
        XCTAssertTrue(devices[0].active)
        XCTAssertFalse(devices[1].active)

        let revoked = try await client.revokeDevice(id: "dev_fixture_1")
        XCTAssertEqual(revoked.id, "dev_fixture_1")
        XCTAssertFalse(revoked.active)

        try await client.deleteDevice(id: "dev_fixture_2")
        let pruned = try await client.pruneRevokedDevices()
        XCTAssertEqual(pruned, 2)

        let detected = await client.detectTailscaleServeURL()
        XCTAssertEqual(detected?.absoluteString, "https://pigeon-local.example.invalid")

        let captured = try String(contentsOf: capture, encoding: .utf8)
        XCTAssertTrue(captured.contains("CALL:pair"))
        XCTAssertTrue(captured.contains("--platform\nmacos\n"))
        XCTAssertTrue(captured.contains("--ttl-seconds\n60\n"))
        XCTAssertTrue(captured.contains("--name\nTest Device\n"))
        XCTAssertTrue(captured.contains("CALL:delete-device"))
        XCTAssertTrue(captured.contains("--device-id\ndev_fixture_2\n"))
        XCTAssertTrue(captured.contains("CALL:prune-revoked-devices"))
        XCTAssertTrue(captured.contains(socket.path))
        XCTAssertFalse(captured.contains(fixtureCode))
    }

    func testClientSurfacesServerErrorEnvelope() async throws {
        let root = try makeTemporaryDirectory()
        defer { try? FileManager.default.removeItem(at: root) }
        let bin = root.appendingPathComponent("bin", isDirectory: true)
        try FileManager.default.createDirectory(at: bin, withIntermediateDirectories: true)
        let script = bin.appendingPathComponent("pigeond")
        let scriptBody = """
        #!/bin/sh
        printf '%s\\n' '{"ok":false,"error":{"code":"INVALID_ARGUMENT","message":"ttl_seconds must be between 1 and 180","retryable":false}}' >&2
        exit 1
        """
        try writeExecutableScript(scriptBody, to: script)
        let environment = [
            "PATH": "\(bin.path):/usr/bin:/bin",
            "PIGEON_ADMIN_BIN": script.path,
            "PIGEON_SOCKET": root.appendingPathComponent("missing.sock").path,
        ]
        let client = LocalPairingAdminClient(environment: environment, homeDirectory: root)
        XCTAssertFalse(client.isAvailable)

        do {
            _ = try await client.createPairing(name: nil, platform: "ios", ttlSeconds: 180)
            XCTFail("expected server error")
        } catch let error as LocalPairingAdminError {
            XCTAssertEqual(
                error,
                .server(
                    code: "INVALID_ARGUMENT",
                    message: "ttl_seconds must be between 1 and 180"
                )
            )
        }

        do {
            _ = try await client.createPairing(name: nil, platform: "ios", ttlSeconds: 0)
            XCTFail("expected invalid TTL")
        } catch let error as LocalPairingAdminError {
            XCTAssertEqual(error, .invalidTTL(0))
        }
        do {
            _ = try await client.createPairing(name: nil, platform: "linux", ttlSeconds: 180)
            XCTFail("expected invalid platform")
        } catch let error as LocalPairingAdminError {
            XCTAssertEqual(error, .invalidPlatform("linux"))
        }
        do {
            _ = try await client.revokeDevice(id: " ")
            XCTFail("expected invalid device id")
        } catch let error as LocalPairingAdminError {
            XCTAssertEqual(error, .invalidDeviceID)
        }
        do {
            try await client.deleteDevice(id: " ")
            XCTFail("expected invalid device id")
        } catch let error as LocalPairingAdminError {
            XCTAssertEqual(error, .invalidDeviceID)
        }
    }
}
#endif

final class AppearancePreferenceTests: XCTestCase {
    func testAppearancePreferenceCasesAndLabels() {
        XCTAssertEqual(
            PigeonAppearancePreference.allCases.map(\.rawValue),
            ["system", "light", "dark"]
        )
        XCTAssertEqual(PigeonAppearancePreference.system.displayName, "跟随系统")
        XCTAssertEqual(PigeonAppearancePreference.light.displayName, "浅色")
        XCTAssertEqual(PigeonAppearancePreference.dark.displayName, "暗黑")
        XCTAssertNil(PigeonAppearancePreference.system.colorScheme)
        XCTAssertEqual(PigeonAppearancePreference.light.colorScheme, .light)
        XCTAssertEqual(PigeonAppearancePreference.dark.colorScheme, .dark)
        XCTAssertEqual(PigeonAppearancePreference.dark.id, "dark")
    }

    func testInMemoryProfileStorePersistsAppearance() {
        let profiles = InMemoryProfileStore()
        XCTAssertEqual(profiles.loadAppearance(), .system)
        profiles.saveAppearance(.dark)
        XCTAssertEqual(profiles.loadAppearance(), .dark)
        profiles.saveAppearance(.light)
        XCTAssertEqual(profiles.loadAppearance(), .light)
    }

    func testUserDefaultsProfileStorePersistsAppearance() throws {
        let suiteName = "pigeon-appearance-tests-\(UUID().uuidString)"
        let defaults = try XCTUnwrap(UserDefaults(suiteName: suiteName))
        defer { defaults.removePersistentDomain(forName: suiteName) }

        let first = UserDefaultsProfileStore(defaults: defaults)
        XCTAssertEqual(first.loadAppearance(), .system)
        first.saveAppearance(.dark)

        let second = UserDefaultsProfileStore(defaults: defaults)
        XCTAssertEqual(second.loadAppearance(), .dark)
    }

    @MainActor
    func testPigeonStoreLoadsAndPersistsAppearance() {
        let profiles = InMemoryProfileStore(appearance: .light)
        let store = PigeonStore(
            tokenStore: InMemoryTokenStore(),
            profileStore: profiles
        )
        XCTAssertEqual(store.appearancePreference, .light)
        XCTAssertEqual(store.appearance, .light)

        store.setAppearance(.dark)
        XCTAssertEqual(store.appearancePreference, .dark)
        XCTAssertEqual(profiles.loadAppearance(), .dark)

        let restored = PigeonStore(
            tokenStore: InMemoryTokenStore(),
            profileStore: profiles
        )
        XCTAssertEqual(restored.appearancePreference, .dark)
    }
}
