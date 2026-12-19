// Package codex implementa el proveedor local de Codex CLI leyendo los
// rollouts JSONL de ~/.codex/sessions.
//
// Los eventos token_count traen rate_limits reportados por el backend
// (porcentajes exactos para las ventanas de 5h y 7d), además del plan. Los
// tokens por respuesta salen de los eventos token_usage_record.
package codex

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"aimeter/daemon/internal/contract"
	"aimeter/daemon/internal/fsutil"
	"aimeter/daemon/internal/provider"
	"aimeter/daemon/internal/scan"
)

const (
	ID            = "codex"
	Name          = "Codex"
	stateFileName = "codex-state.json"
	pruneMargin   = time.Hour
)

// Provider lee los rollouts de Codex CLI.
type Provider struct{}

// New crea el proveedor Codex.
func New() *Provider { return &Provider{} }

// ID implementa provider.Provider.
func (p *Provider) ID() string { return ID }

// Name implementa provider.Provider.
func (p *Provider) Name() string { return Name }

type fileCursor struct {
	scan.Cursor
	ModTimeNs int64 `json:"mtime_ns,omitempty"`
}

type rateWindow struct {
	UsedPercent   float64 `json:"used_percent"`
	WindowMinutes int     `json:"window_minutes"`
	ResetsAt      *int64  `json:"resets_at,omitempty"`
}

type rateInfo struct {
	Ts        time.Time   `json:"ts"`
	Primary   *rateWindow `json:"primary,omitempty"`
	Secondary *rateWindow `json:"secondary,omitempty"`
	PlanType  string      `json:"plan_type,omitempty"`
}

type state struct {
	SchemaVersion int                            `json:"schema_version"`
	Files         map[string]fileCursor          `json:"files"`
	Events        map[string]provider.UsageEvent `json:"events"`
	LatestRate    *rateInfo                      `json:"latest_rate,omitempty"`
}

func loadState(path string) *state {
	st := &state{
		SchemaVersion: contract.SchemaVersion,
		Files:         map[string]fileCursor{},
		Events:        map[string]provider.UsageEvent{},
	}
	if path == "" {
		return st
	}
	if err := fsutil.ReadJSON(path, st); err != nil {
		st.Files = map[string]fileCursor{}
		st.Events = map[string]provider.UsageEvent{}
		st.LatestRate = nil
	}
	if st.Files == nil {
		st.Files = map[string]fileCursor{}
	}
	if st.Events == nil {
		st.Events = map[string]provider.UsageEvent{}
	}
	return st
}

