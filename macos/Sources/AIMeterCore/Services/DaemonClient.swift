import Foundation

package struct HealthResponse: Decodable, Equatable, Sendable {
    package let ok: Bool
    package let version: String
    package let pid: Int?

    package init(ok: Bool, version: String, pid: Int? = nil) {
        self.ok = ok
        self.version = version
        self.pid = pid
    }
}

package struct PairCodeResponse: Decodable, Equatable, Sendable {
    package let code: String
    package let expiresAt: Date
    package let pairUrl: String

    package init(code: String, expiresAt: Date, pairUrl: String) {
        self.code = code
        self.expiresAt = expiresAt
        self.pairUrl = pairUrl
    }
}

package protocol DaemonClientProtocol {
    func health() async throws -> HealthResponse
    func usage(token: String) async throws -> UsageResponse
    func refresh(token: String) async throws -> UsageResponse
    func pairCode(token: String) async throws -> PairCodeResponse
    /// Stream SSE de GET /api/v1/events: emite un UsageResponse por cada cambio.
    func events(token: String) -> AsyncThrowingStream<UsageResponse, Error>
}

package enum DaemonClientError: Error, LocalizedError, Equatable {
    case invalidResponse
    case transport(String)
    case http(status: Int, code: String, message: String)
    case decoding(String)

    package var errorDescription: String? {
        switch self {
        case .invalidResponse:
            return "Respuesta inválida del daemon local"
        case .transport(let detail):
            return "No se pudo conectar al daemon local: \(detail)"
        case .http(_, let code, let message):
            return "\(message) (\(code))"
        case .decoding(let detail):
            return "No se pudo interpretar la respuesta del daemon: \(detail)"
        }
    }
}

private struct APIErrorEnvelope: Decodable {
    let error: APIErrorBody
}

private struct APIErrorBody: Decodable {
    let code: String
    let message: String
}

