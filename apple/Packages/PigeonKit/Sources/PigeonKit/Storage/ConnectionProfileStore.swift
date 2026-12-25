import Foundation

/// Non-secret connection metadata only (server base URL and the paired device
/// view). Device bearer tokens are never accepted by this interface; they live
/// exclusively in TokenStore / Keychain.
public protocol ConnectionProfileStore: AnyObject {
    func loadBaseURL() -> URL?
    func saveBaseURL(_ url: URL?)
    func loadDevice() -> DeviceView?
    func saveDevice(_ device: DeviceView?)
}

public final class InMemoryProfileStore: ConnectionProfileStore {
    private var baseURL: URL?
    private var device: DeviceView?

    public init(baseURL: URL? = nil, device: DeviceView? = nil) {
        self.baseURL = baseURL
        self.device = device
    }

    public func loadBaseURL() -> URL? { baseURL }
    public func saveBaseURL(_ url: URL?) { baseURL = url }
    public func loadDevice() -> DeviceView? { device }
    public func saveDevice(_ device: DeviceView?) { self.device = device }
}

/// UserDefaults persistence for the server URL + device display metadata only.
public final class UserDefaultsProfileStore: ConnectionProfileStore {
    private let defaults: UserDefaults
    private let baseURLKey = "pigeon.connection.base_url"
    private let deviceKey = "pigeon.connection.device"

    public init(defaults: UserDefaults = .standard) {
        self.defaults = defaults
    }

    public func loadBaseURL() -> URL? {
        guard let raw = defaults.string(forKey: baseURLKey) else { return nil }
        return URL(string: raw)
    }

    public func saveBaseURL(_ url: URL?) {
        if let url {
            defaults.set(url.absoluteString, forKey: baseURLKey)
        } else {
            defaults.removeObject(forKey: baseURLKey)
        }
    }

    public func loadDevice() -> DeviceView? {
        guard let data = defaults.data(forKey: deviceKey) else { return nil }
        return try? JSONDecoder().decode(DeviceView.self, from: data)
    }

    public func saveDevice(_ device: DeviceView?) {
        if let device, let data = try? JSONEncoder().encode(device) {
            defaults.set(data, forKey: deviceKey)
        } else {
            defaults.removeObject(forKey: deviceKey)
        }
    }
}
