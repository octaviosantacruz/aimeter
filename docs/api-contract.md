# Contrato JSON — AIMeter v1

Fuente de verdad en código: `daemon/internal/contract/types.go`.
Transporte: HTTP/1.1 en `127.0.0.1:48123`. Todos los timestamps son RFC 3339 en UTC (`Z`). Todos los porcentajes son números `0..100+` (sin clampear; `null` = desconocido). `snake_case` en todos los campos.

La extensión de navegador es **opcional**: sin ella los proveedores se alimentan solo de fuentes locales; `POST /api/v1/ingest`, `extension/hello` y `/pair` solo agregan límites web.

## Endpoints

| Método y ruta | Auth | Respuesta |
|---|---|---|
| `GET /api/v1/health` | no | `200 {"ok":true,"version":"0.1.0","pid":4711}` |
| `GET /api/v1/usage` | Bearer | `200 UsageResponse` |
| `GET /api/v1/events` | Bearer | `200 text/event-stream` (SSE: `event: usage` + `data: UsageResponse`; `: ping` cada 15 s) |
| `POST /api/v1/refresh` | Bearer | `200 UsageResponse` (dispara scan y espera hasta 8 s; `daemon.scan_in_progress` indica si sigue) |
| `POST /api/v1/ingest` | Bearer | `200 IngestResponse` |
| `POST /api/v1/extension/hello` | Bearer | `200 {"ok":true,"daemon_version":"0.1.0"}` |
| `POST /api/v1/pair/code` | Bearer | `200 PairCodeResponse` |
| `POST /api/v1/pair/exchange` | código efímero | `200 PairExchangeResponse` |
| `GET /pair` | no (página local) | `text/html` |

- **Bearer**: `Authorization: Bearer <token>` (token persistente en `~/Library/Application Support/AIMeter/token`, `0600`).
- **Host**: solo `127.0.0.1` o `localhost` (con cualquier puerto); otro `Host` → `403 forbidden_host`.
- **Body**: máximo 64 KB (`413 body_too_large`); un único objeto JSON.
- **Error envelope** (para errores HTTP): `{"error":{"code":"...","message":"..."}}`.
- Sin CORS. Bind exclusivo a loopback.
- `daemon.scan_interval_seconds`: 1 (scans incrementales por stat/mtime).

## `GET /api/v1/events` (SSE, tiempo real)

Stream `text/event-stream` con el estado en vivo. Al conectar envía inmediatamente el `UsageResponse` actual; luego un evento por cada cambio relevante en los datos (tokens, porcentajes, resets, plan, fuentes, `status`, `extension.connected`/`version`). Scans sin cambios no emiten eventos. Envía `: ping` cada 15 s para mantener viva la conexión.

```text
event: usage
data: {"schema_version":1,"generated_at":"...","daemon":{...},"extension":{...},"providers":[...]}

: ping
```

- El `data` es exactamente el mismo `UsageResponse` de `/usage`.
- El servidor anula el `WriteTimeout` para este stream; el cliente debe usar un timeout de inactividad > 15 s.
- La app consume este stream (`DaemonClient.events`) y aplica cada evento al instante; mantiene `GET /usage` cada 30 s como respaldo.

## Fuentes y confianza de los datos

| Proveedor | Fuente local | `confidence` |
|---|---|---|
| Claude | `~/.claude/plugins/store/sub-meter_*.json` (último `at`): `five_hour`/`seven_day` con `percentUsed` y `resetsAt` medidos por Claude Code. Plan: solo `oauthAccount.organizationType` de `~/.claude.json` (`claude_pro` → `"claude pro"`), override opcional `claude.plan` en `config.json` | `exact` |
| Claude (sin sub-meter) | tokens de `~/.claude/projects/**/*.jsonl` | `none` (solo tokens) o `estimated` si `config.json` define presupuesto > 0 |
| Codex | `rate_limits` de `token_count` en `~/.codex/sessions/**/rollout-*.jsonl` (porcentaje usado); `plan_type` → `plan` (`"plus"`) | `exact` |
| Gemini (Antigravity CLI) | `agy usage --json`, grupo “Gemini Models”, buckets `5h`/`weekly`: `usado = (1 − remaining_fraction) × 100`; refresco async cada 15 s. `agy usage` no informa el plan: `plan` opcional vía `gemini.plan` en `config.json` (p. ej. `"gemini ai pro"`) | `exact` |
| Gemini (fallback sin agy) | chats `~/.gemini/tmp/*/chats/*.json` | `none` (o `estimated` con presupuesto) |
| OpenCode | **Cuota Go:** `GET /api/experimental/usage/limits` del server local de OpenCode (HTTP directo con Basic auth `opencode:<password>` desde `~/.local/state/opencode/service.json`, fallback `opencode api GET …`). `rolling`→`short_window`, `weekly`→`long_window`, `monthly`→`monthly_window` (30d); TTL 30 s async. **Tokens:** `~/.local/share/opencode/opencode.db` | `exact` con sesión Go (`plan: go`); si `data`/`go` es `null` o falla la consulta: `none` (solo tokens) o `estimated` con presupuesto |

