// swift-tools-version:6.0
// Verify the gateway's signed calls. Copy Sources/SigVerify/SigVerify.swift into your backend.
import PackageDescription

let package = Package(
    name: "SigVerify",
    platforms: [.macOS(.v13)],
    products: [.library(name: "SigVerify", targets: ["SigVerify"])],
    // CryptoKit is Apple-only, so this example uses swift-crypto, its open source twin, and
    // nothing else. Package.resolved pins the exact revisions.
    dependencies: [
        .package(url: "https://github.com/apple/swift-crypto.git", exact: "5.2.0"),
    ],
    targets: [
        .target(name: "SigVerify", dependencies: [.product(name: "Crypto", package: "swift-crypto")]),
        .testTarget(name: "SigVerifyTests", dependencies: ["SigVerify"]),
    ]
)
