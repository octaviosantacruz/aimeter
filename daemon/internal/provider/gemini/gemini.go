// Package gemini implementa el proveedor local de Gemini / Antigravity CLI.
//
// Fuente principal: el comando oficial `agy usage --json` (Antigravity CLI,
// instalado como /opt/homebrew/bin/agy). Devuelve las cuotas reales del grupo
// "Gemini Models": dos buckets (5h y weekly) con remaining_fraction y
// reset_time; acá se convierten a porcentaje USADO (1 - remaining).
//
// La consulta a agy tarda ~4 s (consulta de red), así que:
//   - la primera vez sin caché se hace de forma sincrónica (para no mostrar
//     datos falsos);
//   - las siguientes actualizaciones corren en segundo plano cada 15 s usando
//     una caché persistida en gemini-state.json, sin bloquear el scan local;
//   - al terminar se dispara un hook que hace re-scan + push por SSE.
//
// Si agy no está instalado, se mantiene el fallback anterior: leer sesiones
// de Gemini CLI (~/.gemini/tmp/*/chats/*.json) como tokens sin porcentaje.
package gemini

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"aimeter/daemon/internal/config"
	"aimeter/daemon/internal/contract"
	"aimeter/daemon/internal/fsutil"
	"aimeter/daemon/internal/provider"
)

const (
	ID   = "gemini"
	Name = "Gemini"

	stateFileName = "gemini-state.json"
	agyCacheTTL   = 15 * time.Second
	agyCmdTimeout = 10 * time.Second
)

// Provider lee la cuota de Antigravity CLI (agy) o, como fallback, las
// sesiones locales de Gemini CLI.
type Provider struct {
	cfg config.Budgets

	// Fallback legacy (chats de Gemini CLI), en memoria.
	cache map[string]fileCache

	mu          sync.Mutex
	agyFetching bool
	onUpdate    func()
	// agyBinFixed permite a los tests forzar el binario (o desactivarlo con "").
	agyBin      string
	agyBinFixed bool
}

type fileCache struct {
	Size      int64
	ModTimeNs int64
	Events    []provider.UsageEvent
}

// New crea el proveedor Gemini.
func New(cfg config.Budgets) *Provider {
	return &Provider{cfg: cfg, cache: map[string]fileCache{}}
}

// SetUpdateHook registra un callback que se invoca cuando termina un refresco
// asincrónico de la cuota (el engine lo usa para re-escanear y empujar por SSE).
func (p *Provider) SetUpdateHook(fn func()) {
	p.mu.Lock()
	p.onUpdate = fn
	p.mu.Unlock()
}

// ID implementa provider.Provider.
func (p *Provider) ID() string { return ID }

// Name implementa provider.Provider.
func (p *Provider) Name() string { return Name }

// ScanLocal implementa provider.Provider.
func (p *Provider) ScanLocal(ctx context.Context, env provider.Env, now time.Time) contract.UsageSnapshot {
	if bin := p.effectiveAgyBin(); bin != "" {
		return p.scanAgy(ctx, env, now, bin)
	}
	return p.scanLegacyChats(ctx, env, now)
}

// MARK: - Antigravity CLI (agy usage --json)

func (p *Provider) effectiveAgyBin() string {
	if p.agyBinFixed {
		return p.agyBin
	}
	if v, ok := os.LookupEnv("AIMETER_AGY_BIN"); ok {
		v = strings.TrimSpace(v)
		if v == "" || v == "off" || v == "-" {
			return ""
		}
		if isExecutable(v) {
			return v
		}
	}
	if path, err := exec.LookPath("agy"); err == nil && isExecutable(path) {
		return path
	}
	for _, candidate := range []string{"/opt/homebrew/bin/agy", "/usr/local/bin/agy"} {
		if isExecutable(candidate) {
			return candidate
		}
	}
	return ""
}

func isExecutable(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0
}

type agyState struct {
	SchemaVersion int        `json:"schema_version"`
	FetchedAt     time.Time  `json:"fetched_at,omitempty"`
	LastAttemptAt time.Time  `json:"last_attempt_at,omitempty"`
	LastError     string     `json:"last_error,omitempty"`
	ShortPct      *float64   `json:"short_pct,omitempty"`
	ShortResetsAt *time.Time `json:"short_resets_at,omitempty"`
	LongPct       *float64   `json:"long_pct,omitempty"`
	LongResetsAt  *time.Time `json:"long_resets_at,omitempty"`
}

