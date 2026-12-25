// swift-tools-version: 5.9
import PackageDescription

// PigeonKit is the shared, zero-third-party-dependency core of the Pigeon
// macOS + iOS clients. Only Apple system frameworks are imported.
let package = Package(
    name: "PigeonKit",
    platforms: [
        .macOS(.v14),
        .iOS(.v17),
    ],
    products: [
        .library(name: "PigeonKit", targets: ["PigeonKit"]),
    ],
    dependencies: [],
    targets: [
        .target(name: "PigeonKit", path: "Sources/PigeonKit"),
        .testTarget(
            name: "PigeonKitTests",
            dependencies: ["PigeonKit"],
            path: "Tests/PigeonKitTests"
        ),
    ]
)
