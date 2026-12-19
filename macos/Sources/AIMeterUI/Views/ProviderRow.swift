import AIMeterCore
import SwiftUI

/// Fila compacta de proveedor para la lista vertical (~310 px de popover).
///
/// - Encabezado: punto de estado + nombre + plan + badge de fuente a la
///   izquierda; `reset 1h 44m` a la derecha (solo si hay cupo/porcentaje).
/// - Con cupo: dos líneas finas (`5h` y `7d`) con barra horizontal y
///   porcentaje; color semántico por barra (verde < 80, ámbar 80–94, rojo ≥ 95).
/// - Solo tokens (p. ej. OpenCode): `463.6M tok · 5h` + subtítulo `solo tokens`.
/// - Sin datos: una línea atenuada `Sin datos`.
struct ProviderRow: View {
    let provider: ProviderUsage
    let isSelected: Bool
    /// Se incrementa cuando el store detecta un cambio visible del proveedor;
    /// dispara un pulso breve (borde + escala) sin afectar el layout.
    var updatePulse: Int = 0
    let onTap: () -> Void

    private var isAvailable: Bool { provider.hasAnyData }
    private var hasPercentages: Bool {
        provider.shortPct != nil || provider.longPct != nil || provider.monthlyPct != nil
    }

    /// Reset de la ventana corta (o de la larga/mensual si no hay corta).
    private var headerResetAt: Date? {
        guard hasPercentages else { return nil }
        if provider.shortPct != nil { return provider.shortResetAt }
        if provider.longPct != nil { return provider.longWindow?.resetsAt }
        return provider.monthlyWindow?.resetsAt
    }

    var body: some View {
        Button(action: onTap) {
            VStack(alignment: .leading, spacing: 3) {
                header
                bodyContent
            }
            .padding(.horizontal, 10)
            .padding(.vertical, 6)
            .frame(maxWidth: .infinity, alignment: .leading)
            .opacity(isAvailable ? 1 : 0.78)
            .background(rowBackground)
            .contentShape(RoundedRectangle(cornerRadius: 9, style: .continuous))
        }
        .buttonStyle(.plain)
        .keyframeAnimator(initialValue: RowUpdateAnimation(), trigger: updatePulse) { content, value in
            content
                .scaleEffect(CGFloat(value.scale))
                .overlay(
                    RoundedRectangle(cornerRadius: 9, style: .continuous)
                        .strokeBorder(Color.accentColor.opacity(value.glow), lineWidth: 1.3)
                        .shadow(color: Color.accentColor.opacity(value.glow * 0.45), radius: 5)
                        .allowsHitTesting(false)
                )
        } keyframes: { _ in
            KeyframeTrack(\.glow) {
                CubicKeyframe(0.0, duration: 0.01)
                CubicKeyframe(0.75, duration: 0.12)
                CubicKeyframe(0.0, duration: 0.55)
            }
            KeyframeTrack(\.scale) {
                CubicKeyframe(1.0, duration: 0.01)
                CubicKeyframe(1.014, duration: 0.12)
                CubicKeyframe(1.0, duration: 0.25)
            }
        }
        .help(provider.summaryHelp)
        .accessibilityLabel(provider.summaryHelp)
        .accessibilityAddTraits(isSelected ? [.isSelected] : [])
    }

    // MARK: Encabezado

    private var header: some View {
        HStack(spacing: 4) {
            Circle()
                .fill(statusColor)
                .frame(width: 6, height: 6)
            Text(provider.name)
                .font(.system(size: 12.5, weight: .semibold))
                .foregroundStyle(.primary)
                .lineLimit(1)
            if !provider.plan.isEmpty {
                PlanBadge(text: provider.plan)
            }
            if let badge = provider.sourceBadge {
                SourceBadge(text: badge.replacingOccurrences(of: " ", with: ""))
            }
            Spacer(minLength: 4)
            if let resetAt = headerResetAt {
                RowResetText(resetsAt: resetAt)
                    .font(.system(size: 10, weight: .medium))
                    .foregroundStyle(.secondary)
                    .monospacedDigit()
                    .lineLimit(1)
                    .minimumScaleFactor(0.8)
            }
        }
        .frame(height: 16)
    }

    // MARK: Cuerpo según estado

