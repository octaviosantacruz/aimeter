package gemini

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aimeter/daemon/internal/config"
	"aimeter/daemon/internal/contract"
	"aimeter/daemon/internal/provider"
)

func approx(t *testing.T, name string, got *float64, want float64) {
	t.Helper()
	if got == nil {
		t.Fatalf("%s = nil, quiero %v", name, want)
	}
	if math.Abs(*got-want) > 1e-9 {
		t.Fatalf("%s = %v, quiero %v", name, *got, want)
	}
}

func newLegacyProvider(cfg config.Budgets) *Provider {
	p := New(cfg)
	p.agyBinFixed = true
	p.agyBin = "" // fuerza el fallback de chats locales (no invoca agy real)
	return p
}

func writeChat(t *testing.T, home, project, name, content string) {
	t.Helper()
	dir := filepath.Join(home, ".gemini", "tmp", project, "chats")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func writeScript(t *testing.T, dir, name, script string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// / Script falso de `agy`: registra cada ejecución en countFile y emite payloadFile.
func fakeAgyScript(t *testing.T, dir, payloadFile, countFile string) string {
	t.Helper()
	return writeScript(t, dir, "agy-fake", fmt.Sprintf("#!/bin/sh\necho run >> %q\ncat %q\n", countFile, payloadFile))
}

func countLines(t *testing.T, path string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	return strings.Count(string(data), "run\n")
}

func waitHook(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatal("timeout esperando el hook de refresco asíncrono")
	}
}

const agyPayloadInitial = `{
  "status": "SUCCESS",
  "response": "Gemini Models\tWeekly Limit Remaining\t3%\t2026-12-22T22:31:01Z\n",
  "command": {
    "name": "usage",
    "data": {
      "groups": [
        {
          "name": "Gemini Models",
          "buckets": [
            {"id": "gemini-weekly", "name": "Weekly Limit Remaining", "window": "weekly", "remaining_fraction": 0.0325, "reset_time": "2026-12-22T22:31:01Z"},
            {"id": "gemini-5h", "name": "Five Hour Limit Remaining", "window": "5h", "remaining_fraction": 0.7382, "reset_time": "2026-12-19T17:29:32Z"}
          ]
        },
        {
          "name": "Claude and GPT models",
          "buckets": [
            {"id": "3p-weekly", "name": "Weekly Limit Remaining", "window": "weekly", "remaining_fraction": 0.50, "reset_time": "2026-12-24T23:56:45Z"},
            {"id": "3p-5h", "name": "Five Hour Limit Remaining", "window": "5h", "disabled": true, "remaining_fraction": 0}
          ]
        }
      ]
    }
  }
}`

func TestAgyPlanTagFromConfig(t *testing.T) {
	dir := t.TempDir()
	payload := filepath.Join(dir, "payload.json")
	count := filepath.Join(dir, "count.txt")
	if err := os.WriteFile(payload, []byte(agyPayloadInitial), 0o600); err != nil {
		t.Fatal(err)
	}
	p := New(config.Budgets{Plan: "Gemini AI Pro"})
	p.agyBin = fakeAgyScript(t, dir, payload, count)
	p.agyBinFixed = true

	now := time.Date(2026, 12, 19, 16, 0, 0, 0, time.UTC)
	snap := p.ScanLocal(context.Background(), provider.Env{Home: t.TempDir(), DataDir: t.TempDir()}, now)
	if snap.Plan != "gemini ai pro" {
		t.Fatalf("plan = %q, quiero gemini ai pro", snap.Plan)
	}
	if snap.Status != contract.StatusOK || snap.Confidence != contract.ConfidenceExact {
		t.Fatalf("status/confidence = %s/%s, quiero ok/exact", snap.Status, snap.Confidence)
	}

}

func TestAgyUsageParsesGeminiGroupAsUsedPercent(t *testing.T) {
	dir := t.TempDir()
	payload := filepath.Join(dir, "payload.json")
	count := filepath.Join(dir, "count.txt")
	if err := os.WriteFile(payload, []byte(agyPayloadInitial), 0o600); err != nil {
		t.Fatal(err)
	}
	bin := fakeAgyScript(t, dir, payload, count)
	p := New(config.Budgets{})
	p.agyBin = bin
	p.agyBinFixed = true

	now := time.Date(2026, 12, 19, 16, 0, 0, 0, time.UTC)
	dataDir := t.TempDir()
	snap := p.ScanLocal(context.Background(), provider.Env{Home: t.TempDir(), DataDir: dataDir}, now)

	if snap.Status != contract.StatusOK {
		t.Fatalf("status = %s (err=%+v)", snap.Status, snap.Error)
	}
	if snap.Confidence != contract.ConfidenceExact || snap.Source != contract.SourceLocal {
		t.Fatalf("confidence/source = %s/%s, quiero exact/local", snap.Confidence, snap.Source)
	}
	// remaining 73.82% → usado 26.18%; remaining 3.25% → usado 96.75%.
	approx(t, "short_window_pct", snap.ShortWindowPct, 26.18)
	approx(t, "long_window_pct", snap.LongWindowPct, 96.75)
	if snap.ShortWindow.WindowSeconds != 18000 || snap.LongWindow.WindowSeconds != 604800 {
		t.Fatalf("window_seconds = %d/%d", snap.ShortWindow.WindowSeconds, snap.LongWindow.WindowSeconds)
	}
	wantShortReset := time.Date(2026, 12, 19, 17, 29, 32, 0, time.UTC)
	wantLongReset := time.Date(2026, 12, 22, 22, 31, 1, 0, time.UTC)
	if snap.ShortWindow.ResetsAt == nil || !snap.ShortWindow.ResetsAt.Equal(wantShortReset) {
		t.Fatalf("short resets_at = %v, quiero %v", snap.ShortWindow.ResetsAt, wantShortReset)
	}
	if snap.LongWindow.ResetsAt == nil || !snap.LongWindow.ResetsAt.Equal(wantLongReset) {
		t.Fatalf("long resets_at = %v, quiero %v", snap.LongWindow.ResetsAt, wantLongReset)
	}
	if snap.ResetInSeconds == nil || *snap.ResetInSeconds != 5372 {
		t.Fatalf("reset_in_seconds = %v, quiero 5372", snap.ResetInSeconds)
	}
	if snap.Tokens != nil || snap.TokensUsed != nil {
		t.Fatalf("agy no aporta tokens de sesión: %+v / %v", snap.Tokens, snap.TokensUsed)
	}
	if !snap.UpdatedAt.Equal(now) {
		t.Fatalf("updated_at = %v, quiero %v", snap.UpdatedAt, now)
	}
	if !strings.Contains(snap.Detail, "agy usage") {
		t.Fatalf("detail = %q", snap.Detail)
	}
	if countLines(t, count) != 1 {
		t.Fatalf("agy se ejecutó %d veces, quiero 1", countLines(t, count))
	}
	if _, err := os.Stat(filepath.Join(dataDir, stateFileName)); err != nil {
		t.Fatalf("no se guardó %s: %v", stateFileName, err)
	}

	// Dentro del TTL (15 s) no se vuelve a invocar agy.
	snap2 := p.ScanLocal(context.Background(), provider.Env{Home: t.TempDir(), DataDir: dataDir}, now.Add(5*time.Second))
	if countLines(t, count) != 1 {
		t.Fatalf("agy se re-ejecutó dentro del TTL: %d", countLines(t, count))
	}
	if snap2.ResetInSeconds == nil || *snap2.ResetInSeconds != 5372-5 {
		t.Fatalf("reset tras 5 s = %v, quiero 5367", snap2.ResetInSeconds)
	}
	approx(t, "long_window_pct cacheado", snap2.LongWindowPct, 96.75)
}

func TestAgyAsyncRefreshUpdatesCacheAndFiresHook(t *testing.T) {
	dir := t.TempDir()
	payload := filepath.Join(dir, "payload.json")
	count := filepath.Join(dir, "count.txt")
	if err := os.WriteFile(payload, []byte(agyPayloadInitial), 0o600); err != nil {
		t.Fatal(err)
	}
	bin := fakeAgyScript(t, dir, payload, count)
	p := New(config.Budgets{})
	p.agyBin = bin
	p.agyBinFixed = true
	hooks := make(chan struct{}, 4)
	p.SetUpdateHook(func() {
		select {
		case hooks <- struct{}{}:
		default:
		}
	})

	now := time.Date(2026, 12, 19, 16, 0, 0, 0, time.UTC)
	env := provider.Env{Home: t.TempDir(), DataDir: t.TempDir()}

	// Primer scan: fetch sincrónico.
	snap := p.ScanLocal(context.Background(), env, now)
	approx(t, "inicial short", snap.ShortWindowPct, 26.18)
	if countLines(t, count) != 1 {
		t.Fatalf("ejecuciones = %d, quiero 1", countLines(t, count))
	}

	// Cambia la cuota en el "servidor" (weekly remaining 0% → 100% usado; 5h remaining 50% → 50% usado).
	updated := strings.Replace(agyPayloadInitial, `"remaining_fraction": 0.0325`, `"remaining_fraction": 0.0`, 1)
	updated = strings.Replace(updated, `"remaining_fraction": 0.7382`, `"remaining_fraction": 0.5`, 1)
	if err := os.WriteFile(payload, []byte(updated), 0o600); err != nil {
		t.Fatal(err)
	}

	// A los 16 s (TTL vencido) el scan devuelve la caché y dispara el refresh async.
	later := now.Add(16 * time.Second)
	snap = p.ScanLocal(context.Background(), env, later)
	approx(t, "short antes del refresh async", snap.ShortWindowPct, 26.18)
	waitHook(t, hooks)

	// El siguiente scan ya ve la cuota nueva y no vuelve a invocar agy.
	after := later.Add(time.Second)
	snap = p.ScanLocal(context.Background(), env, after)
	approx(t, "short tras refresh async", snap.ShortWindowPct, 50)
	approx(t, "long tras refresh async", snap.LongWindowPct, 100)
	if countLines(t, count) != 2 {
		t.Fatalf("ejecuciones = %d, quiero 2", countLines(t, count))
	}
}

func TestAgyDisabledBucketLeavesWindowWithoutPct(t *testing.T) {
	dir := t.TempDir()
	payload := filepath.Join(dir, "payload.json")
	count := filepath.Join(dir, "count.txt")
	const body = `{
	  "status": "SUCCESS",
	  "command": {"name": "usage", "data": {"groups": [{
	    "name": "Gemini Models",
	    "buckets": [
	      {"id": "gemini-weekly", "window": "weekly", "remaining_fraction": 0.0, "reset_time": "2026-12-22T22:31:01Z"},
	      {"id": "gemini-5h", "window": "5h", "disabled": true, "remaining_fraction": 0}
	    ]
	  }]}}
	}`
	if err := os.WriteFile(payload, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	p := New(config.Budgets{})
	p.agyBin = fakeAgyScript(t, dir, payload, count)
	p.agyBinFixed = true

	now := time.Date(2026, 12, 19, 16, 0, 0, 0, time.UTC)
	snap := p.ScanLocal(context.Background(), provider.Env{Home: t.TempDir(), DataDir: t.TempDir()}, now)
	if snap.Status != contract.StatusOK || snap.Confidence != contract.ConfidenceExact {
		t.Fatalf("status/confidence = %s/%s", snap.Status, snap.Confidence)
	}
	if snap.ShortWindow == nil || snap.ShortWindow.Pct != nil {
		t.Fatalf("bucket 5h disabled no debe tener pct: %+v", snap.ShortWindow)
	}
	approx(t, "long_window_pct", snap.LongWindowPct, 100)
}

func TestAgyFailureWithoutCacheIsErrorAndWithCacheIsStale(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 19, 16, 0, 0, 0, time.UTC)
	env := provider.Env{Home: t.TempDir(), DataDir: t.TempDir()}

	// 1. Sin caché: error estructurado.
	badBin := writeScript(t, dir, "agy-bad", "#!/bin/sh\necho 'fallo de red simulado' >&2\nexit 1\n")
	p := New(config.Budgets{})
	p.agyBin = badBin
	p.agyBinFixed = true
	snap := p.ScanLocal(context.Background(), env, now)
	if snap.Status != contract.StatusError || snap.Error == nil || snap.Error.Code != "agy_failed" {
		t.Fatalf("sin caché y agy fallando: %+v", snap)
	}
	if !strings.Contains(snap.Error.Message, "fallo de red simulado") {
		t.Fatalf("mensaje de error = %q", snap.Error.Message)
	}

	// 2. Con caché: primero un fetch exitoso, luego falla el refresh → stale con últimos datos.
	dir2 := t.TempDir()
	payload := filepath.Join(dir2, "payload.json")
	count := filepath.Join(dir2, "count.txt")
	if err := os.WriteFile(payload, []byte(agyPayloadInitial), 0o600); err != nil {
		t.Fatal(err)
	}
	bin := fakeAgyScript(t, dir2, payload, count)
	p2 := New(config.Budgets{})
	p2.agyBin = bin
	p2.agyBinFixed = true
	hooks := make(chan struct{}, 4)
	p2.SetUpdateHook(func() {
		select {
		case hooks <- struct{}{}:
		default:
		}
	})
	env2 := provider.Env{Home: t.TempDir(), DataDir: t.TempDir()}
	first := p2.ScanLocal(context.Background(), env2, now)
	approx(t, "cache inicial short", first.ShortWindowPct, 26.18)

	// El binario ahora falla.
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho 'sin conexión' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	later := now.Add(16 * time.Second)
	p2.ScanLocal(context.Background(), env2, later) // dispara refresh async que va a fallar
	waitHook(t, hooks)

	snap = p2.ScanLocal(context.Background(), env2, later.Add(time.Second))
	if snap.Status != contract.StatusStale {
		t.Fatalf("con caché y refresh fallido: status = %s, quiero stale", snap.Status)
	}
	if snap.Error == nil || snap.Error.Code != "agy_refresh_failed" {
		t.Fatalf("error = %+v", snap.Error)
	}
	approx(t, "short stale conserva caché", snap.ShortWindowPct, 26.18)
	approx(t, "long stale conserva caché", snap.LongWindowPct, 96.75)
}

// MARK: - Fallback legacy (Gemini CLI chats)

func TestScanLocalLegacyParsesTokens(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 12, 19, 15, 0, 0, 0, time.UTC)
	chat := fmt.Sprintf(`{
  "sessionId": "sess-1",
  "startTime": %q,
  "messages": [
    {"id": "m1", "timestamp": %q, "type": "gemini", "model": "gemini-2.5-pro",
     "tokens": {"input": 100, "output": 20, "cached": 10, "thoughts": 5, "tool": 0, "total": 125}},
    {"id": "m2", "timestamp": %q, "type": "gemini",
     "tokens": {"input": 50, "output": 10, "total": 60}},
    {"id": "m3", "timestamp": %q, "type": "gemini",
     "usageMetadata": {"promptTokenCount": 30, "candidatesTokenCount": 4, "thoughtsTokenCount": 1, "cachedContentTokenCount": 2, "totalTokenCount": 34}},
    {"id": "u1", "timestamp": %q, "type": "user", "content": "hola"}
  ]
}`,
		now.Add(-7*time.Hour).Format(time.RFC3339),
		now.Add(-1*time.Hour).Format(time.RFC3339),
		now.Add(-6*time.Hour).Format(time.RFC3339),
		now.Add(-2*time.Hour).Format(time.RFC3339),
		now.Add(-1*time.Hour).Format(time.RFC3339),
	)
	writeChat(t, home, "proj", "session-1.json", chat)

	// Sin presupuesto: solo tokens.
	snap := newLegacyProvider(config.Budgets{}).ScanLocal(context.Background(), provider.Env{Home: home, DataDir: t.TempDir()}, now)
	if snap.Status != contract.StatusOK {
		t.Fatalf("status = %s (err=%+v)", snap.Status, snap.Error)
	}
	if snap.Source != contract.SourceLocal || snap.Confidence != contract.ConfidenceNone {
		t.Fatalf("source/confidence = %s/%s", snap.Source, snap.Confidence)
	}
	if snap.ShortWindowPct != nil || snap.LongWindowPct != nil {
		t.Fatalf("sin presupuesto no debe haber pct: %v/%v", snap.ShortWindowPct, snap.LongWindowPct)
	}
	if snap.Tokens == nil {
		t.Fatal("tokens = nil")
	}
	// Corta: m1 (125) + m3 (34) = 159. Larga: + m2 (60) = 219.
	if snap.Tokens.ShortWindow != 159 || snap.Tokens.LongWindow != 219 {
		t.Fatalf("tokens short/long = %d/%d, quiero 159/219", snap.Tokens.ShortWindow, snap.Tokens.LongWindow)
	}
	b := snap.Tokens.LongBreakdown
	if b == nil || b.Input != 180 || b.Output != 34 || b.Reasoning != 6 || b.CacheRead != 12 {
		t.Fatalf("breakdown = %+v", b)
	}
	// Reset estimado: evento más viejo de la ventana corta (m3, now-2h) + 5h.
	if snap.ResetInSeconds == nil || *snap.ResetInSeconds != 3*3600 {
		t.Fatalf("reset_in_seconds = %v, quiero 10800", snap.ResetInSeconds)
	}
	if !strings.Contains(snap.Detail, "1 sesiones · 3 mensajes (7d)") {
		t.Fatalf("detail = %q", snap.Detail)
	}

	// Con presupuesto: pct estimado sobre tokens crudos.
	snapPct := newLegacyProvider(config.Budgets{ShortBudget: 1000, LongBudget: 10000}).ScanLocal(context.Background(), provider.Env{Home: home, DataDir: t.TempDir()}, now)
	approx(t, "short_window_pct", snapPct.ShortWindowPct, 15.9)
	approx(t, "long_window_pct", snapPct.LongWindowPct, 2.19)
	if snapPct.Confidence != contract.ConfidenceEstimated {
		t.Fatalf("confidence = %s, quiero estimated", snapPct.Confidence)
	}
}

