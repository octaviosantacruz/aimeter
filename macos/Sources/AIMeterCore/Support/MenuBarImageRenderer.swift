import AppKit
import Foundation

/// Tinte de la barra de menú: plantilla (se adapta a claro/oscuro), ámbar o rojo.
package enum MenuBarTint: Equatable, Sendable {
    case template
    case warning
    case critical

    package init(severity: UsageSeverity) {
        switch severity {
        case .normal: self = .template
        case .warning: self = .warning
        case .critical: self = .critical
        }
    }
}

/// Dibuja el label de la barra de menú (ícono + texto) como NSImage.
///
/// `MenuBarExtra` renderiza los labels como plantilla e ignora colores de
/// texto en muchos casos; una NSImage con `isTemplate = false` y
/// `.renderingMode(.original)` conserva el ámbar/rojo.
@MainActor
package enum MenuBarImageRenderer {
    private static var cache: [String: NSImage] = [:]

    package static func image(text: String, tint: MenuBarTint) -> NSImage {
        let key = "\(tintKey(tint))|\(text)"
        if let cached = cache[key] { return cached }
        let image = render(text: text, tint: tint)
        cache[key] = image
        return image
    }

    /// Solo para checks.
    package static func resetCache() {
        cache.removeAll()
    }

    private static func tintKey(_ tint: MenuBarTint) -> String {
        switch tint {
        case .template: return "t"
        case .warning: return "w"
        case .critical: return "c"
        }
    }

    private static func render(text: String, tint: MenuBarTint) -> NSImage {
        let color: NSColor
        let isTemplate: Bool
        switch tint {
        case .template:
            color = .black
            isTemplate = true
        case .warning:
            color = .systemOrange
            isTemplate = false
        case .critical:
            color = .systemRed
            isTemplate = false
        }

        let font = NSFont.monospacedDigitSystemFont(ofSize: 12, weight: .medium)
        let attributed = NSAttributedString(
            string: text,
            attributes: [.font: font, .foregroundColor: color]
        )
        let textSize = attributed.size()

        let symbolConfig = NSImage.SymbolConfiguration(pointSize: 12, weight: .medium)
            .applying(NSImage.SymbolConfiguration(paletteColors: [color]))
        let symbol = NSImage(systemSymbolName: "gauge", accessibilityDescription: nil)?
            .withSymbolConfiguration(symbolConfig)
        let symbolSize = symbol?.size ?? NSSize(width: 14, height: 14)

        let iconSlot = min(max(symbolSize.width, 14), 20)
        let spacing: CGFloat = 3
        let height: CGFloat = 16
        let width = ceil(iconSlot + spacing + textSize.width)

        let image = NSImage(size: NSSize(width: width, height: height), flipped: false) { rect in
            if let symbol {
                let target = NSRect(
                    x: max(0, (iconSlot - symbol.size.width) / 2),
                    y: (rect.height - symbol.size.height) / 2,
                    width: symbol.size.width,
                    height: symbol.size.height
                )
                symbol.draw(in: target)
            } else {
                color.setFill()
                let dot = NSRect(x: (iconSlot - 7) / 2, y: (rect.height - 7) / 2, width: 7, height: 7)
                NSBezierPath(ovalIn: dot).fill()
            }
            attributed.draw(at: NSPoint(x: iconSlot + spacing, y: (rect.height - textSize.height) / 2))
            return true
        }
        image.isTemplate = isTemplate
        return image
    }
}
