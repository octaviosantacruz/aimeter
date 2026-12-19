package engine

import (
	"context"
	"reflect"
	"sync"
	"testing"
	"time"

	"aimeter/daemon/internal/contract"
	"aimeter/daemon/internal/provider"
)

type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *testClock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = t
}

type fakeProvider struct {
	mu        sync.Mutex
	id, name  string
	snaps     []contract.UsageSnapshot
	calls     int
	panicNext bool
}

func (f *fakeProvider) ID() string   { return f.id }
func (f *fakeProvider) Name() string { return f.name }

func (f *fakeProvider) ScanLocal(_ context.Context, _ provider.Env, now time.Time) contract.UsageSnapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.panicNext {
		f.panicNext = false
		panic("boom")
	}
	if len(f.snaps) == 0 {
		return contract.UsageSnapshot{
			ProviderID: f.id, Name: f.name, Source: contract.SourceLocal,
			Status: contract.StatusNoData, Confidence: contract.ConfidenceNone,
			UpdatedAt: contract.TS(now),
		}
	}
	idx := f.calls
	if idx >= len(f.snaps) {
		idx = len(f.snaps) - 1
	}
	f.calls++
	return cloneSnapshot(f.snaps[idx])
}

func (f *fakeProvider) setSnapshots(snaps ...contract.UsageSnapshot) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.snaps = snaps
	f.calls = 0
}

func (f *fakeProvider) setPanic() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.panicNext = true
}

func f64(v float64) *float64 { return contract.FloatPtr(v) }
func i64(v int64) *int64     { return contract.Int64Ptr(v) }

func tptr(t time.Time) *time.Time {
	x := contract.TS(t)
	return &x
}

func makeSnap(id, name, status, confidence string, updated time.Time, shortPct, longPct *float64, shortReset, longReset *time.Time, tokens *contract.TokenTotals) contract.UsageSnapshot {
	snap := contract.UsageSnapshot{
		ProviderID: id,
		Name:       name,
		Source:     contract.SourceLocal,
		Status:     status,
		Confidence: confidence,
		UpdatedAt:  contract.TS(updated),
		Tokens:     tokens,
	}
	if shortPct != nil || shortReset != nil {
		snap.ShortWindow = &contract.WindowUsage{Pct: shortPct, WindowSeconds: 18000}
		if shortReset != nil {
			t := contract.TS(*shortReset)
			snap.ShortWindow.ResetsAt = &t
		}
	}
	if longPct != nil || longReset != nil {
		snap.LongWindow = &contract.WindowUsage{Pct: longPct, WindowSeconds: 604800}
		if longReset != nil {
			t := contract.TS(*longReset)
			snap.LongWindow.ResetsAt = &t
		}
	}
	if tokens != nil {
		snap.TokensUsed = contract.Int64Ptr(tokens.ShortWindow)
	}
	contract.SyncSnapshot(&snap)
	return snap
}

func notDetected(id, name string, now time.Time) contract.UsageSnapshot {
	s := makeSnap(id, name, contract.StatusNotDetected, contract.ConfidenceNone, now, nil, nil, nil, nil, nil)
	s.Detail = "no detectado (fake)"
	return s
}

func tokensOf(short, long int64) *contract.TokenTotals {
	return &contract.TokenTotals{
		ShortWindow: short,
		LongWindow:  long,
		LongBreakdown: &contract.TokenBreakdown{
			Input: long / 2, Output: long / 4, CacheRead: long / 4,
		},
	}
}

func webSnapshot(providerID string, captured time.Time, plan string, shortPct, longPct float64, shortReset, longReset time.Time) contract.IngestSnapshot {
	return contract.IngestSnapshot{
		ProviderID: providerID,
		Source:     contract.SourceWeb,
		Plan:       plan,
		CapturedAt: captured,
		Origin:     webOrigin(providerID),
		ShortWindow: &contract.IngestWindow{
			Pct: f64(shortPct), WindowSeconds: 18000, ResetsAt: tptr(shortReset),
		},
		LongWindow: &contract.IngestWindow{
			Pct: f64(longPct), WindowSeconds: 604800, ResetsAt: tptr(longReset),
		},
	}
}

func webOrigin(providerID string) string {
	switch providerID {
	case "claude":
		return "https://claude.ai/settings/usage"
	case "codex":
		return "https://chatgpt.com/codex/settings/usage"
	case "gemini":
		return "https://gemini.google.com/usage"
	default:
		return "https://example.com/usage"
	}
}

func ingestOne(eng *Engine, snap contract.IngestSnapshot) contract.IngestResponse {
	return eng.Ingest(contract.IngestRequest{
		SchemaVersion: contract.SchemaVersion,
		Client:        "aimeter-extension/0.1.0",
		Snapshots:     []contract.IngestSnapshot{snap},
	})
}

func newTestEngine(t *testing.T, clock *testClock, dataDir string, providers ...provider.Provider) *Engine {
	t.Helper()
	return New(Options{
		Providers:    providers,
		DataDir:      dataDir,
		Home:         t.TempDir(),
		Version:      "0.1.0",
		PID:          4711,
		ScanInterval: 30 * time.Second,
		Now:          clock.Now,
	})
}

type hookProvider struct {
	fakeProvider
	hookMu sync.Mutex
	hook   func()
}

func (h *hookProvider) SetUpdateHook(fn func()) {
	h.hookMu.Lock()
	h.hook = fn
	h.hookMu.Unlock()
}

func (h *hookProvider) triggerHook() {
	h.hookMu.Lock()
	fn := h.hook
	h.hookMu.Unlock()
	if fn != nil {
		fn()
	}
}