func loadAgyState(path string) agyState {
	st := agyState{SchemaVersion: contract.SchemaVersion}
	if path == "" {
		return st
	}
	if err := fsutil.ReadJSON(path, &st); err != nil {
		return agyState{SchemaVersion: contract.SchemaVersion}
	}
	return st
}

func saveAgyState(path string, st agyState) {
	if path == "" {
		return
	}
	st.SchemaVersion = contract.SchemaVersion
	_ = fsutil.WriteJSONAtomic(path, st, 0o600)
}

func (p *Provider) tryBeginAgyFetch() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.agyFetching {
		return false
	}
	p.agyFetching = true
	return true
}

func (p *Provider) endAgyFetch() {
	p.mu.Lock()
	p.agyFetching = false
	p.mu.Unlock()
}

func (p *Provider) updateHook() func() {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.onUpdate
}

// shouldAttemptAgy espacia los intentos (exitosos o fallidos) cada agyCacheTTL.
func shouldAttemptAgy(st agyState, now time.Time) bool {
	last := st.FetchedAt
	if st.LastAttemptAt.After(last) {
		last = st.LastAttemptAt
	}
	if last.IsZero() {
		return true
	}
	return now.Sub(last) >= agyCacheTTL
}

func (p *Provider) scanSnapshot(now time.Time) contract.UsageSnapshot {
	snap := provider.NewSnapshot(ID, Name, now)
	snap.Plan = provider.NormalizePlanLabel(p.cfg.Plan)
	return snap
}

func (p *Provider) scanAgy(ctx context.Context, env provider.Env, now time.Time, bin string) contract.UsageSnapshot {
	statePath := ""
	if env.DataDir != "" {
		statePath = filepath.Join(env.DataDir, stateFileName)
	}
	st := loadAgyState(statePath)
	hasData := st.ShortPct != nil || st.LongPct != nil
	attempt := shouldAttemptAgy(st, now)

	if attempt && !hasData {
		// Primera vez sin caché: fetch sincrónico (el engine escanea los
		// proveedores en paralelo, así que no frena a los demás).
		if p.tryBeginAgyFetch() {
			res, err := fetchAgyUsage(ctx, bin)
			p.endAgyFetch()
			if err != nil {
				st.LastAttemptAt = now.UTC()
				st.LastError = truncateMessage(err.Error(), 300)
				saveAgyState(statePath, st)
				snap := p.scanSnapshot(now)
				snap.Status = contract.StatusError
				snap.Error = &contract.ErrorInfo{Code: "agy_failed", Message: st.LastError}
				snap.Detail = "Antigravity CLI · agy usage"
				return snap
			}
			st = agyStateFromResult(res, now)
			saveAgyState(statePath, st)
		} else {
			snap := p.scanSnapshot(now)
			snap.Status = contract.StatusNoData
			snap.Detail = "Antigravity CLI · consultando cuota…"
			return snap
		}
	} else if attempt && hasData {
		// Refresco en segundo plano: la UI sigue mostrando la última cuota y
		// se actualiza por SSE apenas termina.
		if p.tryBeginAgyFetch() {
			go p.refreshAgyAsync(bin, statePath, now)
		}
	}

	return p.agySnapshot(st, now)
}

func (p *Provider) refreshAgyAsync(bin, statePath string, now time.Time) {
	defer p.endAgyFetch()
	ctx, cancel := context.WithTimeout(context.Background(), agyCmdTimeout)
	defer cancel()
	res, err := fetchAgyUsage(ctx, bin)

	st := loadAgyState(statePath)
	if err != nil {
		st.LastAttemptAt = now.UTC()
		st.LastError = truncateMessage(err.Error(), 300)
		saveAgyState(statePath, st)
	} else {
		st = agyStateFromResult(res, now)
		saveAgyState(statePath, st)
	}
	if hook := p.updateHook(); hook != nil {
		hook()
	}
}

func agyStateFromResult(res agyQuota, now time.Time) agyState {
	ts := now.UTC()
	st := agyState{
		SchemaVersion: contract.SchemaVersion,
		FetchedAt:     ts,
		LastAttemptAt: ts,
	}
	if res.shortPct != nil {
		v := *res.shortPct
		st.ShortPct = &v
	}
	if res.shortResets != nil {
		t := res.shortResets.UTC()
		st.ShortResetsAt = &t
	}
	if res.longPct != nil {
		v := *res.longPct
		st.LongPct = &v
	}
	if res.longResets != nil {
		t := res.longResets.UTC()
		st.LongResetsAt = &t
	}
	return st
}

