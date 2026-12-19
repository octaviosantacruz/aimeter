import AIMeterCore
import AppKit
import SwiftUI

/// Popover principal (~310 px). Estados: arranque/escaneo, error con reintento
/// y listo con lista vertical de barras + detalle plegable + pie.
package struct PopoverView: View {
    package let store: UsageStore

    package init(store: UsageStore) {
        self.store = store
    }

    package var body: some View {
        Group {
            switch store.phase {
            case .starting, .scanning:
                LaunchView(phase: store.phase)
            case .failed(let message):
                FailureView(message: message) {
                    Task { await store.retry() }
                }
            case .ready:
                ReadyView(store: store)
            }
        }
        .frame(width: 310)
        .task { await store.handlePopoverAppear() }
    }
}

struct LaunchView: View {
    let phase: UsageStore.Phase

    private var title: String {
        phase == .scanning ? "Escaneando…" : "Iniciando daemon…"
    }

    var body: some View {
        VStack(spacing: 10) {
            ProgressView()
                .controlSize(.small)
            Text(title)
                .font(.system(size: 13, weight: .semibold))
            Text("Leyendo logs locales de Claude, Codex, OpenCode y Gemini")
                .font(.system(size: 11))
                .foregroundStyle(.secondary)
                .multilineTextAlignment(.center)
        }
        .padding(.horizontal, 24)
        .padding(.vertical, 30)
        .frame(maxWidth: .infinity)
    }
}

struct FailureView: View {
    let message: String
    let onRetry: () -> Void

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack(spacing: 8) {
                Image(systemName: "exclamationmark.triangle.fill")
                    .foregroundStyle(.orange)
                Text("No se pudo iniciar AIMeter")
                    .font(.system(size: 13, weight: .semibold))
            }
            Text(message)
                .font(.system(size: 11))
                .foregroundStyle(.secondary)
                .fixedSize(horizontal: false, vertical: true)
                .textSelection(.enabled)
            HStack {
                Button("Reintentar", action: onRetry)
                    .buttonStyle(.borderedProminent)
                    .controlSize(.small)
                Spacer()
                Button("Salir") {
                    NSApp.terminate(nil)
                }
                .buttonStyle(.borderless)
                .controlSize(.small)
                .foregroundStyle(.secondary)
            }
            .padding(.top, 2)
        }
        .padding(16)
    }
}

struct ReadyView: View {
    let store: UsageStore

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            // Lista vertical compacta: 4 filas siempre visibles.
            VStack(spacing: 4) {
                ForEach(store.providers, id: \.providerId) { provider in
                    ProviderRow(
                        provider: provider,
                        isSelected: store.detailProviderID == provider.providerId,
                        updatePulse: store.updatePulse[provider.providerId] ?? 0
                    ) {
                        store.toggleDetail(provider.providerId)
                    }
                }
            }

            if let detail = store.detailProvider {
                DetailBar(provider: detail) {
                    store.closeDetail()
                }
                .transition(.opacity)
            }

            Divider().opacity(0.6)

            FooterBar(store: store)
        }
        .padding(.horizontal, 12)
        .padding(.top, 10)
        .padding(.bottom, 9)
        .overlay(alignment: .bottom) {
            if let toast = store.toastMessage {
                ToastBanner(text: toast)
                    .padding(.bottom, 48)
                    .transition(.move(edge: .bottom).combined(with: .opacity))
                    .onTapGesture { store.dismissToast() }
            }
        }
        .animation(.easeInOut(duration: 0.18), value: store.toastMessage)
        .animation(.easeInOut(duration: 0.18), value: store.detailProviderID)
    }
}
