// swift-tools-version: 5.10
import PackageDescription

// Nota: este entorno tiene solo Command Line Tools (sin Xcode completo).
// Por eso los checks de AIMeterCore son un ejecutable propio
// (AIMeterCoreSelfCheck) y no un testTarget con XCTest/Swift Testing: CLT no
// trae los plugins de macros SwiftUIMacros/TestingMacros ni XCTest.
let package = Package(
    name: "AIMeter",
    platforms: [
        .macOS(.v14)
    ],
    products: [
        .executable(name: "AIMeter", targets: ["AIMeter"]),
        .library(name: "AIMeterCore", targets: ["AIMeterCore"])
    ],
    targets: [
        .target(
            name: "AIMeterCore",
            path: "Sources/AIMeterCore"
        ),
        .target(
            name: "AIMeterUI",
            dependencies: ["AIMeterCore"],
            path: "Sources/AIMeterUI"
        ),
        .executableTarget(
            name: "AIMeter",
            dependencies: ["AIMeterUI", "AIMeterCore"],
            path: "Sources/AIMeter"
        ),
        // Herramienta de desarrollo: renderiza el popover a PNG con datos de
        // ejemplo para revisar el layout sin abrir la app.
        .executableTarget(
            name: "AIMeterSnapshot",
            dependencies: ["AIMeterUI", "AIMeterCore"],
            path: "Tools/AIMeterSnapshot"
        ),
        .executableTarget(
            name: "AIMeterCoreSelfCheck",
            dependencies: ["AIMeterCore"],
            path: "Tests/AIMeterCoreSelfCheck"
        )
    ]
)
