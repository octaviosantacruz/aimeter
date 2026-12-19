import AppKit
import Foundation
import AIMeterCore

@MainActor
final class MockController: DaemonControlling {
    var token: String
    var error: Error?
    var ensureCalls = 0
    var stopCalls = 0

    init(token: String = "test-token", error: Error? = nil) {
        self.token = token
        self.error = error
    }

    func ensureRunning() async throws -> String {
        ensureCalls += 1
        if let error { throw error }
        return token
    }

    func stop() {
        stopCalls += 1
    }
}

final class MockClient: DaemonClientProtocol {
    var healthResult: Result<HealthResponse, Error> = .success(HealthResponse(ok: true, version: "0.1.0", pid: 4711))
    var usageResult: Result<UsageResponse, Error> = .failure(DaemonClientError.invalidResponse)
    var refreshResult: Result<UsageResponse, Error> = .failure(DaemonClientError.invalidResponse)
    var pairResult: Result<PairCodeResponse, Error> = .failure(DaemonClientError.invalidResponse)

    var refreshDelay: Duration = .zero
    var refreshStarted = false
    var healthCalls = 0
    var usageCalls = 0
    var refreshCalls = 0
    var pairCalls = 0
    var eventsCalls = 0
    var eventsStarted = false
    private var eventContinuations: [UUID: AsyncThrowingStream<UsageResponse, Error>.Continuation] = [:]

    func events(token: String) -> AsyncThrowingStream<UsageResponse, Error> {
        eventsCalls += 1
        let id = UUID()
        return AsyncThrowingStream { continuation in
            self.eventContinuations[id] = continuation
            self.eventsStarted = true
            continuation.onTermination = { [weak self] _ in
                self?.eventContinuations[id] = nil
            }
        }
    }

    /// Simula un push del daemon por SSE.
    func pushEvent(_ usage: UsageResponse) {
        for continuation in Array(eventContinuations.values) {
            continuation.yield(usage)
        }
    }

    func health() async throws -> HealthResponse {
        healthCalls += 1
        return try healthResult.get()
    }

    func usage(token: String) async throws -> UsageResponse {
        usageCalls += 1
        return try usageResult.get()
    }

    func refresh(token: String) async throws -> UsageResponse {
        refreshCalls += 1
        refreshStarted = true
        if refreshDelay > .zero {
            try? await Task.sleep(for: refreshDelay)
        }
        return try refreshResult.get()
    }

    func pairCode(token: String) async throws -> PairCodeResponse {
        pairCalls += 1
        return try pairResult.get()
    }
}

