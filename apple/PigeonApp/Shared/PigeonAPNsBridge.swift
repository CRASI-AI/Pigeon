import Foundation
import UserNotifications
import PigeonKit
#if os(iOS)
import UIKit
#elseif os(macOS)
import AppKit
#endif

/// App-layer APNs seam. It asks for notification permission, registers for
/// remote notifications, applies the foreground presentation policy and
/// extracts `mission_id` from a tapped notification. The raw APNs device token
/// is passed only in memory to `PigeonStore.registerAPNSToken`; it is never
/// printed, logged, persisted or mixed with the device Bearer Token.
@MainActor
public final class PigeonAPNsBridge: NSObject, UNUserNotificationCenterDelegate {
    public static let shared = PigeonAPNsBridge()

    public var onDeviceToken: ((String) -> Void)?
    /// A cold-start notification tap can arrive before SwiftUI has installed
    /// the store callback. Keep the opaque mission id in memory and replay it
    /// as soon as the callback is bound.
    public var onNotificationTap: ((String) -> Void)? {
        didSet {
            guard let onNotificationTap, let pendingTapMissionID else { return }
            self.pendingTapMissionID = nil
            onNotificationTap(pendingTapMissionID)
        }
    }

    private var pendingTapMissionID: String?

    private override init() { super.init() }

    /// Install the notification-center delegate. The app delegates call this
    /// at launch so taps that cold-start the app are still delivered.
    public func configure() {
        UNUserNotificationCenter.current().delegate = self
    }

    // MARK: Permission and registration

    public func notificationPermissionState() async -> NotificationPermissionState {
        let settings = await UNUserNotificationCenter.current().notificationSettings()
        switch settings.authorizationStatus {
        case .authorized, .provisional, .ephemeral:
            return .authorized
        case .denied:
            return .denied
        case .notDetermined:
            return .notDetermined
        @unknown default:
            return .notDetermined
        }
    }

    public func requestPermission() async -> NotificationPermissionState {
        do {
            _ = try await UNUserNotificationCenter.current().requestAuthorization(
                options: [.alert, .sound, .badge]
            )
        } catch {
            // Deliberately not logged: system errors can carry installation data.
        }
        return await notificationPermissionState()
    }

    public func registerForRemoteNotifications() {
        #if os(iOS)
        UIApplication.shared.registerForRemoteNotifications()
        #elseif os(macOS)
        NSApplication.shared.registerForRemoteNotifications()
        #endif
    }

    /// Called by the platform app delegate after the OS hands back a device
    /// token. Hex encoding stays in memory in `PigeonStore`.
    public func didRegisterForRemoteNotifications(deviceToken: Data) {
        let hex = deviceToken.map { byte in String(format: "%02x", byte) }.joined()
        guard !hex.isEmpty else { return }
        onDeviceToken?(hex)
    }

    public func didFailToRegisterForRemoteNotifications(error: Error) {
        // Never log the error: it can include account/device identifiers.
        _ = error
    }

    public func openNotificationSettings() {
        #if os(iOS)
        if let url = URL(string: UIApplication.openSettingsURLString) {
            UIApplication.shared.open(url)
        }
        #elseif os(macOS)
        if let url = URL(string: "x-apple.systempreferences:com.apple.Notifications-Settings.extension") {
            NSWorkspace.shared.open(url)
        }
        #endif
    }

    // MARK: UNUserNotificationCenterDelegate

    /// Foreground policy: always show the redacted banner, list entry and
    /// sound even while the app is active.
    public func userNotificationCenter(
        _ center: UNUserNotificationCenter,
        willPresent notification: UNNotification
    ) async -> UNNotificationPresentationOptions {
        [.banner, .list, .sound]
    }

    /// Notification tap: extract the opaque `mission_id` routing key and hand
    /// it to the store. Never reads or forwards notification content bodies.
    public func userNotificationCenter(
        _ center: UNUserNotificationCenter,
        didReceive response: UNNotificationResponse
    ) async {
        let userInfo = response.notification.request.content.userInfo
        guard let raw = userInfo["mission_id"] as? String else { return }
        let missionID = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !missionID.isEmpty else { return }
        if let onNotificationTap {
            onNotificationTap(missionID)
        } else {
            pendingTapMissionID = missionID
        }
    }
}