/// Cliente HTTP del daemon local. Sin cookies, sin caché, timeouts cortos.
package struct DaemonClient: DaemonClientProtocol {
    package let baseURL: URL
    private let session: URLSession
    private let eventSession: URLSession

    package init(baseURL: URL = URL(string: "http://127.0.0.1:48123")!) {
        self.baseURL = baseURL
        let configuration = URLSessionConfiguration.ephemeral
        configuration.requestCachePolicy = .reloadIgnoringLocalAndRemoteCacheData
        configuration.urlCache = nil
        configuration.httpCookieStorage = nil
        configuration.httpShouldSetCookies = false
        configuration.waitsForConnectivity = false
        configuration.timeoutIntervalForRequest = 12
        configuration.timeoutIntervalForResource = 20
        self.session = URLSession(configuration: configuration)

        // El stream SSE recibe ": ping" cada 15 s; el timeout de request debe
        // ser mayor y el de recurso no debe cortar la conexión de larga duración.
        let eventConfiguration = URLSessionConfiguration.ephemeral
        eventConfiguration.requestCachePolicy = .reloadIgnoringLocalAndRemoteCacheData
        eventConfiguration.urlCache = nil
        eventConfiguration.httpCookieStorage = nil
        eventConfiguration.httpShouldSetCookies = false
        eventConfiguration.waitsForConnectivity = false
        eventConfiguration.timeoutIntervalForRequest = 60
        eventConfiguration.timeoutIntervalForResource = 7 * 24 * 60 * 60
        self.eventSession = URLSession(configuration: eventConfiguration)
    }

    package func health() async throws -> HealthResponse {
        try await send("GET", "api/v1/health", token: nil, timeout: 1.5)
    }

    package func usage(token: String) async throws -> UsageResponse {
        try await send("GET", "api/v1/usage", token: token, timeout: 4)
    }

    package func refresh(token: String) async throws -> UsageResponse {
        // El daemon puede tardar hasta 5 s esperando el scan.
        try await send("POST", "api/v1/refresh", token: token, timeout: 12)
    }

    package func pairCode(token: String) async throws -> PairCodeResponse {
        try await send("POST", "api/v1/pair/code", token: token, timeout: 6)
    }

    /// SSE de tiempo real: GET /api/v1/events. Parsea `data:` por evento y lo
    /// emite como UsageResponse; ignora comentarios (`: ping`) y `event:`.
    package func events(token: String) -> AsyncThrowingStream<UsageResponse, Error> {
        let baseURL = self.baseURL
        let eventSession = self.eventSession
        return AsyncThrowingStream { continuation in
            let task = Task {
                do {
                    var request = URLRequest(url: baseURL.appending(path: "api/v1/events"))
                    request.httpMethod = "GET"
                    request.timeoutInterval = 60
                    request.setValue("text/event-stream", forHTTPHeaderField: "Accept")
                    request.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization")

                    let (bytes, response) = try await eventSession.bytes(for: request)
                    guard let http = response as? HTTPURLResponse else {
                        throw DaemonClientError.invalidResponse
                    }
                    guard (200..<300).contains(http.statusCode) else {
                        throw DaemonClientError.http(
                            status: http.statusCode,
                            code: "http_\(http.statusCode)",
                            message: "Error HTTP \(http.statusCode) en /events"
                        )
                    }

                    // OJO: AsyncLineSequence omite las líneas vacías, así que no
                    // sirve para delimitar eventos SSE ("\n\n"). Leemos bytes y
                    // cortamos frames por doble salto de línea.
                    var buffer = Data()
                    let lf: UInt8 = 0x0A
                    let cr: UInt8 = 0x0D
                    for try await byte in bytes {
                        if Task.isCancelled { break }
                        buffer.append(byte)
                        guard byte == lf else { continue }
                        let count = buffer.count
                        let endsLF = count >= 2 && buffer[count - 2] == lf
                        let endsCRLF = count >= 4
                            && buffer[count - 2] == cr
                            && buffer[count - 3] == lf
                            && buffer[count - 4] == cr
                        if endsLF || endsCRLF {
                            if let frame = String(data: buffer, encoding: .utf8),
                               let usage = parseSSEFrame(frame) {
                                continuation.yield(usage)
                            }
                            buffer.removeAll(keepingCapacity: true)
                        }
                    }
                    continuation.finish()
                } catch is CancellationError {
                    continuation.finish()
                } catch {
                    continuation.finish(throwing: error)
                }
            }
            continuation.onTermination = { _ in
                task.cancel()
            }
        }
    }

    /// Parsea un frame SSE completo (terminado en línea vacía): junta las
    /// líneas `data:` (ignora `event:`, `id:`, `retry:` y comentarios `:`).
    private func parseSSEFrame(_ frame: String) -> UsageResponse? {
        var dataLines: [String] = []
        for rawLine in frame.split(separator: "\n", omittingEmptySubsequences: false) {
            let line = rawLine.hasSuffix("\r") ? String(rawLine.dropLast()) : String(rawLine)
            if line.isEmpty || line.hasPrefix(":") { continue }
            guard line.hasPrefix("data:") else { continue }
            var value = String(line.dropFirst(5))
            if value.hasPrefix(" ") { value.removeFirst() }
            dataLines.append(value)
        }
        guard !dataLines.isEmpty else { return nil }
        let payload = dataLines.joined(separator: "\n")
        return try? AIMeterJSON.decoder.decode(UsageResponse.self, from: Data(payload.utf8))
    }

    private func send<T: Decodable>(
        _ method: String,
        _ path: String,
        token: String?,
        timeout: TimeInterval
    ) async throws -> T {
        var request = URLRequest(url: baseURL.appending(path: path))
        request.httpMethod = method
        request.timeoutInterval = timeout
        request.cachePolicy = .reloadIgnoringLocalAndRemoteCacheData
        request.setValue("application/json", forHTTPHeaderField: "Accept")
        if let token {
            request.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization")
        }

        let data: Data
        let response: URLResponse
        do {
            (data, response) = try await session.data(for: request)
        } catch is CancellationError {
            throw CancellationError()
        } catch {
            throw DaemonClientError.transport((error as NSError).localizedDescription)
        }

        guard let http = response as? HTTPURLResponse else {
            throw DaemonClientError.invalidResponse
        }
        guard (200..<300).contains(http.statusCode) else {
            if let envelope = try? AIMeterJSON.decoder.decode(APIErrorEnvelope.self, from: data) {
                throw DaemonClientError.http(
                    status: http.statusCode,
                    code: envelope.error.code,
                    message: envelope.error.message
                )
            }
            throw DaemonClientError.http(
                status: http.statusCode,
                code: "http_\(http.statusCode)",
                message: "Error HTTP \(http.statusCode)"
            )
        }
        do {
            return try AIMeterJSON.decoder.decode(T.self, from: data)
        } catch {
            throw DaemonClientError.decoding(error.localizedDescription)
        }
    }
}
