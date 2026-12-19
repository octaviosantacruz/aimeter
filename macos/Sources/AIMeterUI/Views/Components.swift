import AIMeterCore
import SwiftUI

/// Fracción 0...1 para barras (clampea porcentajes > 100).
func clampFraction(_ pct: Double?) -> Double {
    guard let pct, pct.isFinite else { return 0 }
    return min(max(pct / 100.0, 0), 1)
}

/// Color semántico de una ventana según su porcentaje usado:
/// verde < 80 %, ámbar 80–94 %, rojo ≥ 95 %.
func usageColor(for pct: Double) -> Color {
    switch UsageSeverity(percent: pct) {
    case .normal: return .green
    case .warning: return .orange
    case .critical: return .red
    }
}

/// Badge discreto de origen del dato: "CLI", "Web", "CLI+Web" o "CLI + Web".
struct SourceBadge: View {
    let text: String

    var body: some View {
        Text(text)
            .font(.system(size: 9, weight: .semibold))
            .foregroundStyle(.secondary)
            .lineLimit(1)
            .padding(.horizontal, 4)
            .padding(.vertical, 1)
            .background(Capsule(style: .continuous).fill(Color.primary.opacity(0.065)))
            .fixedSize()
    }
}

/// Badge discreto del plan de suscripción ("plus", "max", "go", …).
struct PlanBadge: View {
    let text: String

    var body: some View {
        Text(text)
            .font(.system(size: 9, weight: .semibold))
            .foregroundStyle(.secondary)
            .lineLimit(1)
            .padding(.horizontal, 4)
            .padding(.vertical, 1)
            .background(Capsule(style: .continuous).fill(Color.primary.opacity(0.065)))
            .fixedSize()
    }
}

/// Aviso transitorio (pairing, errores de refresh) sobre el pie del popover.
struct ToastBanner: View {
    let text: String

    var body: some View {
        Text(text)
            .font(.system(size: 11, weight: .medium))
            .multilineTextAlignment(.center)
            .foregroundStyle(.primary)
            .padding(.horizontal, 10)
            .padding(.vertical, 6)
            .background(
                RoundedRectangle(cornerRadius: 8, style: .continuous)
                    .fill(.regularMaterial)
            )
            .overlay(
                RoundedRectangle(cornerRadius: 8, style: .continuous)
                    .strokeBorder(Color.primary.opacity(0.1), lineWidth: 0.5)
            )
            .shadow(color: .black.opacity(0.14), radius: 6, y: 2)
            .padding(.horizontal, 14)
    }
}