func (p *Provider) agySnapshot(st agyState, now time.Time) contract.UsageSnapshot {
	snap := p.scanSnapshot(now)
	snap.ShortWindow = agyWindow(st.ShortPct, st.ShortResetsAt, 18000, now)
	snap.LongWindow = agyWindow(st.LongPct, st.LongResetsAt, 604800, now)
	hasPct := snap.ShortWindow.Pct != nil || snap.LongWindow.Pct != nil
	if hasPct {
		snap.Confidence = contract.ConfidenceExact
	}
	if !st.FetchedAt.IsZero() {
		snap.UpdatedAt = contract.TS(st.FetchedAt)
	}
	snap.Detail = "Antigravity CLI · agy usage"
	failed := st.LastError != ""
	switch {
	case failed && !hasPct:
		snap.Status = contract.StatusError
		snap.Error = &contract.ErrorInfo{Code: "agy_failed", Message: st.LastError}
	case failed && !st.FetchedAt.IsZero() && now.Sub(st.FetchedAt) >= agyCacheTTL:
		snap.Status = contract.StatusStale
		snap.Error = &contract.ErrorInfo{Code: "agy_refresh_failed", Message: st.LastError}
	case hasPct:
		snap.Status = contract.StatusOK
	default:
		snap.Status = contract.StatusNoData
		snap.Detail = "Antigravity CLI · sin límites activos"
	}
	contract.SyncSnapshot(&snap)
	return snap
}

func agyWindow(pct *float64, resets *time.Time, windowSeconds int, now time.Time) *contract.WindowUsage {
	w := &contract.WindowUsage{WindowSeconds: windowSeconds}
	if pct == nil {
		return w
	}
	if resets != nil {
		rt := contract.TS(*resets)
		if !rt.After(now) {
			w.Pct = contract.FloatPtr(0)
			return w
		}
		w.ResetsAt = &rt
		secs := int64(rt.Sub(now).Seconds())
		if secs < 0 {
			secs = 0
		}
		w.ResetInSeconds = &secs
	}
	p := *pct
	if p < 0 {
		p = 0
	}
	w.Pct = contract.FloatPtr(p)
	return w
}

type agyResponse struct {
	Status   string `json:"status"`
	Response string `json:"response"`
	Command  struct {
		Name string `json:"name"`
		Data struct {
			Groups []agyGroup `json:"groups"`
		} `json:"data"`
	} `json:"command"`
}

type agyGroup struct {
	Name    string      `json:"name"`
	Buckets []agyBucket `json:"buckets"`
}

type agyBucket struct {
	ID                string   `json:"id"`
	Name              string   `json:"name"`
	Window            string   `json:"window"`
	RemainingFraction *float64 `json:"remaining_fraction"`
	ResetTime         *string  `json:"reset_time"`
	Disabled          bool     `json:"disabled"`
}

type agyQuota struct {
	shortPct    *float64
	shortResets *time.Time
	longPct     *float64
	longResets  *time.Time
}

