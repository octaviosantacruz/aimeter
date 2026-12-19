import AppKit
import AIMeterCore
import AIMeterUI
import SwiftUI

/// Herramienta de desarrollo: renderiza el popover y el label de la barra de
/// menú a PNG, sin abrir la app ni tocar el daemon.
///
/// Uso:
///   swift run AIMeterSnapshot <outputDir> <usage.json> [detailProviderID]
///   AIMETER_APPEARANCE=dark swift run AIMeterSnapshot <outputDir> <usage.json>
///
/// El JSON es una respuesta de GET /api/v1/usage (por ejemplo la salida de
/// `aimeterd --once`).
@main
struct SnapshotMain {
    @MainActor
    static func main() async {
        let args = CommandLine.arguments
        guard args.count >= 3 else {
            print("uso: AIMeterSnapshot <outputDir> <usage.json> [detailProviderID]")
            exit(2)
        }
        let outDir = URL(fileURLWithPath: args[1], isDirectory: true)
        let jsonPath = URL(fileURLWithPath: args[2])
        let detailID = args.count > 3 ? args[3] : nil

        try? FileManager.default.createDirectory(at: outDir, withIntermediateDirectories: true)
        guard let data = try? Data(contentsOf: jsonPath) else {
            fputs("no se pudo leer \(jsonPath.path)\n", stderr)
            exit(1)
        }
        let response: UsageResponse
        do {
            response = try AIMeterJSON.decoder.decode(UsageResponse.self, from: data)
        } catch {
            fputs("JSON inválido: \(error)\n", stderr)
            exit(1)
        }

        let app = NSApplication.shared
        app.setActivationPolicy(.prohibited)

        let appearanceName: NSAppearance.Name = ProcessInfo.processInfo.environment["AIMETER_APPEARANCE"] == "dark"
            ? .darkAqua
            : .aqua
        let suffix = appearanceName == .darkAqua ? "dark" : "light"

        // 1. Popover sin detalle y con detalle abierto.
        let plainStore = UsageStore(previewResponse: response)
        if capturePopover(store: plainStore, appearance: appearanceName, to: outDir.appendingPathComponent("popover-\(suffix).png")) {
            print("ok popover-\(suffix).png")
        } else {
            print("falló popover-\(suffix).png")
        }

        if let detailID {
            let detailStore = UsageStore(previewResponse: response, detailProviderID: detailID)
            if capturePopover(store: detailStore, appearance: appearanceName, to: outDir.appendingPathComponent("popover-\(suffix)-detail-\(detailID).png")) {
                print("ok popover-\(suffix)-detail-\(detailID).png")
            } else {
                print("falló popover-\(suffix)-detail-\(detailID).png")
            }
        }

        // 2. Label de la barra de menú en sus tres tintes (sobre fondo neutro).
        captureMenuBarStrip(to: outDir.appendingPathComponent("menubar-\(suffix).png"), dark: appearanceName == .darkAqua)
        print("ok menubar-\(suffix).png")
        exit(0)
    }

    @MainActor
    private static func capturePopover(store: UsageStore, appearance: NSAppearance.Name, to url: URL) -> Bool {
        let width: CGFloat = 310
        let hosting = NSHostingView(
            rootView: PopoverView(store: store)
                .background(Color(nsColor: .windowBackgroundColor))
        )
        hosting.appearance = NSAppearance(named: appearance)
        hosting.frame = NSRect(x: 0, y: 0, width: width, height: 420)

        let window = NSWindow(
            contentRect: hosting.frame,
            styleMask: [.borderless],
            backing: .buffered,
            defer: false
        )
        window.isReleasedWhenClosed = false
        window.appearance = NSAppearance(named: appearance)
        window.backgroundColor = .windowBackgroundColor
        window.contentView = hosting
        _ = window.backingScaleFactor

        hosting.layoutSubtreeIfNeeded()
        RunLoop.current.run(until: Date().addingTimeInterval(0.35))

        let fitting = hosting.fittingSize
        let height = max(ceil(fitting.height), 120)
        hosting.frame = NSRect(x: 0, y: 0, width: width, height: height)
        window.setContentSize(NSSize(width: width, height: height))
        hosting.layoutSubtreeIfNeeded()
        RunLoop.current.run(until: Date().addingTimeInterval(0.15))

        let bounds = hosting.bounds
        guard let rep = hosting.bitmapImageRepForCachingDisplay(in: bounds) else { return false }
        hosting.cacheDisplay(in: bounds, to: rep)
        guard let png = rep.representation(using: .png, properties: [:]) else { return false }
        do {
            try png.write(to: url)
            print("  popover \(Int(width))x\(Int(height)) @\(rep.pixelsWide)x\(rep.pixelsHigh)")
            return true
        } catch {
            return false
        }
    }

    @MainActor
    private static func captureMenuBarStrip(to url: URL, dark: Bool) {
        let samples: [(String, MenuBarTint)] = [
            ("CL 66%", .template),
            ("CX 85%", .warning),
            ("OC 96%", .critical)
        ]
        let height: CGFloat = 28
        let padding: CGFloat = 10
        let spacing: CGFloat = 14
        let images = samples.map { MenuBarImageRenderer.image(text: $0.0, tint: $0.1) }
        let totalWidth = padding * 2 + images.reduce(0) { $0 + $1.size.width } + spacing * CGFloat(max(images.count - 1, 0))

        let canvas = NSImage(size: NSSize(width: totalWidth, height: height), flipped: false) { rect in
            let background = dark ? NSColor(calibratedWhite: 0.16, alpha: 1) : NSColor(calibratedWhite: 0.92, alpha: 1)
            background.setFill()
            rect.fill()
            var x = padding
            for index in images.indices {
                let image = images[index]
                let template = samples[index].1 == .template
                let y = (rect.height - image.size.height) / 2
                if template {
                    // Simula el tint del sistema para la imagen plantilla.
                    let tint = dark ? NSColor.white : NSColor.black
                    drawTinted(image, color: tint, at: NSPoint(x: x, y: y))
                } else {
                    image.draw(at: NSPoint(x: x, y: y), from: .zero, operation: .sourceOver, fraction: 1)
                }
                x += image.size.width + spacing
            }
            return true
        }
        guard
            let tiff = canvas.tiffRepresentation,
            let rep = NSBitmapImageRep(data: tiff),
            let png = rep.representation(using: .png, properties: [:])
        else { return }
        try? png.write(to: url)
    }

    /// Dibuja una imagen plantilla (negra) con el color indicado.
    private static func drawTinted(_ image: NSImage, color: NSColor, at point: NSPoint) {
        let rect = NSRect(origin: point, size: image.size)
        let tinted = NSImage(size: image.size, flipped: false) { drawRect in
            image.draw(in: drawRect)
            color.setFill()
            drawRect.fill(using: .sourceAtop)
            return true
        }
        tinted.draw(in: rect)
    }
}
