// Package opencode implementa el proveedor local de OpenCode:
//
//   - Tokens: lee ~/.local/share/opencode/opencode.db en modo solo lectura con
//     el CLI de SQLite de macOS (sin cgo ni drivers externos) y calcula
//     ventanas rodantes 5h/7d en Go. Si opencode.db y -wal no cambiaron
//     (tamaño+mtime) no vuelve a consultar SQLite.
//   - Cuota OpenCode Go: consulta GET /api/experimental/usage/limits del
//     servidor local de OpenCode (HTTP directo con Basic auth leyendo url y
//     password de ~/.local/state/opencode/service.json; fallback a
//     `opencode api GET /api/experimental/usage/limits`). Mapea rolling→5h,
//     weekly→7d y monthly→monthly_window (30d). Caché persistida
//     (opencode-state.json) con refresco async cada 30 s y hook para push SSE.
//     Si no hay sesión Go (data/go null) o falla la consulta, cae a solo tokens.
package opencode

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"aimeter/daemon/internal/config"
	"aimeter/daemon/internal/contract"
	"aimeter/daemon/internal/provider"
	"aimeter/daemon/internal/sqlitecli"
)

const (
	ID   = "opencode"
	Name = "OpenCode"
)

// Provider lee la base de OpenCode y consulta la cuota de OpenCode Go.
type Provider struct {
	cfg config.Budgets

	mu        sync.Mutex
	cachedSig string
	events    []rowEvent

	quotaMu          sync.Mutex
	quotaFetching    bool
	updateHook       func()
	opencodeBin      string
	opencodeBinFixed bool
}

// New crea el proveedor OpenCode.
func New(cfg config.Budgets) *Provider { return &Provider{cfg: cfg} }

// ID implementa provider.Provider.
func (p *Provider) ID() string { return ID }

// Name implementa provider.Provider.
func (p *Provider) Name() string { return Name }

type rowEvent struct {
	TimeCreated int64 `json:"time_created"`
	Input       int64 `json:"t_in"`
	Output      int64 `json:"t_out"`
	Reasoning   int64 `json:"t_reason"`
	CacheRead   int64 `json:"t_cr"`
	CacheWrite  int64 `json:"t_cw"`
}

func dbSignature(dbPath string) (string, error) {
	fi, err := os.Stat(dbPath)
	if err != nil {
		return "", err
	}
	sig := fmt.Sprintf("%d:%d", fi.Size(), fi.ModTime().UnixNano())
	if wal, err := os.Stat(dbPath + "-wal"); err == nil {
		sig += fmt.Sprintf("|%d:%d", wal.Size(), wal.ModTime().UnixNano())
	}
	return sig, nil
}

