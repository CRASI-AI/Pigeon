import Foundation
import SwiftUI

/// User-selectable appearance preference shared by macOS, iOS and iPadOS.
/// Raw values are persisted in UserDefaults; anything unknown falls back to
/// following the system appearance.
public enum PigeonAppearancePreference: String, CaseIterable, Identifiable, Sendable {
    case system
    case light
    case dark

    public var id: String { rawValue }

    public var displayName: String {
        switch self {
        case .system: return "跟随系统"
        case .light: return "浅色"
        case .dark: return "暗黑"
        }
    }

    public var label: String { displayName }

    public var colorScheme: ColorScheme? {
        switch self {
        case .system: return nil
        case .light: return .light
        case .dark: return .dark
        }
    }
}

/// Non-secret local metadata only (server base URL, paired device view,
/// appearance preference and per-mission role execution choices). Device
/// bearer tokens are never accepted by this interface; they live exclusively
/// in TokenStore / Keychain.
public protocol ConnectionProfileStore: AnyObject {
    func loadBaseURL() -> URL?
    func saveBaseURL(_ url: URL?)
    func loadDevice() -> DeviceView?
    func saveDevice(_ device: DeviceView?)
    func loadAppearance() -> PigeonAppearancePreference
    func saveAppearance(_ appearance: PigeonAppearancePreference)
    func loadMissionRolePreferences() -> [String: MissionRoleExecutionPreference]
    func saveMissionRolePreferences(_ preferences: [String: MissionRoleExecutionPreference])
}

public extension ConnectionProfileStore {
    func loadAppearance() -> PigeonAppearancePreference { .system }
    func saveAppearance(_ appearance: PigeonAppearancePreference) {}
    func loadAppearancePreference() -> PigeonAppearancePreference { loadAppearance() }
    func saveAppearancePreference(_ preference: PigeonAppearancePreference) {
        saveAppearance(preference)
    }
    func loadMissionRolePreferences() -> [String: MissionRoleExecutionPreference] { [:] }
    func saveMissionRolePreferences(_ preferences: [String: MissionRoleExecutionPreference]) {}
}

public final class InMemoryProfileStore: ConnectionProfileStore {
    private var baseURL: URL?
    private var device: DeviceView?
    private var appearance: PigeonAppearancePreference
    private var missionRolePreferences: [String: MissionRoleExecutionPreference]

    public init(
        baseURL: URL? = nil,
        device: DeviceView? = nil,
        appearance: PigeonAppearancePreference = .system,
        missionRolePreferences: [String: MissionRoleExecutionPreference] = [:]
    ) {
        self.baseURL = baseURL
        self.device = device
        self.appearance = appearance
        self.missionRolePreferences = missionRolePreferences
    }

    public func loadBaseURL() -> URL? { baseURL }
    public func saveBaseURL(_ url: URL?) { baseURL = url }
    public func loadDevice() -> DeviceView? { device }
    public func saveDevice(_ device: DeviceView?) { self.device = device }
    public func loadAppearance() -> PigeonAppearancePreference { appearance }
    public func saveAppearance(_ appearance: PigeonAppearancePreference) {
        self.appearance = appearance
    }
    public func loadMissionRolePreferences() -> [String: MissionRoleExecutionPreference] {
        missionRolePreferences
    }
    public func saveMissionRolePreferences(_ preferences: [String: MissionRoleExecutionPreference]) {
        missionRolePreferences = preferences
    }
}

/// UserDefaults persistence for the server URL, device display metadata,
/// appearance preference and non-secret per-mission role choices only.
public final class UserDefaultsProfileStore: ConnectionProfileStore {
    private let defaults: UserDefaults
    private let baseURLKey = "pigeon.connection.base_url"
    private let deviceKey = "pigeon.connection.device"
    private let appearanceKey = "pigeon.appearance.preference"
    private let missionRolePreferencesKey = "pigeon.mission.role_preferences"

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

    public func loadAppearance() -> PigeonAppearancePreference {
        guard let raw = defaults.string(forKey: appearanceKey),
              let preference = PigeonAppearancePreference(rawValue: raw)
        else {
            return .system
        }
        return preference
    }

    public func saveAppearance(_ appearance: PigeonAppearancePreference) {
        defaults.set(appearance.rawValue, forKey: appearanceKey)
    }

    public func loadMissionRolePreferences() -> [String: MissionRoleExecutionPreference] {
        guard let data = defaults.data(forKey: missionRolePreferencesKey),
              let preferences = try? JSONDecoder().decode(
                  [String: MissionRoleExecutionPreference].self, from: data
              ) else { return [:] }
        return preferences
    }

    public func saveMissionRolePreferences(_ preferences: [String: MissionRoleExecutionPreference]) {
        if preferences.isEmpty {
            defaults.removeObject(forKey: missionRolePreferencesKey)
            return
        }
        guard let data = try? JSONEncoder().encode(preferences) else { return }
        defaults.set(data, forKey: missionRolePreferencesKey)
    }
}
