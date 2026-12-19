import AppKit
import Foundation
import Observation

/// Estado observable de la app: arranque del daemon, refresh inicial, polling
/// cada 30 s y selección del proveedor principal.
@MainActor
@Observable
package final class UsageStore {
    package enum Phase: Equatable {
        case starting
        case scanning
        case ready
        case failed(String)
    }

    package static let shared = UsageStore()
    package static let menuBarModeDefaultsKey = "menuBarMode"

    // MARK: Estado observable

    package private(set) var phase: Phase = .starting
    package private(set) var response: UsageResponse?
    package private(set) var isRefreshing = false
    package private(set) var isConnectingBrowser = false
    package private(set) var toastMessage: String?
    package private(set) var lastRefreshError: String?
    /// Modo de la barra de menú: Auto (por defecto) o un proveedor fijado.
    package private(set) var menuBarMode: MenuBarMode
    /// Proveedor con la barra de detalle abierta debajo de la grilla (o nil).
    package private(set) var detailProviderID: String?
    /// Contador por proveedor que se incrementa cuando cambian datos visibles
    /// (porcentajes, tokens, plan, reset, estado o detalle). Lo usa la fila
    /// para animar un pulso de actualización.
    package private(set) var updatePulse: [String: Int] = [:]
    /// Se incrementa ante cualquier cambio visible de algún proveedor; lo usa
    /// el footer para animar el indicador de datos en vivo.
    package private(set) var dataRevision = 0
    /// Momento local del último cambio visible (o nil si aún no hubo cambios).
    package private(set) var lastChangeAt: Date?

    // MARK: Dependencias

    private let client: DaemonClientProtocol
    private let controller: DaemonControlling
    private let defaults: UserDefaults
    private let minimumScanDisplay: Duration
    private let pollInterval: Duration
    private let previewMode: Bool

    private var token: String?
    private var pollTask: Task<Void, Never>?
    private var eventsTask: Task<Void, Never>?
    private var toastTask: Task<Void, Never>?
    private var bootstrapTask: Task<Void, Never>?
    private var lastRefreshAt: Date?
    private var didStart = false

    package init(
        client: DaemonClientProtocol? = nil,
        controller: DaemonControlling? = nil,
        defaults: UserDefaults = .standard,
        minimumScanDisplay: Duration = .milliseconds(900),
        pollInterval: Duration = .seconds(30)
    ) {
        self.client = client ?? DaemonClient()
        self.controller = controller ?? DaemonController()
        self.defaults = defaults
        self.minimumScanDisplay = minimumScanDisplay
        self.pollInterval = pollInterval
        self.previewMode = false
        self.menuBarMode = MenuBarMode(rawValue: defaults.string(forKey: Self.menuBarModeDefaultsKey))
    }

    /// Solo para snapshots de layout (AIMeterSnapshot): arranca en .ready con
    /// una respuesta ya cargada, sin tocar red ni daemon.
    package init(
        previewResponse: UsageResponse,
        detailProviderID: String? = nil,
        menuBarMode: MenuBarMode = .icon
    ) {
        self.client = DaemonClient()
        self.controller = DaemonController()
        self.defaults = .standard
        self.minimumScanDisplay = .zero
        self.pollInterval = .seconds(3600)
        self.previewMode = true
        self.menuBarMode = menuBarMode
        self.detailProviderID = detailProviderID
        self.response = previewResponse
        self.phase = .ready
    }

    // MARK: Ciclo de vida

    /// Lo llama AppDelegate al terminar el lanzamiento de la app.
    package func start() {
        guard !didStart else { return }
        didStart = true
        bootstrapTask?.cancel()
        bootstrapTask = Task { [weak self] in
            await self?.bootstrap()
        }
    }

    /// Espera a que /health responda, dispara POST /refresh una vez y recién
    /// entonces pasa a .ready (evita flashear los placeholders no_data).
    package func bootstrap() async {
        pollTask?.cancel()
        pollTask = nil
        eventsTask?.cancel()
        eventsTask = nil
        token = nil
        lastRefreshError = nil
        phase = .starting

        do {
            // 1. Esperar health (y lanzar aimeterd embebido si hace falta).
            let token = try await controller.ensureRunning()
            if Task.isCancelled { return }
            self.token = token

            // 2. Primer scan: la UI muestra "Escaneando…" al menos ~0.9 s.
            phase = .scanning
            let scanStart = ContinuousClock.now
            let fresh = try await client.refresh(token: token)
            if Task.isCancelled { return }

            let elapsed = scanStart.duration(to: ContinuousClock.now)
            if elapsed < minimumScanDisplay {
                try? await Task.sleep(for: minimumScanDisplay - elapsed)
            }
            if Task.isCancelled { return }

            apply(fresh)
            lastRefreshAt = Date()
            lastRefreshError = nil
            phase = .ready
            startPolling()
            startEventStream()
        } catch is CancellationError {
            return
        } catch {
            if Task.isCancelled { return }
            phase = .failed(Self.message(for: error))
        }
    }

    /// Reintento manual desde la vista de error.
    package func retry() async {
        bootstrapTask?.cancel()
        bootstrapTask = nil
        await bootstrap()
    }

    /// Corta polling y termina el daemon si lo lanzamos nosotros.
    package func shutdown() {
        bootstrapTask?.cancel()
        bootstrapTask = nil
        pollTask?.cancel()
        pollTask = nil
        eventsTask?.cancel()
        eventsTask = nil
        toastTask?.cancel()
        toastTask = nil
        controller.stop()
    }

    // MARK: Refresh y polling

    /// Se llama al abrir el popover: refresca salvo que el último refresh haya
    /// sido hace menos de 3 s (p. ej. justo después del arranque).
    package func handlePopoverAppear() async {
        guard !previewMode else { return }
        guard phase == .ready else { return }
        if let last = lastRefreshAt, Date().timeIntervalSince(last) < 3 { return }
        await refreshNow()
    }

    /// POST /api/v1/refresh (botón manual y apertura del popover).
    package func refreshNow() async {
        guard !previewMode, !isRefreshing, phase == .ready else { return }
        isRefreshing = true
        defer { isRefreshing = false }

        do {
            let token = try await currentToken()
            let fresh = try await client.refresh(token: token)
            apply(fresh)
            lastRefreshError = nil
            lastRefreshAt = Date()
        } catch is CancellationError {
            return
        } catch {
            token = nil
            lastRefreshError = Self.message(for: error)
            if case DaemonClientError.transport = error {
                // El daemon pudo haberse caído: rearranque completo (health → refresh).
                await bootstrap()
                return
            }
            showToast("No se pudo actualizar: \(Self.message(for: error))")
        }
    }

    /// Stream SSE (GET /api/v1/events): el daemon empuja el estado apenas
    /// cambia algo (logs locales en ~1 s, ingest web, cuota de agy, heartbeat).
    /// Si la conexión se corta, se reintenta cada 2 s reusando ensureRunning
    /// (que relanza el daemon si hace falta).
    private func startEventStream() {
        guard eventsTask == nil else { return }
        eventsTask = Task { [weak self] in
            while !Task.isCancelled {
                guard let self else { return }
                do {
                    let token = try await self.currentToken()
                    if Task.isCancelled { return }
                    let stream = self.client.events(token: token)
                    for try await update in stream {
                        if Task.isCancelled { return }
                        self.apply(update)
                        self.lastRefreshError = nil
                    }
                    if Task.isCancelled { return }
                    try? await Task.sleep(for: .seconds(2))
                } catch is CancellationError {
                    return
                } catch {
                    if Task.isCancelled { return }
                    self.token = nil
                    self.lastRefreshError = Self.message(for: error)
                    try? await Task.sleep(for: .seconds(2))
                }
            }
        }
    }

    private func startPolling() {
        guard pollTask == nil else { return }
        let interval = pollInterval
        pollTask = Task { [weak self] in
            while !Task.isCancelled {
                do {
                    try await Task.sleep(for: interval)
                } catch {
                    return
                }
                if Task.isCancelled { return }
                guard let self else { return }
                await self.pollOnce()
            }
        }
    }

    /// GET /api/v1/usage cada 30 s (liviano, sin forzar scan).
    private func pollOnce() async {
        guard phase == .ready else { return }
        do {
            let token = try await currentToken()
            let fresh = try await client.usage(token: token)
            apply(fresh)
            lastRefreshError = nil
        } catch is CancellationError {
            return
        } catch {
            token = nil
            lastRefreshError = Self.message(for: error)
        }
    }

    private func currentToken() async throws -> String {
        if let token, !token.isEmpty { return token }
        let fresh = try await controller.ensureRunning()
        token = fresh
        return fresh
    }

    private func apply(_ new: UsageResponse) {
        if phase == .ready, let current = response, new.generatedAt < current.generatedAt {
            return
        }
        let previous = response
        let changed = previous.map { Self.changedProviderIDs(from: $0.providers, to: new.providers) } ?? []
        response = new
        if previous != nil {
            for id in changed {
                updatePulse[id, default: 0] += 1
            }
            if !changed.isEmpty {
                dataRevision += 1
                lastChangeAt = Date()
            }
        } else {
            lastChangeAt = new.generatedAt
        }
        if let detailProviderID, !new.providers.contains(where: { $0.providerId == detailProviderID }) {
            self.detailProviderID = nil
        }
    }

    /// Fecha que muestra el footer ("hace X"): último cambio visible o, si aún
    /// no hubo cambios, el generated_at del daemon.
    package var lastUpdateAt: Date? {
        lastChangeAt ?? response?.generatedAt
    }

    /// IDs de proveedores cuyo estado visible cambió. Ignora `updated_at` y
    /// `reset_in_seconds` (se recalculan en cada scan y no son cambios de datos).
    private static func changedProviderIDs(from old: [ProviderUsage], to new: [ProviderUsage]) -> Set<String> {
        var oldByID: [String: ProviderUsage] = [:]
        oldByID.reserveCapacity(old.count)
        for provider in old {
            oldByID[provider.providerId] = provider
        }
        var changed = Set<String>()
        for provider in new {
            guard let previous = oldByID[provider.providerId] else {
                changed.insert(provider.providerId)
                continue
            }
            if displaySignature(previous) != displaySignature(provider) {
                changed.insert(provider.providerId)
            }
        }
        return changed
    }

    private static func displaySignature(_ provider: ProviderUsage) -> String {
        func window(_ w: WindowUsage?) -> String {
            guard let w else { return "-" }
            let pct = w.pct.map { String($0) } ?? "n"
            let reset = w.resetsAt.map { String($0.timeIntervalSince1970) } ?? "-"
            return "\(pct)@\(w.windowSeconds)@\(reset)"
        }
        let tokens = provider.tokens.map { "\($0.shortWindow)/\($0.longWindow)" } ?? "-"
        let error = provider.error.map { "\($0.code):\($0.message)" } ?? "-"
        let shortPct = provider.shortWindowPct.map { String($0) } ?? "-"
        let longPct = provider.longWindowPct.map { String($0) } ?? "-"
        let tokensUsed = provider.tokensUsed.map { String($0) } ?? "-"
        return [
            provider.status,
            provider.source,
            provider.sources.joined(separator: ","),
            provider.confidence,
            provider.plan,
            window(provider.shortWindow),
            window(provider.longWindow),
            window(provider.monthlyWindow),
            shortPct,
            longPct,
            tokensUsed,
            tokens,
            provider.snapshots.map { $0.detail ?? "-" }.joined(separator: ","),
            error
        ].joined(separator: "|")
    }

    // MARK: Pairing con la extensión

    /// Pide un código efímero y abre /pair en el navegador por defecto.
    package func connectBrowser() async {
        guard !isConnectingBrowser else { return }
        isConnectingBrowser = true
        defer { isConnectingBrowser = false }

        do {
            let token = try await currentToken()
            let pair = try await client.pairCode(token: token)
            guard let url = URL(string: pair.pairUrl) else {
                throw DaemonClientError.invalidResponse
            }
            NSWorkspace.shared.open(url)
            showToast("Se abrió el navegador para vincular la extensión (el código vence en 2 min)")
        } catch is CancellationError {
            return
        } catch {
            showToast("No se pudo iniciar la vinculación: \(Self.message(for: error))")
        }
    }

    package func showToast(_ message: String, duration: Duration = .seconds(4)) {
        toastMessage = message
        toastTask?.cancel()
        toastTask = Task { [weak self] in
            do {
                try await Task.sleep(for: duration)
            } catch {
                return
            }
            self?.toastMessage = nil
        }
    }

    package func dismissToast() {
        toastTask?.cancel()
        toastTask = nil
        toastMessage = nil
    }

    // MARK: Lista de proveedores, detalle y barra de menú

    package var providers: [ProviderUsage] { response?.providers ?? [] }

    /// Ventana con mayor porcentaje entre TODOS los proveedores (5h, 7d y 30d).
    /// Es la que muestra la barra de menú en modo Auto; el color se calcula
    /// sobre este mismo valor, así valor y color siempre coinciden.
    /// Desempate: orden del daemon, y dentro de cada proveedor 5h → 7d → 30d.
    package var autoPeak: MenuBarPeak? {
        var best: MenuBarPeak?
        for provider in providers where provider.hasValidPercentages {
            if let pct = provider.shortPct {
                if best == nil || pct > best!.percent {
                    best = MenuBarPeak(
                        providerId: provider.providerId,
                        abbreviation: provider.menuBarAbbreviation,
                        percent: pct,
                        window: "5h"
                    )
                }
            }
            if let pct = provider.longPct {
                if best == nil || pct > best!.percent {
                    best = MenuBarPeak(
                        providerId: provider.providerId,
                        abbreviation: provider.menuBarAbbreviation,
                        percent: pct,
                        window: "7d"
                    )
                }
            }
            if let pct = provider.monthlyPct {
                if best == nil || pct > best!.percent {
                    best = MenuBarPeak(
                        providerId: provider.providerId,
                        abbreviation: provider.menuBarAbbreviation,
                        percent: pct,
                        window: "30d"
                    )
                }
            }
        }
        return best
    }

    /// Proveedor de Auto: el de la ventana más alta; si ninguno tiene
    /// porcentajes, el primero con tokens; si no, el primero.
    package var autoProvider: ProviderUsage? {
        if let peak = autoPeak {
            return providers.first(where: { $0.providerId == peak.providerId })
        }
        if let withTokens = providers.first(where: { $0.shortTokens != nil }) { return withTokens }
        return providers.first
    }

    /// Proveedor activo para la barra de menú: el fijado si existe, si no Auto.
    package var activeProvider: ProviderUsage? {
        if case .pinned(let id) = menuBarMode, let chosen = providers.first(where: { $0.providerId == id }) {
            return chosen
        }
        return autoProvider
    }

    package var activeProviderID: String? { activeProvider?.providerId }

    package var menuBarModeDisplayName: String {
        switch menuBarMode {
        case .icon:
            return "Ícono"
        case .auto:
            return "Auto"
        case .pinned(let id):
            return providers.first(where: { $0.providerId == id })?.name ?? Self.fallbackName(for: id)
        }
    }

    /// Nombre corto para el selector del footer (siempre entra en 310 px):
    /// "Ícono", "Auto", "CL", "CX", "OC" o "GM".
    package var menuBarModeShortName: String {
        switch menuBarMode {
        case .icon:
            return "Ícono"
        case .auto:
            return "Auto"
        case .pinned(let id):
            if let provider = providers.first(where: { $0.providerId == id }) {
                return provider.menuBarAbbreviation
            }
            switch id {
            case "claude": return "CL"
            case "codex": return "CX"
            case "opencode": return "OC"
            case "gemini": return "GM"
            default: return String(id.prefix(2)).uppercased()
            }
        }
    }

    package func setMenuBarMode(_ mode: MenuBarMode) {
        menuBarMode = mode
        defaults.set(mode.rawValue, forKey: Self.menuBarModeDefaultsKey)
    }

    /// Estado visual del label en modo `icon` (sin texto ni color):
    /// `gauge.with.dots.needle.50percent` cuando el daemon está conectado,
    /// `gauge.with.dots.needle.0percent` (+ atenuado) si falló o se desconectó.
    package var menuBarIconState: MenuBarIconState {
        let scanning: Bool
        let disconnected: Bool
        switch phase {
        case .starting, .scanning:
            scanning = true
            disconnected = false
        case .failed:
            scanning = false
            disconnected = true
        case .ready:
            scanning = false
            disconnected = lastRefreshError != nil
        }

        let symbolName: String
        if scanning || disconnected {
            symbolName = Self.availableSymbol(
                preferred: "gauge.with.dots.needle.0percent",
                fallback: "gauge"
            )
        } else {
            symbolName = Self.availableSymbol(
                preferred: "gauge.with.dots.needle.50percent",
                fallback: "gauge"
            )
        }

        let accessibility: String
        if scanning {
            accessibility = "AIMeter, escaneando"
        } else if disconnected {
            accessibility = "AIMeter, sin conexión con el daemon"
        } else {
            accessibility = "AIMeter, conectado"
        }
        return MenuBarIconState(
            symbolName: symbolName,
            dimmed: disconnected,
            accessibilityText: accessibility
        )
    }

    private static func availableSymbol(preferred: String, fallback: String) -> String {
        if NSImage(systemSymbolName: preferred, accessibilityDescription: nil) != nil {
            return preferred
        }
        return fallback
    }

    /// Texto, severidad y accesibilidad que consume `MenuBarLabel` en los
    /// modos con números:
    ///
    /// - `icon` (default): sin texto ni color; `text == ""` y severidad normal.
    /// - `auto`: sigla + % de la ventana más alta entre todos los proveedores y
    ///   ventanas (5h/7d), con la severidad de ese mismo porcentaje.
    /// - `pinned`: sigla + valor del proveedor fijado (5h si existe; si no 7d;
    ///   si no tokens), con la severidad de ese mismo valor mostrado.
    package var menuBarLabelState: MenuBarLabelState {
        if menuBarMode == .icon {
            return MenuBarLabelState(
                text: "",
                severity: .normal,
                providerId: nil,
                isAuto: false,
                accessibilityText: menuBarIconState.accessibilityText
            )
        }
        let isAuto = menuBarMode == .auto
        switch phase {
        case .starting, .scanning:
            return MenuBarLabelState(
                text: "…",
                severity: .normal,
                providerId: nil,
                isAuto: isAuto,
                accessibilityText: "AIMeter, escaneando"
            )
        case .failed:
            return MenuBarLabelState(
                text: "!",
                severity: .critical,
                providerId: nil,
                isAuto: isAuto,
                accessibilityText: "AIMeter, error al iniciar"
            )
        case .ready:
            if case .pinned(let id) = menuBarMode, let provider = providers.first(where: { $0.providerId == id }) {
                return pinnedLabelState(for: provider)
            }
            if let peak = autoPeak {
                let providerName = providers.first(where: { $0.providerId == peak.providerId })?.name ?? peak.providerId
                let value = Formatters.percent(peak.percent)
                return MenuBarLabelState(
                    text: "\(peak.abbreviation) \(value)",
                    severity: UsageSeverity(percent: peak.percent),
                    providerId: peak.providerId,
                    isAuto: true,
                    accessibilityText: "AIMeter, \(providerName) \(value) (\(peak.window))"
                )
            }
            // Ningún proveedor tiene porcentajes: primer proveedor con tokens.
            if let provider = providers.first(where: { $0.shortTokens != nil }) {
                let value = Formatters.compactTokens(provider.shortTokens ?? 0)
                return MenuBarLabelState(
                    text: "\(provider.menuBarAbbreviation) \(value)",
                    severity: .normal,
                    providerId: provider.providerId,
                    isAuto: isAuto,
                    accessibilityText: "AIMeter, \(provider.name) \(value)"
                )
            }
            return MenuBarLabelState(
                text: "—",
                severity: .normal,
                providerId: nil,
                isAuto: isAuto,
                accessibilityText: "AIMeter, sin datos"
            )
        }
    }

    private func pinnedLabelState(for provider: ProviderUsage) -> MenuBarLabelState {
        if let pct = provider.shortPct ?? provider.longPct ?? provider.monthlyPct {
            let window: String
            if provider.shortPct != nil {
                window = "5h"
            } else if provider.longPct != nil {
                window = "7d"
            } else {
                window = "30d"
            }
            let value = Formatters.percent(pct)
            return MenuBarLabelState(
                text: "\(provider.menuBarAbbreviation) \(value)",
                severity: UsageSeverity(percent: pct),
                providerId: provider.providerId,
                isAuto: false,
                accessibilityText: "AIMeter, \(provider.name) \(value) (\(window))"
            )
        }
        if let tokens = provider.shortTokens {
            let value = Formatters.compactTokens(tokens)
            return MenuBarLabelState(
                text: "\(provider.menuBarAbbreviation) \(value)",
                severity: .normal,
                providerId: provider.providerId,
                isAuto: false,
                accessibilityText: "AIMeter, \(provider.name) \(value)"
            )
        }
        return MenuBarLabelState(
            text: "\(provider.menuBarAbbreviation) —",
            severity: .normal,
            providerId: provider.providerId,
            isAuto: false,
            accessibilityText: "AIMeter, \(provider.name) sin datos"
        )
    }

    /// Proveedor cuyo detalle se muestra debajo de la lista (si sigue existiendo).
    package var detailProvider: ProviderUsage? {
        guard let detailProviderID else { return nil }
        return providers.first(where: { $0.providerId == detailProviderID })
    }

    /// Un clic en una fila abre su detalle; otro clic en la misma lo cierra.
    package func toggleDetail(_ providerID: String) {
        detailProviderID = (detailProviderID == providerID) ? nil : providerID
    }

    package func closeDetail() {
        detailProviderID = nil
    }

    private static func fallbackName(for id: String) -> String {
        switch id {
        case "claude": return "Claude"
        case "codex": return "Codex"
        case "opencode": return "OpenCode"
        case "gemini": return "Gemini"
        default: return id
        }
    }

    // MARK: Estado de conexión para el footer

    package var daemonVersion: String { response?.daemon.version ?? "—" }
    package var daemonConnected: Bool { response != nil && lastRefreshError == nil }
    package var extensionConnected: Bool { response?.extensionInfo.connected ?? false }

    private static func message(for error: Error) -> String {
        if let localized = error as? LocalizedError, let description = localized.errorDescription {
            return description
        }
        return (error as NSError).localizedDescription
    }
}
