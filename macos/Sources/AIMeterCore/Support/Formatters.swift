import Foundation

/// Helpers de formato para el UI. Los tests usan valores deterministas.
package enum Formatters {
    private static let posix = Locale(identifier: "en_US_POSIX")
    private static let spanish = Locale(identifier: "es_AR")

    /// Formato compacto de tokens con sufijos K/M/B: 950 → "950",
    /// 12_400 → "12.4K", 358_254_418 → "358.3M", 1_587_336_495 → "1.59B".
    package static func compactTokens(_ value: Int64) -> String {
        let sign = value < 0 ? "-" : ""
        let magnitude = Double(value.magnitude)

        func trim(_ raw: String) -> String {
            var s = raw
            while s.hasSuffix("0") { s.removeLast() }
            if s.hasSuffix(".") { s.removeLast() }
            return s
        }

        switch magnitude {
        case 1_000_000_000...:
            return sign + trim(String(format: "%.2f", locale: posix, magnitude / 1_000_000_000)) + "B"
        case 1_000_000...:
            return sign + trim(String(format: "%.1f", locale: posix, magnitude / 1_000_000)) + "M"
        case 1_000...:
            return sign + trim(String(format: "%.1f", locale: posix, magnitude / 1_000)) + "K"
        default:
            return "\(value)"
        }
    }

    /// Tokens con separadores de miles según la locale del sistema.
    package static func groupedTokens(_ value: Int64) -> String {
        let formatter = NumberFormatter()
        formatter.numberStyle = .decimal
        formatter.maximumFractionDigits = 0
        formatter.locale = Locale.current
        return formatter.string(from: NSNumber(value: value)) ?? "\(value)"
    }

    /// Porcentaje redondeado para barras, tarjetas y barra de menú: 64.8 → "65%".
    package static func percent(_ value: Double) -> String {
        "\(Int(value.rounded()))%"
    }

    /// Porcentaje exacto solo para la vista de detalle: enteros si el valor es
    /// entero (38 → "38%"); si tiene fracción, dos decimales con coma
    /// (96.34899 → "96,35%").
    package static func exactPercent(_ value: Double) -> String {
        let nearest = value.rounded()
        if abs(value - nearest) < 0.005 {
            return "\(Int(nearest))%"
        }
        return String(format: "%.2f%%", locale: spanish, value)
    }

    /// Tiempo relativo corto para la barra de detalle: "recién", "hace 42 s",
    /// "hace 3 min", "hace 2 h", "hace 1 d". Fechas futuras → "ahora".
    package static func relativeTime(from date: Date, to now: Date) -> String {
        let delta = now.timeIntervalSince(date)
        if delta < 5 { return "ahora" }
        if delta < 60 { return "hace \(Int(delta)) s" }
        let minutes = Int(delta / 60)
        if minutes < 60 { return "hace \(minutes) min" }
        let hours = minutes / 60
        if hours < 24 { return "hace \(hours) h" }
        return "hace \(hours / 24) d"
    }

    /// Countdown compacto hacia un reset: "6d 4h", "4h 12m", "8m 05s", "0m".
    package static func countdown(to target: Date, now: Date) -> String {
        let remaining = Int(target.timeIntervalSince(now))
        guard remaining > 0 else { return "0m" }
        let days = remaining / 86_400
        let hours = (remaining % 86_400) / 3_600
        let minutes = (remaining % 3_600) / 60
        let seconds = remaining % 60
        if days > 0 { return "\(days)d \(hours)h" }
        if hours > 0 { return "\(hours)h \(minutes)m" }
        return String(format: "%dm %02ds", minutes, seconds)
    }
}