func providerByID(t *testing.T, u contract.UsageResponse, id string) contract.ProviderUsage {
	t.Helper()
	for _, p := range u.Providers {
		if p.ProviderID == id {
			return p
		}
	}
	t.Fatalf("proveedor %q no está en la respuesta", id)
	return contract.ProviderUsage{}
}

func TestMergeEstimatedLocalThenFreshWebThenStaleWeb(t *testing.T) {
	now := time.Date(2026, 12, 19, 15, 0, 0, 0, time.UTC)
	clock := &testClock{t: now}
	dataDir := t.TempDir()

	local := makeSnap("claude", "Claude", contract.StatusOK, contract.ConfidenceEstimated, now,
		f64(28.4), f64(12.1), tptr(now.Add(4*time.Hour)), tptr(now.Add(6*24*time.Hour)), tokensOf(1150, 1265))
	cp := &fakeProvider{id: "claude", name: "Claude", snaps: []contract.UsageSnapshot{local}}
	eng := newTestEngine(t, clock, dataDir, cp)

	u := eng.Refresh(2 * time.Second)
	p := providerByID(t, u, "claude")
	if p.Status != contract.StatusOK || p.Source != contract.SourceLocal || p.Confidence != contract.ConfidenceEstimated {
		t.Fatalf("estado inicial = status %s source %s confidence %s", p.Status, p.Source, p.Confidence)
	}
	if !reflect.DeepEqual(p.Sources, []string{"local"}) {
		t.Fatalf("sources inicial = %v", p.Sources)
	}
	if p.ShortWindowPct == nil || *p.ShortWindowPct != 28.4 || p.LongWindowPct == nil || *p.LongWindowPct != 12.1 {
		t.Fatalf("pcts iniciales = %v / %v", p.ShortWindowPct, p.LongWindowPct)
	}
	if p.ResetInSeconds == nil || *p.ResetInSeconds != 4*3600 {
		t.Fatalf("reset inicial = %v", p.ResetInSeconds)
	}
	if len(p.Snapshots) != 1 || p.Snapshots[0].Source != contract.SourceLocal {
		t.Fatalf("snapshots iniciales = %+v", p.Snapshots)
	}

	// Web fresca (hace 2 min) con Claude local estimado: gana web para pct,
	// local aporta tokens.
	captured := now.Add(-2 * time.Minute)
	resp := ingestOne(eng, webSnapshot("claude", captured, "max", 42, 31, now.Add(3*time.Hour), now.Add(5*24*time.Hour)))
	if resp.Accepted != 1 || resp.Rejected != 0 {
		t.Fatalf("ingest = %+v", resp)
	}
	p = providerByID(t, eng.Usage(), "claude")
	if p.Source != contract.SourceWeb || p.Confidence != contract.ConfidenceExact || p.Status != contract.StatusOK {
		t.Fatalf("con web: source %s confidence %s status %s", p.Source, p.Confidence, p.Status)
	}
	if !reflect.DeepEqual(p.Sources, []string{"local", "web"}) {
		t.Fatalf("sources con web = %v", p.Sources)
	}
	if p.Plan != "max" {
		t.Fatalf("plan = %q, quiero max", p.Plan)
	}
	if *p.ShortWindowPct != 42 || *p.LongWindowPct != 31 {
		t.Fatalf("pcts con web = %v / %v", *p.ShortWindowPct, *p.LongWindowPct)
	}
	if p.ResetInSeconds == nil || *p.ResetInSeconds != 3*3600 {
		t.Fatalf("reset con web = %v, quiero 10800", p.ResetInSeconds)
	}
	if p.TokensUsed == nil || *p.TokensUsed != 1150 || p.Tokens == nil || p.Tokens.LongWindow != 1265 {
		t.Fatalf("tokens deben venir de local: used=%v tokens=%+v", p.TokensUsed, p.Tokens)
	}
	if len(p.Snapshots) != 2 || p.Snapshots[0].Source != contract.SourceLocal || p.Snapshots[1].Source != contract.SourceWeb {
		t.Fatalf("snapshots con web = %+v", p.Snapshots)
	}
	ws := p.Snapshots[1]
	if ws.ShortWindow == nil || ws.ShortWindow.ResetInSeconds == nil || *ws.ShortWindow.ResetInSeconds != 3*3600 {
		t.Fatalf("snapshot web sin reset normalizado: %+v", ws.ShortWindow)
	}
	if !p.UpdatedAt.Equal(now) {
		t.Fatalf("updated_at = %v, quiero %v (max de local y web)", p.UpdatedAt, now)
	}

	// 20 minutos después la web tiene 22 min (> TTL 15 min): vuelve el estimado local.
	clock.Set(now.Add(20 * time.Minute))
	p = providerByID(t, eng.Usage(), "claude")
	if p.Source != contract.SourceLocal || p.Confidence != contract.ConfidenceEstimated || p.Status != contract.StatusOK {
		t.Fatalf("con web stale: source %s confidence %s status %s", p.Source, p.Confidence, p.Status)
	}
	if !reflect.DeepEqual(p.Sources, []string{"local"}) {
		t.Fatalf("sources con web stale = %v", p.Sources)
	}
	if *p.ShortWindowPct != 28.4 {
		t.Fatalf("short pct con web stale = %v, quiero 28.4", *p.ShortWindowPct)
	}
	if len(p.Snapshots) != 1 {
		t.Fatalf("web stale no debe aparecer cuando local es utilizable: %d snapshots", len(p.Snapshots))
	}
	if p.ResetInSeconds == nil || *p.ResetInSeconds != 4*3600-20*60 {
		t.Fatalf("reset a los 20m = %v, quiero %d", p.ResetInSeconds, 4*3600-20*60)
	}
}

