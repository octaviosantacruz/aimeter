import AIMeterCore
import SwiftUI

/// Barra de detalle compacta debajo de la grilla 2×2: tokens exactos,
/// última actualización, confianza y detalle de las fuentes local/web.
struct DetailBar: View {
    let provider: ProviderUsage
    let onClose: () -> Void

    var body: some View {
        VStack(alignment: .leading, spacing: 7) {
            HStack(spacing: 5) {
                Text(provider.name)
                    .font(.system(size: 12, weight: .semibold))
                if !provider.plan.isEmpty {
                    PlanBadge(text: provider.plan)
                }
                if let badge = provider.sourceBadge {
                    SourceBadge(text: badge)
                }
                Spacer(minLength: 4)
                Text("Confianza: \(provider.confidenceDisplay)")
                    .font(.system(size: 9.5, weight: .medium))
                    .foregroundStyle(.secondary)
                    .lineLimit(1)
                    .fixedSize()
                Button(action: onClose) {
                    Image(systemName: "xmark")
                        .font(.system(size: 8, weight: .bold))
                        .foregroundStyle(.secondary)
                        .frame(width: 18, height: 18)
                        .background(Circle().fill(Color.primary.opacity(0.07)))
                }
                .buttonStyle(.plain)
                .help("Cerrar detalle")
            }

            exactQuotaSection

            HStack(alignment: .top, spacing: 8) {
                DetailMetric(
                    title: "Tokens 5h",
                    value: provider.shortTokens.map { Formatters.groupedTokens($0) } ?? "—"
                )
                DetailMetric(
                    title: "Tokens 7d",
                    value: provider.longTokens.map { Formatters.groupedTokens($0) } ?? "—"
                )
                TimelineView(.periodic(from: Date(), by: 30)) { context in
                    DetailMetric(
                        title: "Actualizado",
                        value: Formatters.relativeTime(from: provider.updatedAt, to: context.date)
                    )
                    .help("Última lectura: \(provider.updatedAt.formatted(date: .abbreviated, time: .standard))")
                }
            }

            sourceDetails
        }
        .padding(9)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(
            RoundedRectangle(cornerRadius: 9, style: .continuous)
                .fill(Color.primary.opacity(0.04))
        )
        .overlay(
            RoundedRectangle(cornerRadius: 9, style: .continuous)
                .strokeBorder(Color.primary.opacity(0.08), lineWidth: 0.8)
        )
    }

    /// Valores exactos de cada ventana (con decimales si la fuente los tiene)
    /// visibles solo en esta vista de detalle; las barras siguen en enteros.
    /// El mensual (30d) incluye su reset cuando existe.
    @ViewBuilder
    private var exactQuotaSection: some View {
        if provider.shortPct != nil || provider.longPct != nil || provider.monthlyWindow?.pct != nil {
            TimelineView(.periodic(from: Date(), by: 1)) { context in
                VStack(alignment: .leading, spacing: 1) {
                    if let short = provider.shortPct {
                        exactQuotaLine(label: "5h", used: short, resetText: nil)
                    }
                    if let long = provider.longPct {
                        exactQuotaLine(label: "7d", used: long, resetText: nil)
                    }
                    if let monthly = provider.monthlyWindow?.pct {
                        exactQuotaLine(
                            label: "30d",
                            used: monthly,
                            resetText: monthlyResetText(provider.monthlyWindow?.resetsAt, now: context.date)
                        )
                    }
                }
            }
        }
    }

    private func monthlyResetText(_ resetsAt: Date?, now: Date) -> String? {
        guard let resetsAt, resetsAt > now else { return nil }
        return "reset \(Formatters.countdown(to: resetsAt, now: now))"
    }

    private func exactQuotaLine(label: String, used: Double, resetText: String?) -> some View {
        let remaining = max(0, 100 - used)
        var text = "\(Formatters.exactPercent(used)) usado · \(Formatters.exactPercent(remaining)) restante"
        if let resetText {
            text += " · \(resetText)"
        }
        return HStack(spacing: 4) {
            Text(label)
                .font(.system(size: 9.5, weight: .semibold))
                .foregroundStyle(.secondary)
                .lineLimit(1)
                .frame(width: 20, alignment: .leading)
            Text(text)
                .font(.system(size: 9.5, weight: .medium))
                .monospacedDigit()
                .foregroundStyle(.secondary)
                .lineLimit(1)
                .minimumScaleFactor(0.75)
        }
        .accessibilityElement(children: .combine)
    }

    @ViewBuilder
    private var sourceDetails: some View {
        let lines = snapshotLines
        if !lines.isEmpty {
            VStack(alignment: .leading, spacing: 2) {
                ForEach(lines, id: \.self) { line in
                    Text(line)
                        .font(.system(size: 9.5))
                        .foregroundStyle(.secondary)
                        .lineLimit(2)
                        .fixedSize(horizontal: false, vertical: true)
                }
            }
        }
        if let error = provider.error {
            Text("\(error.code): \(error.message)")
                .font(.system(size: 9.5))
                .foregroundStyle(.red.opacity(0.9))
                .lineLimit(2)
                .fixedSize(horizontal: false, vertical: true)
        }
    }

    private var snapshotLines: [String] {
        var lines: [String] = []
        for snapshot in provider.snapshots {
            guard let raw = snapshot.detail?.trimmingCharacters(in: .whitespacesAndNewlines), !raw.isEmpty else {
                continue
            }
            let isWeb = snapshot.source == "web"
            let cleaned = isWeb && raw.hasPrefix("web · ") ? String(raw.dropFirst("web · ".count)) : raw
            lines.append("\(isWeb ? "Web" : "Local") · \(cleaned)")
        }
        return lines
    }
}

private struct DetailMetric: View {
    let title: String
    let value: String

    var body: some View {
        VStack(alignment: .leading, spacing: 1) {
            Text(title)
                .font(.system(size: 9, weight: .medium))
                .foregroundStyle(.secondary)
                .lineLimit(1)
            Text(value)
                .font(.system(size: 10.5, weight: .semibold))
                .monospacedDigit()
                .foregroundStyle(.primary)
                .lineLimit(1)
                .minimumScaleFactor(0.6)
        }
        .frame(maxWidth: .infinity, alignment: .leading)
    }
}
