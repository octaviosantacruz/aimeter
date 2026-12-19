import Foundation
import AIMeterCore

/// Respuestas JSON reales del contrato v1 (mismo shape que produce aimeterd).
enum Fixtures {
    static func decode<T: Decodable>(_ type: T.Type, from json: String) throws -> T {
        try AIMeterJSON.decoder.decode(type, from: Data(json.utf8))
    }

    static func fullResponse() throws -> UsageResponse {
        try decode(UsageResponse.self, from: fullResponseJSON)
    }

    static func codexAndOpenCodeResponse() throws -> UsageResponse {
        try decode(UsageResponse.self, from: codexAndOpenCodeJSON)
    }

    static func realWindowsResponse() throws -> UsageResponse {
        try decode(UsageResponse.self, from: realWindowsJSON)
    }

    static func monthlyPeakResponse() throws -> UsageResponse {
        try decode(UsageResponse.self, from: monthlyPeakJSON)
    }

    /// OpenCode Go con tercera ventana mensual (30d) al 85 %: en Auto debe
    /// ganar la ventana 30d.
    static let monthlyPeakJSON = """
    {
      "schema_version": 1,
      "generated_at": "2026-12-19T17:45:00Z",
      "daemon": {
        "version": "0.1.0", "pid": 4711, "started_at": "2026-12-19T17:00:00Z",
        "scan_interval_seconds": 1, "last_scan_at": "2026-12-19T17:45:00Z",
        "last_scan_ms": 12, "scan_in_progress": false
      },
      "extension": { "connected": false, "version": "", "last_seen_at": null },
      "providers": [
        {
          "provider_id": "opencode", "name": "OpenCode", "status": "ok", "source": "local",
          "sources": ["local"], "confidence": "exact", "plan": "go",
          "short_window_pct": 15.0, "long_window_pct": 30.0, "reset_in_seconds": 3600,
          "tokens_used": 500000,
          "short_window": { "pct": 15.0, "window_seconds": 18000, "resets_at": "2026-12-19T18:45:00Z", "reset_in_seconds": 3600 },
          "long_window": { "pct": 30.0, "window_seconds": 604800, "resets_at": "2026-12-22T17:45:00Z", "reset_in_seconds": 259200 },
          "monthly_window": { "pct": 85.0, "window_seconds": 2592000, "resets_at": "2027-01-08T17:45:00Z", "reset_in_seconds": 1728000 },
          "tokens": { "short_window": 500000, "long_window": 2000000, "long_breakdown": null },
          "updated_at": "2026-12-19T17:45:00Z", "error": null, "snapshots": []
        }
      ]
    }
    """

