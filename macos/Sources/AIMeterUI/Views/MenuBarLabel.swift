import AIMeterCore
import SwiftUI

/// Label de la barra de menú.
///
/// - Modo `icon` (por defecto): solo SF Symbol monocromático template, sin
///   texto ni tinte rojo/ámbar. Si el daemon no está conectado usa el símbolo
///   `...0percent` atenuado.
/// - Modos `auto` / `pinned` (opt-in): sigla + valor y color según el
///   porcentaje mostrado (plantilla, ámbar o rojo).
package struct MenuBarLabel: View {
    package let store: UsageStore

    package init(store: UsageStore) {
        self.store = store
    }

    package var body: some View {
        if store.menuBarMode == .icon {
            let icon = store.menuBarIconState
            Image(systemName: icon.symbolName)
                .symbolRenderingMode(.monochrome)
                .renderingMode(.template)
                .opacity(icon.dimmed ? 0.5 : 1.0)
                .accessibilityLabel(icon.accessibilityText)
        } else {
            let state = store.menuBarLabelState
            let tint = MenuBarTint(severity: state.severity)
            Image(nsImage: MenuBarImageRenderer.image(text: state.text, tint: tint))
                .renderingMode(tint == .template ? .template : .original)
                .accessibilityLabel(state.accessibilityText)
        }
    }
}