@MainActor
func runStoreChecks(_ r: CheckRunner) async {
    print("UsageStore")

    func makeDefaults() -> (UserDefaults, String) {
        let name = "aimeter.selfcheck.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: name)!
        defaults.removePersistentDomain(forName: name)
        return (defaults, name)
    }

    func makeStore(
        client: MockClient,
        controller: MockController,
        defaults: UserDefaults,
        pollInterval: Duration = .seconds(3600)
    ) -> UsageStore {
        UsageStore(
            client: client,
            controller: controller,
            defaults: defaults,
            minimumScanDisplay: .zero,
            pollInterval: pollInterval
        )
    }

    func bootstrapped(
        response: UsageResponse,
        defaults: UserDefaults,
        controller: MockController? = nil
    ) async -> (store: UsageStore, client: MockClient) {
        let controller = controller ?? MockController()
        let client = MockClient()
        client.refreshResult = .success(response)
        client.usageResult = .success(response)
        let store = makeStore(client: client, controller: controller, defaults: defaults)
        await store.bootstrap()
        return (store, client)
    }

    func variant(_ old: String, _ new: String) throws -> UsageResponse {
        let json = Fixtures.fullResponseJSON.replacingOccurrences(of: old, with: new)
        return try Fixtures.decode(UsageResponse.self, from: json)
    }

    /// SF Symbol esperado en modo Ícono según disponibilidad del sistema.
    func expectedGaugeSymbol(active: Bool) -> String {
        let preferred = active ? "gauge.with.dots.needle.50percent" : "gauge.with.dots.needle.0percent"
        return NSImage(systemSymbolName: preferred, accessibilityDescription: nil) != nil ? preferred : "gauge"
    }

    // MARK: - Arranque: health → scanning → refresh → ready

    await r.test("bootstrap: espera health, muestra Escaneando y publica tras POST /refresh") {
        let response = try Fixtures.fullResponse()
        let client = MockClient()
        client.refreshResult = .success(response)
        client.usageResult = .success(response)
        client.refreshDelay = .milliseconds(60)
        let controller = MockController(token: "tok")
        let (defaults, suite) = makeDefaults()
        defer { defaults.removePersistentDomain(forName: suite) }
        let store = makeStore(client: client, controller: controller, defaults: defaults)
        defer { store.shutdown() }

        // Default: modo Ícono (solo símbolo, sin texto ni color).
        r.expectEqual(store.phase, .starting)
        r.expectEqual(store.menuBarMode, .icon)
        r.expectEqual(store.menuBarModeDisplayName, "Ícono")
        r.expectEqual(store.menuBarModeShortName, "Ícono")
        r.expectEqual(store.menuBarLabelState.text, "", "en modo Ícono no hay texto en la barra")
        r.expectEqual(store.menuBarLabelState.severity, .normal, "en modo Ícono no hay colores de alerta")
        r.expectEqual(store.menuBarLabelState.isAuto, false)
        r.expectEqual(store.menuBarIconState.symbolName, expectedGaugeSymbol(active: false))
        r.expectEqual(store.menuBarIconState.dimmed, false)
        r.expectNil(store.response)
        r.expectNil(store.detailProviderID)

        let task = Task { await store.bootstrap() }
        var spins = 0
        while !client.refreshStarted && spins < 500 {
            await Task.yield()
            spins += 1
        }
        r.expect(client.refreshStarted, "POST /refresh no comenzó")

        // Mientras el refresh está en vuelo: ícono 0percent (scanning) y nada de no_data.
        r.expectEqual(store.phase, .scanning)
        r.expectNil(store.response, "no debe exponer placeholders antes del primer refresh")
        r.expectEqual(store.menuBarLabelState.text, "")
        r.expectEqual(store.menuBarIconState.symbolName, expectedGaugeSymbol(active: false))
        r.expect(store.menuBarIconState.accessibilityText.contains("escaneando"), "accesibilidad de escaneo")

        await task.value

        r.expectEqual(store.phase, .ready)
        r.expectEqual(controller.ensureCalls, 1, "primero debe esperar health")
        r.expectEqual(client.refreshCalls, 1, "un único POST /refresh inicial")
        r.expectEqual(client.usageCalls, 0, "el arranque no hace GET /usage")
        r.expectEqual(store.providers.count, 4)
        r.expectEqual(store.extensionConnected, true)
        r.expectEqual(store.daemonVersion, "0.1.0")
        r.expectEqual(store.daemonConnected, true)
        r.expectNil(store.detailProviderID, "la barra de detalle arranca cerrada")

        // Sigue en modo Ícono: gauge 50percent, conectado, sin texto ni color.
        r.expectEqual(store.menuBarMode, .icon)
        r.expectEqual(store.menuBarLabelState.text, "")
        r.expectEqual(store.menuBarIconState.symbolName, expectedGaugeSymbol(active: true))
        r.expectEqual(store.menuBarIconState.dimmed, false)
        r.expectEqual(store.menuBarIconState.accessibilityText, "AIMeter, conectado")

        // Auto (opt-in): ventana más alta entre todos: Codex 7d 66% (vs su 5h 58%, Claude 42%).
        store.setMenuBarMode(.auto)
        r.expectEqual(store.autoProvider?.providerId, "codex")
        r.expectEqual(store.activeProviderID, "codex")
        r.expectEqual(store.autoPeak?.providerId, "codex")
        r.expectEqual(store.autoPeak?.percent, 66.0)
        r.expectEqual(store.autoPeak?.window, "7d")
        r.expectEqual(store.menuBarLabelState.text, "CX 66%")
        r.expectEqual(store.menuBarLabelState.providerId, "codex")
        r.expectEqual(store.menuBarLabelState.severity, .normal)
        r.expectEqual(store.menuBarLabelState.isAuto, true)
        r.expect(store.menuBarLabelState.accessibilityText.contains("7d"), "accesibilidad debe indicar la ventana 7d")
        r.expectEqual(store.menuBarModeDisplayName, "Auto")
    }

    await r.test("si el daemon nunca responde health no hay refresh y queda failed") {
        let controller = MockController(error: DaemonControllerError.binaryNotFound)
        let client = MockClient()
        let (defaults, suite) = makeDefaults()
        defer { defaults.removePersistentDomain(forName: suite) }
        let store = makeStore(client: client, controller: controller, defaults: defaults)

        await store.bootstrap()

        r.expectEqual(client.refreshCalls, 0)
        r.expectEqual(store.phase, .failed("No se encontró el binario aimeterd junto a la app. Recompilá con `make app`."))
        // En modo Ícono (default) no hay "!" ni colores: ícono 0percent atenuado.
        r.expectEqual(store.menuBarMode, .icon)
        r.expectEqual(store.menuBarLabelState.text, "", "en modo Ícono no debe haber texto ni '!'")
        r.expectEqual(store.menuBarLabelState.severity, .normal, "en modo Ícono no hay colores de alerta")
        let failedIcon = store.menuBarIconState
        r.expectEqual(failedIcon.symbolName, expectedGaugeSymbol(active: false))
        r.expectEqual(failedIcon.dimmed, true)
        r.expect(failedIcon.accessibilityText.contains("sin conexión"), "accesibilidad debe indicar desconexión")
        r.expectNil(store.activeProviderID)
        r.expectNil(store.response)

        // En modo numérico (opt-in) el fallo sigue mostrando "!" en rojo.
        store.setMenuBarMode(.auto)
        r.expectEqual(store.menuBarLabelState.text, "!")
        r.expectEqual(store.menuBarLabelState.severity, .critical)
    }

    await r.test("bootstrap fallido se puede reintentar") {
        let response = try Fixtures.fullResponse()
        let client = MockClient()
        client.refreshResult = .failure(DaemonClientError.transport("Connection refused"))
        let controller = MockController()
        let (defaults, suite) = makeDefaults()
        defer { defaults.removePersistentDomain(forName: suite) }
        let store = makeStore(client: client, controller: controller, defaults: defaults)
        defer { store.shutdown() }

        await store.bootstrap()
        guard case .failed(let message) = store.phase else {
            r.expect(false, "esperaba phase .failed, tuve \(store.phase)")
            return
        }
        r.expect(message.contains("No se pudo conectar al daemon local"), "mensaje inesperado: \(message)")
        r.expectNil(store.response)

        client.refreshResult = .success(response)
        client.usageResult = .success(response)
        await store.retry()

        r.expectEqual(store.phase, .ready)
        r.expectEqual(client.refreshCalls, 2)
        r.expectNotNil(store.response)
        // Default Ícono: vuelve el gauge 50percent sin texto; Auto queda como opt-in.
        r.expectEqual(store.menuBarMode, .icon)
        r.expectEqual(store.menuBarLabelState.text, "")
        r.expectEqual(store.menuBarIconState.symbolName, expectedGaugeSymbol(active: true))
        r.expectEqual(store.menuBarIconState.dimmed, false)
        store.setMenuBarMode(.auto)
        r.expectEqual(store.menuBarLabelState.text, "CX 66%")
    }

    // MARK: - Barra de menú: Auto (más alto), fijar proveedor y persistencia

    await r.test("Auto elige el mayor uso y fijar un proveedor se persiste") {
        let response = try Fixtures.codexAndOpenCodeResponse()
        let (defaults, suite) = makeDefaults()
        defer { defaults.removePersistentDomain(forName: suite) }
        let controller = MockController()
        let first = await bootstrapped(response: response, defaults: defaults, controller: controller)
        let store = first.store
        defer { store.shutdown() }

        // Al arrancar sin preferencia, el modo por defecto es Ícono (sin texto).
        r.expectEqual(store.phase, .ready)
        r.expectEqual(store.providers.map(\.providerId), ["claude", "codex", "opencode"])
        r.expectEqual(store.menuBarMode, .icon)
        r.expectEqual(store.menuBarLabelState.text, "")

        // Auto (opt-in): Claude solo tokens, Codex 58/66 %, OpenCode tokens → Codex 7d 66 %.
        store.setMenuBarMode(.auto)
        r.expectEqual(store.providers[0].hasValidPercentages, false)
        r.expectEqual(store.autoProvider?.providerId, "codex")
        r.expectEqual(store.activeProviderID, "codex")
        r.expectEqual(store.menuBarLabelState.text, "CX 66%")
        r.expectEqual(store.menuBarLabelState.isAuto, true)

        // Fijar OpenCode (sin porcentajes): sigla + tokens de 5h formateados.
        store.setMenuBarMode(.pinned("opencode"))
        r.expectEqual(store.menuBarMode, .pinned("opencode"))
        r.expectEqual(store.activeProviderID, "opencode")
        r.expectEqual(store.menuBarLabelState.text, "OC 358.3M")
        r.expectEqual(store.menuBarLabelState.providerId, "opencode")
        r.expectEqual(store.menuBarLabelState.isAuto, false)
        r.expectEqual(store.menuBarModeDisplayName, "OpenCode")
        r.expectEqual(store.menuBarModeShortName, "OC")
        r.expectEqual(defaults.string(forKey: UsageStore.menuBarModeDefaultsKey), "opencode")
        r.expectEqual(store.autoPeak?.providerId, "codex", "Auto sigue siendo Codex aunque haya un fijo")

        // La elección persiste entre arranques del store.
        let second = await bootstrapped(response: response, defaults: defaults, controller: controller)
        let store2 = second.store
        defer { store2.shutdown() }
        r.expectEqual(store2.menuBarMode, .pinned("opencode"))
        r.expectEqual(store2.menuBarLabelState.text, "OC 358.3M")
        r.expectEqual(store2.menuBarModeDisplayName, "OpenCode")

        // Fijar Claude (solo tokens, 5M).
        store2.setMenuBarMode(.pinned("claude"))
        r.expectEqual(store2.menuBarLabelState.text, "CL 5M")
        r.expectEqual(store2.menuBarModeDisplayName, "Claude")

        // Volver a Auto.
        store2.setMenuBarMode(.auto)
        r.expectEqual(store2.menuBarMode, .auto)
        r.expectEqual(store2.menuBarModeShortName, "Auto")
        r.expectEqual(store2.menuBarLabelState.text, "CX 66%")
        r.expectEqual(defaults.string(forKey: UsageStore.menuBarModeDefaultsKey), "auto")

        // Volver al modo por defecto Ícono: sin texto y persiste "icon".
        store2.setMenuBarMode(.icon)
        r.expectEqual(store2.menuBarMode, .icon)
        r.expectEqual(store2.menuBarModeDisplayName, "Ícono")
        r.expectEqual(store2.menuBarModeShortName, "Ícono")
        r.expectEqual(store2.menuBarLabelState.text, "")
        r.expectEqual(store2.menuBarLabelState.severity, .normal)
        r.expectEqual(defaults.string(forKey: UsageStore.menuBarModeDefaultsKey), "icon")

        let third = await bootstrapped(response: response, defaults: defaults, controller: controller)
        let store3 = third.store
        defer { store3.shutdown() }
        r.expectEqual(store3.menuBarMode, .icon)
        r.expectEqual(store3.menuBarLabelState.text, "")
        r.expectEqual(store3.menuBarIconState.symbolName, expectedGaugeSymbol(active: true))
    }

    await r.test("valor persistido desconocido cae en Ícono y los conocidos se respetan") {
        let response = try Fixtures.fullResponse()
        let (defaults, suite) = makeDefaults()
        defer { defaults.removePersistentDomain(forName: suite) }
        let controller = MockController()

        // Default y valores desconocidos → Ícono.
        defaults.set("foo", forKey: UsageStore.menuBarModeDefaultsKey)
        let unknown = await bootstrapped(response: response, defaults: defaults, controller: controller)
        unknown.store.shutdown()
        r.expectEqual(unknown.store.menuBarMode, .icon)
        r.expectEqual(unknown.store.menuBarLabelState.text, "")

        defaults.set("icon", forKey: UsageStore.menuBarModeDefaultsKey)
        let icon = await bootstrapped(response: response, defaults: defaults, controller: controller)
        icon.store.shutdown()
        r.expectEqual(icon.store.menuBarMode, .icon)
        r.expectEqual(icon.store.menuBarLabelState.text, "")

        // "auto" y un proveedor conocido se respetan.
        defaults.set("auto", forKey: UsageStore.menuBarModeDefaultsKey)
        let auto = await bootstrapped(response: response, defaults: defaults, controller: controller)
        auto.store.shutdown()
        r.expectEqual(auto.store.menuBarMode, .auto)
        r.expectEqual(auto.store.menuBarLabelState.text, "CX 66%")

        defaults.set("claude", forKey: UsageStore.menuBarModeDefaultsKey)
        let known = await bootstrapped(response: response, defaults: defaults, controller: controller)
        defer { known.store.shutdown() }
        r.expectEqual(known.store.menuBarMode, .pinned("claude"))
        r.expectEqual(known.store.menuBarLabelState.text, "CL 42%")
        r.expectEqual(known.store.menuBarModeDisplayName, "Claude")
    }

    await r.test("Auto muestra la ventana más alta y el color coincide con ese valor") {
        let (defaults, suite) = makeDefaults()
        defer { defaults.removePersistentDomain(forName: suite) }
        let controller = MockController()

        // Caso real: Claude 35/81, Codex 61/67, OpenCode tokens, Gemini 26.46/97.26.
        let real = await bootstrapped(response: try Fixtures.realWindowsResponse(), defaults: defaults, controller: controller)
        defer { real.store.shutdown() }
        // Arranca en modo Ícono (sin texto); Auto es opt-in.
        r.expectEqual(real.store.menuBarMode, .icon)
        r.expectEqual(real.store.menuBarLabelState.text, "")
        real.store.setMenuBarMode(.auto)
        r.expectEqual(real.store.autoPeak?.providerId, "gemini")
        r.expectEqual(real.store.autoPeak?.window, "7d")
        r.expectEqual(real.store.autoPeak?.percent, 97.2615484148264)
        r.expectEqual(real.store.menuBarLabelState.text, "GM 97%")
        r.expectEqual(real.store.menuBarLabelState.providerId, "gemini")
        r.expectEqual(real.store.menuBarLabelState.severity, .critical, "97% debe ser rojo")
        r.expect(real.store.menuBarLabelState.accessibilityText.contains("7d"), "accesibilidad debe indicar 7d")

        // Fijar Codex (5h 61 %): muestra CX 61% y el color es normal (61 < 80),
        // aunque Gemini 7d siga en 97 %.
        real.store.setMenuBarMode(.pinned("codex"))
        r.expectEqual(real.store.menuBarLabelState.text, "CX 61%")
        r.expectEqual(real.store.menuBarLabelState.severity, .normal, "el color depende del valor mostrado")

        // Fijar Claude (5h 35 %): CL 35%, normal (su 7d 81 % no pinta el label).
        real.store.setMenuBarMode(.pinned("claude"))
        r.expectEqual(real.store.menuBarLabelState.text, "CL 35%")
        r.expectEqual(real.store.menuBarLabelState.severity, .normal)

        // Fijar Gemini: muestra su 5h (26 %), normal; su 7d 97 % no lo pinta de rojo.
        real.store.setMenuBarMode(.pinned("gemini"))
        r.expectEqual(real.store.menuBarLabelState.text, "GM 26%")
        r.expectEqual(real.store.menuBarLabelState.severity, .normal)

        // Volver a Auto: GM 97% rojo otra vez.
        real.store.setMenuBarMode(.auto)
        r.expectEqual(real.store.menuBarLabelState.text, "GM 97%")
        r.expectEqual(real.store.menuBarLabelState.severity, .critical)

        // Umbral ámbar: si la ventana más alta es 85 %, Auto muestra GM 85% ámbar.
        let amberJSON = Fixtures.realWindowsJSON.replacingOccurrences(of: "97.2615484148264", with: "85.0")
        let amber = await bootstrapped(response: try Fixtures.decode(UsageResponse.self, from: amberJSON), defaults: defaults, controller: controller)
        defer { amber.store.shutdown() }
        amber.store.setMenuBarMode(.auto)
        r.expectEqual(amber.store.menuBarLabelState.text, "GM 85%")
        r.expectEqual(amber.store.menuBarLabelState.providerId, "gemini")
        r.expectEqual(amber.store.menuBarLabelState.severity, .warning)
        amber.store.setMenuBarMode(.pinned("codex"))
        r.expectEqual(amber.store.menuBarLabelState.text, "CX 61%")
        r.expectEqual(amber.store.menuBarLabelState.severity, .normal)
        amber.store.setMenuBarMode(.auto) // los próximos stores comparten defaults

        // Si la ventana más alta es de Claude (Codex 20/22, Claude 42/31), Auto = CL 42%.
        let claudeJSON = Fixtures.fullResponseJSON
            .replacingOccurrences(of: "58.0", with: "20.0")
            .replacingOccurrences(of: "66.0", with: "22.0")
        let claudeWins = await bootstrapped(response: try Fixtures.decode(UsageResponse.self, from: claudeJSON), defaults: defaults, controller: controller)
        defer { claudeWins.store.shutdown() }
        claudeWins.store.setMenuBarMode(.auto)
        r.expectEqual(claudeWins.store.autoPeak?.providerId, "claude")
        r.expectEqual(claudeWins.store.autoPeak?.window, "5h")
        r.expectEqual(claudeWins.store.menuBarLabelState.text, "CL 42%")
        r.expectEqual(claudeWins.store.menuBarLabelState.severity, .normal)

        // Empate en 42 % (Claude 35/31, Codex 42/42, Gemini 26.46/42):
        // gana Codex 5h por orden de proveedor y 5h antes que 7d.
        let tieJSON = Fixtures.realWindowsJSON
            .replacingOccurrences(of: "81.0", with: "31.0")
            .replacingOccurrences(of: "61.0", with: "42.0")
            .replacingOccurrences(of: "67.0", with: "42.0")
            .replacingOccurrences(of: "97.2615484148264", with: "42.0")
        let tie = await bootstrapped(response: try Fixtures.decode(UsageResponse.self, from: tieJSON), defaults: defaults, controller: controller)
        defer { tie.store.shutdown() }
        tie.store.setMenuBarMode(.auto)
        r.expectEqual(tie.store.autoPeak?.providerId, "codex")
        r.expectEqual(tie.store.autoPeak?.window, "5h")
        r.expectEqual(tie.store.menuBarLabelState.text, "CX 42%")
        r.expectEqual(tie.store.menuBarLabelState.severity, .normal)
    }

    await r.test("OpenCode Go: Auto considera la ventana 30d y el color usa el entero mostrado") {
        let (defaults, suite) = makeDefaults()
        defer { defaults.removePersistentDomain(forName: suite) }
        let controller = MockController()

        let boot = await bootstrapped(response: try Fixtures.monthlyPeakResponse(), defaults: defaults, controller: controller)
        let store = boot.store
        defer { store.shutdown() }
        r.expectEqual(store.menuBarMode, .icon) // default
        store.setMenuBarMode(.auto)
        r.expectEqual(store.autoPeak?.providerId, "opencode")
        r.expectEqual(store.autoPeak?.window, "30d")
        r.expectEqual(store.autoPeak?.percent, 85.0)
        r.expectEqual(store.menuBarLabelState.text, "OC 85%")
        r.expectEqual(store.menuBarLabelState.severity, .warning)
        r.expect(store.menuBarLabelState.accessibilityText.contains("30d"), "accesibilidad debe indicar 30d")

        // Fijado: sigue mostrando 5h (15 %) con color normal.
        store.setMenuBarMode(.pinned("opencode"))
        r.expectEqual(store.menuBarLabelState.text, "OC 15%")
        r.expectEqual(store.menuBarLabelState.severity, .normal)
        store.setMenuBarMode(.auto)

        // Mensual 94.6 se muestra como 95 % → debe ser rojo (umbral sobre el entero mostrado).
        let redJSON = Fixtures.monthlyPeakJSON.replacingOccurrences(of: "\"pct\": 85.0", with: "\"pct\": 94.6")
        let red = await bootstrapped(response: try Fixtures.decode(UsageResponse.self, from: redJSON), defaults: defaults, controller: controller)
        defer { red.store.shutdown() }
        red.store.setMenuBarMode(.auto)
        r.expectEqual(red.store.autoPeak?.window, "30d")
        r.expectEqual(red.store.autoPeak?.percent, 94.6)
        r.expectEqual(red.store.menuBarLabelState.text, "OC 95%")
        r.expectEqual(red.store.menuBarLabelState.severity, .critical)
    }

    await r.test("cambios visibles disparan pulso por proveedor (y los datos iguales no)") {
        let response = try Fixtures.fullResponse()
        let (defaults, suite) = makeDefaults()
        defer { defaults.removePersistentDomain(forName: suite) }
        let boot = await bootstrapped(response: response, defaults: defaults)
        let store = boot.store
        let client = boot.client
        defer { store.shutdown() }

        // El arranque inicial no pulsa ninguna fila.
        r.expectEqual(store.dataRevision, 0)
        r.expect(store.updatePulse.isEmpty, "el primer apply no debe disparar pulsos")
        r.expectNotNil(store.lastUpdateAt)

        var spins = 0
        while !client.eventsStarted && spins < 500 {
            await Task.yield()
            spins += 1
        }
        r.expect(client.eventsStarted, "el stream SSE debe estar abierto")

        // Cambia solo Codex 5h (58 → 96.1): pulsa Codex y nadie más.
        let updated = try variant("58.0", "96.1")
        client.pushEvent(updated)
        var deadline = ContinuousClock.now + .seconds(1)
        while store.providers.first(where: { $0.providerId == "codex" })?.shortPct != 96.1 && ContinuousClock.now < deadline {
            await Task.yield()
            try? await Task.sleep(for: .milliseconds(5))
        }
        r.expectEqual(store.providers.first(where: { $0.providerId == "codex" })?.shortPct, 96.1)
        r.expectEqual(store.updatePulse["codex"], 1)
        r.expectEqual(store.updatePulse["claude"] ?? 0, 0)
        r.expectEqual(store.dataRevision, 1)
        r.expectNotNil(store.lastChangeAt)

        // Un refresh con exactamente los mismos datos visibles no vuelve a pulsar.
        client.refreshResult = .success(updated)
        await store.refreshNow()
        r.expectEqual(store.updatePulse["codex"], 1)
        r.expectEqual(store.dataRevision, 1)

        // Un cambio solo en monthly_window (OpenCode 30d) también pulsa su fila.
        let monthlyDefaults = makeDefaults()
        defer { monthlyDefaults.0.removePersistentDomain(forName: monthlyDefaults.1) }
        let monthlyBoot = await bootstrapped(response: try Fixtures.monthlyPeakResponse(), defaults: monthlyDefaults.0)
        let monthlyStore = monthlyBoot.store
        let monthlyClient = monthlyBoot.client
        defer { monthlyStore.shutdown() }
        deadline = ContinuousClock.now + .seconds(1)
        while !monthlyClient.eventsStarted && ContinuousClock.now < deadline {
            await Task.yield()
        }
        let monthlyChanged = try Fixtures.decode(
            UsageResponse.self,
            from: Fixtures.monthlyPeakJSON.replacingOccurrences(of: "\"pct\": 85.0", with: "\"pct\": 40.0")
        )
        monthlyClient.pushEvent(monthlyChanged)
        deadline = ContinuousClock.now + .seconds(1)
        while monthlyStore.providers.first(where: { $0.providerId == "opencode" })?.monthlyPct != 40.0 && ContinuousClock.now < deadline {
            await Task.yield()
            try? await Task.sleep(for: .milliseconds(5))
        }
        r.expectEqual(monthlyStore.providers.first(where: { $0.providerId == "opencode" })?.monthlyPct, 40.0)
        r.expectEqual(monthlyStore.updatePulse["opencode"], 1)
        r.expectEqual(monthlyStore.dataRevision, 1)
    }

    // MARK: - Tiempo real: push por SSE

    await r.test("SSE en tiempo real: los eventos actualizan el store sin refresh ni polling") {
        let response = try Fixtures.fullResponse()
        let (defaults, suite) = makeDefaults()
        defer { defaults.removePersistentDomain(forName: suite) }
        let boot = await bootstrapped(response: response, defaults: defaults)
        let store = boot.store
        let client = boot.client
        defer { store.shutdown() }
        // Los números en la barra son opt-in: activamos Auto para verlos en el label.
        store.setMenuBarMode(.auto)

        // El stream SSE se abre solo tras el bootstrap.
        var spins = 0
        while !client.eventsStarted && spins < 500 {
            await Task.yield()
            spins += 1
        }
        r.expect(client.eventsStarted, "el store debe suscribirse a /events al quedar listo")
        r.expectEqual(client.eventsCalls, 1)
        r.expectEqual(client.refreshCalls, 1)
        r.expectEqual(client.usageCalls, 0)

        // Llega un push con Codex al 96.1 % → el estado cambia al instante.
        client.pushEvent(try variant("58.0", "96.1"))
        var deadline = ContinuousClock.now + .seconds(1)
        while store.menuBarLabelState.text != "CX 96%" && ContinuousClock.now < deadline {
            await Task.yield()
            try? await Task.sleep(for: .milliseconds(5))
        }
        r.expectEqual(store.menuBarLabelState.text, "CX 96%")
        r.expectEqual(store.menuBarLabelState.severity, .critical)
        r.expectEqual(store.activeProvider?.shortPct, 96.1)
        r.expectEqual(client.refreshCalls, 1, "el push no requiere POST /refresh")
        r.expectEqual(client.usageCalls, 0, "el push no requiere GET /usage")

        // Otro push (85 %) actualiza de nuevo sin intervención.
        client.pushEvent(try variant("58.0", "85.0"))
        deadline = ContinuousClock.now + .seconds(1)
        while store.menuBarLabelState.text != "CX 85%" && ContinuousClock.now < deadline {
            await Task.yield()
            try? await Task.sleep(for: .milliseconds(5))
        }
        r.expectEqual(store.menuBarLabelState.text, "CX 85%")
        r.expectEqual(store.menuBarLabelState.severity, .warning)

        // Tercer push con el caso real (Gemini 7d 97.26 %) → Auto = GM 97% rojo.
        client.pushEvent(try Fixtures.realWindowsResponse())
        deadline = ContinuousClock.now + .seconds(1)
        while store.menuBarLabelState.text != "GM 97%" && ContinuousClock.now < deadline {
            await Task.yield()
            try? await Task.sleep(for: .milliseconds(5))
        }
        r.expectEqual(store.menuBarLabelState.text, "GM 97%")
        r.expectEqual(store.menuBarLabelState.providerId, "gemini")
        r.expectEqual(store.menuBarLabelState.severity, .critical)
    }

    // MARK: - Detalle plegable debajo de la grilla

    await r.test("clic en tarjeta abre/cierra la barra de detalle sin ocultar la grilla") {
        let response = try Fixtures.fullResponse()
        let (defaults, suite) = makeDefaults()
        defer { defaults.removePersistentDomain(forName: suite) }
        let boot = await bootstrapped(response: response, defaults: defaults)
        let store = boot.store
        let client = boot.client
        defer { store.shutdown() }

        r.expectNil(store.detailProviderID)
        r.expectNil(store.detailProvider)

        store.toggleDetail("opencode")
        r.expectEqual(store.detailProviderID, "opencode")
        r.expectEqual(store.detailProvider?.providerId, "opencode")
        r.expectEqual(store.detailProvider?.confidenceDisplay, "Sin porcentaje")
        r.expectEqual(store.detailProvider?.shortTokens, 358_254_418)
        r.expectEqual(store.providers.count, 4, "las 4 tarjetas siguen visibles")

        // Clic en otra tarjeta cambia el detalle; clic en la misma lo cierra.
        store.toggleDetail("claude")
        r.expectEqual(store.detailProviderID, "claude")
        r.expectEqual(store.detailProvider?.snapshots.count, 2)
        store.toggleDetail("claude")
        r.expectNil(store.detailProviderID)
        r.expectNil(store.detailProvider)

        store.toggleDetail("gemini")
        store.closeDetail()
        r.expectNil(store.detailProviderID)

        // Si el proveedor elegido desaparece de la respuesta, el detalle se cierra.
        store.toggleDetail("gemini")
        r.expectEqual(store.detailProviderID, "gemini")
        let subset = try Fixtures.codexAndOpenCodeResponse()
        client.usageResult = .success(subset)
        client.refreshResult = .success(subset)
        await store.refreshNow()
        r.expectNil(store.detailProviderID, "si el proveedor ya no está, se cierra el detalle")
        r.expectEqual(store.providers.count, 3)
    }

    // MARK: - Refresh manual, apertura del popover y polling

    await r.test("refresh manual y throttling al abrir el popover") {
        let response = try Fixtures.fullResponse()
        let (defaults, suite) = makeDefaults()
        defer { defaults.removePersistentDomain(forName: suite) }
        let boot = await bootstrapped(response: response, defaults: defaults)
        let store = boot.store
        let client = boot.client
        defer { store.shutdown() }

        r.expectEqual(client.refreshCalls, 1)

        // Abrir el popover justo después del arranque no dispara otro refresh.
        await store.handlePopoverAppear()
        r.expectEqual(client.refreshCalls, 1)

        // Botón de refresh manual: POST /refresh y mantiene phase .ready.
        await store.refreshNow()
        r.expectEqual(client.refreshCalls, 2)
        r.expectEqual(store.phase, .ready)
        r.expectEqual(store.isRefreshing, false)
    }

    await r.test("refresh fallido conserva los últimos datos y muestra toast") {
        let response = try Fixtures.fullResponse()
        let (defaults, suite) = makeDefaults()
        defer { defaults.removePersistentDomain(forName: suite) }
        let boot = await bootstrapped(response: response, defaults: defaults)
        let store = boot.store
        let client = boot.client
        defer { store.shutdown() }

        r.expectNotNil(store.response)
        r.expectEqual(store.menuBarMode, .icon) // default
        r.expectEqual(store.menuBarLabelState.text, "")

        client.refreshResult = .failure(DaemonClientError.http(status: 500, code: "internal_error", message: "fallo simulado"))
        await store.refreshNow()

        r.expectEqual(store.phase, .ready, "un error de refresh no debe borrar los datos")
        r.expectNotNil(store.response)
        r.expectEqual(store.lastRefreshError, "fallo simulado (internal_error)")
        r.expectEqual(store.daemonConnected, false)
        r.expectEqual(store.toastMessage, "No se pudo actualizar: fallo simulado (internal_error)")
        // Modo Ícono: sin texto ni colores; ícono 0percent atenuado por desconexión.
        r.expectEqual(store.menuBarLabelState.text, "", "en modo Ícono no hay texto")
        r.expectEqual(store.menuBarLabelState.severity, .normal)
        r.expectEqual(store.menuBarIconState.symbolName, expectedGaugeSymbol(active: false))
        r.expectEqual(store.menuBarIconState.dimmed, true)
        r.expect(store.menuBarIconState.accessibilityText.contains("sin conexión"), "accesibilidad de desconexión")

        // En modo Auto (opt-in) el label numérico mantiene los últimos datos.
        store.setMenuBarMode(.auto)
        r.expectEqual(store.menuBarLabelState.text, "CX 66%", "el label mantiene los últimos datos")
        store.setMenuBarMode(.icon)

        // El siguiente refresh exitoso limpia el estado de error.
        client.refreshResult = .success(response)
        await store.refreshNow()
        r.expectNil(store.lastRefreshError)
        r.expectEqual(store.daemonConnected, true)
        r.expectEqual(store.menuBarIconState.symbolName, expectedGaugeSymbol(active: true))
        r.expectEqual(store.menuBarIconState.dimmed, false)
    }

    await r.test("el polling usa GET /usage y no fuerza refresh") {
        let response = try Fixtures.fullResponse()
        let client = MockClient()
        client.refreshResult = .success(response)
        client.usageResult = .success(response)
        let controller = MockController()
        let (defaults, suite) = makeDefaults()
        defer { defaults.removePersistentDomain(forName: suite) }
        let store = makeStore(client: client, controller: controller, defaults: defaults, pollInterval: .milliseconds(25))
        defer { store.shutdown() }

        await store.bootstrap()
        let deadline = ContinuousClock.now + .seconds(1.5)
        while client.usageCalls < 1 && ContinuousClock.now < deadline {
            try? await Task.sleep(for: .milliseconds(15))
        }

        r.expect(client.usageCalls >= 1, "el polling no llamó a GET /usage")
        r.expectEqual(client.refreshCalls, 1, "el polling no debe disparar POST /refresh")
        r.expectEqual(store.phase, .ready)
    }

    await r.test("shutdown detiene el controller y el polling") {
        let response = try Fixtures.fullResponse()
        let (defaults, suite) = makeDefaults()
        defer { defaults.removePersistentDomain(forName: suite) }
        let controller = MockController()
        let boot = await bootstrapped(response: response, defaults: defaults, controller: controller)
        let store = boot.store

        store.shutdown()
        r.expectEqual(controller.stopCalls, 1)
    }

    // Chequeo opcional de integración contra un daemon real (no corre por defecto):
    //   AIMETER_LIVE_URL=http://127.0.0.1:48123 AIMETER_LIVE_TOKEN=$(cat token) \
    //     swift run AIMeterCoreSelfCheck
    if let liveURL = ProcessInfo.processInfo.environment["AIMETER_LIVE_URL"],
       let liveToken = ProcessInfo.processInfo.environment["AIMETER_LIVE_TOKEN"],
       let url = URL(string: liveURL) {
        print("Integración en vivo")
        await r.test("DaemonClient.events contra el daemon real (SSE)") {
            let client = DaemonClient(baseURL: url)
            let stream = client.events(token: liveToken)
            let first: UsageResponse? = await withTaskGroup(of: UsageResponse?.self) { group in
                group.addTask {
                    do {
                        for try await usage in stream { return usage }
                    } catch {
                        return nil
                    }
                    return nil
                }
                group.addTask {
                    try? await Task.sleep(for: .seconds(4))
                    return nil
                }
                let value = await group.next() ?? nil
                group.cancelAll()
                return value
            }
            guard let first else {
                r.expect(false, "no llegó ningún evento SSE en 4 s")
                return
            }
            r.expectEqual(first.schemaVersion, 1)
            r.expectEqual(first.providers.map(\.providerId), ["claude", "codex", "opencode", "gemini"])
            r.expectEqual(first.daemon.scanIntervalSeconds, 1)
        }
    }
}
