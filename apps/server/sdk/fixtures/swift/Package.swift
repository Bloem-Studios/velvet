// swift-tools-version:6.0

import PackageDescription

let package = Package(
    name: "VelvetServerSDK",
    platforms: [.iOS(.v13), .macOS(.v10_15), .tvOS(.v13), .watchOS(.v6)],
    products: [.library(name: "VelvetServerSDK", targets: ["VelvetServerSDK"])],
    targets: [
        .target(name: "VelvetServerSDK", path: "Sources/VelvetServerSDK"),
        .testTarget(
            name: "VelvetServerSDKFixtureTests",
            dependencies: ["VelvetServerSDK"],
            path: "Tests/VelvetServerSDKFixtureTests",
            resources: [.copy("offline-download.json"), .copy("offline-cache-policy.json"), .copy("offline-authorization.json"), .copy("canonical-scene.json"), .copy("metadata-comparison.json"), .copy("dedupe-candidate.json"), .copy("operational-job.json"), .copy("assisted-preview.json"), .copy("presentation-policy-cases.json"), .copy("home-feed-cases.json"), .copy("account-pin-cases.json"), .copy("clear-generation-cases.json")]
        ),
    ],
    swiftLanguageModes: [.v6]
)