// ScanLocal implementa provider.Provider.
func (p *Provider) ScanLocal(ctx context.Context, env provider.Env, now time.Time) contract.UsageSnapshot {
	snap := provider.NewSnapshot(ID, Name, now)
	sessionsDir := filepath.Join(env.Home, ".codex", "sessions")
	if st, err := os.Stat(sessionsDir); err != nil || !st.IsDir() {
		snap.Status = contract.StatusNotDetected
		snap.Detail = "~/.codex/sessions no existe"
		return snap
	}

	statePath := ""
	if env.DataDir != "" {
		statePath = filepath.Join(env.DataDir, stateFileName)
	}
	st := loadState(statePath)
	dirty := false

	pruneCutoff := now.Add(-provider.LongWindow - pruneMargin)
	for k, ev := range st.Events {
		if ev.Timestamp.Before(pruneCutoff) {
			delete(st.Events, k)
			dirty = true
		}
	}

	activeFiles := 0
	walkErr := filepath.WalkDir(sessionsDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		name := d.Name()
		if !strings.HasPrefix(name, "rollout-") || !strings.HasSuffix(name, ".jsonl") {
			return nil
		}
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		fi, ierr := d.Info()
		if ierr != nil {
			return nil
		}
		if fi.ModTime().Before(pruneCutoff) {
			return nil
		}
		activeFiles++
		cur := st.Files[path]
		if cur.Identity != "" && cur.Size == fi.Size() && cur.ModTimeNs == fi.ModTime().UnixNano() {
			return nil
		}
		newCur, rerr := scan.ReadNewLines(path, cur.Cursor, func(line []byte) {
			parseLine(line, st)
		})
		if rerr != nil {
			return nil
		}
		if newCur.Offset != cur.Offset || newCur.Identity != cur.Identity || newCur.Size != cur.Size {
			dirty = true
		}
		st.Files[path] = fileCursor{Cursor: newCur, ModTimeNs: fi.ModTime().UnixNano()}
		return nil
	})
	if errors.Is(walkErr, context.Canceled) || errors.Is(walkErr, context.DeadlineExceeded) {
		snap.Status = contract.StatusError
		snap.Error = &contract.ErrorInfo{Code: "canceled", Message: walkErr.Error()}
		return snap
	}

	if dirty && statePath != "" {
		_ = fsutil.WriteJSONAtomic(statePath, st, 0o600)
	}

	shortAgg := provider.Aggregate(st.Events, now, provider.ShortWindow, nil)
	longAgg := provider.Aggregate(st.Events, now, provider.LongWindow, nil)
	snap.Tokens = provider.BuildTokens(shortAgg, longAgg)
	if snap.Tokens != nil {
		snap.TokensUsed = contract.Int64Ptr(snap.Tokens.ShortWindow)
	}

	if st.LatestRate != nil {
		r := st.LatestRate
		snap.Plan = r.PlanType
		snap.ShortWindow, snap.LongWindow = resolveWindows(r, now)
		snap.Confidence = contract.ConfidenceExact
		snap.UpdatedAt = contract.TS(r.Ts)
	}

	hasPct := (snap.ShortWindow != nil && snap.ShortWindow.Pct != nil) ||
		(snap.LongWindow != nil && snap.LongWindow.Pct != nil)
	if !hasPct && st.LatestRate == nil && snap.Tokens == nil {
		snap.Status = contract.StatusNoData
		snap.Detail = "sin eventos de uso en 7 días"
	} else {
		snap.Status = contract.StatusOK
		if st.LatestRate != nil {
			snap.Detail = fmt.Sprintf("rollout token_count · %d archivos", activeFiles)
		} else {
			snap.Detail = fmt.Sprintf("rollout sin rate_limits · %d archivos", activeFiles)
		}
	}
	contract.SyncSnapshot(&snap)
	return snap
}

type wireRateWindow struct {
	UsedPercent   float64  `json:"used_percent"`
	WindowMinutes float64  `json:"window_minutes"`
	ResetsAt      *float64 `json:"resets_at"`
}

func fromWire(w *wireRateWindow) *rateWindow {
	if w == nil {
		return nil
	}
	out := &rateWindow{
		UsedPercent:   w.UsedPercent,
		WindowMinutes: int(math.Round(w.WindowMinutes)),
	}
	if w.ResetsAt != nil {
		v := int64(math.Round(*w.ResetsAt))
		out.ResetsAt = &v
	}
	return out
}

