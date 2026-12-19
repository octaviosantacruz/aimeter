import Foundation

package enum DaemonControllerError: Error, LocalizedError {
    case binaryNotFound
    case launchFailed(String)
    case startTimeout(String)
    case tokenUnreadable(String)

    package var errorDescription: String? {
        switch self {
        case .binaryNotFound:
            return "No se encontró el binario aimeterd junto a la app. Recompilá con `make app`."
        case .launchFailed(let detail):
            if detail.isEmpty {
                return "No se pudo iniciar el daemon local."
            }
            return "No se pudo iniciar el daemon local: \(detail)"
        case .startTimeout(let detail):
            var message = "El daemon local no respondió en /api/v1/health a tiempo."
            if !detail.isEmpty { message += " Último log: \(detail)" }
            return message
        case .tokenUnreadable(let path):
            return "No se pudo leer el token local en \(path)."
        }
    }
}

@MainActor
package protocol DaemonControlling: AnyObject {
    /// Garantiza que el daemon esté escuchando en 127.0.0.1 y devuelve el token Bearer.
    func ensureRunning() async throws -> String
    /// Termina el daemon solo si esta instancia lo lanzó.
    func stop()
}

/// Lanza `aimeterd` (embebido en Contents/MacOS) si no hay un daemon sano
/// escuchando, espera a que /api/v1/health responda y lee el token persistente.
@MainActor
package final class DaemonController: DaemonControlling {
    package static let defaultBaseURL = URL(string: "http://127.0.0.1:48123")!
    package static let healthTimeout: Duration = .seconds(8)

    package let baseURL: URL
    package let dataDir: URL
    private let client: DaemonClientProtocol
    private let fileManager = FileManager.default

    private var process: Process?
    private var logHandle: FileHandle?
    private var ownsProcess = false

    package init(
        baseURL: URL? = nil,
        dataDir: URL? = nil,
        client: DaemonClientProtocol? = nil
    ) {
        let resolvedBaseURL = baseURL ?? Self.defaultBaseURL
        self.baseURL = resolvedBaseURL
        self.dataDir = dataDir ?? Self.resolveDataDir()
        self.client = client ?? DaemonClient(baseURL: resolvedBaseURL)
    }

    /// ~/Library/Application Support/AIMeter (o AIMETER_DATA_DIR si está definido).
    package static func resolveDataDir() -> URL {
        if let override = ProcessInfo.processInfo.environment["AIMETER_DATA_DIR"], !override.isEmpty {
            return URL(fileURLWithPath: override, isDirectory: true)
        }
        let home = FileManager.default.homeDirectoryForCurrentUser
        return home.appendingPathComponent("Library/Application Support/AIMeter", isDirectory: true)
    }

    /// Busca aimeterd: AIMETER_DAEMON_BIN, luego hermano del ejecutable de la app.
    package static func resolveDaemonBinary() -> URL? {
        let fm = FileManager.default
        if let override = ProcessInfo.processInfo.environment["AIMETER_DAEMON_BIN"],
           fm.isExecutableFile(atPath: override) {
            return URL(fileURLWithPath: override)
        }
        if let executable = Bundle.main.executableURL {
            let sibling = executable.deletingLastPathComponent().appendingPathComponent("aimeterd")
            if fm.isExecutableFile(atPath: sibling.path) {
                return sibling
            }
        }
        return nil
    }

    package func ensureRunning() async throws -> String {
        if await isHealthy() {
            return try readToken()
        }

        if process == nil || process?.isRunning == false {
            resetProcessState()
            try launchDaemon()
        }

        let deadline = ContinuousClock.now + Self.healthTimeout
        while ContinuousClock.now < deadline {
            if Task.isCancelled { throw CancellationError() }

            if let running = process, !running.isRunning {
                let status = running.terminationStatus
                let log = tailLog()
                stop()
                let detail = log.isEmpty ? "aimeterd terminó con código \(status)" : log
                throw DaemonControllerError.launchFailed(detail)
            }

            if await isHealthy() {
                return try readToken()
            }
            try? await Task.sleep(for: .milliseconds(120))
        }

        let log = tailLog()
        stop()
        throw DaemonControllerError.startTimeout(log)
    }

    package func stop() {
        if ownsProcess, let running = process, running.isRunning {
            running.terminate()
        }
        resetProcessState()
    }

    // MARK: - Privados

    private func isHealthy() async -> Bool {
        guard let health = try? await client.health() else { return false }
        return health.ok
    }

    private func readToken() throws -> String {
        let path = dataDir.appendingPathComponent("token")
        guard
            let data = try? Data(contentsOf: path),
            let raw = String(data: data, encoding: .utf8),
            case let token = raw.trimmingCharacters(in: .whitespacesAndNewlines),
            !token.isEmpty
        else {
            throw DaemonControllerError.tokenUnreadable(path.path)
        }
        return token
    }

    private func resetProcessState() {
        try? logHandle?.close()
        logHandle = nil
        process = nil
        ownsProcess = false
    }

    private func launchDaemon() throws {
        guard let binary = Self.resolveDaemonBinary() else {
            throw DaemonControllerError.binaryNotFound
        }
        do {
            try fileManager.createDirectory(
                at: dataDir,
                withIntermediateDirectories: true,
                attributes: [.posixPermissions: 0o700]
            )
        } catch {
            throw DaemonControllerError.launchFailed(
                "no se pudo crear \(dataDir.path): \(error.localizedDescription)"
            )
        }

        let logURL = dataDir.appendingPathComponent("daemon.log")
        if !fileManager.fileExists(atPath: logURL.path) {
            fileManager.createFile(
                atPath: logURL.path,
                contents: nil,
                attributes: [.posixPermissions: 0o600]
            )
        }

        let handle: FileHandle
        do {
            handle = try FileHandle(forWritingTo: logURL)
            try handle.seekToEnd()
        } catch {
            throw DaemonControllerError.launchFailed(
                "no se pudo abrir daemon.log: \(error.localizedDescription)"
            )
        }

        let child = Process()
        child.executableURL = binary
        child.arguments = ["--parent-pid", String(ProcessInfo.processInfo.processIdentifier)]
        child.currentDirectoryURL = fileManager.homeDirectoryForCurrentUser
        child.standardInput = FileHandle.nullDevice
        child.standardOutput = handle
        child.standardError = handle

        do {
            try child.run()
        } catch {
            try? handle.close()
            throw DaemonControllerError.launchFailed(
                "no se pudo ejecutar aimeterd: \(error.localizedDescription)"
            )
        }

        process = child
        logHandle = handle
        ownsProcess = true
    }

    /// Última línea no vacía de daemon.log, recortada para mostrar en errores.
    private func tailLog() -> String {
        let logURL = dataDir.appendingPathComponent("daemon.log")
        guard let data = try? Data(contentsOf: logURL) else { return "" }
        let tail = data.suffix(600)
        let text = String(decoding: tail, as: UTF8.self)
        let lastLine = text
            .split(whereSeparator: { $0 == "\n" || $0 == "\r" })
            .map { $0.trimmingCharacters(in: .whitespaces) }
            .last(where: { !$0.isEmpty }) ?? ""
        if lastLine.count > 260 {
            return String(lastLine.suffix(260))
        }
        return lastLine
    }
}