// ScanLocal implementa provider.Provider.
func (p *Provider) ScanLocal(ctx context.Context, env provider.Env, now time.Time) contract.UsageSnapshot {
	snap := provider.NewSnapshot(ID, Name, now)
	dbPath := filepath.Join(env.Home, ".local", "share", "opencode", "opencode.db")
	if st, err := os.Stat(dbPath); err != nil || st.IsDir() {
		snap.Status = contract.StatusNotDetected
		snap.Detail = "~/.local/share/opencode/opencode.db no existe"
		return snap
	}

	sig, err := dbSignature(dbPath)
	if err != nil {
		snap.Status = contract.StatusError
		snap.Error = &contract.ErrorInfo{Code: "db_stat_failed", Message: err.Error()}
		return snap
	}

	p.mu.Lock()
	events := p.events
	unchanged := p.cachedSig == sig && events != nil
	p.mu.Unlock()

	if !unchanged {
		tables, err := sqlitecli.Tables(ctx, dbPath)
		if err != nil {
			snap.Status = contract.StatusError
			snap.Error = &contract.ErrorInfo{Code: "sqlite_unavailable", Message: err.Error()}
			return snap
		}
		var table string
		switch {
		case tables["session_message"]:
			table = "session_message"
		case tables["message"]:
			table = "message"
		default:
			snap.Status = contract.StatusError
			snap.Error = &contract.ErrorInfo{Code: "schema_unsupported", Message: "opencode.db no tiene session_message ni message"}
			return snap
		}
		longStart := now.Add(-provider.LongWindow).UnixMilli()
		rows, err := queryEvents(ctx, dbPath, table, longStart)
		if err != nil {
			snap.Status = contract.StatusError
			snap.Error = &contract.ErrorInfo{Code: "sqlite_query_failed", Message: err.Error()}
			return snap
		}
		events = rows
		p.mu.Lock()
		p.cachedSig = sig
		p.events = rows
		p.mu.Unlock()
	}

	// Ventanas rodantes calculadas en Go contra el reloj actual (aunque la DB
	// no haya cambiado, los eventos viejos salen de la ventana a su hora).
	shortStart := now.Add(-provider.ShortWindow).UnixMilli()
	longStart := now.Add(-provider.LongWindow).UnixMilli()
	var shortAgg, longAgg provider.WindowAggregate
	for _, ev := range events {
		if ev.TimeCreated < longStart {
			continue
		}
		total := ev.Input + ev.Output + ev.CacheRead + ev.CacheWrite
		ts := time.UnixMilli(ev.TimeCreated).UTC()
		longAgg.Count++
		longAgg.Total += total
		longAgg.Weighted += float64(total)
		longAgg.Input += ev.Input
		longAgg.Output += ev.Output
		longAgg.Reasoning += ev.Reasoning
		longAgg.CacheRead += ev.CacheRead
		longAgg.CacheWrite += ev.CacheWrite
		if longAgg.Oldest.IsZero() || ts.Before(longAgg.Oldest) {
			longAgg.Oldest = ts
		}
		if ev.TimeCreated >= shortStart {
			shortAgg.Count++
			shortAgg.Total += total
			shortAgg.Weighted += float64(total)
			if shortAgg.Oldest.IsZero() || ts.Before(shortAgg.Oldest) {
				shortAgg.Oldest = ts
			}
		}
	}

	provider.ApplyRolling(&snap, shortAgg, longAgg, now, p.cfg.ShortBudget, p.cfg.LongBudget)

	// Cuota real de OpenCode Go (si hay sesión): reemplaza los porcentajes de
	// las ventanas pero conserva los tokens calculados arriba.
	st := p.quotaStateForScan(ctx, env, now)
	hasQuota := st.Short != nil || st.Long != nil || st.Monthly != nil
	if hasQuota {
		snap.ShortWindow = buildQuotaWindow(st.Short, 18000, now)
		snap.LongWindow = buildQuotaWindow(st.Long, 604800, now)
		if st.Monthly != nil {
			snap.MonthlyWindow = buildQuotaWindow(st.Monthly, 2592000, now)
		}
		snap.Confidence = contract.ConfidenceExact
		snap.Plan = "go"
	}
	tokenOK := longAgg.Count > 0
	quotaFailedStale := hasQuota && st.LastError != "" && !st.FetchedAt.IsZero() && now.Sub(st.FetchedAt) >= quotaRefreshTTL
	switch {
	case quotaFailedStale:
		snap.Status = contract.StatusStale
		snap.Error = &contract.ErrorInfo{Code: "opencode_quota_refresh_failed", Message: st.LastError}
	case hasQuota, tokenOK:
		snap.Status = contract.StatusOK
		snap.Error = nil
	default:
		snap.Status = contract.StatusNoData
		snap.Error = nil
	}
	snap.Detail = buildQuotaDetail(st, hasQuota, tokenOK, longAgg.Count)
	if hasQuota && !tokenOK {
		snap.UpdatedAt = contract.TS(st.FetchedAt)
	}
	contract.SyncSnapshot(&snap)
	return snap
}

// queryEvents lista los mensajes assistant con tokens de los últimos 7 días.
// El total por mensaje es input + output + cache.read + cache.write
// (reasoning es informativo y se asume incluido en output).
func queryEvents(ctx context.Context, dbPath, table string, longStart int64) ([]rowEvent, error) {
	var inner string
	switch table {
	case "session_message":
		inner = fmt.Sprintf(`
SELECT
  time_created,
  CAST(COALESCE(json_extract(data,'$.tokens.input'),0) AS INTEGER) AS t_in,
  CAST(COALESCE(json_extract(data,'$.tokens.output'),0) AS INTEGER) AS t_out,
  CAST(COALESCE(json_extract(data,'$.tokens.reasoning'),0) AS INTEGER) AS t_reason,
  CAST(COALESCE(json_extract(data,'$.tokens.cache.read'),0) AS INTEGER) AS t_cr,
  CAST(COALESCE(json_extract(data,'$.tokens.cache.write'),0) AS INTEGER) AS t_cw
FROM session_message
WHERE type='assistant'
  AND time_created >= %d
  AND json_extract(data,'$.tokens') IS NOT NULL
ORDER BY time_created ASC`, longStart)
	default: // legacy "message"
		inner = fmt.Sprintf(`
SELECT
  time_created,
  CAST(COALESCE(json_extract(data,'$.tokens.input'),0) AS INTEGER) AS t_in,
  CAST(COALESCE(json_extract(data,'$.tokens.output'),0) AS INTEGER) AS t_out,
  CAST(COALESCE(json_extract(data,'$.tokens.reasoning'),0) AS INTEGER) AS t_reason,
  CAST(COALESCE(json_extract(data,'$.tokens.cache.read'),0) AS INTEGER) AS t_cr,
  CAST(COALESCE(json_extract(data,'$.tokens.cache.write'),0) AS INTEGER) AS t_cw
FROM message
WHERE json_extract(data,'$.role')='assistant'
  AND time_created >= %d
  AND json_extract(data,'$.tokens') IS NOT NULL
ORDER BY time_created ASC`, longStart)
	}

	var rows []rowEvent
	if err := sqlitecli.Query(ctx, dbPath, inner, &rows); err != nil {
		return nil, err
	}
	if rows == nil {
		rows = []rowEvent{}
	}
	return rows, nil
}