Los presupuestos de `config.json` están en `0` por defecto: sin fuente real no se inventan porcentajes.

## `GET /api/v1/usage` → `UsageResponse`

```json
{
  "schema_version": 1,
  "generated_at": "2026-12-19T15:10:00Z",
  "daemon": {
    "version": "0.1.0",
    "pid": 4711,
    "started_at": "2026-12-19T14:00:00Z",
    "scan_interval_seconds": 1,
    "last_scan_at": "2026-12-19T15:09:50Z",
    "last_scan_ms": 38,
    "scan_in_progress": false
  },
  "extension": {
    "connected": true,
    "version": "0.1.0",
    "last_seen_at": "2026-12-19T15:09:40Z"
  },
  "providers": [
    {
      "provider_id": "claude",
      "name": "Claude",
      "status": "ok",
      "source": "web",
      "sources": ["local", "web"],
      "confidence": "exact",
      "plan": "max",
      "short_window_pct": 42.0,
      "long_window_pct": 31.0,
      "reset_in_seconds": 10800,
      "tokens_used": 118466879,
      "short_window": {
        "pct": 42.0,
        "window_seconds": 18000,
        "resets_at": "2026-12-19T18:11:51Z",
        "reset_in_seconds": 10800
      },
      "long_window": {
        "pct": 31.0,
        "window_seconds": 604800,
        "resets_at": "2026-12-24T15:11:51Z",
        "reset_in_seconds": 432000
      },
      "tokens": {
        "short_window": 118466879,
        "long_window": 1587336495,
        "long_breakdown": {
          "input": 92000,
          "output": 41000,
          "reasoning": 0,
          "cache_read": 5200000,
          "cache_write": 1100000
        }
      },
      "updated_at": "2026-12-19T15:11:51Z",
      "error": null,
      "snapshots": [
        {
          "provider_id": "claude",
          "name": "Claude",
          "source": "local",
          "confidence": "estimated",
          "status": "ok",
          "plan": "",
          "short_window_pct": 64.85,
          "long_window_pct": 45.28,
          "reset_in_seconds": 1800,
          "tokens_used": 118466879,
          "short_window": { "pct": 64.85, "window_seconds": 18000, "resets_at": "2026-12-19T15:41:50Z", "reset_in_seconds": 1800 },
          "long_window": { "pct": 45.28, "window_seconds": 604800, "resets_at": "2026-12-20T21:44:06Z", "reset_in_seconds": 109935 },
          "tokens": { "short_window": 118466879, "long_window": 1587336495, "long_breakdown": { "input": 1, "output": 1, "reasoning": 0, "cache_read": 1, "cache_write": 0 } },
          "updated_at": "2026-12-19T15:11:50Z",
          "detail": "14 archivos · 6890 mensajes únicos (7d)",
          "error": null
        },
        {
          "provider_id": "claude",
          "name": "Claude",
          "source": "web",
          "confidence": "exact",
          "status": "ok",
          "plan": "max",
          "short_window_pct": 42.0,
          "long_window_pct": 31.0,
          "reset_in_seconds": 10800,
          "tokens_used": null,
          "short_window": { "pct": 42.0, "window_seconds": 18000, "resets_at": "2026-12-19T18:11:51Z", "reset_in_seconds": 10800 },
          "long_window": { "pct": 31.0, "window_seconds": 604800, "resets_at": "2026-12-24T15:11:51Z", "reset_in_seconds": 432000 },
          "tokens": null,
          "updated_at": "2026-12-19T15:11:51Z",
          "detail": "web · claude.ai/settings/usage",
          "error": null
        }
      ]
    }
  ]
}
```

