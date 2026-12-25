import Foundation

/// Wave 3b seam only. This wave defines the callback shape and keeps the last
/// token in memory; it does not register for remote notifications, does not
/// declare a push entitlement, does not send any APNs request and never mixes
/// an APNs device token with the device Bearer Token.
public final class PigeonAPNsBridge {
    public static let shared = PigeonAPNsBridge()

    /// Closed until Wave 3b wires an authenticated server-granted upload.
    public private(set) var lastDeviceTokenHex: String?
    public var onDeviceToken: ((String) -> Void)?

    private init() {}

    public func didRegisterForRemoteNotifications(deviceToken: Data) {
        let hex = deviceToken.map { byte in String(format: "%02x", byte) }.joined()
        lastDeviceTokenHex = hex
        onDeviceToken?(hex)
    }

    public func didFailToRegisterForRemoteNotifications(error: Error) {
        // Deliberately does not log the error/token material.
        _ = error
    }
}