    /// Mezcla tipo producción: Claude 35/81, Codex 61/67, OpenCode solo tokens,
    /// Gemini (agy) 26.46/97.26. En Auto la ventana más alta es Gemini 7d.
    static let realWindowsJSON = """
    {
      "schema_version": 1,
      "generated_at": "2026-12-19T16:12:00Z",
      "daemon": {
        "version": "0.1.0", "pid": 4711, "started_at": "2026-12-19T16:00:00Z",
        "scan_interval_seconds": 1, "last_scan_at": "2026-12-19T16:12:00Z",
        "last_scan_ms": 12, "scan_in_progress": false
      },
      "extension": { "connected": false, "version": "", "last_seen_at": null },
      "providers": [
        {
          "provider_id": "claude", "name": "Claude", "status": "ok", "source": "local",
          "sources": ["local"], "confidence": "exact", "plan": "",
          "short_window_pct": 35.0, "long_window_pct": 81.0, "reset_in_seconds": 7000,
          "tokens_used": 117447749,
          "short_window": { "pct": 35.0, "window_seconds": 18000, "resets_at": "2026-12-19T18:10:00Z", "reset_in_seconds": 7000 },
          "long_window": { "pct": 81.0, "window_seconds": 604800, "resets_at": "2026-12-23T05:00:00Z", "reset_in_seconds": 400000 },
          "tokens": { "short_window": 117447749, "long_window": 1601648526, "long_breakdown": null },
          "updated_at": "2026-12-19T16:11:50Z", "error": null, "snapshots": []
        },
        {
          "provider_id": "codex", "name": "Codex", "status": "ok", "source": "local",
          "sources": ["local"], "confidence": "exact", "plan": "plus",
          "short_window_pct": 61.0, "long_window_pct": 67.0, "reset_in_seconds": 4800,
          "tokens_used": 19889247,
          "short_window": { "pct": 61.0, "window_seconds": 18000, "resets_at": "2026-12-19T17:32:04Z", "reset_in_seconds": 4800 },
          "long_window": { "pct": 67.0, "window_seconds": 604800, "resets_at": "2026-12-24T22:41:03Z", "reset_in_seconds": 450000 },
          "tokens": { "short_window": 19889247, "long_window": 306524341, "long_breakdown": null },
          "updated_at": "2026-12-19T16:11:55Z", "error": null, "snapshots": []
        },
        {
          "provider_id": "opencode", "name": "OpenCode", "status": "ok", "source": "local",
          "sources": ["local"], "confidence": "none", "plan": "",
          "short_window_pct": null, "long_window_pct": null, "reset_in_seconds": null,
          "tokens_used": 439665233,
          "short_window": { "pct": null, "window_seconds": 18000, "resets_at": null, "reset_in_seconds": null },
          "long_window": { "pct": null, "window_seconds": 604800, "resets_at": null, "reset_in_seconds": null },
          "tokens": { "short_window": 439665233, "long_window": 1700000000, "long_breakdown": null },
          "updated_at": "2026-12-19T16:12:00Z", "error": null, "snapshots": []
        },
        {
          "provider_id": "gemini", "name": "Gemini", "status": "ok", "source": "local",
          "sources": ["local"], "confidence": "exact", "plan": "",
          "short_window_pct": 26.457637548446655, "long_window_pct": 97.2615484148264, "reset_in_seconds": 4652,
          "tokens_used": null,
          "short_window": { "pct": 26.457637548446655, "window_seconds": 18000, "resets_at": "2026-12-19T17:29:32Z", "reset_in_seconds": 4652 },
          "long_window": { "pct": 97.2615484148264, "window_seconds": 604800, "resets_at": "2026-12-22T22:31:01Z", "reset_in_seconds": 230000 },
          "tokens": null,
          "updated_at": "2026-12-19T16:12:00Z", "error": null, "snapshots": []
        }
      ]
    }
    """