func TestWebStaleFallbackWhenLocalHasNoData(t *testing.T) {
	t0 := time.Date(2026, 12, 19, 15, 0, 0, 0, time.UTC)
	clock := &testClock{t: t0}
	cp := &fakeProvider{id: "claude", name: "Claude", snaps: []contract.UsageSnapshot{notDetected("claude", "Claude", t0)}}
	eng := newTestEngine(t, clock, t.TempDir(), cp)
	eng.Refresh(2 * time.Second)

	// Caso 1: short expira a los 30 min, long sigue vigente a la hora.
	if resp := ingestOne(eng, webSnapshot("claude", t0, "pro", 42, 31, t0.Add(30*time.Minute), t0.Add(5*24*time.Hour))); resp.Accepted != 1 {
		t.Fatalf("ingest = %+v", resp)
	}
	clock.Set(t0.Add(time.Hour))
	p := providerByID(t, eng.Usage(), "claude")
	if p.Status != contract.StatusStale || p.Source != contract.SourceWeb || p.Confidence != contract.ConfidenceExact {
		t.Fatalf("fallback stale: status %s source %s confidence %s", p.Status, p.Source, p.Confidence)
	}
	if !reflect.DeepEqual(p.Sources, []string{"web"}) {
		t.Fatalf("sources = %v, quiero [web]", p.Sources)
	}
	if p.Plan != "pro" {
		t.Fatalf("plan = %q", p.Plan)
	}
	if p.ShortWindowPct == nil || *p.ShortWindowPct != 0 {
		t.Fatalf("short expirada debe quedar en 0, tuve %v", p.ShortWindowPct)
	}
	if p.ShortWindow == nil || p.ShortWindow.ResetsAt != nil || p.ShortWindow.ResetInSeconds != nil {
		t.Fatalf("short expirada no debe tener reset: %+v", p.ShortWindow)
	}
	if p.LongWindowPct == nil || *p.LongWindowPct != 31 {
		t.Fatalf("long pct = %v, quiero 31", p.LongWindowPct)
	}
	if p.LongWindow.ResetInSeconds == nil || *p.LongWindow.ResetInSeconds != int64((5*24-1)*time.Hour/time.Second) {
		t.Fatalf("long reset = %v", p.LongWindow.ResetInSeconds)
	}
	if len(p.Snapshots) != 2 || p.Snapshots[0].Status != contract.StatusNotDetected ||
		p.Snapshots[1].Source != contract.SourceWeb || p.Snapshots[1].Status != contract.StatusStale {
		t.Fatalf("snapshots = %+v", p.Snapshots)
	}
	if p.Error != nil || !p.UpdatedAt.Equal(t0) {
		t.Fatalf("error=%+v updated_at=%v", p.Error, p.UpdatedAt)
	}

	// Caso 2: a las 25 h la web supera el máximo de 24 h: no queda nada.
	clock.Set(t0.Add(25 * time.Hour))
	p = providerByID(t, eng.Usage(), "claude")
	if p.Status != contract.StatusNotDetected || p.Source != contract.SourceNone || p.Confidence != contract.ConfidenceNone {
		t.Fatalf("web vencida: status %s source %s confidence %s", p.Status, p.Source, p.Confidence)
	}
	if len(p.Sources) != 0 || p.ShortWindowPct != nil || p.LongWindowPct != nil || p.Tokens != nil {
		t.Fatalf("web vencida no debe aportar nada: %+v", p)
	}
	if len(p.Snapshots) != 1 || p.Snapshots[0].Status != contract.StatusNotDetected {
		t.Fatalf("solo debe quedar el snapshot local not_detected: %+v", p.Snapshots)
	}

	// Caso 3: stale dentro del TTL de 15 min pero con ventanas vigentes.
	clock.Set(t0)
	cp2 := &fakeProvider{id: "claude", name: "Claude", snaps: []contract.UsageSnapshot{notDetected("claude", "Claude", t0)}}
	eng2 := newTestEngine(t, clock, t.TempDir(), cp2)
	eng2.Refresh(2 * time.Second)
	ingestOne(eng2, webSnapshot("claude", t0, "max", 42, 31, t0.Add(3*time.Hour), t0.Add(5*24*time.Hour)))
	clock.Set(t0.Add(20 * time.Minute))
	p = providerByID(t, eng2.Usage(), "claude")
	if p.Status != contract.StatusStale || p.ShortWindowPct == nil || *p.ShortWindowPct != 42 {
		t.Fatalf("stale con ventana vigente: %+v", p)
	}
	if p.ResetInSeconds == nil || *p.ResetInSeconds != 3*3600-20*60 {
		t.Fatalf("reset stale = %v, quiero %d", p.ResetInSeconds, 3*3600-20*60)
	}
}

