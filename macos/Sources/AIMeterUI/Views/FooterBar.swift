import AIMeterCore
import SwiftUI

/// Pie del popover: estado de daemon/extensión, selector del modo de la barra
/// de menú (Auto / fijo), botón discreto "Conectar navegador", refresh manual
/// y salir.
struct FooterBar: View {
    let store: UsageStore

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack(spacing: 10) {
                HStack(spacing: 4) {
                    Circle()
                        .fill(store.daemonConnected ? Color.green : Color.orange)
                        .frame(width: 6, height: 6)
                        .keyframeAnimator(initialValue: LiveDotAnimation(), trigger: store.dataRevision) { content, value in
                            content
                                .scaleEffect(CGFloat(value.scale))
                                .opacity(value.opacity)
                        } keyframes: { _ in
                            KeyframeTrack(\.scale) {
                                CubicKeyframe(1.0, duration: 0.01)
                                CubicKeyframe(1.8, duration: 0.18)
                                CubicKeyframe(1.0, duration: 0.32)
                            }
                            KeyframeTrack(\.opacity) {
                                CubicKeyframe(1.0, duration: 0.01)
                                CubicKeyframe(0.55, duration: 0.18)
                                CubicKeyframe(1.0, duration: 0.32)
                            }
                        }
                    Text(store.daemonConnected ? "Daemon \(store.daemonVersion)" : "Daemon sin conexión")
                }
                .help(store.lastRefreshError ?? "Daemon local activo en 127.0.0.1:48123")

                HStack(spacing: 4) {
                    Circle()
                        .fill(store.extensionConnected ? Color.green : Color.primary.opacity(0.3))
                        .frame(width: 6, height: 6)
                    Text(store.extensionConnected ? "Extensión conectada" : "Extensión opcional")
                }
                .help(store.extensionConnected
                      ? "La extensión de navegador está sincronizando límites web (opcional)"
                      : "Los datos ya llegan de fuentes locales; la extensión es opcional y solo suma límites web")

                Spacer(minLength: 0)

                if let updated = store.lastUpdateAt {
                    TimelineView(.periodic(from: Date(), by: 1)) { context in
                        Text(Formatters.relativeTime(from: updated, to: context.date))
                            .monospacedDigit()
                            .contentTransition(.numericText())
                            .help("Última actualización: \(updated.formatted(date: .abbreviated, time: .standard))")
                    }
                }
            }
            .font(.system(size: 10.5))
            .foregroundStyle(.secondary)

            HStack(spacing: 6) {
                // Mini selector del modo de la barra de menú: Auto (más alto)
                // o un proveedor fijo; persiste en UserDefaults.
                MenuBarModeMenu(store: store)

                // Botón discreto para la fase de extensión: pide un código
                // efímero y abre http://127.0.0.1:48123/pair en el navegador.
                Button {
                    Task { await store.connectBrowser() }
                } label: {
                    HStack(spacing: 4) {
                        if store.isConnectingBrowser {
                            ProgressView().controlSize(.mini)
                        } else {
                            Image(systemName: "link")
                        }
                        Text("Conectar navegador")
                    }
                }
                .buttonStyle(.borderless)
                .font(.system(size: 10.5, weight: .medium))
                .foregroundStyle(.secondary)
                .lineLimit(1)
                .fixedSize(horizontal: true, vertical: false)
                .disabled(store.isConnectingBrowser)
                .help("Opcional: abre la página de vinculación de la extensión (127.0.0.1:48123/pair) en tu navegador para sumar límites web")

                Spacer(minLength: 0)

                Button {
                    Task { await store.refreshNow() }
                } label: {
                    if store.isRefreshing {
                        ProgressView().controlSize(.mini)
                    } else {
                        Image(systemName: "arrow.clockwise")
                    }
                }
                .buttonStyle(.borderless)
                .foregroundStyle(.secondary)
                .disabled(store.isRefreshing)
                .help("Actualizar ahora (fuerza un re-escaneo local)")

                Button {
                    NSApp.terminate(nil)
                } label: {
                    Image(systemName: "power")
                }
                .buttonStyle(.borderless)
                .foregroundStyle(.secondary)
                .help("Salir de AIMeter")
            }
            .font(.system(size: 12))
        }
    }
}

/// Valores del pulso del punto "en vivo" del footer.
private struct LiveDotAnimation {
    var scale: Double = 1
    var opacity: Double = 1
}

/// Menú compacto para elegir qué muestra la barra de menú: Auto (proveedor
/// con mayor uso actual) o uno de los 4 proveedores fijo.
struct MenuBarModeMenu: View {
    let store: UsageStore

    var body: some View {
        Menu {
            Button {
                store.setMenuBarMode(.icon)
            } label: {
                menuRow(title: "Ícono", detail: "Solo símbolo", selected: store.menuBarMode == .icon)
            }
            Divider()
            Button {
                store.setMenuBarMode(.auto)
            } label: {
                menuRow(
                    title: "Auto (más alto)",
                    detail: autoDetail,
                    selected: store.menuBarMode == .auto
                )
            }
            Divider()
            ForEach(store.providers, id: \.providerId) { provider in
                Button {
                    store.setMenuBarMode(.pinned(provider.providerId))
                } label: {
                    menuRow(
                        title: "\(provider.name) (\(provider.menuBarAbbreviation))",
                        detail: pinnedDetail(for: provider),
                        selected: store.menuBarMode == .pinned(provider.providerId)
                    )
                }
            }
        } label: {
            HStack(spacing: 4) {
                Image(systemName: "gauge")
                Text("Barra: \(store.menuBarModeShortName)")
                    .lineLimit(1)
                Image(systemName: "chevron.down")
                    .font(.system(size: 7.5, weight: .bold))
            }
        }
        .menuStyle(.borderlessButton)
        .menuIndicator(.hidden)
        .fixedSize()
        .font(.system(size: 10.5, weight: .medium))
        .foregroundStyle(.secondary)
        .help("Qué muestra la barra de menú: Ícono (solo símbolo, por defecto), Auto (la ventana más alta) o un proveedor fijo")
        .accessibilityLabel("Modo de la barra de menú: \(store.menuBarModeDisplayName)")
    }

    private var autoDetail: String? {
        if let peak = store.autoPeak {
            return "\(peak.abbreviation) \(Formatters.percent(peak.percent)) · \(peak.window)"
        }
        guard let provider = store.autoProvider, let tokens = provider.shortTokens else { return nil }
        return "\(provider.menuBarAbbreviation) \(Formatters.compactTokens(tokens))"
    }

    private func pinnedDetail(for provider: ProviderUsage) -> String? {
        if let pct = provider.shortPct ?? provider.longPct ?? provider.monthlyPct {
            let window: String
            if provider.shortPct != nil {
                window = "5h"
            } else if provider.longPct != nil {
                window = "7d"
            } else {
                window = "30d"
            }
            return "\(Formatters.percent(pct)) · \(window)"
        }
        if let tokens = provider.shortTokens {
            return Formatters.compactTokens(tokens)
        }
        return nil
    }

    @ViewBuilder
    private func menuRow(title: String, detail: String?, selected: Bool) -> some View {
        HStack(spacing: 6) {
            Text(title)
            if let detail {
                Text(detail).foregroundStyle(.secondary)
            }
            if selected {
                Image(systemName: "checkmark")
            }
        }
    }
}
