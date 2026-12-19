import Foundation

// Espejo Swift del contrato JSON v1 del daemon (daemon/internal/contract/types.go).
// Los nombres camelCase coinciden con lo que produce JSONDecoder.keyDecodingStrategy
// = .convertFromSnakeCase (p. ej. short_window_pct → shortWindowPct, pair_url → pairUrl).

package struct UsageResponse: Decodable, Equatable, Sendable {
    package let schemaVersion: Int
    package let generatedAt: Date
    package let daemon: DaemonInfo
    package let extensionInfo: ExtensionInfo
    package let providers: [ProviderUsage]

    enum CodingKeys: String, CodingKey {
        case schemaVersion
        case generatedAt
        case daemon
        case extensionInfo = "extension"
        case providers
    }
}

package struct DaemonInfo: Decodable, Equatable, Sendable {
    package let version: String
    package let pid: Int
    package let startedAt: Date
    package let scanIntervalSeconds: Int
    package let lastScanAt: Date?
    package let lastScanMs: Int64
    package let scanInProgress: Bool
}

package struct ExtensionInfo: Decodable, Equatable, Sendable {
    package let connected: Bool
    package let version: String
    package let lastSeenAt: Date?
}

package struct WindowUsage: Decodable, Equatable, Sendable {
    package let pct: Double?
    package let windowSeconds: Int
    package let resetsAt: Date?
    package let resetInSeconds: Int?
}

package struct TokenBreakdown: Decodable, Equatable, Sendable {
    package let input: Int64
    package let output: Int64
    package let reasoning: Int64
    package let cacheRead: Int64
    package let cacheWrite: Int64
}

package struct TokenTotals: Decodable, Equatable, Sendable {
    package let shortWindow: Int64
    package let longWindow: Int64
    package let longBreakdown: TokenBreakdown?
}

package struct ErrorInfo: Decodable, Equatable, Sendable {
    package let code: String
    package let message: String
}

package struct UsageSnapshot: Decodable, Equatable, Sendable {
    package let providerId: String
    package let name: String
    package let source: String
    package let confidence: String
    package let status: String
    package let plan: String
    package let shortWindowPct: Double?
    package let longWindowPct: Double?
    package let resetInSeconds: Int?
    package let tokensUsed: Int64?
    package let shortWindow: WindowUsage?
    package let longWindow: WindowUsage?
    package let monthlyWindow: WindowUsage?
    package let tokens: TokenTotals?
    package let updatedAt: Date
    package let detail: String?
    package let error: ErrorInfo?
}

package struct ProviderUsage: Decodable, Equatable, Sendable {
    package let providerId: String
    package let name: String
    package let status: String
    package let source: String
    package let sources: [String]
    package let confidence: String
    package let plan: String
    package let shortWindowPct: Double?
    package let longWindowPct: Double?
    package let resetInSeconds: Int?
    package let tokensUsed: Int64?
    package let shortWindow: WindowUsage?
    package let longWindow: WindowUsage?
    /// Tercera ventana opcional (30d) usada por OpenCode Go.
    package let monthlyWindow: WindowUsage?
    package let tokens: TokenTotals?
    package let updatedAt: Date
    package let error: ErrorInfo?
    package let snapshots: [UsageSnapshot]
}

// MARK: - Helpers de presentación (sin SwiftUI)

extension ProviderUsage {
    /// Porcentaje de la ventana corta (5h), venga de la ventana o del espejo superior.
    package var shortPct: Double? { shortWindow?.pct ?? shortWindowPct }
    package var longPct: Double? { longWindow?.pct ?? longWindowPct }
    package var monthlyPct: Double? { monthlyWindow?.pct }
    package var shortResetAt: Date? { shortWindow?.resetsAt }

    /// Un proveedor tiene porcentajes válidos si está ok/stale y trae al menos un pct
    /// (5h, 7d o 30d).
    package var hasValidPercentages: Bool {
        (status == "ok" || status == "stale") &&
            (shortPct != nil || longPct != nil || monthlyPct != nil)
    }

    package var shortTokens: Int64? {
        if let tokensUsed { return tokensUsed }
        if let tokens { return tokens.shortWindow }
        return nil
    }

    package var longTokens: Int64? { tokens?.longWindow }

    package var hasAnyData: Bool { hasValidPercentages || shortTokens != nil }

    /// "CLI", "Web" o "CLI + Web" según las fuentes que aportaron al agregado.
    package var sourceBadge: String? {
        let hasLocal = sources.contains("local")
        let hasWeb = sources.contains("web")
        switch (hasLocal, hasWeb) {
        case (true, true): return "CLI + Web"
        case (true, false): return "CLI"
        case (false, true): return "Web"
        default: return nil
        }
    }

    package var isStale: Bool { status == "stale" }
    package var isError: Bool { status == "error" }

    /// Sigla corta para la barra de menú: CL, CX, OC, GM.
    package var menuBarAbbreviation: String {
        switch providerId {
        case "claude": return "CL"
        case "codex": return "CX"
        case "opencode": return "OC"
        case "gemini": return "GM"
        default:
            let letters = name.filter(\.isLetter).prefix(2)
            return letters.isEmpty ? "??" : String(letters).uppercased()
        }
    }

    /// Etiqueta legible de la confianza del dato.
    package var confidenceDisplay: String {
        switch confidence {
        case "exact": return "Exacta"
        case "estimated": return "Estimada"
        case "none": return "Sin porcentaje"
        default: return confidence.isEmpty ? "—" : confidence
        }
    }

    /// Etiqueta corta para la lista cuando no hay porcentajes ni tokens.
    package var statusShortLabel: String {
        switch status {
        case "no_data": return "Sin datos"
        case "not_detected": return "No detectado"
        case "error": return "Error"
        case "stale": return "Desactualizado"
        default: return "—"
        }
    }

    /// Descripción larga (para el detalle/ayuda).
    package var statusLabel: String {
        switch status {
        case "no_data": return "Sin datos todavía"
        case "not_detected": return "No detectado en este Mac"
        case "error": return error?.message ?? "Error de escaneo"
        case "stale": return "Datos desactualizados"
        default: return ""
        }
    }

    /// Texto de ayuda con el resumen del proveedor.
    package var summaryHelp: String {
        var parts: [String] = [name]
        if let short = shortPct { parts.append("5h \(Formatters.percent(short))") }
        if let long = longPct { parts.append("7d \(Formatters.percent(long))") }
        if let monthly = monthlyPct { parts.append("30d \(Formatters.percent(monthly))") }
        if let tokens = shortTokens, shortPct == nil {
            parts.append("\(Formatters.groupedTokens(tokens)) tokens en 5h")
        }
        if shortPct == nil && shortTokens == nil { parts.append(statusLabel) }
        if let badge = sourceBadge { parts.append("origen \(badge)") }
        if !plan.isEmpty { parts.append("plan \(plan)") }
        return parts.joined(separator: " · ")
    }
}