func TestExactLocalBeatsOlderWebAndLosesToNewerWeb(t *testing.T) {
	now := time.Date(2026, 12, 19, 15, 0, 0, 0, time.UTC)
	clock := &testClock{t: now}
	local := makeSnap("codex", "Codex", contract.StatusOK, contract.ConfidenceExact, now.Add(-1*time.Minute),
		f64(52), f64(65), tptr(now.Add(2*time.Hour)), tptr(now.Add(5*24*time.Hour)), tokensOf(120, 170))
	local.Plan = "plus"
	cp := &fakeProvider{id: "codex", name: "Codex", snaps: []contract.UsageSnapshot{local}}
	eng := newTestEngine(t, clock, t.TempDir(), cp)
	eng.Refresh(2 * time.Second)

	// Web fresca pero 2 minutos más vieja que el último rate_limits local.
	ingestOne(eng, webSnapshot("codex", now.Add(-3*time.Minute), "pro", 60, 70, now.Add(150*time.Minute), now.Add(6*24*time.Hour)))
	p := providerByID(t, eng.Usage(), "codex")
	if p.Source != contract.SourceLocal || *p.ShortWindowPct != 52 || *p.LongWindowPct != 65 {
		t.Fatalf("local exacto más nuevo debe ganar: source %s pct %v/%v", p.Source, p.ShortWindowPct, p.LongWindowPct)
	}
	if p.Plan != "plus" || p.Confidence != contract.ConfidenceExact {
		t.Fatalf("plan/confidence = %s/%s", p.Plan, p.Confidence)
	}
	if !reflect.DeepEqual(p.Sources, []string{"local"}) || len(p.Snapshots) != 1 {
		t.Fatalf("sources/snapshots = %v / %d", p.Sources, len(p.Snapshots))
	}
	if p.ResetInSeconds == nil || *p.ResetInSeconds != 2*3600 {
		t.Fatalf("reset = %v, quiero 7200", p.ResetInSeconds)
	}

	// Web más nueva (hace 10 s): gana web para pct, local sigue aportando tokens.
	ingestOne(eng, webSnapshot("codex", now.Add(-10*time.Second), "pro", 60, 70, now.Add(150*time.Minute), now.Add(6*24*time.Hour)))
	p = providerByID(t, eng.Usage(), "codex")
	if p.Source != contract.SourceWeb || *p.ShortWindowPct != 60 || *p.LongWindowPct != 70 {
		t.Fatalf("web más nueva debe ganar: source %s pct %v/%v", p.Source, p.ShortWindowPct, p.LongWindowPct)
	}
	if !reflect.DeepEqual(p.Sources, []string{"local", "web"}) {
		t.Fatalf("sources = %v, quiero [local web]", p.Sources)
	}
	if p.Plan != "pro" || p.Confidence != contract.ConfidenceExact {
		t.Fatalf("plan/confidence = %s/%s", p.Plan, p.Confidence)
	}
	if p.TokensUsed == nil || *p.TokensUsed != 120 || p.Tokens == nil || p.Tokens.LongWindow != 170 {
		t.Fatalf("tokens deben seguir viniendo de local: used=%v", p.TokensUsed)
	}
	if p.ResetInSeconds == nil || *p.ResetInSeconds != 150*60 {
		t.Fatalf("reset web = %v, quiero 9000", p.ResetInSeconds)
	}
	if len(p.Snapshots) != 2 || p.Snapshots[0].Source != contract.SourceLocal || p.Snapshots[1].Source != contract.SourceWeb {
		t.Fatalf("snapshots = %+v", p.Snapshots)
	}
	if !p.UpdatedAt.Equal(now.Add(-10 * time.Second)) {
		t.Fatalf("updated_at = %v, quiero %v", p.UpdatedAt, now.Add(-10*time.Second))
	}
}

func TestTokensOnlyWithExpiredRollingResetStaysWithoutPct(t *testing.T) {
	now := time.Date(2026, 12, 19, 16, 0, 0, 0, time.UTC)
	clock := &testClock{t: now}
	// Snapshot local solo tokens con resets_at ya vencido (ventana rodante).
	local := makeSnap("opencode", "OpenCode", contract.StatusOK, contract.ConfidenceNone, now,
		nil, nil, tptr(now.Add(-time.Minute)), tptr(now.Add(6*24*time.Hour)), tokensOf(1000, 2000))
	oc := &fakeProvider{id: "opencode", name: "OpenCode", snaps: []contract.UsageSnapshot{local}}
	eng := newTestEngine(t, clock, t.TempDir(), oc)
	eng.Refresh(2 * time.Second)

	p := providerByID(t, eng.Usage(), "opencode")
	if p.ShortWindowPct != nil || p.LongWindowPct != nil {
		t.Fatalf("tokens-only no debe inventar pct 0 tras rollover: %v / %v", p.ShortWindowPct, p.LongWindowPct)
	}
	if p.Confidence != contract.ConfidenceNone {
		t.Fatalf("confidence = %s, quiero none", p.Confidence)
	}
	if p.ShortWindow == nil || p.ShortWindow.Pct != nil || p.ShortWindow.ResetsAt != nil || p.ShortWindow.ResetInSeconds != nil {
		t.Fatalf("ventana corta expirada sin pct = %+v", p.ShortWindow)
	}
	if p.TokensUsed == nil || *p.TokensUsed != 1000 {
		t.Fatalf("tokens_used = %v", p.TokensUsed)
	}
}

