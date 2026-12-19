import AppKit
import Foundation
import AIMeterCore

@MainActor
func runModelAndFormatterChecks(_ r: CheckRunner) async {
    print("Formatters")
    await r.test("compactTokens") {
        r.expectEqual(Formatters.compactTokens(0), "0")
        r.expectEqual(Formatters.compactTokens(950), "950")
        r.expectEqual(Formatters.compactTokens(1_000), "1K")
        r.expectEqual(Formatters.compactTokens(12_000), "12K")
        r.expectEqual(Formatters.compactTokens(12_400), "12.4K")
        r.expectEqual(Formatters.compactTokens(358_254_418), "358.3M")
        r.expectEqual(Formatters.compactTokens(1_000_000_000), "1B")
        r.expectEqual(Formatters.compactTokens(1_587_336_495), "1.59B")
    }

    await r.test("percent") {
        r.expectEqual(Formatters.percent(0), "0%")
        r.expectEqual(Formatters.percent(42.0), "42%")
        r.expectEqual(Formatters.percent(64.84), "65%")
        r.expectEqual(Formatters.percent(96.1), "96%")
        r.expectEqual(Formatters.percent(162.1), "162%")
    }

    await r.test("exactPercent (solo para el detalle)") {
        r.expectEqual(Formatters.exactPercent(0), "0%")
        r.expectEqual(Formatters.exactPercent(38), "38%")
        r.expectEqual(Formatters.exactPercent(100), "100%")
        r.expectEqual(Formatters.exactPercent(96.34899497), "96,35%")
        r.expectEqual(Formatters.exactPercent(3.65100503), "3,65%")
        r.expectEqual(Formatters.exactPercent(96.75), "96,75%")
    }

    await r.test("countdown") {
        let now = Date(timeIntervalSince1970: 1_000_000)
        r.expectEqual(Formatters.countdown(to: now.addingTimeInterval(6 * 86_400 + 4 * 3_600 + 30), now: now), "6d 4h")
        r.expectEqual(Formatters.countdown(to: now.addingTimeInterval(4 * 3_600 + 12 * 60 + 5), now: now), "4h 12m")
        r.expectEqual(Formatters.countdown(to: now.addingTimeInterval(8 * 60 + 5), now: now), "8m 05s")
        r.expectEqual(Formatters.countdown(to: now.addingTimeInterval(42), now: now), "0m 42s")
        r.expectEqual(Formatters.countdown(to: now, now: now), "0m")
        r.expectEqual(Formatters.countdown(to: now.addingTimeInterval(-50), now: now), "0m")
    }

    await r.test("relativeTime") {
        let now = Date(timeIntervalSince1970: 1_000_000)
        r.expectEqual(Formatters.relativeTime(from: now.addingTimeInterval(-2), to: now), "ahora")
        r.expectEqual(Formatters.relativeTime(from: now.addingTimeInterval(10), to: now), "ahora")
        r.expectEqual(Formatters.relativeTime(from: now.addingTimeInterval(-42), to: now), "hace 42 s")
        r.expectEqual(Formatters.relativeTime(from: now.addingTimeInterval(-3 * 60), to: now), "hace 3 min")
        r.expectEqual(Formatters.relativeTime(from: now.addingTimeInterval(-2 * 3_600 - 40), to: now), "hace 2 h")
        r.expectEqual(Formatters.relativeTime(from: now.addingTimeInterval(-50 * 3_600), to: now), "hace 2 d")
    }

    print("Models")
    await r.test("decode full UsageResponse") {
        let response = try Fixtures.fullResponse()
        r.expectEqual(response.schemaVersion, 1)
        r.expectEqual(response.generatedAt, Date(timeIntervalSince1970: 1_797_693_000))
        r.expectEqual(response.daemon.version, "0.1.0")
        r.expectEqual(response.daemon.pid, 4711)
        r.expectEqual(response.daemon.scanIntervalSeconds, 30)
        r.expectEqual(response.daemon.lastScanMs, 38)
        r.expectEqual(response.daemon.scanInProgress, false)
        r.expectNotNil(response.daemon.lastScanAt)
        // La clave JSON "extension" se mapea a extensionInfo.
        r.expectEqual(response.extensionInfo.connected, true)
        r.expectEqual(response.extensionInfo.version, "0.1.0")
        r.expectNotNil(response.extensionInfo.lastSeenAt)
        r.expectEqual(response.providers.map(\.providerId), ["claude", "codex", "opencode", "gemini"])
    }

    await r.test("Claude con web + local") {
        let claude = try Fixtures.fullResponse().providers[0]
        r.expectEqual(claude.name, "Claude")
        r.expectEqual(claude.status, "ok")
        r.expectEqual(claude.source, "web")
        r.expectEqual(claude.sources, ["local", "web"])
        r.expectEqual(claude.sourceBadge, "CLI + Web")
        r.expectEqual(claude.confidence, "exact")
        r.expectEqual(claude.plan, "max")
        r.expectEqual(claude.shortPct, 42.0)
        r.expectEqual(claude.longPct, 31.0)
        r.expectEqual(claude.resetInSeconds, 10800)
        r.expectEqual(claude.shortResetAt, AIMeterJSON.date(from: "2026-12-19T18:11:51Z"))
        r.expect(claude.hasValidPercentages)
        r.expect(claude.hasAnyData)
        r.expectEqual(claude.shortTokens, 118_466_879)
        r.expectEqual(claude.longTokens, 1_587_336_495)
        r.expectEqual(claude.shortWindow?.windowSeconds, 18000)
        r.expectEqual(claude.longWindow?.windowSeconds, 604800)
        r.expectEqual(claude.tokens?.longBreakdown?.cacheRead, 5_200_000)
        r.expectEqual(claude.snapshots.count, 2)
        r.expectEqual(claude.snapshots[0].source, "local")
        r.expectEqual(claude.snapshots[0].confidence, "estimated")
        r.expectEqual(claude.snapshots[1].source, "web")
        r.expectEqual(claude.snapshots[1].detail, "web · claude.ai/settings/usage")
        r.expectEqual(claude.menuBarAbbreviation, "CL")
        r.expectEqual(claude.confidenceDisplay, "Exacta")
    }

    await r.test("Codex exacto local") {
        let codex = try Fixtures.fullResponse().providers[1]
        r.expectEqual(codex.confidence, "exact")
        r.expectEqual(codex.sourceBadge, "CLI")
        r.expectEqual(codex.plan, "plus")
        r.expectEqual(codex.shortPct, 58.0)
        r.expectEqual(codex.longPct, 66.0)
        r.expectEqual(codex.shortTokens, 20_732_908)
        r.expectEqual(codex.longTokens, 306_524_341)
        r.expect(codex.hasValidPercentages)
        r.expectEqual(codex.menuBarAbbreviation, "CX")
        r.expectEqual(codex.confidenceDisplay, "Exacta")
    }

    await r.test("OpenCode solo tokens (sin porcentajes)") {
        let openCode = try Fixtures.fullResponse().providers[2]
        r.expectEqual(openCode.name, "OpenCode")
        r.expectEqual(openCode.status, "ok")
        r.expectEqual(openCode.confidence, "none")
        r.expectNil(openCode.shortPct, "OpenCode no tiene shortPct")
        r.expectNil(openCode.longPct, "OpenCode no tiene longPct")
        r.expectNil(openCode.shortWindow?.pct, "la ventana corta no trae pct")
        r.expectEqual(openCode.hasValidPercentages, false)
        r.expect(openCode.hasAnyData)
        r.expectEqual(openCode.shortTokens, 358_254_418)
        r.expectEqual(openCode.longTokens, 1_565_122_797)
        r.expectEqual(openCode.sourceBadge, "CLI")
        r.expectEqual(openCode.isError, false)
        r.expect(openCode.summaryHelp.contains("tokens en 5h"), "summaryHelp debe mostrar tokens de 5h")
        r.expect(openCode.summaryHelp.contains("origen CLI"), "summaryHelp debe indicar el origen CLI")
        r.expectEqual(openCode.menuBarAbbreviation, "OC")
        r.expectEqual(openCode.confidenceDisplay, "Sin porcentaje")
    }

    await r.test("Gemini sin datos") {
        let gemini = try Fixtures.fullResponse().providers[3]
        r.expectEqual(gemini.status, "no_data")
        r.expectEqual(gemini.source, "none")
        r.expect(gemini.sources.isEmpty)
        r.expectNil(gemini.sourceBadge)
        r.expectNil(gemini.shortTokens)
        r.expectNil(gemini.shortPct)
        r.expectEqual(gemini.hasAnyData, false)
        r.expectEqual(gemini.statusShortLabel, "Sin datos")
        r.expectEqual(gemini.statusLabel, "Sin datos todavía")
        r.expectEqual(gemini.menuBarAbbreviation, "GM")
    }

    await r.test("proveedor con error estructurado") {
        let response = try Fixtures.decode(UsageResponse.self, from: Fixtures.errorResponseJSON)
        guard let openCode = response.providers.first else {
            r.expect(false, "falta el proveedor")
            return
        }
        r.expect(openCode.isError)
        r.expectEqual(openCode.statusLabel, "sqlite3 no está disponible")
        r.expectEqual(openCode.error?.code, "sqlite_unavailable")
        r.expectEqual(openCode.statusShortLabel, "Error")
        r.expectNil(openCode.sourceBadge)
    }

    await r.test("ventana mensual opcional (monthly_window)") {
        let claude = try Fixtures.fullResponse().providers[0]
        r.expectNil(claude.monthlyWindow, "sin monthly_window debe decodificar nil")
        r.expectNil(claude.monthlyPct)
        let openCode = try Fixtures.monthlyPeakResponse().providers[0]
        r.expectEqual(openCode.plan, "go")
        r.expectNotNil(openCode.monthlyWindow)
        r.expectEqual(openCode.monthlyWindow?.windowSeconds, 2592000)
        r.expectEqual(openCode.monthlyPct, 85.0)
        r.expectEqual(openCode.monthlyWindow?.resetsAt, AIMeterJSON.date(from: "2027-01-08T17:45:00Z"))
        r.expect(openCode.hasValidPercentages)
        r.expect(openCode.summaryHelp.contains("30d 85%"), "summaryHelp debe incluir 30d")
    }

    await r.test("fechas con y sin fracciones de segundo") {
        guard let date = AIMeterJSON.date(from: "2026-12-19T15:10:00.250Z") else {
            r.expect(false, "no parseó la fecha con fracciones")
            return
        }
        r.expect(abs(date.timeIntervalSince1970 - 1_797_693_000.25) < 0.0005, "epoch inesperado: \(date.timeIntervalSince1970)")
        r.expectNil(AIMeterJSON.date(from: "no-es-fecha"))
    }

    print("Barra de menú")
    await r.test("severidad según el entero mostrado (80% siempre ámbar, 95% siempre rojo)") {
        r.expectEqual(UsageSeverity(percent: 0), .normal)
        r.expectEqual(UsageSeverity(percent: 79.4), .normal)
        // 79.5 redondea a 80 % → debe ser ámbar, igual que el texto "80%".
        r.expectEqual(UsageSeverity(percent: 79.5), .warning)
        r.expectEqual(UsageSeverity(percent: 80.0), .warning)
        r.expectEqual(UsageSeverity(percent: 94.4), .warning)
        // 94.5 redondea a 95 % → debe ser rojo, igual que el texto "95%".
        r.expectEqual(UsageSeverity(percent: 94.5), .critical)
        r.expectEqual(UsageSeverity(percent: 95.0), .critical)
        r.expectEqual(UsageSeverity(percent: 180), .critical)
        r.expect(UsageSeverity.normal < UsageSeverity.warning, "normal < warning")
        r.expect(UsageSeverity.warning < UsageSeverity.critical, "warning < critical")
    }

    await r.test("MenuBarMode: Ícono por defecto; Auto y fijados se parsean al persistir") {
        r.expectEqual(MenuBarMode(rawValue: nil), .icon)
        r.expectEqual(MenuBarMode(rawValue: ""), .icon)
        r.expectEqual(MenuBarMode(rawValue: "icon"), .icon)
        r.expectEqual(MenuBarMode(rawValue: "auto"), .auto)
        r.expectEqual(MenuBarMode(rawValue: "claude"), .pinned("claude"))
        r.expectEqual(MenuBarMode(rawValue: "codex"), .pinned("codex"))
        r.expectEqual(MenuBarMode(rawValue: "opencode"), .pinned("opencode"))
        r.expectEqual(MenuBarMode(rawValue: "gemini"), .pinned("gemini"))
        r.expectEqual(MenuBarMode(rawValue: "desconocido"), .icon)
        r.expectEqual(MenuBarMode.icon.rawValue, "icon")
        r.expectEqual(MenuBarMode.auto.rawValue, "auto")
        r.expectEqual(MenuBarMode.pinned("opencode").rawValue, "opencode")
    }

    await r.test("MenuBarTint y renderer del label (plantilla vs ámbar/rojo)") {
        r.expectEqual(MenuBarTint(severity: .normal), .template)
        r.expectEqual(MenuBarTint(severity: .warning), .warning)
        r.expectEqual(MenuBarTint(severity: .critical), .critical)

        MenuBarImageRenderer.resetCache()
        let template = MenuBarImageRenderer.image(text: "CL 66%", tint: .template)
        r.expect(template.isTemplate, "el tinte normal debe ser template (se adapta al menú)")
        let warning = MenuBarImageRenderer.image(text: "CL 66%", tint: .warning)
        r.expectEqual(warning.isTemplate, false, "ámbar debe conservar el color (no template)")
        let critical = MenuBarImageRenderer.image(text: "CX 59%", tint: .critical)
        r.expectEqual(critical.isTemplate, false, "rojo debe conservar el color (no template)")
        r.expect(warning.size.width > 30 && warning.size.width < 140, "ancho inesperado: \(warning.size.width)")
        r.expect(abs(warning.size.height - 16) < 0.01, "alto inesperado: \(warning.size.height)")

        // Forzar el dibujo (drawingHandler) para validar que rasteriza sin fallar.
        var rect = NSRect(origin: .zero, size: warning.size)
        let cgImage = warning.cgImage(forProposedRect: &rect, context: nil, hints: nil)
        r.expectNotNil(cgImage, "el renderer debe producir un CGImage")
        // La caché devuelve la misma instancia para el mismo texto+tinte.
        r.expect(MenuBarImageRenderer.image(text: "CL 66%", tint: .warning) === warning, "la caché debe reutilizar la imagen")
    }
}