- `providers`: siempre los 4 en orden `claude, codex, opencode, gemini`.
- `status`: `ok | stale | no_data | not_detected | error`.
- `confidence`: `exact` (reportado por backend: Codex local o web) `| estimated` (modelo de tokens local) `| none`.
- `source` (agregado): `local | web | none` = origen de los porcentajes (o de los tokens si no hay porcentajes).
- `sources`: subconjunto de `["local","web"]` que efectivamente aportó al agregado.
- `snapshots`: 0–2 snapshots crudos, siempre local primero (si existe) y web después (si aportó).
- `short_window` / `long_window`: `pct`, `window_seconds` (18000 / 604800 en estimaciones; el real reportado en Codex/web), `resets_at`, `reset_in_seconds`.
- `monthly_window` (opcional, `omitempty`, presente en `ProviderUsage` y en cada `UsageSnapshot`): tercera ventana de 30 días (`window_seconds: 2592000`) usada por OpenCode Go (`rolling`→`short_window`, `weekly`→`long_window`, `monthly`→`monthly_window`). Los proveedores que no la usan omiten el campo. No tiene espejo `monthly_window_pct` de nivel superior; el UI lee `monthly_window.pct`.
  - `reset_in_seconds` se recalcula en cada respuesta `usage`/`refresh`; la app puede calcular el countdown desde `resets_at` para no quedar desfasada entre polls.
  - Si `resets_at` ya pasó, el daemon devuelve `pct: 0`, `resets_at: null`, `reset_in_seconds: null` (rollover).
- `short_window_pct`, `long_window_pct`, `reset_in_seconds`: espejo de `short_window`/`long_window` (redundancia pedida por el contrato; `reset_in_seconds` es el de la ventana corta).
- `tokens_used`: tokens crudos de la ventana corta (`tokens.short_window`). `tokens` es `null` si no hay datos locales. `long_breakdown` es el desglose de la ventana larga.
- `updated_at`: timestamp de la evidencia que produjo el snapshot (para estimaciones rodantes recalculadas, el momento del scan).
- `error`: `null` o `{"code":"...","message":"..."}`.
- `extension.connected`: `last_seen_at` con antigüedad ≤ 180 s.

### Unidades de tokens por proveedor

| Proveedor | Total por evento | Desglose |
|---|---|---|
| Claude | `input + output + cache_creation + cache_read` | `cache_write = cache_creation` |
| Codex | `total_tokens` (fallback `input + output`) | `cache_read = cached_input`, `reasoning = reasoning_output` (subconjuntos, no se suman aparte) |
| OpenCode | `input + output + cache.read + cache.write` | `reasoning` informativo (incluido en output) |
| Gemini | `tokens.total` / `usageMetadata.totalTokenCount` (fallback `input + output`) | `cache_read = cached`, `reasoning = thoughts` |

## `POST /api/v1/ingest`

```json
{
  "schema_version": 1,
  "client": "aimeter-extension/0.1.0",
  "snapshots": [
    {
      "provider_id": "claude",
      "source": "web",
      "plan": "max",
      "captured_at": "2026-12-19T15:09:58Z",
      "origin": "https://claude.ai/settings/usage",
      "short_window": { "pct": 42.0, "window_seconds": 18000, "resets_at": "2026-12-19T18:11:51Z" },
      "long_window":  { "pct": 31.0, "window_seconds": 604800, "resets_at": "2026-12-24T15:11:51Z" }
    }
  ]
}
```

Respuesta `200`:

```json
{ "accepted": 1, "rejected": 0, "received_at": "2026-12-19T15:10:00Z", "errors": [] }
```

Validaciones de envelope (400): `schema_version` debe ser 1 (`unsupported_schema`), `client` 1..100 chars (`bad_client`), `snapshots` ≤ 16 (`too_many_snapshots`), JSON válido con un único objeto (`bad_request`), body ≤ 64 KB (`body_too_large`).

Validaciones por snapshot (se rechaza solo ese snapshot; `errors[].index` es su posición):

| Código | Regla |
|---|---|
| `unknown_provider` | `provider_id` ∈ `claude, codex, opencode, gemini` |
| `bad_source` | `source` debe ser `"web"` |
| `bad_origin` | `origin` https con host permitido: `claude.ai`, `chatgpt.com`, `gemini.google.com` (o subdominios) |
| `bad_capture_time` / `stale_capture` / `future_capture` | `captured_at` presente y dentro de ±5 min del reloj del daemon |
| `bad_plan` | `plan` ≤ 64 caracteres |
| `missing_windows` | al menos `short_window` o `long_window` |
| `bad_pct` | `pct` presente, finito, `0..1000` |
| `bad_window_seconds` | `60..31536000` |
| `bad_resets_at` | opcional; dentro de ±1 año |