func TestTokensOnlyAndNotDetected(t *testing.T) {
	now := time.Date(2026, 12, 19, 15, 0, 0, 0, time.UTC)
	clock := &testClock{t: now}
	oc := &fakeProvider{id: "opencode", name: "OpenCode", snaps: []contract.UsageSnapshot{
		makeSnap("opencode", "OpenCode", contract.StatusOK, contract.ConfidenceNone, now,
			nil, nil, tptr(now.Add(4*time.Hour)), tptr(now.Add(6*24*time.Hour)), tokensOf(1155, 1165)),
	}}
	gm := &fakeProvider{id: "gemini", name: "Gemini", snaps: []contract.UsageSnapshot{notDetected("gemini", "Gemini", now)}}
	eng := newTestEngine(t, clock, t.TempDir(), oc, gm)
	eng.Refresh(2 * time.Second)
	u := eng.Usage()

	p := providerByID(t, u, "opencode")
	if p.Status != contract.StatusOK || p.Source != contract.SourceLocal || p.Confidence != contract.ConfidenceNone {
		t.Fatalf("opencode: status %s source %s confidence %s", p.Status, p.Source, p.Confidence)
	}
	if p.ShortWindowPct != nil || p.LongWindowPct != nil {
		t.Fatalf("opencode sin presupuesto no debe tener pct: %v/%v", p.ShortWindowPct, p.LongWindowPct)
	}
	if p.TokensUsed == nil || *p.TokensUsed != 1155 || p.Tokens == nil || p.Tokens.LongWindow != 1165 {
		t.Fatalf("opencode tokens = %v / %+v", p.TokensUsed, p.Tokens)
	}
	if p.ResetInSeconds == nil || *p.ResetInSeconds != 4*3600 {
		t.Fatalf("opencode reset = %v", p.ResetInSeconds)
	}
	if !reflect.DeepEqual(p.Sources, []string{"local"}) || len(p.Snapshots) != 1 {
		t.Fatalf("opencode sources/snapshots = %v / %d", p.Sources, len(p.Snapshots))
	}

	g := providerByID(t, u, "gemini")
	if g.Status != contract.StatusNotDetected || g.Source != contract.SourceNone || g.Confidence != contract.ConfidenceNone {
		t.Fatalf("gemini: status %s source %s confidence %s", g.Status, g.Source, g.Confidence)
	}
	if len(g.Sources) != 0 || len(g.Snapshots) != 1 || g.Snapshots[0].Status != contract.StatusNotDetected ||
		g.ShortWindow != nil || g.Tokens != nil || g.Snapshots[0].Detail == "" {
		t.Fatalf("gemini no detectado no debe traer datos: %+v", g)
	}
	if !g.UpdatedAt.Equal(now) {
		t.Fatalf("gemini updated_at = %v", g.UpdatedAt)
	}
}

func TestIngestValidationAndPersistence(t *testing.T) {
	now := time.Date(2026, 12, 19, 15, 0, 0, 0, time.UTC)
	clock := &testClock{t: now}
	dataDir := t.TempDir()
	cp := &fakeProvider{id: "claude", name: "Claude", snaps: []contract.UsageSnapshot{notDetected("claude", "Claude", now)}}
	cx := &fakeProvider{id: "codex", name: "Codex", snaps: []contract.UsageSnapshot{notDetected("codex", "Codex", now)}}
	gm := &fakeProvider{id: "gemini", name: "Gemini", snaps: []contract.UsageSnapshot{notDetected("gemini", "Gemini", now)}}
	eng := newTestEngine(t, clock, dataDir, cp, cx, gm)
	eng.Refresh(2 * time.Second)

	validClaude := webSnapshot("claude", now.Add(-1*time.Minute), "max", 42, 31, now.Add(3*time.Hour), now.Add(5*24*time.Hour))
	validCodex := webSnapshot("codex", now.Add(-30*time.Second), "plus", 52, 65, now.Add(2*time.Hour), now.Add(5*24*time.Hour))
	validGemini := webSnapshot("gemini", now.Add(-20*time.Second), "", 10, 5, now.Add(1*time.Hour), now.Add(2*24*time.Hour))

	unknown := validClaude
	unknown.ProviderID = "foo"

	badSource := validClaude
	badSource.Source = contract.SourceLocal

	badOrigin := validClaude
	badOrigin.Origin = "https://evil.example/usage"

	httpOrigin := validClaude
	httpOrigin.Origin = "http://claude.ai/settings/usage"

	stale := validClaude
	stale.CapturedAt = now.Add(-10 * time.Minute)

	future := validClaude
	future.CapturedAt = now.Add(10 * time.Minute)

	pctHigh := validClaude
	pctHigh.ShortWindow = &contract.IngestWindow{Pct: f64(1001), WindowSeconds: 18000}

	pctNeg := validClaude
	pctNeg.ShortWindow = &contract.IngestWindow{Pct: f64(-1), WindowSeconds: 18000}

	badWindow := validClaude
	badWindow.ShortWindow = &contract.IngestWindow{Pct: f64(10), WindowSeconds: 10}

	noWindows := validClaude
	noWindows.ShortWindow = nil
	noWindows.LongWindow = nil

	req := contract.IngestRequest{
		SchemaVersion: contract.SchemaVersion,
		Client:        "aimeter-extension/0.1.0",
		Snapshots: []contract.IngestSnapshot{
			validClaude, unknown, badSource, badOrigin, httpOrigin, stale, future, pctHigh, pctNeg, badWindow, noWindows,
			validCodex, validGemini,
		},
	}
	resp := eng.Ingest(req)
	if resp.Accepted != 3 || resp.Rejected != 10 {
		t.Fatalf("accepted/rejected = %d/%d, quiero 3/10 (errores: %+v)", resp.Accepted, resp.Rejected, resp.Errors)
	}
	wantErrors := []struct {
		index int
		code  string
	}{
		{1, "unknown_provider"}, {2, "bad_source"}, {3, "bad_origin"}, {4, "bad_origin"},
		{5, "stale_capture"}, {6, "future_capture"}, {7, "bad_pct"}, {8, "bad_pct"},
		{9, "bad_window_seconds"}, {10, "missing_windows"},
	}
	if len(resp.Errors) != len(wantErrors) {
		t.Fatalf("errores = %+v", resp.Errors)
	}
	for i, want := range wantErrors {
		got := resp.Errors[i]
		if got.Index != want.index || got.Code != want.code || got.Message == "" {
			t.Errorf("error[%d] = %+v, quiero index %d code %s", i, got, want.index, want.code)
		}
	}

	// Lo aceptado se ve en el merge inmediatamente.
	u := eng.Usage()
	p := providerByID(t, u, "claude")
	if p.Source != contract.SourceWeb || *p.ShortWindowPct != 42 || !reflect.DeepEqual(p.Sources, []string{"web"}) {
		t.Fatalf("claude tras ingest: %+v", p)
	}
	if len(p.Snapshots) != 2 || p.Snapshots[0].Status != contract.StatusNotDetected || p.Snapshots[1].Source != contract.SourceWeb {
		t.Fatalf("snapshots de claude tras ingest: %+v", p.Snapshots)
	}
	if p.Plan != "max" || p.ShortWindow == nil || p.ShortWindow.WindowSeconds != 18000 {
		t.Fatalf("claude plan/ventana: %+v", p)
	}

	// Heartbeat de la extensión.
	eng.Hello("0.1.0", "aimeter-extension")
	u = eng.Usage()
	if !u.Extension.Connected || u.Extension.Version != "0.1.0" || u.Extension.LastSeenAt == nil {
		t.Fatalf("extension tras hello = %+v", u.Extension)
	}

	// Persistencia: un engine nuevo con el mismo dataDir conserva web y heartbeat.
	clock.Set(now.Add(60 * time.Second))
	cp2 := &fakeProvider{id: "claude", name: "Claude", snaps: []contract.UsageSnapshot{notDetected("claude", "Claude", now.Add(60*time.Second))}}
	cx2 := &fakeProvider{id: "codex", name: "Codex", snaps: []contract.UsageSnapshot{notDetected("codex", "Codex", now.Add(60*time.Second))}}
	gm2 := &fakeProvider{id: "gemini", name: "Gemini", snaps: []contract.UsageSnapshot{notDetected("gemini", "Gemini", now.Add(60*time.Second))}}
	eng2 := newTestEngine(t, clock, dataDir, cp2, cx2, gm2)
	u2 := eng2.Usage()
	p2 := providerByID(t, u2, "claude")
	if p2.Source != contract.SourceWeb || *p2.ShortWindowPct != 42 || p2.Status != contract.StatusOK {
		t.Fatalf("web no persistió: %+v", p2)
	}
	if !u2.Extension.Connected {
		t.Fatalf("heartbeat no persistió: %+v", u2.Extension)
	}
	// A los 200 s del hello (> 180 s) la extensión figura desconectada.
	clock.Set(now.Add(200 * time.Second))
	if u3 := eng2.Usage(); u3.Extension.Connected {
		t.Fatalf("extensión debería estar desconectada a los 200 s: %+v", u3.Extension)
	}
}

