import SwiftUI
import PigeonKit

@main
@MainActor
struct PigeonApp: App {
    @StateObject private var store: PigeonStore

    init() {
        _store = StateObject(wrappedValue: PigeonStore.live())
        // Wave 3b will attach the APNs delegate/token callback to this stub.
        // Wave 3a declares no push entitlement and never registers remotely.
        _ = PigeonAPNsBridge.shared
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