func TestScanLocalLegacyNotDetectedAndNoData(t *testing.T) {
	now := time.Date(2026, 12, 19, 15, 0, 0, 0, time.UTC)
	p := newLegacyProvider(config.Budgets{})
	snap := p.ScanLocal(context.Background(), provider.Env{Home: t.TempDir(), DataDir: t.TempDir()}, now)
	if snap.Status != contract.StatusNotDetected {
		t.Fatalf("sin ~/.gemini: status = %s", snap.Status)
	}

	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".gemini", "tmp"), 0o700); err != nil {
		t.Fatal(err)
	}
	snap = p.ScanLocal(context.Background(), provider.Env{Home: home, DataDir: t.TempDir()}, now)
	if snap.Status != contract.StatusNoData {
		t.Fatalf("sin chats: status = %s, quiero no_data", snap.Status)
	}
	if snap.Tokens != nil || snap.ShortWindowPct != nil {
		t.Fatalf("no_data no debe traer datos: %+v", snap)
	}
}

func TestParseFlexibleTime(t *testing.T) {
	cases := []struct {
		raw  string
		want time.Time
	}{
		{`"2026-12-19T15:00:00Z"`, time.Date(2026, 12, 19, 15, 0, 0, 0, time.UTC)},
		{`"2026-12-19T15:00:00.250Z"`, time.Date(2026, 12, 19, 15, 0, 0, 250_000_000, time.UTC)},
		{`1797692400`, time.Unix(1797692400, 0).UTC()},
		{`1797692400000`, time.UnixMilli(1797692400000).UTC()},
	}
	for _, tc := range cases {
		got := parseFlexibleTime([]byte(tc.raw))
		if !got.Equal(tc.want) {
			t.Errorf("parseFlexibleTime(%s) = %v, quiero %v", tc.raw, got, tc.want)
		}
	}
	if got := parseFlexibleTime([]byte(`null`)); !got.IsZero() {
		t.Errorf("null debería dar zero time, tuve %v", got)
	}
}