func TestErrorRetainsLastGoodAsStaleAndPanicRecovery(t *testing.T) {
	now := time.Date(2026, 12, 19, 15, 0, 0, 0, time.UTC)
	clock := &testClock{t: now}
	okSnap := makeSnap("claude", "Claude", contract.StatusOK, contract.ConfidenceEstimated, now,
		f64(20), f64(10), tptr(now.Add(3*time.Hour)), tptr(now.Add(5*24*time.Hour)), tokensOf(100, 200))
	errSnap := contract.UsageSnapshot{
		ProviderID: "claude", Name: "Claude", Source: contract.SourceLocal,
		Status: contract.StatusError, Confidence: contract.ConfidenceNone, UpdatedAt: now,
		Error: &contract.ErrorInfo{Code: "scan_failed", Message: "disco lleno"},
	}
	cp := &fakeProvider{id: "claude", name: "Claude", snaps: []contract.UsageSnapshot{okSnap, errSnap}}
	eng := newTestEngine(t, clock, t.TempDir(), cp)

	eng.Refresh(2 * time.Second)
	p := providerByID(t, eng.Usage(), "claude")
	if p.Status != contract.StatusOK || *p.ShortWindowPct != 20 {
		t.Fatalf("primer scan = %s / %v", p.Status, p.ShortWindowPct)
	}

	// Segundo scan devuelve error: se conserva el último bueno como stale.
	eng.Refresh(2 * time.Second)
	p = providerByID(t, eng.Usage(), "claude")
	if p.Status != contract.StatusStale || p.Source != contract.SourceLocal {
		t.Fatalf("tras error: status %s source %s", p.Status, p.Source)
	}
	if p.TokensUsed == nil || *p.TokensUsed != 100 || p.ShortWindowPct == nil || *p.ShortWindowPct != 20 {
		t.Fatalf("debe conservar los datos previos: used=%v pct=%v", p.TokensUsed, p.ShortWindowPct)
	}
	if p.Error == nil || p.Error.Code != "scan_failed" {
		t.Fatalf("error = %+v", p.Error)
	}
	if len(p.Snapshots) != 1 || p.Snapshots[0].Status != contract.StatusStale {
		t.Fatalf("snapshot retenido = %+v", p.Snapshots)
	}

	// Tercer scan: panic del proveedor, el engine lo captura y mantiene stale.
	cp.setPanic()
	eng.Refresh(2 * time.Second)
	p = providerByID(t, eng.Usage(), "claude")
	if p.Status != contract.StatusStale || p.Error == nil || p.Error.Code != "panic" {
		t.Fatalf("tras panic: status %s error %+v", p.Status, p.Error)
	}
	if p.TokensUsed == nil || *p.TokensUsed != 100 {
		t.Fatalf("tras panic debe conservar tokens: %v", p.TokensUsed)
	}

	// Proveedor sin datos previos que entra en panic: status error directo.
	home := t.TempDir()
	clock2 := &testClock{t: now}
	gm := &fakeProvider{id: "gemini", name: "Gemini"}
	gm.setPanic()
	eng2 := newTestEngine(t, clock2, home, gm)
	eng2.Refresh(2 * time.Second)
	g := providerByID(t, eng2.Usage(), "gemini")
	if g.Status != contract.StatusError || g.Error == nil || g.Error.Code != "panic" {
		t.Fatalf("panic sin datos previos: status %s error %+v", g.Status, g.Error)
	}
}