// fetchAgyUsage ejecuta `agy usage --json` y extrae los buckets del grupo
// "Gemini Models" (ignora "Claude and GPT models", que es otra cuota).
func fetchAgyUsage(ctx context.Context, bin string) (agyQuota, error) {
	runCtx, cancel := context.WithTimeout(ctx, agyCmdTimeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, bin, "usage", "--json")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			return agyQuota{}, fmt.Errorf("agy usage: timeout tras %s", agyCmdTimeout)
		}
		msg := lastNonEmptyLine(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return agyQuota{}, fmt.Errorf("agy usage: %s", msg)
	}

	var resp agyResponse
	if err := json.Unmarshal(stdout.Bytes(), &resp); err != nil {
		return agyQuota{}, fmt.Errorf("agy usage: salida JSON inválida: %v", err)
	}
	if resp.Status != "SUCCESS" {
		msg := strings.TrimSpace(resp.Response)
		if msg == "" {
			msg = "status " + resp.Status
		}
		return agyQuota{}, fmt.Errorf("agy usage: %s", msg)
	}

	var group *agyGroup
	for i := range resp.Command.Data.Groups {
		if strings.Contains(strings.ToLower(resp.Command.Data.Groups[i].Name), "gemini") {
			group = &resp.Command.Data.Groups[i]
			break
		}
	}
	if group == nil {
		return agyQuota{}, fmt.Errorf("agy usage: no se encontró el grupo Gemini Models")
	}

	var out agyQuota
	for _, b := range group.Buckets {
		if b.Disabled || b.RemainingFraction == nil {
			continue
		}
		frac := *b.RemainingFraction
		used := (1 - frac) * 100
		if math.IsNaN(used) || math.IsInf(used, 0) {
			continue
		}
		if used < 0 {
			used = 0
		} else if used > 100 {
			used = 100
		}
		var reset *time.Time
		if b.ResetTime != nil && *b.ResetTime != "" {
			if t, err := time.Parse(time.RFC3339Nano, *b.ResetTime); err == nil {
				u := t.UTC()
				reset = &u
			}
		}
		win := strings.ToLower(strings.TrimSpace(b.Window))
		v := used
		switch {
		case win == "5h" || strings.Contains(win, "5"):
			out.shortPct = &v
			out.shortResets = reset
		case win == "weekly" || strings.Contains(win, "week"):
			out.longPct = &v
			out.longResets = reset
		}
	}
	return out, nil
}

func lastNonEmptyLine(s string) string {
	lines := strings.Split(s, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if line := strings.TrimSpace(lines[i]); line != "" {
			return line
		}
	}
	return ""
}

func truncateMessage(s string, max int) string {
	s = strings.TrimSpace(s)
	if len(s) <= max {
		return s
	}
	return s[:max] + "…"
}

// MARK: - Fallback: sesiones locales de Gemini CLI (solo tokens)

func (p *Provider) scanLegacyChats(ctx context.Context, env provider.Env, now time.Time) contract.UsageSnapshot {
	snap := p.scanSnapshot(now)
	baseDir := filepath.Join(env.Home, ".gemini")
	if st, err := os.Stat(baseDir); err != nil || !st.IsDir() {
		snap.Status = contract.StatusNotDetected
		snap.Detail = "~/.gemini no existe"
		return snap
	}

	files, _ := filepath.Glob(filepath.Join(baseDir, "tmp", "*", "chats", "*.json"))
	if len(files) == 0 {
		snap.Status = contract.StatusNoData
		snap.Detail = "sin sesiones de Gemini CLI"
		return snap
	}

	events := map[string]provider.UsageEvent{}
	sessions := 0
	for _, path := range files {
		if err := ctx.Err(); err != nil {
			snap.Status = contract.StatusError
			snap.Error = &contract.ErrorInfo{Code: "canceled", Message: err.Error()}
			return snap
		}
		fi, err := os.Stat(path)
		if err != nil || fi.IsDir() {
			continue
		}
		sessions++
		cached, ok := p.cache[path]
		if !ok || cached.Size != fi.Size() || cached.ModTimeNs != fi.ModTime().UnixNano() {
			evs := parseChatFile(path, fi.ModTime())
			cached = fileCache{Size: fi.Size(), ModTimeNs: fi.ModTime().UnixNano(), Events: evs}
			p.cache[path] = cached
		}
		for _, ev := range cached.Events {
			events[ev.Key] = ev
		}
	}
	// Limpiar caché de archivos desaparecidos.
	for path := range p.cache {
		if _, err := os.Stat(path); err != nil {
			delete(p.cache, path)
		}
	}

	if len(events) == 0 {
		snap.Status = contract.StatusNoData
		snap.Detail = "sin mensajes con tokens en Gemini CLI"
		return snap
	}

	shortAgg := provider.Aggregate(events, now, provider.ShortWindow, nil)
	longAgg := provider.Aggregate(events, now, provider.LongWindow, nil)
	provider.ApplyRolling(&snap, shortAgg, longAgg, now, p.cfg.ShortBudget, p.cfg.LongBudget)
	if longAgg.Count == 0 {
		snap.Status = contract.StatusNoData
		snap.Detail = "sin mensajes con tokens en los últimos 7 días"
		return snap
	}
	snap.Status = contract.StatusOK
	snap.Detail = fmt.Sprintf("%d sesiones · %d mensajes (7d)", sessions, longAgg.Count)
	return snap
}