// parseLine procesa una línea de rollout. Solo deserializa las líneas que
// pueden aportar datos (token_usage_record o token_count).
func parseLine(line []byte, st *state) {
	if len(line) == 0 || line[0] != '{' {
		return
	}
	isUsage := bytes.Contains(line, []byte(`"token_usage_record"`))
	isCount := bytes.Contains(line, []byte(`"token_count"`))
	if !isUsage && !isCount {
		return
	}
	var head struct {
		Timestamp time.Time       `json:"timestamp"`
		Type      string          `json:"type"`
		Payload   json.RawMessage `json:"payload"`
	}
	if err := json.Unmarshal(line, &head); err != nil {
		return
	}
	if head.Timestamp.IsZero() {
		return
	}
	ts := head.Timestamp.UTC()

	switch head.Type {
	case "token_usage_record":
		var rec struct {
			ResponseID string `json:"response_id"`
			Usage      *struct {
				InputTokens           int64 `json:"input_tokens"`
				CachedInputTokens     int64 `json:"cached_input_tokens"`
				CacheWriteInputTokens int64 `json:"cache_write_input_tokens"`
				OutputTokens          int64 `json:"output_tokens"`
				ReasoningOutputTokens int64 `json:"reasoning_output_tokens"`
				TotalTokens           int64 `json:"total_tokens"`
			} `json:"usage"`
		}
		if len(head.Payload) == 0 || json.Unmarshal(head.Payload, &rec) != nil || rec.Usage == nil {
			return
		}
		u := rec.Usage
		total := u.TotalTokens
		if total <= 0 {
			total = u.InputTokens + u.OutputTokens
		}
		if total <= 0 {
			return
		}
		key := "codex:" + rec.ResponseID
		if rec.ResponseID == "" {
			sum := sha1.Sum(line)
			key = "codex:sha1:" + hex.EncodeToString(sum[:])
		}
		st.Events[key] = provider.UsageEvent{
			Key:        key,
			Timestamp:  ts,
			Total:      total,
			Input:      u.InputTokens,
			Output:     u.OutputTokens,
			Reasoning:  u.ReasoningOutputTokens,
			CacheRead:  u.CachedInputTokens,
			CacheWrite: u.CacheWriteInputTokens,
		}

	case "event_msg":
		var payload struct {
			Type       string `json:"type"`
			RateLimits *struct {
				LimitID   string          `json:"limit_id"`
				Primary   *wireRateWindow `json:"primary"`
				Secondary *wireRateWindow `json:"secondary"`
				PlanType  string          `json:"plan_type"`
			} `json:"rate_limits"`
		}
		if len(head.Payload) == 0 || json.Unmarshal(head.Payload, &payload) != nil {
			return
		}
		if payload.Type != "token_count" || payload.RateLimits == nil {
			return
		}
		primary := fromWire(payload.RateLimits.Primary)
		secondary := fromWire(payload.RateLimits.Secondary)
		if primary == nil && secondary == nil {
			return
		}
		ri := &rateInfo{
			Ts:        ts,
			Primary:   primary,
			Secondary: secondary,
			PlanType:  strings.ToLower(strings.TrimSpace(payload.RateLimits.PlanType)),
		}
		if st.LatestRate == nil || !ri.Ts.Before(st.LatestRate.Ts) {
			st.LatestRate = ri
		}
	}
}

// resolveWindows mapea las ventanas por window_minutes (no por posición):
// la más corta es la corta (5h) y la más larga la larga (7d).
func resolveWindows(r *rateInfo, now time.Time) (short, long *contract.WindowUsage) {
	p, s := r.Primary, r.Secondary
	switch {
	case p != nil && s != nil:
		if p.WindowMinutes > 0 && s.WindowMinutes > 0 && s.WindowMinutes < p.WindowMinutes {
			short = resolveWindow(s, now, 18000)
			long = resolveWindow(p, now, 604800)
		} else {
			short = resolveWindow(p, now, 18000)
			long = resolveWindow(s, now, 604800)
		}
	case p != nil:
		if p.WindowMinutes >= 1440 {
			long = resolveWindow(p, now, 604800)
		} else {
			short = resolveWindow(p, now, 18000)
		}
	case s != nil:
		if s.WindowMinutes >= 1440 {
			long = resolveWindow(s, now, 604800)
		} else {
			short = resolveWindow(s, now, 18000)
		}
	}
	return short, long
}

func resolveWindow(w *rateWindow, now time.Time, defaultSeconds int) *contract.WindowUsage {
	if w == nil {
		return nil
	}
	secs := w.WindowMinutes * 60
	if secs <= 0 {
		secs = defaultSeconds
	}
	out := &contract.WindowUsage{WindowSeconds: secs}
	expired := false
	if w.ResetsAt != nil {
		rt := contract.TS(time.Unix(*w.ResetsAt, 0))
		if rt.After(now) {
			out.ResetsAt = &rt
			remaining := int64(rt.Sub(now).Seconds())
			if remaining < 0 {
				remaining = 0
			}
			out.ResetInSeconds = &remaining
		} else {
			// La ventana ya se reinició y todavía no hubo un nuevo reporte
			// del servidor: el consumo de la ventana nueva es 0.
			expired = true
		}
	}
	pct := w.UsedPercent
	if expired {
		pct = 0
	}
	if pct < 0 {
		pct = 0
	}
	out.Pct = contract.FloatPtr(pct)
	return out
}