func TestSubscribePushesOnlyRelevantChanges(t *testing.T) {
	now := time.Date(2026, 12, 19, 15, 0, 0, 0, time.UTC)
	clock := &testClock{t: now}
	local := makeSnap("claude", "Claude", contract.StatusOK, contract.ConfidenceEstimated, now,
		f64(20), f64(10), tptr(now.Add(3*time.Hour)), tptr(now.Add(5*24*time.Hour)), tokensOf(100, 200))
	cp := &fakeProvider{id: "claude", name: "Claude", snaps: []contract.UsageSnapshot{local}}
	eng := newTestEngine(t, clock, t.TempDir(), cp)
	eng.Refresh(2 * time.Second)

	ch, cancel := eng.Subscribe()
	defer cancel()

	// El suscriptor recibe el estado actual apenas se suscribe.
	select {
	case u := <-ch:
		p := providerByID(t, u, "claude")
		if p.ShortWindowPct == nil || *p.ShortWindowPct != 20 || p.Source != contract.SourceLocal {
			t.Fatalf("estado inicial del stream inesperado: %+v", p)
		}
	case <-time.After(time.Second):
		t.Fatal("no llegó el estado inicial del stream")
	}

	// Un scan sin cambios (solo avanza el reloj) no debe emitir nada.
	clock.Set(now.Add(2 * time.Second))
	eng.Refresh(2 * time.Second)
	select {
	case u := <-ch:
		t.Fatalf("no debería emitir sin cambios relevantes: %+v", u)
	default:
	}

	// Un ingest web sí cambia el estado → evento inmediato.
	resp := ingestOne(eng, webSnapshot("claude", now.Add(2*time.Second), "max", 42, 31, now.Add(3*time.Hour), now.Add(5*24*time.Hour)))
	if resp.Accepted != 1 {
		t.Fatalf("ingest = %+v", resp)
	}
	select {
	case u := <-ch:
		p := providerByID(t, u, "claude")
		if p.Source != contract.SourceWeb || p.ShortWindowPct == nil || *p.ShortWindowPct != 42 {
			t.Fatalf("evento tras ingest inesperado: %+v", p)
		}
		if len(p.Sources) != 2 {
			t.Fatalf("sources = %v, quiero [local web]", p.Sources)
		}
	case <-time.After(time.Second):
		t.Fatal("no llegó el evento tras el ingest")
	}

	// Heartbeat de la extensión: connected pasa a true → evento.
	eng.Hello("0.1.0", "aimeter-extension")
	select {
	case u := <-ch:
		if !u.Extension.Connected {
			t.Fatalf("evento tras hello sin extensión conectada: %+v", u.Extension)
		}
	case <-time.After(time.Second):
		t.Fatal("no llegó el evento tras hello")
	}

	// Un segundo hello con la misma versión no cambia la firma → no emite.
	eng.Hello("0.1.0", "aimeter-extension")
	select {
	case u := <-ch:
		t.Fatalf("hello repetido no debería emitir: %+v", u.Extension)
	default:
	}

	// cancel() cierra el canal (no debe haber pánico con broadcasts posteriores).
	cancel()
	select {
	case _, ok := <-ch:
		if ok {
			t.Fatal("el canal debería estar cerrado tras cancel()")
		}
	case <-time.After(time.Second):
		t.Fatal("el canal no se cerró tras cancel()")
	}
	eng.Hello("0.1.1", "aimeter-extension") // no debe entrar en pánico
	cancel()                                // doble cancel es no-op
}