    static let fullResponseJSON = """
    {
      "schema_version": 1,
      "generated_at": "2026-12-19T15:10:00Z",
      "daemon": {
        "version": "0.1.0",
        "pid": 4711,
        "started_at": "2026-12-19T14:00:00Z",
        "scan_interval_seconds": 30,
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
              "provider_id": "claude", "name": "Claude", "source": "local",
              "confidence": "estimated", "status": "ok", "plan": "",
              "short_window_pct": 64.8, "long_window_pct": 45.3, "reset_in_seconds": 1800,
              "tokens_used": 118466879, "short_window": null, "long_window": null, "tokens": null,
              "updated_at": "2026-12-19T15:11:50Z", "detail": "14 archivos · 6893 mensajes únicos (7d)", "error": null
            },
            {
              "provider_id": "claude", "name": "Claude", "source": "web",
              "confidence": "exact", "status": "ok", "plan": "max",
              "short_window_pct": 42.0, "long_window_pct": 31.0, "reset_in_seconds": 10800,
              "tokens_used": null, "short_window": null, "long_window": null, "tokens": null,
              "updated_at": "2026-12-19T15:11:51Z", "detail": "web · claude.ai/settings/usage", "error": null
            }
          ]
        },
        {
          "provider_id": "codex",
          "name": "Codex",
          "status": "ok",
          "source": "local",
          "sources": ["local"],
          "confidence": "exact",
          "plan": "plus",
          "short_window_pct": 58.0,
          "long_window_pct": 66.0,
          "reset_in_seconds": 8445,
          "tokens_used": 20732908,
          "short_window": {
            "pct": 58.0, "window_seconds": 18000,
            "resets_at": "2026-12-19T17:32:04Z", "reset_in_seconds": 8445
          },
          "long_window": {
            "pct": 66.0, "window_seconds": 604800,
            "resets_at": "2026-12-24T22:41:03Z", "reset_in_seconds": 458984
          },
          "tokens": {
            "short_window": 20732908,
            "long_window": 306524341,
            "long_breakdown": null
          },
          "updated_at": "2026-12-19T15:06:55Z",
          "error": null,
          "snapshots": [
            {
              "provider_id": "codex", "name": "Codex", "source": "local",
              "confidence": "exact", "status": "ok", "plan": "plus",
              "short_window_pct": 58.0, "long_window_pct": 66.0, "reset_in_seconds": 8445,
              "tokens_used": 20732908, "short_window": null, "long_window": null, "tokens": null,
              "updated_at": "2026-12-19T15:06:55Z", "detail": "rollout token_count · 2 archivos", "error": null
            }
          ]
        },
        {
          "provider_id": "opencode",
          "name": "OpenCode",
          "status": "ok",
          "source": "local",
          "sources": ["local"],
          "confidence": "none",
          "plan": "",
          "short_window_pct": null,
          "long_window_pct": null,
          "reset_in_seconds": 338,
          "tokens_used": 358254418,
          "short_window": {
            "pct": null, "window_seconds": 18000,
            "resets_at": "2026-12-19T15:16:57Z", "reset_in_seconds": 338
          },
          "long_window": {
            "pct": null, "window_seconds": 604800,
            "resets_at": "2026-12-24T00:17:47Z", "reset_in_seconds": 378388
          },
          "tokens": {
            "short_window": 358254418,
            "long_window": 1565122797,
            "long_breakdown": null
          },
          "updated_at": "2026-12-19T15:11:37Z",
          "error": null,
          "snapshots": [
            {
              "provider_id": "opencode", "name": "OpenCode", "source": "local",
              "confidence": "none", "status": "ok", "plan": "",
              "short_window_pct": null, "long_window_pct": null, "reset_in_seconds": 338,
              "tokens_used": 358254418, "short_window": null, "long_window": null, "tokens": null,
              "updated_at": "2026-12-19T15:11:37Z", "detail": "opencode.db · 3623 mensajes (7d)", "error": null
            }
          ]
        },
        {
          "provider_id": "gemini",
          "name": "Gemini",
          "status": "no_data",
          "source": "none",
          "sources": [],
          "confidence": "none",
          "plan": "",
          "short_window_pct": null,
          "long_window_pct": null,
          "reset_in_seconds": null,
          "tokens_used": null,
          "short_window": null,
          "long_window": null,
          "tokens": null,
          "updated_at": "2026-12-19T15:11:37Z",
          "error": null,
          "snapshots": [
            {
              "provider_id": "gemini", "name": "Gemini", "source": "local",
              "confidence": "none", "status": "no_data", "plan": "",
              "short_window_pct": null, "long_window_pct": null, "reset_in_seconds": null,
              "tokens_used": null, "short_window": null, "long_window": null, "tokens": null,
              "updated_at": "2026-12-19T15:11:37Z", "detail": "sin sesiones de Gemini CLI", "error": null
            }
          ]
        }
      ]
    }
    """

