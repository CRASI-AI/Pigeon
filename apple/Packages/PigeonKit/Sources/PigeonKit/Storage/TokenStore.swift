import Foundation
import Security

/// The only place a device bearer token may rest on a device is a
/// TokenStore. Production uses KeychainTokenStore; tests use the in-memory
/// implementation and never write a token to UserDefaults or a log.
public protocol TokenStore: AnyObject {
    func load() -> String?
    @discardableResult func save(_ token: String) -> Bool
    func clear()
}

public final class InMemoryTokenStore: TokenStore {
    private let lock = NSLock()
    private var token: String?

    public init(initial: String? = nil) {
        token = initial
    }

    public func load() -> String? {
        lock.lock()
        defer { lock.unlock() }
        return token
    }

    @discardableResult
    public func save(_ token: String) -> Bool {
        lock.lock()
        defer { lock.unlock() }
        self.token = token
        return true
    }

    public func clear() {
        lock.lock()
        defer { lock.unlock() }
        token = nil
    }
}

/// Keychain-backed device bearer storage. Every add/update pins
/// `kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly` and
/// `kSecAttrSynchronizable = false`, so the credential never leaves this device
/// through iCloud Keychain and is available only after the first unlock.
public final class KeychainTokenStore: TokenStore {
    public static let legacyService = "com.example.pigeon.app.device-token"
    public static let defaultAccount = "device-bearer-token"

    public static var defaultService: String {
        resolvedService(bundleIdentifier: Bundle.main.bundleIdentifier)
    }

    public static func resolvedService(bundleIdentifier: String?) -> String {
        if let id = bundleIdentifier?.trimmingCharacters(in: .whitespacesAndNewlines),
           !id.isEmpty,
           !id.hasPrefix("com.apple.dt.") {
            return "\(id).device-token"
        }
        return legacyService
    }

    private let service: String
    private let account: String

    public init(service: String = KeychainTokenStore.defaultService,
                account: String = KeychainTokenStore.defaultAccount) {
        self.service = service
        self.account = account
    }

    static func identityQuery(service: String, account: String) -> [String: Any] {
        [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: account,
            kSecAttrSynchronizable as String: false,
        ]
    }

    static func addQuery(token: String, service: String, account: String) -> [String: Any] {
        var query = identityQuery(service: service, account: account)
        query[kSecValueData as String] = Data(token.utf8)
        query[kSecAttrAccessible as String] = kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly
        return query
    }

    private func loadFrom(service targetService: String) -> String? {
        var query = Self.identityQuery(service: targetService, account: account)
        query[kSecReturnData as String] = true
        query[kSecMatchLimit as String] = kSecMatchLimitOne
        var item: CFTypeRef?
        let status = SecItemCopyMatching(query as CFDictionary, &item)
        guard status == errSecSuccess, let data = item as? Data else { return nil }
        return String(data: data, encoding: .utf8)
    }

    public func load() -> String? {
        if let token = loadFrom(service: service) {
            return token
        }
        // Seamless one-time migration from the Wave 3a placeholder service name
        // to the bundle-scoped service name.
        if service != Self.legacyService, let migrated = loadFrom(service: Self.legacyService) {
            if save(migrated) {
                let legacyIdentity = Self.identityQuery(service: Self.legacyService, account: account) as CFDictionary
                _ = SecItemDelete(legacyIdentity)
            }
            return migrated
        }
        return nil
    }

    @discardableResult
    public func save(_ token: String) -> Bool {
        // Replace rather than SecItemUpdate so the ThisDeviceOnly accessibility
        // attribute is guaranteed to be applied to the new item. The old value
        // is removed even if the add later fails (the store returns false and
        // the caller stays unpaired instead of using a stale token).
        let identity = Self.identityQuery(service: service, account: account) as CFDictionary
        _ = SecItemDelete(identity)
        let add = Self.addQuery(token: token, service: service, account: account)
        return SecItemAdd(add as CFDictionary, nil) == errSecSuccess
    }

    public func clear() {
        let identity = Self.identityQuery(service: service, account: account) as CFDictionary
        _ = SecItemDelete(identity)
        if service != Self.legacyService {
            let legacyIdentity = Self.identityQuery(service: Self.legacyService, account: account) as CFDictionary
            _ = SecItemDelete(legacyIdentity)
        }
    }
}