func TestMergeAndSignatureIncludeMonthlyWindow(t *testing.T) {
	now := time.Date(2026, 12, 19, 17, 30, 0, 0, time.UTC)
	clock := &testClock{t: now}
	monthlyAt := now.Add(20 * 24 * time.Hour)
	monthlyWindow := func(pct float64) *contract.WindowUsage {
		rt := monthlyAt
		return &contract.WindowUsage{
			Pct:           contract.FloatPtr(pct),
			WindowSeconds: 2592000,
			ResetsAt:      &rt,
		}
	}
	base := makeSnap("opencode", "OpenCode", contract.StatusOK, contract.ConfidenceExact, now,
		f64(15), f64(30), tptr(now.Add(2*time.Hour)), tptr(now.Add(3*24*time.Hour)), tokensOf(1150, 5000))
	base.Plan = "go"
	base.MonthlyWindow = monthlyWindow(15)

	oc := &fakeProvider{id: "opencode", name: "OpenCode", snaps: []contract.UsageSnapshot{base}}
	eng := newTestEngine(t, clock, t.TempDir(), oc)
	eng.Refresh(2 * time.Second)

	p := providerByID(t, eng.Usage(), "opencode")
	if p.MonthlyWindow == nil {
		t.Fatal("ProviderUsage debe incluir monthly_window")
	}
	if p.MonthlyWindow.WindowSeconds != 2592000 || p.MonthlyWindow.Pct == nil || *p.MonthlyWindow.Pct != 15 {
		t.Fatalf("monthly_window = %+v", p.MonthlyWindow)
	}
	if p.MonthlyWindow.ResetInSeconds == nil || *p.MonthlyWindow.ResetInSeconds != int64((20*24*time.Hour).Seconds()) {
		t.Fatalf("monthly reset_in_seconds = %v", p.MonthlyWindow.ResetInSeconds)
	}
	if p.MonthlyWindow.ResetsAt == nil || !p.MonthlyWindow.ResetsAt.Equal(monthlyAt) {
		t.Fatalf("monthly resets_at = %v, quiero %v", p.MonthlyWindow.ResetsAt, monthlyAt)
	}
	if len(p.Snapshots) != 1 || p.Snapshots[0].MonthlyWindow == nil || p.Snapshots[0].MonthlyWindow.Pct == nil || *p.Snapshots[0].MonthlyWindow.Pct != 15 {
		t.Fatalf("snapshot local sin monthly_window: %+v", p.Snapshots)
	}

	ch, cancel := eng.Subscribe()
	defer cancel()
	select {
	case <-ch: // estado inicial
	case <-time.After(time.Second):
		t.Fatal("sin estado inicial en el stream")
	}

	// Un cambio SOLO en monthly_window (5h/7d/tokens iguales) debe disparar push SSE.
	changed := cloneSnapshot(base)
	changed.MonthlyWindow = monthlyWindow(40)
	oc.setSnapshots(changed)
	eng.Refresh(2 * time.Second)
	select {
	case ev := <-ch:
		ep := providerByID(t, ev, "opencode")
		if ep.MonthlyWindow == nil || ep.MonthlyWindow.Pct == nil || *ep.MonthlyWindow.Pct != 40 {
			t.Fatalf("evento SSE sin monthly_window actualizado: %+v", ep.MonthlyWindow)
		}
		if ep.ShortWindowPct == nil || *ep.ShortWindowPct != 15 || ep.LongWindowPct == nil || *ep.LongWindowPct != 30 {
			t.Fatalf("el cambio mensual no debe alterar 5h/7d: %v / %v", ep.ShortWindowPct, ep.LongWindowPct)
		}
	case <-time.After(time.Second):
		t.Fatal("un cambio solo en monthly_window debe disparar push SSE")
	}
}

func TestProviderUpdateHookTriggersScanAndPush(t *testing.T) {
	now := time.Date(2026, 12, 19, 15, 0, 0, 0, time.UTC)
	clock := &testClock{t: now}
	first := makeSnap("gemini", "Gemini", contract.StatusOK, contract.ConfidenceExact, now,
		f64(10), f64(20), tptr(now.Add(time.Hour)), tptr(now.Add(48*time.Hour)), nil)
	updated := makeSnap("gemini", "Gemini", contract.StatusOK, contract.ConfidenceExact, now,
		f64(50), f64(80), tptr(now.Add(time.Hour)), tptr(now.Add(48*time.Hour)), nil)
	hp := &hookProvider{fakeProvider: fakeProvider{id: "gemini", name: "Gemini", snaps: []contract.UsageSnapshot{first}}}
	eng := newTestEngine(t, clock, t.TempDir(), hp)
	eng.Refresh(2 * time.Second)

	ch, cancel := eng.Subscribe()
	defer cancel()
	select {
	case u := <-ch:
		if p := providerByID(t, u, "gemini"); *p.ShortWindowPct != 10 {
			t.Fatalf("inicial = %v", *p.ShortWindowPct)
		}
	case <-time.After(time.Second):
		t.Fatal("sin estado inicial")
	}

	// El proveedor cambia su caché y avisa por el hook (equivale al refresh async de agy).
	hp.setSnapshots(updated)
	hp.triggerHook()
	select {
	case u := <-ch:
		p := providerByID(t, u, "gemini")
		if p.ShortWindowPct == nil || *p.ShortWindowPct != 50 {
			t.Fatalf("evento tras hook = %+v", p)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("el hook del proveedor no disparó scan + push")
	}
}

func TestRefreshBookkeepingAndProviderOrder(t *testing.T) {
	now := time.Date(2026, 12, 19, 15, 0, 0, 0, time.UTC)
	clock := &testClock{t: now}
	var ps []provider.Provider
	for _, id := range []string{"claude", "codex", "opencode", "gemini"} {
		name := map[string]string{"claude": "Claude", "codex": "Codex", "opencode": "OpenCode", "gemini": "Gemini"}[id]
		ps = append(ps, &fakeProvider{id: id, name: name, snaps: []contract.UsageSnapshot{notDetected(id, name, now)}})
	}
	eng := newTestEngine(t, clock, t.TempDir(), ps...)
	u := eng.Refresh(2 * time.Second)

	if u.SchemaVersion != 1 || !u.GeneratedAt.Equal(now) {
		t.Fatalf("cabecera = schema %d generated_at %v", u.SchemaVersion, u.GeneratedAt)
	}
	if u.Daemon.Version != "0.1.0" || u.Daemon.PID != 4711 || u.Daemon.ScanIntervalSeconds != 30 {
		t.Fatalf("daemon = %+v", u.Daemon)
	}
	if u.Daemon.LastScanAt == nil || !u.Daemon.LastScanAt.Equal(now) || u.Daemon.LastScanMS < 0 || u.Daemon.ScanInProgress {
		t.Fatalf("daemon scan = %+v", u.Daemon)
	}
	if len(u.Providers) != 4 {
		t.Fatalf("providers = %d, quiero 4", len(u.Providers))
	}
	wantOrder := []string{"claude", "codex", "opencode", "gemini"}
	for i, id := range wantOrder {
		if u.Providers[i].ProviderID != id {
			t.Fatalf("providers[%d] = %s, quiero %s", i, u.Providers[i].ProviderID, id)
		}
	}
	if u.Extension.Connected || u.Extension.LastSeenAt != nil {
		t.Fatalf("extension inicial = %+v", u.Extension)
	}
}
