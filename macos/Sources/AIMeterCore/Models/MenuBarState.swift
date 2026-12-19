import Foundation

/// Severidad de uso para barras y barra de menú.
/// Se calcula sobre el mismo entero redondeado que se muestra en pantalla:
/// normal < 80 %, ámbar 80–94 %, rojo ≥ 95 % (80 % siempre ámbar, 95 % siempre rojo).
package enum UsageSeverity: Int, Equatable, Sendable, Comparable {
    case normal = 0
    case warning = 1
    case critical = 2

    package init(percent: Double) {
        let shown = Int(percent.rounded())
        if shown >= 95 {
            self = .critical
        } else if shown >= 80 {
            self = .warning
        } else {
            self = .normal
        }
    }

    package static func < (lhs: UsageSeverity, rhs: UsageSeverity) -> Bool {
        lhs.rawValue < rhs.rawValue
    }
}

/// Ventana con mayor uso entre todos los proveedores; la usa el modo Auto de
/// la barra de menú para que el valor mostrado y el color coincidan.
package struct MenuBarPeak: Equatable, Sendable {
    package let providerId: String
    package let abbreviation: String
    package let percent: Double
    /// "5h", "7d" o "30d"
    package let window: String
}

/// Modo de la barra de menú:
/// - `icon` (por defecto): solo el símbolo SF monocromático, sin texto ni color.
/// - `auto`: sigla + % de la ventana más alta entre todos los proveedores.
/// - `pinned`: un proveedor fijo (5h, o 7d/tokens si no hay 5h).
package enum MenuBarMode: Equatable, Sendable {
    case icon
    case auto
    case pinned(String)

    package static let knownProviderIDs: Set<String> = ["claude", "codex", "opencode", "gemini"]

    package var rawValue: String {
        switch self {
        case .icon: return "icon"
        case .auto: return "auto"
        case .pinned(let id): return id
        }
    }

    /// Default: `.icon`. Acepta "icon", "auto" o el id de un proveedor
    /// conocido; vacío/nil/desconocido cae en `.icon`.
    package init(rawValue: String?) {
        guard let rawValue, !rawValue.isEmpty else {
            self = .icon
            return
        }
        switch rawValue {
        case "icon":
            self = .icon
        case "auto":
            self = .auto
        default:
            self = Self.knownProviderIDs.contains(rawValue) ? .pinned(rawValue) : .icon
        }
    }
}

/// Estado visual del label cuando la barra está en modo `icon`.
package struct MenuBarIconState: Equatable, Sendable {
    package let symbolName: String
    package let dimmed: Bool
    package let accessibilityText: String
}

/// Lo que muestra la barra de menú en un momento dado.
package struct MenuBarLabelState: Equatable, Sendable {
    package let text: String
    package let severity: UsageSeverity
    package let providerId: String?
    package let isAuto: Bool
    package let accessibilityText: String
}