    /// Claude sin porcentajes (presupuesto desactivado) + Codex exacto + OpenCode tokens.
    static let codexAndOpenCodeJSON = """
    {
      "schema_version": 1,
      "generated_at": "2026-12-19T15:10:00Z",
      "daemon": {
        "version": "0.1.0", "pid": 4711, "started_at": "2026-12-19T14:00:00Z",
        "scan_interval_seconds": 30, "last_scan_at": "2026-12-19T15:09:50Z",
        "last_scan_ms": 12, "scan_in_progress": false
      },
      "extension": { "connected": false, "version": "", "last_seen_at": null },
      "providers": [
        {
          "provider_id": "claude", "name": "Claude", "status": "ok", "source": "local",
          "sources": ["local"], "confidence": "none", "plan": "",
          "short_window_pct": null, "long_window_pct": null, "reset_in_seconds": 1800,
          "tokens_used": 5000000,
          "short_window": { "pct": null, "window_seconds": 18000, "resets_at": "2026-12-19T15:40:00Z", "reset_in_seconds": 1800 },
          "long_window": { "pct": null, "window_seconds": 604800, "resets_at": "2026-12-20T20:00:00Z", "reset_in_seconds": 100000 },
          "tokens": { "short_window": 5000000, "long_window": 50000000, "long_breakdown": null },
          "updated_at": "2026-12-19T15:10:00Z", "error": null, "snapshots": []
        },
        {
          "provider_id": "codex", "name": "Codex", "status": "ok", "source": "local",
          "sources": ["local"], "confidence": "exact", "plan": "plus",
          "short_window_pct": 58.0, "long_window_pct": 66.0, "reset_in_seconds": 8445,
          "tokens_used": 20732908,
          "short_window": { "pct": 58.0, "window_seconds": 18000, "resets_at": "2026-12-19T17:32:04Z", "reset_in_seconds": 8445 },
          "long_window": { "pct": 66.0, "window_seconds": 604800, "resets_at": "2026-12-24T22:41:03Z", "reset_in_seconds": 458984 },
          "tokens": { "short_window": 20732908, "long_window": 306524341, "long_breakdown": null },
          "updated_at": "2026-12-19T15:06:55Z", "error": null, "snapshots": []
        },
        {
          "provider_id": "opencode", "name": "OpenCode", "status": "ok", "source": "local",
          "sources": ["local"], "confidence": "none", "plan": "",
          "short_window_pct": null, "long_window_pct": null, "reset_in_seconds": 338,
          "tokens_used": 358254418,
          "short_window": { "pct": null, "window_seconds": 18000, "resets_at": "2026-12-19T15:16:57Z", "reset_in_seconds": 338 },
          "long_window": { "pct": null, "window_seconds": 604800, "resets_at": "2026-12-24T00:17:47Z", "reset_in_seconds": 378388 },
          "tokens": { "short_window": 358254418, "long_window": 1565122797, "long_breakdown": null },
          "updated_at": "2026-12-19T15:11:37Z", "error": null, "snapshots": []
        }
      ]
    }
    """

    static let errorResponseJSON = """
    {
      "schema_version": 1,
      "generated_at": "2026-12-19T15:10:00Z",
      "daemon": {
        "version": "0.1.0", "pid": 1, "started_at": "2026-12-19T14:00:00Z",
        "scan_interval_seconds": 30, "last_scan_at": null, "last_scan_ms": 0, "scan_in_progress": false
      },
      "extension": { "connected": false, "version": "", "last_seen_at": null },
      "providers": [
        {
          "provider_id": "opencode", "name": "OpenCode", "status": "error", "source": "none",
          "sources": [], "confidence": "none", "plan": "",
          "short_window_pct": null, "long_window_pct": null, "reset_in_seconds": null,
          "tokens_used": null, "short_window": null, "long_window": null, "tokens": null,
          "updated_at": "2026-12-19T15:10:00Z",
          "error": { "code": "sqlite_unavailable", "message": "sqlite3 no está disponible" },
          "snapshots": []
        }
      ]
    }
    """
}
