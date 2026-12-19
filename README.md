# AIMeter

Medidor nativo de uso de suscripciones de IA para la barra de menú de macOS. Inspirado en Tokenkarma, enfocado en **suscripciones y CLIs locales** (no API billing): **Claude, Codex, OpenCode y Gemini**.

<p align="center">
  <img src="docs/screenshots/popover-light.png" width="310" alt="Popover de AIMeter con Claude, Codex, OpenCode y Gemini">
  <img src="docs/screenshots/popover-detail.png" width="310" alt="Detalle exacto de OpenCode Go con ventanas 5h, 7d y 30d">
</p>

- **Local y privado:** lee solo fuentes locales en modo lectura; nunca toca credenciales ni API billing.
- **Tiempo real:** scans cada 1 s + push por SSE; la UI reacciona con animaciones de pulso, barras y números.
- **4 proveedores:** Claude Code (sub-meter), Codex (`rate_limits`), OpenCode Go (5h/7d/30d + tokens) y Gemini (Antigravity CLI `agy`).
- **Nativo y liviano:** daemon Go sin dependencias externas + app SwiftUI `MenuBarExtra` embebida en un solo bundle.
- **La extensión de navegador es opcional:** sin ella todo funciona; solo agrega límites web que no estén disponibles por CLI.

## Estado

| Módulo | Estado |
|---|---|
| `daemon/` (Go, stdlib, 0 dependencias) | **Listo y testeado** (scans 1 s + push SSE) |
| `macos/` (Swift + SwiftUI, `MenuBarExtra`) | **Listo** (`make app` → `dist/AIMeter.app`) |
| `extension/` (Chrome/Arc/Brave, Manifest V3 + TypeScript) | **Opcional, no incluida** (los endpoints `/api/v1/ingest` y `/pair` ya existen en el daemon) |

## Inicio rápido

Requisitos: macOS 14+ (Apple Silicon), Go 1.24+, Swift 5.10+ (Command Line Tools alcanza) y `/usr/bin/sqlite3` (viene con macOS). Para la cuota de Gemini, `agy` (Antigravity CLI) en el `PATH`.

```sh
make check       # go vet + go test -race + checks Swift de AIMeterCore
make app         # compila daemon + app y arma dist/AIMeter.app
make app-run     # abre la app (y su daemon embebido en 127.0.0.1:48123)
```