    @ViewBuilder
    private var bodyContent: some View {
        if hasPercentages {
            VStack(spacing: 3) {
                if let short = provider.shortPct {
                    QuotaBarLine(label: "5h", pct: short)
                }
                if let long = provider.longPct {
                    QuotaBarLine(label: "7d", pct: long)
                }
                if let monthly = provider.monthlyPct {
                    QuotaBarLine(label: "30d", pct: monthly)
                }
            }
        } else if let tokens = provider.shortTokens {
            VStack(alignment: .leading, spacing: 0) {
                Text("\(Formatters.compactTokens(tokens)) tok · 5h")
                    .font(.system(size: 12, weight: .semibold))
                    .monospacedDigit()
                    .foregroundStyle(.primary)
                    .contentTransition(.numericText(value: Double(tokens)))
                    .lineLimit(1)
                Text("solo tokens")
                    .font(.system(size: 9.5, weight: .medium))
                    .foregroundStyle(.secondary)
                    .lineLimit(1)
            }
            .animation(.snappy(duration: 0.4), value: tokens)
        } else {
            Text(unavailableText)
                .font(.system(size: 11, weight: .medium))
                .foregroundStyle(provider.isError ? Color.red.opacity(0.85) : Color.secondary)
                .lineLimit(2)
                .fixedSize(horizontal: false, vertical: true)
        }
    }

    private var unavailableText: String {
        if provider.isError, let message = provider.error?.message, !message.isEmpty {
            return "Error: \(message)"
        }
        switch provider.status {
        case "no_data":
            return "Sin datos"
        case "not_detected":
            return "No detectado"
        default:
            return provider.statusLabel.isEmpty ? "Sin datos" : provider.statusLabel
        }
    }

    private var statusColor: Color {
        switch provider.status {
        case "ok": return .green
        case "stale": return .orange
        case "error": return .red
        default: return Color.primary.opacity(0.3)
        }
    }

    private var rowBackground: some View {
        RoundedRectangle(cornerRadius: 9, style: .continuous)
            .fill(isSelected ? Color.accentColor.opacity(0.11) : Color.primary.opacity(0.04))
            .overlay(
                RoundedRectangle(cornerRadius: 9, style: .continuous)
                    .strokeBorder(
                        isSelected ? Color.accentColor.opacity(0.55) : Color.primary.opacity(0.07),
                        lineWidth: isSelected ? 1.1 : 0.7
                    )
            )
    }
}

/// Valores iniciales del keyframe animator del pulso de actualización de fila.
private struct RowUpdateAnimation {
    var glow: Double = 0
    var scale: Double = 1
}

/// Línea de cupo: etiqueta (`5h` / `7d`) · barra horizontal · porcentaje.
/// El color depende solo de esta ventana: verde < 80, ámbar 80–94, rojo ≥ 95.
struct QuotaBarLine: View {
    let label: String
    let pct: Double

    private var color: Color { usageColor(for: pct) }
    private var fraction: Double { clampFraction(pct) }

    var body: some View {
        HStack(spacing: 8) {
            Text(label)
                .font(.system(size: 10.5, weight: .medium))
                .foregroundStyle(.secondary)
                .lineLimit(1)
                .fixedSize(horizontal: true, vertical: false)
                .frame(width: 24, alignment: .leading)

            GeometryReader { geometry in
                ZStack(alignment: .leading) {
                    Capsule(style: .continuous)
                        .fill(Color.primary.opacity(0.08))
                    Capsule(style: .continuous)
                        .fill(color)
                        .frame(width: max(0, min(1, fraction)) * geometry.size.width)
                }
            }
            .frame(height: 6)

            Text(Formatters.percent(pct))
                .font(.system(size: 11.5, weight: .semibold))
                .monospacedDigit()
                .foregroundStyle(color)
                .contentTransition(.numericText(value: pct))
                .lineLimit(1)
                .minimumScaleFactor(0.8)
                .frame(width: 36, alignment: .trailing)
        }
        .frame(height: 14)
        .animation(.spring(response: 0.45, dampingFraction: 0.82), value: pct)
        .accessibilityElement(children: .ignore)
        .accessibilityLabel("\(label): \(Formatters.percent(pct)) usado")
    }
}

/// Countdown de reset para el encabezado de la fila: "reset 1h 44m"
/// (tickea 1 s solo con el popover abierto).
struct RowResetText: View {
    let resetsAt: Date

    var body: some View {
        TimelineView(.periodic(from: Date(), by: 1)) { context in
            Text("reset \(Formatters.countdown(to: resetsAt, now: context.date))")
        }
    }
}
