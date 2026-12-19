import Foundation

/// Runner mínimo de checks (sin XCTest ni Swift Testing: CLT no trae sus
/// plugins de macros). Acumula fallos por check y devuelve exit code != 0.
@MainActor
final class CheckRunner {
    private var passedTests = 0
    private var failedTests = 0
    private var assertions = 0
    private var failures: [String] = []
    private var currentTest = ""

    func test(_ name: String, _ body: () async throws -> Void) async {
        currentTest = name
        let before = failures.count
        do {
            try await body()
        } catch {
            failures.append("\(name): excepción no capturada: \(error)")
        }
        if failures.count == before {
            passedTests += 1
            print("  ✓ \(name)")
        } else {
            failedTests += 1
            print("  ✗ \(name)")
            for failure in failures[before...] {
                print("      - \(failure)")
            }
        }
    }

    func expect(_ condition: Bool, _ message: @autoclosure () -> String = "", line: UInt = #line) {
        assertions += 1
        if !condition {
            let detail = message()
            failures.append("\(currentTest) [línea \(line)]: \(detail.isEmpty ? "expectativa falló" : detail)")
        }
    }

    func expectEqual<T: Equatable>(_ actual: T, _ expected: T, _ message: String = "", line: UInt = #line) {
        assertions += 1
        if actual != expected {
            let prefix = message.isEmpty ? "" : "\(message): "
            failures.append("\(currentTest) [línea \(line)]: \(prefix)\(actual) != \(expected)")
        }
    }

    func expectNil<T>(_ value: T?, _ message: String = "", line: UInt = #line) {
        assertions += 1
        if let value {
            let prefix = message.isEmpty ? "se esperaba nil" : message
            failures.append("\(currentTest) [línea \(line)]: \(prefix) (tuve \(value))")
        }
    }

    func expectNotNil<T>(_ value: T?, _ message: String = "", line: UInt = #line) {
        assertions += 1
        if value == nil {
            failures.append("\(currentTest) [línea \(line)]: \(message.isEmpty ? "se esperaba un valor no nil" : message)")
        }
    }

    func finish() -> Int32 {
        print("")
        print("\(passedTests) checks OK, \(failedTests) fallidos, \(assertions) expectativas")
        if failures.isEmpty {
            print("Todo OK ✓")
            return 0
        }
        print("Fallaron \(failures.count) expectativas ✗")
        return 1
    }
}
