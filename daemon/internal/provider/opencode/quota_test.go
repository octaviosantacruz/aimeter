package opencode

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"aimeter/daemon/internal/config"
	"aimeter/daemon/internal/contract"
	"aimeter/daemon/internal/provider"
)

const testServicePassword = "test-service-password"

func seedQuotaDB(t *testing.T, home string, now time.Time, withMessage bool) {
	t.Helper()
	db := dbPathFor(home)
	ensureDir(t, db)
	execSQL(t, db, `
CREATE TABLE session_message (
  id TEXT PRIMARY KEY, session_id TEXT, type TEXT, seq INTEGER,
  time_created INTEGER, time_updated INTEGER, data TEXT
);`)
	if !withMessage {
		return
	}
	ts := now.Add(-30 * time.Minute).UnixMilli()
	execSQL(t, db, fmt.Sprintf(
		`INSERT INTO session_message VALUES ('m1','s1','assistant',1,%d,%d,'%s');`,
		ts, ts, assistantData("deepseek-v4.1-flash", 100, 50, 0, 1000, 0)))
}

func writeTestService(t *testing.T, home, rawURL, password string) {
	t.Helper()
	dir := filepath.Join(home, ".local", "state", "opencode")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	content := fmt.Sprintf(
		`{"id":"svc_test","version":"2.6.4","url":%q,"pid":1,"password":%q}`,
		rawURL, password)
	if err := os.WriteFile(filepath.Join(dir, "service.json"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

type fakeUsageServer struct {
	mu     sync.Mutex
	hits   int
	authOK int
	status int
	body   string
	server *httptest.Server
}

func newFakeUsageServer(t *testing.T, status int, body string) *fakeUsageServer {
	t.Helper()
	f := &fakeUsageServer{status: status, body: body}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.hits++
		f.mu.Unlock()
		if r.Method != http.MethodGet || r.URL.Path != quotaUsagePath {
			http.NotFound(w, r)
			return
		}
		user, pass, ok := r.BasicAuth()
		if !ok || user != "opencode" || pass != testServicePassword {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		f.mu.Lock()
		f.authOK++
		status, body := f.status, f.body
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeUsageServer) set(status int, body string) {
	f.mu.Lock()
	f.status, f.body = status, body
	f.mu.Unlock()
}

func (f *fakeUsageServer) stats() (hits, authOK int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.hits, f.authOK
}

func usageBody(now time.Time, rollingPct, weeklyPct, monthlyPct float64) string {
	rollingReset := now.Add(2 * time.Hour).UnixMilli()
	weeklyReset := now.Add(3 * 24 * time.Hour).UnixMilli()
	monthlyReset := now.Add(20 * 24 * time.Hour).UnixMilli()
	return fmt.Sprintf(
		`{"location":{"directory":"/tmp"},"data":{"workspace":{"id":"org_test","name":"Personal","usageURL":"https://opencode.ai/console/org_test/activity/overview"},"go":{"rolling":{"percent":%v,"limited":false,"resetsAt":%d},"weekly":{"percent":%v,"limited":false,"resetsAt":%d},"monthly":{"percent":%v,"limited":false,"resetsAt":%d}},"budgets":[]}}`,
		rollingPct, rollingReset, weeklyPct, weeklyReset, monthlyPct, monthlyReset)
}

func writeFakeOpencodeCLI(t *testing.T, dir, payloadPath, countPath string) string {
	t.Helper()
	script := fmt.Sprintf("#!/bin/sh\necho run >> %q\ncat %q\n", countPath, payloadPath)
	path := filepath.Join(dir, "opencode-fake")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func scriptRuns(t *testing.T, countPath string) int {
	t.Helper()
	data, err := os.ReadFile(countPath)
	if err != nil {
		return 0
	}
	return strings.Count(string(data), "run\n")
}

func TestQuotaHTTPDirectMapsWindowsAndKeepsTokens(t *testing.T) {
	now := time.Date(2026, 12, 19, 17, 30, 0, 0, time.UTC)
	home := t.TempDir()
	seedQuotaDB(t, home, now, true)
	server := newFakeUsageServer(t, http.StatusOK, usageBody(now, 15, 30, 15))
	writeTestService(t, home, server.server.URL, testServicePassword)
	dataDir := t.TempDir()

	p := New(config.Budgets{})
	p.opencodeBinFixed = true
	p.opencodeBin = "" // HTTP directo debe alcanzar; el CLI no se usa

	snap := p.ScanLocal(context.Background(), provider.Env{Home: home, DataDir: dataDir}, now)
	if snap.Status != contract.StatusOK {
		t.Fatalf("status = %s (err=%+v)", snap.Status, snap.Error)
	}
	if snap.Confidence != contract.ConfidenceExact || snap.Plan != "go" {
		t.Fatalf("confidence/plan = %s/%q, quiero exact/go", snap.Confidence, snap.Plan)
	}
	approx(t, "short_window_pct", snap.ShortWindowPct, 15)
	approx(t, "long_window_pct", snap.LongWindowPct, 30)
	if snap.ShortWindow == nil || snap.LongWindow == nil {
		t.Fatal("faltan ventanas")
	}
	if snap.ShortWindow.WindowSeconds != 18000 || snap.LongWindow.WindowSeconds != 604800 {
		t.Fatalf("window_seconds = %d/%d", snap.ShortWindow.WindowSeconds, snap.LongWindow.WindowSeconds)
	}
	wantShortReset := now.Add(2 * time.Hour)
	wantLongReset := now.Add(3 * 24 * time.Hour)
	if snap.ShortWindow.ResetsAt == nil || !snap.ShortWindow.ResetsAt.Equal(wantShortReset) {
		t.Fatalf("short resets_at = %v, quiero %v", snap.ShortWindow.ResetsAt, wantShortReset)
	}
	if snap.LongWindow.ResetsAt == nil || !snap.LongWindow.ResetsAt.Equal(wantLongReset) {
		t.Fatalf("long resets_at = %v, quiero %v", snap.LongWindow.ResetsAt, wantLongReset)
	}
	if snap.MonthlyWindow == nil {
		t.Fatal("falta monthly_window (30d)")
	}
	if snap.MonthlyWindow.WindowSeconds != 2592000 {
		t.Fatalf("monthly window_seconds = %d, quiero 2592000", snap.MonthlyWindow.WindowSeconds)
	}
	approx(t, "monthly_window.pct", snap.MonthlyWindow.Pct, 15)
	wantMonthlyReset := now.Add(20 * 24 * time.Hour)
	if snap.MonthlyWindow.ResetsAt == nil || !snap.MonthlyWindow.ResetsAt.Equal(wantMonthlyReset) {
		t.Fatalf("monthly resets_at = %v, quiero %v", snap.MonthlyWindow.ResetsAt, wantMonthlyReset)
	}
	if snap.MonthlyWindow.ResetInSeconds == nil || *snap.MonthlyWindow.ResetInSeconds != int64((20*24*time.Hour).Seconds()) {
		t.Fatalf("monthly reset_in_seconds = %v", snap.MonthlyWindow.ResetInSeconds)
	}
	if snap.ResetInSeconds == nil || *snap.ResetInSeconds != 2*3600 {
		t.Fatalf("reset_in_seconds = %v, quiero 7200", snap.ResetInSeconds)
	}
	// Los tokens de opencode.db se conservan junto a la cuota.
	if snap.TokensUsed == nil || *snap.TokensUsed != 1150 {
		t.Fatalf("tokens_used = %v, quiero 1150", snap.TokensUsed)
	}
	if snap.Tokens == nil || snap.Tokens.LongWindow != 1150 {
		t.Fatalf("tokens = %+v, quiero long 1150", snap.Tokens)
	}
	for _, want := range []string{"OpenCode Go", "1 mensajes (7d)"} {
		if !strings.Contains(snap.Detail, want) {
			t.Fatalf("detail = %q, debe contener %q", snap.Detail, want)
		}
	}
	if strings.Contains(snap.Detail, "mensual") {
		t.Fatalf("detail = %q, el mensual ya vive en monthly_window", snap.Detail)
	}
	hits, authOK := server.stats()
	if hits != 1 || authOK != 1 {
		t.Fatalf("hits/authOK = %d/%d, quiero 1/1", hits, authOK)
	}

	st := loadQuotaState(filepath.Join(dataDir, quotaStateFileName))
	if st.Source != "http" || st.Short == nil || st.Short.Pct != 15 || st.Long == nil || st.Long.Pct != 30 || st.Monthly == nil || st.Monthly.Pct != 15 {
		t.Fatalf("estado persistido inesperado: %+v", st)
	}
	if !st.FetchedAt.Equal(now) {
		t.Fatalf("fetched_at = %v, quiero %v", st.FetchedAt, now)
	}

	// Dentro del TTL (30 s) no se vuelve a consultar y el countdown se recalcula.
	later := now.Add(5 * time.Second)
	snap2 := p.ScanLocal(context.Background(), provider.Env{Home: home, DataDir: dataDir}, later)
	if hits2, _ := server.stats(); hits2 != 1 {
		t.Fatalf("no debe re-consultar dentro del TTL: hits=%d", hits2)
	}
	approx(t, "short_window_pct cacheado", snap2.ShortWindowPct, 15)
	approx(t, "long_window_pct cacheado", snap2.LongWindowPct, 30)
	if snap2.ResetInSeconds == nil || *snap2.ResetInSeconds != 2*3600-5 {
		t.Fatalf("reset tras 5 s = %v, quiero %d", snap2.ResetInSeconds, 2*3600-5)
	}
	if snap2.TokensUsed == nil || *snap2.TokensUsed != 1150 {
		t.Fatalf("tokens_used cacheados = %v", snap2.TokensUsed)
	}
}

func TestQuotaAsyncRefreshEvery30sUpdatesCacheAndFiresHook(t *testing.T) {
	now := time.Date(2026, 12, 19, 17, 30, 0, 0, time.UTC)
	home := t.TempDir()
	seedQuotaDB(t, home, now, true)
	server := newFakeUsageServer(t, http.StatusOK, usageBody(now, 15, 30, 15))
	writeTestService(t, home, server.server.URL, testServicePassword)
	dataDir := t.TempDir()
	env := provider.Env{Home: home, DataDir: dataDir}

	p := New(config.Budgets{})
	p.opencodeBinFixed = true
	p.opencodeBin = ""
	hooks := make(chan struct{}, 4)
	p.SetUpdateHook(func() {
		select {
		case hooks <- struct{}{}:
		default:
		}
	})

	first := p.ScanLocal(context.Background(), env, now)
	approx(t, "inicial short", first.ShortWindowPct, 15)
	approx(t, "inicial long", first.LongWindowPct, 30)
	if first.MonthlyWindow == nil {
		t.Fatal("falta monthly_window inicial")
	}
	approx(t, "inicial monthly", first.MonthlyWindow.Pct, 15)
	if hits, _ := server.stats(); hits != 1 {
		t.Fatalf("hits iniciales = %d, quiero 1", hits)
	}

	// La cuota cambia en el servidor (rolling 40, weekly 55, monthly 20).
	server.set(http.StatusOK, usageBody(now, 40, 55, 20))

	// A los 31 s el scan devuelve la caché vieja y dispara el refresh async.
	later := now.Add(31 * time.Second)
	cached := p.ScanLocal(context.Background(), env, later)
	approx(t, "short antes del refresh", cached.ShortWindowPct, 15)
	approx(t, "long antes del refresh", cached.LongWindowPct, 30)
	select {
	case <-hooks:
	case <-time.After(3 * time.Second):
		t.Fatal("timeout esperando el hook del refresco async")
	}

	// El siguiente scan ya ve la cuota nueva y el detalle mensual actualizado.
	after := p.ScanLocal(context.Background(), env, later.Add(time.Second))
	approx(t, "short tras refresh", after.ShortWindowPct, 40)
	approx(t, "long tras refresh", after.LongWindowPct, 55)
	if after.Confidence != contract.ConfidenceExact {
		t.Fatalf("confidence = %s, quiero exact", after.Confidence)
	}
	if after.MonthlyWindow == nil {
		t.Fatal("falta monthly_window tras refresh")
	}
	approx(t, "monthly tras refresh", after.MonthlyWindow.Pct, 20)
	if strings.Contains(after.Detail, "mensual") {
		t.Fatalf("detail = %q, el mensual ya no debe ir en detail", after.Detail)
	}
	if hits, _ := server.stats(); hits != 2 {
		t.Fatalf("hits tras refresh = %d, quiero 2", hits)
	}

	// Sin nuevo TTL no vuelve a consultar.
	_ = p.ScanLocal(context.Background(), env, later.Add(2*time.Second))
	if hits, _ := server.stats(); hits != 2 {
		t.Fatalf("no debe consultar de nuevo dentro del TTL: hits=%d", hits)
	}
}

func TestQuotaCLIFallbackWhenServiceMissingOrHTTPFails(t *testing.T) {
	now := time.Date(2026, 12, 19, 17, 30, 0, 0, time.UTC)

	// Caso A: sin service.json → CLI directo.
	homeA := t.TempDir()
	seedQuotaDB(t, homeA, now, true)
	dirA := t.TempDir()
	payloadA := filepath.Join(dirA, "payload.json")
	countA := filepath.Join(dirA, "count.txt")
	if err := os.WriteFile(payloadA, []byte(usageBody(now, 12, 34, 5)), 0o600); err != nil {
		t.Fatal(err)
	}
	scriptA := writeFakeOpencodeCLI(t, dirA, payloadA, countA)
	dataDirA := t.TempDir()
	pA := New(config.Budgets{})
	pA.opencodeBinFixed = true
	pA.opencodeBin = scriptA

	snapA := pA.ScanLocal(context.Background(), provider.Env{Home: homeA, DataDir: dataDirA}, now)
	if snapA.Status != contract.StatusOK || snapA.Confidence != contract.ConfidenceExact || snapA.Plan != "go" {
		t.Fatalf("caso A: status/confidence/plan = %s/%s/%q", snapA.Status, snapA.Confidence, snapA.Plan)
	}
	approx(t, "A short", snapA.ShortWindowPct, 12)
	approx(t, "A long", snapA.LongWindowPct, 34)
	if snapA.MonthlyWindow == nil {
		t.Fatal("caso A: falta monthly_window")
	}
	approx(t, "A monthly", snapA.MonthlyWindow.Pct, 5)
	if runs := scriptRuns(t, countA); runs != 1 {
		t.Fatalf("caso A: ejecuciones del CLI = %d, quiero 1", runs)
	}
	stA := loadQuotaState(filepath.Join(dataDirA, quotaStateFileName))
	if stA.Source != "cli" {
		t.Fatalf("caso A: source = %q, quiero cli", stA.Source)
	}
	if snapA.TokensUsed == nil || *snapA.TokensUsed != 1150 {
		t.Fatalf("caso A: tokens_used = %v", snapA.TokensUsed)
	}

	// Caso B: service.json existe pero HTTP devuelve 500 → fallback CLI.
	homeB := t.TempDir()
	seedQuotaDB(t, homeB, now, true)
	serverB := newFakeUsageServer(t, http.StatusInternalServerError, `{"error":"boom"}`)
	writeTestService(t, homeB, serverB.server.URL, testServicePassword)
	dirB := t.TempDir()
	payloadB := filepath.Join(dirB, "payload.json")
	countB := filepath.Join(dirB, "count.txt")
	if err := os.WriteFile(payloadB, []byte(usageBody(now, 20, 45, 7)), 0o600); err != nil {
		t.Fatal(err)
	}
	scriptB := writeFakeOpencodeCLI(t, dirB, payloadB, countB)
	pB := New(config.Budgets{})
	pB.opencodeBinFixed = true
	pB.opencodeBin = scriptB

	snapB := pB.ScanLocal(context.Background(), provider.Env{Home: homeB, DataDir: t.TempDir()}, now)
	if snapB.Status != contract.StatusOK || snapB.Confidence != contract.ConfidenceExact {
		t.Fatalf("caso B: status/confidence = %s/%s (err=%+v)", snapB.Status, snapB.Confidence, snapB.Error)
	}
	approx(t, "B short", snapB.ShortWindowPct, 20)
	approx(t, "B long", snapB.LongWindowPct, 45)
	if snapB.MonthlyWindow == nil {
		t.Fatal("caso B: falta monthly_window")
	}
	approx(t, "B monthly", snapB.MonthlyWindow.Pct, 7)
	if hits, _ := serverB.stats(); hits != 1 {
		t.Fatalf("caso B: hits HTTP = %d, quiero 1", hits)
	}
	if runs := scriptRuns(t, countB); runs != 1 {
		t.Fatalf("caso B: ejecuciones del CLI = %d, quiero 1", runs)
	}
}

func TestQuotaSignedOutFallsBackToTokensOnly(t *testing.T) {
	now := time.Date(2026, 12, 19, 17, 30, 0, 0, time.UTC)
	home := t.TempDir()
	seedQuotaDB(t, home, now, true)
	server := newFakeUsageServer(t, http.StatusOK, `{"location":{"directory":"/tmp"},"data":null}`)
	writeTestService(t, home, server.server.URL, testServicePassword)
	dataDir := t.TempDir()
	env := provider.Env{Home: home, DataDir: dataDir}

	p := New(config.Budgets{})
	p.opencodeBinFixed = true
	p.opencodeBin = ""

	snap := p.ScanLocal(context.Background(), env, now)
	if snap.Status != contract.StatusOK || snap.Confidence != contract.ConfidenceNone {
		t.Fatalf("status/confidence = %s/%s, quiero ok/none", snap.Status, snap.Confidence)
	}
	if snap.ShortWindowPct != nil || snap.LongWindowPct != nil || snap.MonthlyWindow != nil || snap.Plan != "" {
		t.Fatalf("sin sesión Go no debe haber pct/plan: %v / %v / monthly=%v / %q", snap.ShortWindowPct, snap.LongWindowPct, snap.MonthlyWindow, snap.Plan)
	}
	if snap.TokensUsed == nil || *snap.TokensUsed != 1150 {
		t.Fatalf("tokens_used = %v, quiero 1150", snap.TokensUsed)
	}
	for _, want := range []string{"sin sesión Go", "1 mensajes (7d)"} {
		if !strings.Contains(snap.Detail, want) {
			t.Fatalf("detail = %q, debe contener %q", snap.Detail, want)
		}
	}
	st := loadQuotaState(filepath.Join(dataDir, quotaStateFileName))
	if !st.SignedOut || st.Short != nil || st.Long != nil {
		t.Fatalf("estado firmado fuera inesperado: %+v", st)
	}
	// Dentro del TTL no re-consulta (data null es una respuesta válida).
	_ = p.ScanLocal(context.Background(), env, now.Add(5*time.Second))
	if hits, _ := server.stats(); hits != 1 {
		t.Fatalf("hits dentro del TTL = %d, quiero 1", hits)
	}

	// Variante data.go = null: también cae a solo tokens.
	home2 := t.TempDir()
	seedQuotaDB(t, home2, now, true)
	server2 := newFakeUsageServer(t, http.StatusOK, `{"data":{"go":null,"budgets":[]}}`)
	writeTestService(t, home2, server2.server.URL, testServicePassword)
	snap2 := p.ScanLocal(context.Background(), provider.Env{Home: home2, DataDir: t.TempDir()}, now)
	if snap2.Status != contract.StatusOK || snap2.ShortWindowPct != nil || snap2.LongWindowPct != nil {
		t.Fatalf("data.go null: status=%s pcts=%v/%v", snap2.Status, snap2.ShortWindowPct, snap2.LongWindowPct)
	}
	if !strings.Contains(snap2.Detail, "sin sesión Go") {
		t.Fatalf("data.go null detail = %q", snap2.Detail)
	}
}

func TestQuotaFailureFallsBackToTokensAndStaleCache(t *testing.T) {
	now := time.Date(2026, 12, 19, 17, 30, 0, 0, time.UTC)

	// A: sin caché, HTTP 500 y CLI no disponible → solo tokens, sin reintentar cada segundo.
	home := t.TempDir()
	seedQuotaDB(t, home, now, true)
	server := newFakeUsageServer(t, http.StatusInternalServerError, `{"error":"boom"}`)
	writeTestService(t, home, server.server.URL, testServicePassword)
	dataDir := t.TempDir()
	env := provider.Env{Home: home, DataDir: dataDir}
	p := New(config.Budgets{})
	p.opencodeBinFixed = true
	p.opencodeBin = ""

	snap := p.ScanLocal(context.Background(), env, now)
	if snap.Status != contract.StatusOK || snap.Confidence != contract.ConfidenceNone {
		t.Fatalf("A: status/confidence = %s/%s, quiero ok/none", snap.Status, snap.Confidence)
	}
	if snap.ShortWindowPct != nil || snap.LongWindowPct != nil || snap.MonthlyWindow != nil {
		t.Fatalf("A: sin cuota no debe haber pct: %v/%v monthly=%v", snap.ShortWindowPct, snap.LongWindowPct, snap.MonthlyWindow)
	}
	if snap.TokensUsed == nil || *snap.TokensUsed != 1150 {
		t.Fatalf("A: tokens_used = %v, quiero 1150", snap.TokensUsed)
	}
	if !strings.Contains(snap.Detail, "cuota Go no disponible") || !strings.Contains(snap.Detail, "1 mensajes (7d)") {
		t.Fatalf("A: detail = %q", snap.Detail)
	}
	if snap.Error != nil {
		t.Fatalf("A: tokens-only no debe propagar error de cuota: %+v", snap.Error)
	}
	if hits, _ := server.stats(); hits != 1 {
		t.Fatalf("A: hits = %d, quiero 1", hits)
	}
	_ = p.ScanLocal(context.Background(), env, now.Add(5*time.Second))
	if hits, _ := server.stats(); hits != 1 {
		t.Fatalf("A: no debe reintentar dentro del TTL de 30 s (hits=%d)", hits)
	}

	// B: con caché y luego falla el refresh → stale con los últimos valores.
	homeB := t.TempDir()
	seedQuotaDB(t, homeB, now, true)
	serverB := newFakeUsageServer(t, http.StatusOK, usageBody(now, 15, 30, 15))
	writeTestService(t, homeB, serverB.server.URL, testServicePassword)
	envB := provider.Env{Home: homeB, DataDir: t.TempDir()}
	pB := New(config.Budgets{})
	pB.opencodeBinFixed = true
	pB.opencodeBin = ""
	hooks := make(chan struct{}, 4)
	pB.SetUpdateHook(func() {
		select {
		case hooks <- struct{}{}:
		default:
		}
	})

	first := pB.ScanLocal(context.Background(), envB, now)
	approx(t, "B inicial short", first.ShortWindowPct, 15)
	if first.MonthlyWindow == nil {
		t.Fatal("B: falta monthly_window inicial")
	}
	approx(t, "B inicial monthly", first.MonthlyWindow.Pct, 15)
	serverB.set(http.StatusInternalServerError, `{"error":"boom"}`)

	later := now.Add(31 * time.Second)
	_ = pB.ScanLocal(context.Background(), envB, later) // dispara refresh async que falla
	select {
	case <-hooks:
	case <-time.After(3 * time.Second):
		t.Fatal("B: timeout esperando el hook del refresh fallido")
	}

	stale := pB.ScanLocal(context.Background(), envB, later.Add(time.Second))
	if stale.Status != contract.StatusStale {
		t.Fatalf("B: status = %s, quiero stale", stale.Status)
	}
	if stale.Error == nil || stale.Error.Code != "opencode_quota_refresh_failed" {
		t.Fatalf("B: error = %+v", stale.Error)
	}
	approx(t, "B stale short", stale.ShortWindowPct, 15)
	approx(t, "B stale long", stale.LongWindowPct, 30)
	if stale.MonthlyWindow == nil {
		t.Fatal("B stale: falta monthly_window cacheado")
	}
	approx(t, "B stale monthly", stale.MonthlyWindow.Pct, 15)
	if stale.TokensUsed == nil || *stale.TokensUsed != 1150 {
		t.Fatalf("B: tokens_used = %v, quiero 1150", stale.TokensUsed)
	}
}

func TestQuotaRolloverLimitedMonthlyAndNonLoopback(t *testing.T) {
	now := time.Date(2026, 12, 19, 17, 30, 0, 0, time.UTC)

	// A: rolling vencido (rollover a 0), weekly 96.3489 limitado, mensual 15.5.
	home := t.TempDir()
	seedQuotaDB(t, home, now, true)
	body := fmt.Sprintf(
		`{"data":{"go":{"rolling":{"percent":50,"limited":false,"resetsAt":%d},"weekly":{"percent":96.3489,"limited":true,"resetsAt":%d},"monthly":{"percent":15.5,"limited":false,"resetsAt":%d}},"budgets":[]}}`,
		now.Add(-time.Minute).UnixMilli(), now.Add(48*time.Hour).UnixMilli(), now.Add(20*24*time.Hour).UnixMilli())
	server := newFakeUsageServer(t, http.StatusOK, body)
	writeTestService(t, home, server.server.URL, testServicePassword)
	p := New(config.Budgets{})
	p.opencodeBinFixed = true
	p.opencodeBin = ""

	snap := p.ScanLocal(context.Background(), provider.Env{Home: home, DataDir: t.TempDir()}, now)
	if snap.Status != contract.StatusOK || snap.Confidence != contract.ConfidenceExact {
		t.Fatalf("A: status/confidence = %s/%s", snap.Status, snap.Confidence)
	}
	approx(t, "A rolling vencido", snap.ShortWindowPct, 0)
	if snap.ShortWindow.ResetsAt != nil || snap.ShortWindow.ResetInSeconds != nil {
		t.Fatalf("A: rolling vencido no debe tener reset: %+v", snap.ShortWindow)
	}
	approx(t, "A weekly", snap.LongWindowPct, 96.3489)
	if snap.MonthlyWindow == nil {
		t.Fatal("A: falta monthly_window")
	}
	approx(t, "A monthly", snap.MonthlyWindow.Pct, 15.5)
	wantMonthlyReset := now.Add(20 * 24 * time.Hour)
	if snap.MonthlyWindow.ResetsAt == nil || !snap.MonthlyWindow.ResetsAt.Equal(wantMonthlyReset) {
		t.Fatalf("A: monthly resets_at = %v, quiero %v", snap.MonthlyWindow.ResetsAt, wantMonthlyReset)
	}
	if !strings.Contains(snap.Detail, "límite alcanzado") {
		t.Fatalf("A: detail = %q, debe indicar límite alcanzado", snap.Detail)
	}

	// B: service.json apunta a un host no loopback → se rechaza sin enviar la
	// credencial y queda solo tokens.
	homeB := t.TempDir()
	seedQuotaDB(t, homeB, now, true)
	writeTestService(t, homeB, "http://example.com:49374", testServicePassword)
	dataDirB := t.TempDir()
	pB := New(config.Budgets{})
	pB.opencodeBinFixed = true
	pB.opencodeBin = ""
	snapB := pB.ScanLocal(context.Background(), provider.Env{Home: homeB, DataDir: dataDirB}, now)
	if snapB.Status != contract.StatusOK || snapB.Confidence != contract.ConfidenceNone {
		t.Fatalf("B: status/confidence = %s/%s", snapB.Status, snapB.Confidence)
	}
	if snapB.ShortWindowPct != nil || snapB.LongWindowPct != nil || snapB.MonthlyWindow != nil {
		t.Fatalf("B: no debe haber pct: %v/%v monthly=%v", snapB.ShortWindowPct, snapB.LongWindowPct, snapB.MonthlyWindow)
	}
	if !strings.Contains(snapB.Detail, "cuota Go no disponible") {
		t.Fatalf("B: detail = %q", snapB.Detail)
	}
	stB := loadQuotaState(filepath.Join(dataDirB, quotaStateFileName))
	if !strings.Contains(stB.LastError, "no loopback") {
		t.Fatalf("B: last_error = %q, debe rechazar host no loopback", stB.LastError)
	}
}
