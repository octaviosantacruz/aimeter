import AppKit
import AIMeterCore
import AIMeterUI
import SwiftUI

@main
struct AIMeterApp: App {
    @NSApplicationDelegateAdaptor(AppDelegate.self) private var appDelegate
    // Sin @State: el toolchain de Command Line Tools no trae SwiftUIMacros.
    // El singleton @Observable se trackea igual al leerse en los body de las vistas.
    private let store = UsageStore.shared

    var body: some Scene {
        MenuBarExtra {
            PopoverView(store: store)
        } label: {
            MenuBarLabel(store: store)
        }
        .menuBarExtraStyle(.window)
    }
}

@MainActor
final class AppDelegate: NSObject, NSApplicationDelegate {
    func applicationDidFinishLaunching(_ notification: Notification) {
        // LSUIElement=true ya evita el Dock; lo reforzamos por si se corre sin bundle.
        NSApp.setActivationPolicy(.accessory)
        UsageStore.shared.start()
    }

    func applicationWillTerminate(_ notification: Notification) {
        // Termina aimeterd solo si esta app lo lanzó.
        UsageStore.shared.shutdown()
    }
}