La app queda en la barra de menú. Por defecto muestra solo el ícono; el selector **Barra: …** del pie permite activar **Auto** o fijar un proveedor. Ver [desarrollo y verificación](#desarrollo-y-verificación) para los comandos detallados.

## Arquitectura

```text
extension/ ──POST /api/v1/ingest (Bearer)──▶  aimeterd (127.0.0.1:48123)  ◀──GET /api/v1/events (SSE)── AIMeter.app
 (lee límites reales de la web)               │  scans locales cada 1 s
                                              │  (stat/mtime, solo relee lo que cambió)
                                              ├── Claude Code        ~/.claude/plugins/store/sub-meter_*.json → % real 5h/7d
                                              │                      ~/.claude/projects/**/*.jsonl          → tokens
                                              ├── Codex CLI          ~/.codex/sessions/**/rollout-*.jsonl     → % real + tokens
                                              ├── Antigravity (agy)  `agy usage --json` (grupo Gemini Models) → % real (refresco 15 s async)
                                              ├── OpenCode           opencode.db (tokens) + GET local /api/experimental/usage/limits (OpenCode Go) → % real + tokens
                                              └── Gemini CLI         ~/.gemini/tmp/*/chats/*.json (fallback si no hay agy) → tokens
```

- **La extensión de navegador es opcional:** sin ella los 4 proveedores ya funcionan con sus fuentes locales (Claude sub-meter, Codex `rate_limits`, OpenCode Go por API local y Gemini vía `agy`). La extensión solo agrega límites web que no estén disponibles por CLI.
- El daemon corre en loopback, protegido por un **token local persistente** (`0600`) y validación de `Host` (anti DNS rebinding).
- Los cambios locales se detectan en ~1 s y se **empujan por SSE** (`GET /api/v1/events`), no por polling de 30 s.
- `AIMeter.app` embebe `aimeterd` y lo lanza/termina como proceso hijo.
- Contrato JSON completo: [`docs/api-contract.md`](docs/api-contract.md).

## Daemon

```sh
make daemon-test          # tests unitarios Go
make daemon-race          # tests con -race
make daemon               # → daemon/bin/aimeterd
./daemon/bin/aimeterd --once | jq '.providers[] | {provider_id, status, confidence, plan, short_window_pct, long_window_pct, tokens_used}'
./daemon/bin/aimeterd     # escucha en 127.0.0.1:48123, escanea cada 1 s y empuja por SSE
```

Archivos de ejecución (permisos `0600`, directorio `0700`):

```text
~/Library/Application Support/AIMeter/
├── token              # token Bearer persistente (no rota entre reinicios)
├── runtime.json       # {version, pid, port, started_at}; se borra al salir limpio
├── config.json        # opcional: presupuestos opt-in (ver abajo)
├── engine-state.json  # snapshots web + heartbeat de la extensión
├── claude-state.json  # cursores incrementales + eventos deduplicados (7d)
├── codex-state.json   # cursores incrementales + tokens + último rate_limits
├── gemini-state.json  # caché de la última cuota de agy usage (TTL 15 s)
└── opencode-state.json # caché de cuota OpenCode Go rolling/weekly/monthly (TTL 30 s)
```

Probar la API a mano:

```sh
TOKEN=$(cat "$HOME/Library/Application Support/AIMeter/token")
curl -s http://127.0.0.1:48123/api/v1/health
curl -s -H "Authorization: Bearer $TOKEN" http://127.0.0.1:48123/api/v1/usage | jq
curl -sN -H "Authorization: Bearer $TOKEN" http://127.0.0.1:48123/api/v1/events   # SSE en vivo
curl -s -X POST -H "Authorization: Bearer $TOKEN" http://127.0.0.1:48123/api/v1/refresh | jq '.daemon'
curl -s -X POST -H "Authorization: Bearer $TOKEN" http://127.0.0.1:48123/api/v1/pair/code
```

### Configuración opcional (`config.json`)

Los presupuestos son **tokens ponderados** y están **desactivados por defecto** (`0`). Solo si se configuran se estima un porcentaje local cuando no hay límites reales (fallback de Claude sin sub-meter, OpenCode sin sesión Go, Gemini sin agy); esa estimación se marca `confidence: estimated` y no es una cifra oficial. Los `%` reales vienen de Claude Code (sub-meter), Codex (`rate_limits`), Antigravity (`agy usage`) y OpenCode Go (`/api/experimental/usage/limits`).

```json
{
  "claude": {
    "weights": { "input": 1.0, "output": 1.0, "cache_write": 1.0, "cache_read": 0.1 },
    "short_budget": 0,
    "long_budget": 0,
    "plan": ""
  },
  "opencode": { "short_budget": 0, "long_budget": 0 },
  "gemini":   { "short_budget": 0, "long_budget": 0, "plan": "" }
}
```

**Tag de plan (`plan`):** Claude lo detecta automáticamente desde `~/.claude.json` (`oauthAccount.organizationType`, p. ej. `claude_pro` → `claude pro`) y se puede sobrescribir con `claude.plan`. `agy usage` no informa el plan de Gemini; si querés el tag (p. ej. `"plan": "gemini ai pro"` en `gemini`) definilo en `config.json`. Se muestran como badges junto al nombre, igual que `plus` (Codex) y `go` (OpenCode Go); un cambio de plan dispara SSE.

## Fuentes de datos (solo lectura)

| Proveedor | Fuente | Confianza |
|---|---|---|
| Claude | `~/.claude/plugins/store/sub-meter_*.json` (último `at`): límites `five_hour` / `seven_day` que Claude Code mide con `percentUsed` + `resetsAt` (mismo dato que Claude Code / claude.ai). Los logs `~/.claude/projects/**/*.jsonl` aportan tokens (dedupe por `message.id`). Plan: solo `oauthAccount.organizationType` de `~/.claude.json` (`claude_pro` → `claude pro`), con override `claude.plan`. La inactividad de Claude Code **no** lo marca `stale`: la antigüedad queda en `updated_at` y se muestra como “actualizado hace X” en el detalle | `exact` con sub-meter; si no hay, solo tokens (`none`) o estimación opt-in (`estimated`) |
| Codex | `~/.codex/sessions/**/rollout-*.jsonl`: `token_count.rate_limits` (porcentaje **usado** del backend, mapeado por `window_minutes`) y tokens por respuesta (`token_usage_record`) | `exact` |
| Gemini | `agy usage --json`: grupo **Gemini Models**, buckets `5h` y `weekly`; se convierte `remaining_fraction` → usado `(1 − remaining) × 100`. El grupo “Claude and GPT models” de agy es otra cuota y se ignora. `agy usage` no informa el plan: tag opcional vía `gemini.plan` en `config.json` (p. ej. `gemini ai pro`). Fetch inicial sincrónico y refrescos async cada 15 s sin bloquear scans | `exact` (si no hay `agy`, fallback a chats de Gemini CLI: solo tokens) |
| OpenCode | **Cuota Go:** `GET <url>/api/experimental/usage/limits` en el server local de OpenCode, leyendo `url`+`password` de `~/.local/state/opencode/service.json` (Basic auth `opencode:<password>`, timeout 3 s, solo loopback); fallback `opencode api GET /api/experimental/usage/limits`. `rolling`→5h (`short_window`), `weekly`→7d (`long_window`), `monthly`→30d (`monthly_window`, tercera ventana opcional). Caché `opencode-state.json`, refresco async cada 30 s + hook SSE. **Tokens:** `~/.local/share/opencode/opencode.db` vía `/usr/bin/sqlite3 -readonly -json` (stat-gated) | `exact` con sesión Go (`plan: go`); si `data`/`go` es `null` o falla la consulta cae a solo tokens (`none`) o presupuesto opt-in |

**Privacidad:** nunca se leen `~/.claude/.credentials.json*`, `~/.codex/auth.json`, `~/.gemini/oauth_creds.json`, `~/.gemini/google_accounts.json`, ni las tablas `account`/`credential`/`env_secret` de OpenCode. De `~/.claude.json` solo se extrae `oauthAccount.organizationType` para el tag de plan (nada más se guarda ni se muestra). Para la cuota OpenCode Go solo se usa la contraseña del **servidor local** (`~/.local/state/opencode/service.json`) contra `127.0.0.1`; la sesión de OpenCode Go la maneja el propio server local. Tampoco se tocan `state_5.sqlite`, `logs_2.sqlite` ni `thread_history_1.sqlite` de Codex.

### Tiempo real

- Engine: scan cada **1 s**; Claude/Codex solo hacen stat de archivos y leen bytes nuevos; OpenCode evita SQLite si la DB no cambió; `agy` se consulta en segundo plano cada 15 s; la cuota de OpenCode Go se refresca en segundo plano cada 30 s (HTTP directo ~0,25 s). Al terminar cualquiera de los dos, un hook dispara scan inmediato + push SSE.
- `GET /api/v1/events` (SSE, Bearer): manda `event: usage` con el `UsageResponse` completo al conectar y en cada cambio relevante (tokens, %, reset, plan, fuentes, estado de extensión). Sin cambios no emite nada; `: ping` cada 15 s.
- La app se suscribe por SSE y actualiza la UI al instante; mantiene además un `GET /usage` de respaldo cada 30 s y un `POST /refresh` con throttle al abrir el popover.

## Reglas de merge (local + web)

1. Web fresca (`captured_at` ≤ 15 min) manda para `pct`, `resets_at` y `plan` con `confidence: exact`.
2. Datos locales `exact` (Claude sub-meter, Codex `rate_limits`, Gemini `agy`) compiten con la web por **evidencia más nueva** (`updated_at` vs `captured_at`).
3. Local solo tokens (OpenCode sin sesión Go, Claude sin sub-meter, Gemini sin agy) aporta tokens pero no porcentajes; `confidence: none`.
4. Web stale (> 15 min, ≤ 24 h) solo es fallback si no hay datos locales utilizables; queda con `status: stale`.
5. Los porcentajes nunca se suman ni promedian. Si `resets_at` ya pasó, la ventana se considera reiniciada (`pct: 0`, sin reset); si `pct` era `nil` (solo tokens), sigue `nil`.
6. `sources` indica qué fuentes aportaron; `snapshots` incluye hasta dos snapshots crudos (local y web).

## App macOS (`macos/`)

```sh
make app         # → dist/AIMeter.app (Info.plist LSUIElement=true + AIMeter + aimeterd)
make app-run     # arma y abre la app
make app-test    # checks de AIMeterCore (modelos, formatos, SSE, UsageStore con mocks)
```

Bundle generado (arm64, firma ad-hoc, sin App Sandbox):

```text
dist/AIMeter.app/Contents/
├── Info.plist              # LSUIElement=true, LSMinimumSystemVersion=14.0
├── MacOS/
│   ├── AIMeter             # SwiftPM release (SwiftUI, @Observable)
│   └── aimeterd            # daemon Go embebido (lo lanza DaemonController)
├── PkgInfo
└── _CodeSignature/
```

UI del popover (~310 px × ~333 px sin detalle):

- **Lista vertical compacta** con Claude, Codex, OpenCode y Gemini siempre visibles (4 filas de poco padding):
  - Encabezado: punto de estado + nombre + plan (`plus`, `go`, `claude pro`, `gemini ai pro`) + badge de fuente (`CLI`/`Web`/`CLI+Web`) a la izquierda; `reset 1h 37m` a la derecha (solo si hay cupo).
  - Con cupo: dos o tres líneas finas (`5h`, `7d` y `30d` cuando el proveedor trae `monthly_window`, como OpenCode Go), cada una con barra horizontal de 6 px y porcentaje entero (`monospacedDigit()`). Color semántico calculado sobre el **mismo entero redondeado que se muestra**: **verde < 80 %**, **ámbar 80–94 %**, **rojo ≥ 95 %** (80 % siempre ámbar, 95 % siempre rojo).
  - **Animación de actualización:** al cambiar datos visibles (SSE o polling) la fila hace un pulso breve (borde/acento + escala), las barras y los números animan con transición numérica, el punto del daemon en el footer pulsa y el “hace X” se actualiza cada segundo. Un refresh con los mismos datos no dispara pulsos.
  - OpenCode: con sesión Go muestra barras 5h/7d/30d (plan `go`) más sus tokens; sin sesión Go o si falla la consulta cae a `499.6M tok · 5h` y subtítulo `solo tokens`.
  - Sin datos (`no_data`): una línea atenuada `Sin datos`.
- **Detalle plegable**: un clic en una fila abre debajo de la lista una barra con los porcentajes exactos de cada ventana (`96,35 % usado · 3,65 % restante`; enteros si la fuente ya es entera), la línea del mensual cuando existe (`30d 15% usado · 85% restante · reset 29d 6h`), tokens exactos 5h/7d, antigüedad (`Actualizado hace 48 min`, se refresca cada 30 s mientras está abierto), confianza (`Exacta`/`Estimada`/`Sin porcentaje`) y detalle de fuentes local/web. Las barras principales siempre muestran enteros; los decimales viven solo acá. Otro clic (o la x) lo cierra y las 4 filas siguen visibles.
- **Barra de menú** (`MenuBarExtra` label):
  - Por defecto **Ícono**: solo SF Symbol monocromático template (`gauge.with.dots.needle.50percent`), sin porcentaje, sigla ni tinte rojo/ámbar. Si el daemon falló o se desconectó usa `gauge.with.dots.needle.0percent` atenuado (opacidad 50 %).
  - El selector `Barra: Ícono` del footer permite activar manualmente **Auto (más alto)** (opt-in: sigla + % de la ventana más alta entre todos los proveedores, 5h, 7d y 30d; color plantilla < 80, ámbar 80–94, rojo ≥ 95 calculado sobre el entero redondeado que se muestra) o fijar un proveedor (`CL`, `CX`, `OC`, `GM`; muestra su 5h, o 7d/30d/tokens si no hay 5h, y colorea solo según ese valor mostrado). Persistido en `UserDefaults` con clave `menuBarMode` (`icon` | `auto` | id). SwiftUI `MenuBarExtra` no expone clic derecho, por eso el selector está en el footer.
- **Pie**: estado de daemon, estado de la extensión **opcional** (`Extensión opcional` / `Extensión conectada`), tiempo relativo de actualización (`hace X`), selector `Barra: …`, botón discreto **Conectar navegador** (opcional: pide `POST /api/v1/pair/code` y abre `pair_url` = `/pair#code=…`), refresh manual y salir.
- **Arranque sin parpadeo**: espera `/health` (lanzando `aimeterd --parent-pid` si hace falta), muestra “Escaneando…” (≥0,9 s) y dispara **un** `POST /api/v1/refresh`; recién con la respuesta publica `.ready` y abre el stream SSE. Si el stream se corta, reintenta cada 2 s y reusa `ensureRunning`.
- **Ciclo de vida**: reutiliza un daemon sano existente y no lo mata; si lo lanzó la app, lo termina en `applicationWillTerminate` (y `aimeterd --parent-pid` cubre cierres bruscos).

## Extensión de navegador (opcional)

**No es necesaria para que AIMeter funcione** y todavía no está incluida en este repo (ver `extension/README.md`). Los 4 proveedores se alimentan de fuentes locales. Los endpoints de vinculación e ingesta ya están en el daemon por si querés construirla o sumar límites web que no estén en las CLIs (`/api/v1/ingest`).

1. La app pide `POST /api/v1/pair/code` (Bearer) → `{code, expires_at, pair_url}` y abre `pair_url` en el navegador.
2. El content script de la extensión en `http://127.0.0.1:48123/pair*` lee `#code=...`, lo canjea en `POST /api/v1/pair/exchange` (un solo uso, TTL 120 s), guarda `{token, server_url}` y marca `<html data-aimeter-pair="ok">`.
3. La página (`GET /pair`) muestra "Extensión conectada ✓". Si no hay extensión, explica cómo cargarla.
4. La extensión envía heartbeats a `POST /api/v1/extension/hello` (cada 60 s; `connected` = visto hace ≤ 180 s) y snapshots a `POST /api/v1/ingest` (el daemon hace push inmediato por SSE).

## Layout

```text
docs/
├── api-contract.md         # contrato JSON v1 (endpoints, merge, archivos)
└── screenshots/            # capturas generadas con AIMeterSnapshot (datos de ejemplo)

extension/
└── README.md               # nota: extensión opcional, no incluida todavía

daemon/
├── cmd/aimeterd/            # main: flags, lifecycle, señales, --parent-pid, --once
└── internal/
    ├── contract/            # structs JSON (fuente de verdad del contrato)
    ├── api/                 # net/http: auth, hosts, ingest, pair, SSE /events, página /pair
    ├── engine/              # scans paralelos 1 s, pub/sub SSE, merge local/web, TTL, persistencia
    ├── provider/            # interfaz Provider + ventanas rodantes + 4 proveedores
    ├── registry/            # orden fijo: claude, codex, opencode, gemini
    ├── scan/                # lectura incremental JSONL por offset + identidad de inodo
    ├── sqlitecli/           # wrapper de /usr/bin/sqlite3 -readonly -json
    ├── config/              # config.json opcional (presupuestos/pesos)
    ├── runtime/             # token persistente, runtime.json, data dir
    └── fsutil/              # escritura atómica 0600

macos/
├── Package.swift            # AIMeterCore + AIMeterUI + AIMeter + AIMeterSnapshot + SelfCheck
├── Sources/AIMeterCore/
│   ├── Models/              # contrato Decodable, MenuBarMode/Severity, JSON decoder
│   ├── Services/            # DaemonClient (HTTP + SSE), DaemonController, UsageStore (@Observable)
│   └── Support/             # Formatters (tokens, %, countdown, relativo) + MenuBarImageRenderer
├── Sources/AIMeterUI/       # vistas SwiftUI: lista de barras, detalle, footer, MenuBarLabel
├── Sources/AIMeter/         # @main, AppDelegate, MenuBarExtra(.window)
├── Tests/AIMeterCoreSelfCheck/  # runner propio: 30 checks / 374 expectativas
├── Tools/AIMeterSnapshot/   # render offline del popover y label a PNG (verificación de layout)
├── Resources/Info.plist     # LSUIElement=true, sin App Sandbox
└── scripts/bundle-app.sh    # arma y firma dist/AIMeter.app
```

### Desarrollo y verificación

```sh
make check           # daemon-vet + daemon-race + app-test
make daemon-test     # solo tests Go
make app-test        # solo checks de AIMeterCore (30 checks / 374 expectativas)
make app             # bundle release firmado ad-hoc en dist/AIMeter.app
make clean           # limpia binarios, .build y dist
```

- El toolchain de CLT no trae los plugins de macros `SwiftUIMacros` ni los de XCTest/Swift Testing. Por eso las vistas no usan `@State` (el singleton `@Observable` se lee directo en los `body`) y los checks de `AIMeterCore` viven en el ejecutable `AIMeterCoreSelfCheck`.
- `macos/Tools/AIMeterSnapshot` renderiza `PopoverView` (claro/oscuro, con y sin detalle) y el label de la barra de menú a PNG usando `aimeterd --once` como JSON de entrada:
  `swift run AIMeterSnapshot <outDir> <usage.json> [detailProviderID]`.
- `swift build` emite warnings de `ld` sobre search paths de CLT que no afectan el binario.
- CI en GitHub Actions (`.github/workflows/ci.yml`) corre `make check` y `make app` en `macos-latest`.

## Licencia

MIT — ver [`LICENSE`](LICENSE).
