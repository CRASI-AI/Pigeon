import SwiftUI
import PigeonKit

#if os(iOS)
import UIKit

@MainActor
final class PigeonAppDelegate: NSObject, UIApplicationDelegate {
    func application(
        _ application: UIApplication,
        didFinishLaunchingWithOptions launchOptions: [UIApplication.LaunchOptionsKey: Any]? = nil
    ) -> Bool {
        PigeonAPNsBridge.shared.configure()
        return true
    }

    func application(
        _ application: UIApplication,
        didRegisterForRemoteNotificationsWithDeviceToken deviceToken: Data
    ) {
        PigeonAPNsBridge.shared.didRegisterForRemoteNotifications(deviceToken: deviceToken)
    }

    func application(
        _ application: UIApplication,
        didFailToRegisterForRemoteNotificationsWithError error: Error
    ) {
        PigeonAPNsBridge.shared.didFailToRegisterForRemoteNotifications(error: error)
    }
}
#elseif os(macOS)
import AppKit

@MainActor
final class PigeonAppDelegate: NSObject, NSApplicationDelegate {
    func applicationDidFinishLaunching(_ notification: Notification) {
        PigeonAPNsBridge.shared.configure()
    }

    func application(
        _ application: NSApplication,
        didRegisterForRemoteNotificationsWithDeviceToken deviceToken: Data
    ) {
        PigeonAPNsBridge.shared.didRegisterForRemoteNotifications(deviceToken: deviceToken)
    }

    func application(
        _ application: NSApplication,
        didFailToRegisterForRemoteNotificationsWithError error: Error
    ) {
        PigeonAPNsBridge.shared.didFailToRegisterForRemoteNotifications(error: error)
    }
}
#endif

@main
@MainActor
struct PigeonApp: App {
    @StateObject private var store: PigeonStore
    #if os(iOS)
    @UIApplicationDelegateAdaptor(PigeonAppDelegate.self) private var appDelegate
    #elseif os(macOS)
    @NSApplicationDelegateAdaptor(PigeonAppDelegate.self) private var appDelegate
    #endif

    init() {
        let store = PigeonStore.live()
        _store = StateObject(wrappedValue: store)
        Self.wireAPNsBridge(store: store)
    }

    /// Connect the app-layer APNs bridge to the observable store: token
    /// callbacks, notification taps (mission_id routing) and the permission
    /// request/registration closures used by the "锁屏推送提醒" button.
    private static func wireAPNsBridge(store: PigeonStore) {
        let bridge = PigeonAPNsBridge.shared
        bridge.onDeviceToken = { token in
            Task { @MainActor in
                await store.registerAPNSToken(token)
            }
        }
        bridge.onNotificationTap = { missionID in
            Task { @MainActor in
                store.openMissionFromNotification(missionID: missionID)
            }
        }
        store.notificationPermissionRequester = { await bridge.requestPermission() }
        store.notificationPermissionReader = { await bridge.notificationPermissionState() }
        store.remoteNotificationRegistrar = { bridge.registerForRemoteNotifications() }
        store.notificationSettingsOpener = { bridge.openNotificationSettings() }
    }

    var body: some Scene {
        WindowGroup {
            PigeonRootView(store: store)
                #if os(macOS)
                .frame(minWidth: 920, minHeight: 600)
                #endif
        }
        #if os(macOS)
        .defaultSize(width: 1120, height: 760)
        #endif
    }
}