La web **nunca** envía tokens. Un snapshot aceptado reemplaza el anterior del mismo proveedor, se persiste en `engine-state.json` y se ve inmediatamente en `/usage`.

## Vinculación (`/pair`)

1. `POST /api/v1/pair/code` (Bearer) →
   ```json
   { "code": "74HW-6SG9", "expires_at": "2026-12-19T15:13:59Z", "pair_url": "http://127.0.0.1:48123/pair#code=74HW-6SG9" }
   ```
   Código de 8 caracteres del alfabeto `ABCDEFGHJKMNPQRSTUVWXYZ23456789` (formato `XXXX-XXXX`), TTL 120 s, un solo uso, máximo 16 activos.
2. La app abre `pair_url` en el navegador. El content script de la extensión (match `http://127.0.0.1:48123/pair*`) lee `location.hash`, y su service worker hace:
   ```http
   POST /api/v1/pair/exchange
   Content-Type: application/json

   { "code": "74HW-6SG9", "client": "aimeter-extension/0.1.0" }
   ```
   → `200 { "token": "<token persistente>", "server_url": "http://127.0.0.1:48123" }`.
   El código se consume siempre (aunque haya expirado). Código inválido/expirado/usado → `401 invalid_code`; ≥ 10 fallos en un minuto → `429 rate_limited` con `Retry-After: 60`.
3. El content script guarda `{token, server_url}` en `chrome.storage.local`, llama a `POST /api/v1/extension/hello` y setea `document.documentElement.dataset.aimeterPair = "ok"` (o `"error:<mensaje>"`). La página hace polling de ese atributo y muestra "Extensión conectada ✓".
4. La página nunca recibe ni muestra el token.

## `POST /api/v1/extension/hello`

```json
{ "client": "aimeter-extension", "version": "0.1.0" }
```

Respuesta: `{ "ok": true, "daemon_version": "0.1.0" }`. `version` es obligatorio (≤ 64 chars). La extensión debe enviarlo al iniciar, al despertar el service worker y al menos cada 60 s (alarma).

## Reglas de merge

1. **Web fresca** (`now - captured_at ≤ 15 min`) manda para `pct`, `resets_at` y `plan` con `confidence: exact`.
2. **Codex local** (`rate_limits`) también es `exact`. Si hay web fresca, gana el que tenga evidencia más nueva (`local.updated_at` vs `captured_at`).
3. **Local estimado** (Claude/OpenCode/Gemini): su `pct` se usa solo si no hay web fresca; sus tokens se usan siempre. `confidence` es `estimated` si hay presupuesto configurado y `none` si solo hay tokens.
4. **Web stale** (`15 min < edad ≤ 24 h`): solo se usa como fallback si el local no es utilizable (sin datos/error); `status: "stale"`, `source: "web"`, `sources: ["web"]`. Pasadas 24 h se descarta.
5. Los porcentajes nunca se suman ni promedian.
6. Si el scan local falla y había datos buenos previos, se conservan con `status: "stale"` y el `error` nuevo.
7. `updated_at` del agregado = evidencia más nueva que aportó.

## Archivos locales del daemon

| Archivo | Contenido |
|---|---|
| `token` | token Bearer (43 chars base64url), `0600`, persistente |
| `runtime.json` | `{schema_version, version, pid, port, started_at}`, `0600`, se escribe al escuchar y se borra al salir limpio |
| `config.json` | opcional; presupuestos, pesos y tags `plan` opcionales (`claude.plan`/`gemini.plan`) (defaults si falta o es inválido) |
| `claude-state.json` | cursores por archivo + `events` deduplicados por `message.id` (ventana 7d + 1h) |
| `codex-state.json` | cursores + `events` por `response_id` + `latest_rate` |
| `engine-state.json` | snapshots web (`web`) + heartbeat de extensión (`extension`) |
| `gemini-state.json` | caché de la última consulta a `agy usage --json` (`fetched_at`, `short_pct`, `short_resets_at`, `long_pct`, `long_resets_at`, `last_attempt_at`, `last_error`); TTL 15 s |
| `opencode-state.json` | caché de cuota OpenCode Go (`fetched_at`, `last_attempt_at`, `last_error`, `source` http/cli, `signed_out`, `short`/`long`/`monthly` con `pct`, `resets_at`, `limited`); TTL 30 s |