type chatTokens struct {
	Input    int64 `json:"input"`
	Output   int64 `json:"output"`
	Cached   int64 `json:"cached"`
	Thoughts int64 `json:"thoughts"`
	Tool     int64 `json:"tool"`
	Total    int64 `json:"total"`
}

type chatUsageMetadata struct {
	PromptTokenCount        int64 `json:"promptTokenCount"`
	CandidatesTokenCount    int64 `json:"candidatesTokenCount"`
	CachedContentTokenCount int64 `json:"cachedContentTokenCount"`
	ThoughtsTokenCount      int64 `json:"thoughtsTokenCount"`
	TotalTokenCount         int64 `json:"totalTokenCount"`
}

type chatMessage struct {
	ID            string             `json:"id"`
	Timestamp     json.RawMessage    `json:"timestamp"`
	Type          string             `json:"type"`
	Model         string             `json:"model"`
	Tokens        *chatTokens        `json:"tokens"`
	UsageMetadata *chatUsageMetadata `json:"usageMetadata"`
}

type chatFile struct {
	SessionID string          `json:"sessionId"`
	StartTime json.RawMessage `json:"startTime"`
	Messages  []chatMessage   `json:"messages"`
}

// parseChatFile extrae eventos de tokens de una sesión de Gemini CLI.
func parseChatFile(path string, fallback time.Time) []provider.UsageEvent {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var cf chatFile
	if err := json.Unmarshal(data, &cf); err != nil {
		return nil
	}
	base := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	sessionID := cf.SessionID
	if sessionID == "" {
		sessionID = base
	}
	start := parseFlexibleTime(cf.StartTime)
	if start.IsZero() {
		start = fallback.UTC()
	}

	out := make([]provider.UsageEvent, 0, len(cf.Messages))
	for i, m := range cf.Messages {
		ts := parseFlexibleTime(m.Timestamp)
		if ts.IsZero() {
			ts = start.Add(time.Duration(i) * time.Millisecond)
		}
		var (
			total                               int64
			input, output, reasoning, cacheRead int64
		)
		switch {
		case m.Tokens != nil && (m.Tokens.Total > 0 || m.Tokens.Input > 0 || m.Tokens.Output > 0):
			total = m.Tokens.Total
			if total <= 0 {
				total = m.Tokens.Input + m.Tokens.Output
			}
			input, output, reasoning, cacheRead = m.Tokens.Input, m.Tokens.Output, m.Tokens.Thoughts, m.Tokens.Cached
		case m.UsageMetadata != nil && (m.UsageMetadata.TotalTokenCount > 0 || m.UsageMetadata.PromptTokenCount > 0 || m.UsageMetadata.CandidatesTokenCount > 0):
			total = m.UsageMetadata.TotalTokenCount
			if total <= 0 {
				total = m.UsageMetadata.PromptTokenCount + m.UsageMetadata.CandidatesTokenCount
			}
			input = m.UsageMetadata.PromptTokenCount
			output = m.UsageMetadata.CandidatesTokenCount
			reasoning = m.UsageMetadata.ThoughtsTokenCount
			cacheRead = m.UsageMetadata.CachedContentTokenCount
		}
		if total <= 0 {
			continue
		}
		id := m.ID
		if id == "" {
			id = strconv.Itoa(i)
		}
		key := "gemini:" + sessionID + "#" + id
		out = append(out, provider.UsageEvent{
			Key:       key,
			Timestamp: ts.UTC(),
			Total:     total,
			Input:     input,
			Output:    output,
			Reasoning: reasoning,
			CacheRead: cacheRead,
		})
	}
	return out
}

// parseFlexibleTime acepta RFC 3339 (string), o epoch numérico en segundos o
// milisegundos.
func parseFlexibleTime(raw json.RawMessage) time.Time {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return time.Time{}
	}
	if raw[0] == '"' {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return time.Time{}
		}
		s = strings.TrimSpace(s)
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05.000Z", "2006-01-02 15:04:05"} {
			if t, err := time.Parse(layout, s); err == nil {
				return t.UTC()
			}
		}
		return time.Time{}
	}
	f, err := strconv.ParseFloat(string(raw), 64)
	if err != nil || f <= 0 {
		return time.Time{}
	}
	if f > 1e11 {
		return time.UnixMilli(int64(f)).UTC()
	}
	return time.Unix(int64(f), 0).UTC()
}
