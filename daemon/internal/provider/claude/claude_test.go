package claude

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

func assistantLine(id, ts string, in, out, cacheWrite, cacheRead int64) string {
	return fmt.Sprintf(
		`{"type":"assistant","timestamp":%q,"requestId":"req_%s","uuid":"uuid_%s","message":{"id":%q,"model":"claude-sonnet-5-5","usage":{"input_tokens":%d,"output_tokens":%d,"cache_creation_input_tokens":%d,"cache_read_input_tokens":%d}}}`,
		ts, id, id, id, in, out, cacheWrite, cacheRead,
	)
}

func writeLines(t *testing.T, path string, lines []string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func approx(t *testing.T, name string, got *float64, want float64) {
	t.Helper()
	if got == nil {
		t.Fatalf("%s = nil, quiero %v", name, want)
	}
	if math.Abs(*got-want) > 1e-9 {
		t.Fatalf("%s = %v, quiero %v", name, *got, want)
	}
}

func TestScanLocalDedupeAndWindows(t *testing.T) {
	home := t.TempDir()
	dataDir := t.TempDir()
	now := time.Date(2026, 12, 19, 15, 0, 0, 0, time.UTC)

	path := filepath.Join(home, ".claude", "projects", "-proj", "sess-1.jsonl")
	writeLines(t, path, []string{
		assistantLine("msg_1", now.Add(-1*time.Hour).Format(time.RFC3339Nano), 100, 50, 0, 1000),
		assistantLine("msg_1", now.Add(-1*time.Hour).Format(time.RFC3339Nano), 100, 50, 0, 1000),
		assistantLine("msg_1", now.Add(-1*time.Hour).Format(time.RFC3339Nano), 100, 50, 0, 1000),
		assistantLine("msg_2", now.Add(-6*time.Hour).Format(time.RFC3339Nano), 10, 5, 100, 0),
		assistantLine("msg_old", now.Add(-8*24*time.Hour).Format(time.RFC3339Nano), 9999, 9999, 0, 0),
		`{"type":"user","timestamp":"2026-12-19T14:00:00Z","message":{"content":"assistant mencionado en texto"}}`,
		`nota corrupta`,
	})
	// Subagent transcript con el mismo message.id que el principal: no duplica.
	writeLines(t, filepath.Join(home, ".claude", "projects", "-proj", "sess-1", "subagents", "agent-a.jsonl"), []string{
		assistantLine("msg_1", now.Add(-1*time.Hour).Format(time.RFC3339Nano), 100, 50, 0, 1000),
	})

	// Presupuestos explícitos: esta parte prueba la estimación opt-in.
	cfg := config.Default().Claude
	cfg.ShortBudget, cfg.LongBudget = 8_000_000, 80_000_000
	p := New(cfg)
	snap := p.ScanLocal(context.Background(), provider.Env{Home: home, DataDir: dataDir}, now)
	if snap.Status != contract.StatusOK {
		t.Fatalf("status = %s, quiero ok (err=%+v)", snap.Status, snap.Error)
	}
	if snap.Source != contract.SourceLocal || snap.Confidence != contract.ConfidenceEstimated {
		t.Fatalf("source/confidence = %s/%s", snap.Source, snap.Confidence)
	}
	if snap.ProviderID != ID || snap.Name != Name {
		t.Fatalf("identidad = %s/%s", snap.ProviderID, snap.Name)
	}

	// Corta (5h): solo msg_1. Ponderado = 100 + 50 + 0 + 0.1*1000 = 250.
	approx(t, "short_window_pct", snap.ShortWindowPct, 250.0/8_000_000*100)
	// Larga (7d): msg_1 + msg_2. Ponderado = 250 + (10 + 5 + 100) = 365.
	approx(t, "long_window_pct", snap.LongWindowPct, 365.0/80_000_000*100)

	if snap.Tokens == nil {
		t.Fatal("tokens = nil")
	}
	if snap.Tokens.ShortWindow != 1150 || snap.Tokens.LongWindow != 1265 {
		t.Fatalf("tokens short/long = %d/%d, quiero 1150/1265", snap.Tokens.ShortWindow, snap.Tokens.LongWindow)
	}
	b := snap.Tokens.LongBreakdown
	if b == nil || b.Input != 110 || b.Output != 55 || b.CacheWrite != 100 || b.CacheRead != 1000 || b.Reasoning != 0 {
		t.Fatalf("breakdown = %+v", b)
	}
	if snap.TokensUsed == nil || *snap.TokensUsed != 1150 {
		t.Fatalf("tokens_used = %v, quiero 1150", snap.TokensUsed)
	}
	// Reset estimado de la ventana corta: evento más viejo (now-1h) + 5h = now+4h.
	if snap.ResetInSeconds == nil || *snap.ResetInSeconds != 4*3600 {
		t.Fatalf("reset_in_seconds = %v, quiero 14400", snap.ResetInSeconds)
	}
	wantResets := now.Add(4 * time.Hour)
	if snap.ShortWindow.ResetsAt == nil || !snap.ShortWindow.ResetsAt.Equal(wantResets) {
		t.Fatalf("short resets_at = %v, quiero %v", snap.ShortWindow.ResetsAt, wantResets)
	}
	if snap.ShortWindow.WindowSeconds != 18000 || snap.LongWindow.WindowSeconds != 604800 {
		t.Fatalf("window_seconds = %d/%d", snap.ShortWindow.WindowSeconds, snap.LongWindow.WindowSeconds)
	}
	if !snap.UpdatedAt.Equal(now) {
		t.Fatalf("updated_at = %v, quiero %v", snap.UpdatedAt, now)
	}
	if !strings.Contains(snap.Detail, "2 mensajes únicos") {
		t.Fatalf("detail = %q", snap.Detail)
	}

	// Segundo scan sin cambios: idempotente, mismo resultado.
	snap2 := p.ScanLocal(context.Background(), provider.Env{Home: home, DataDir: dataDir}, now)
	if snap2.Tokens == nil || snap2.Tokens.ShortWindow != 1150 || snap2.Tokens.LongWindow != 1265 {
		t.Fatalf("segundo scan cambió tokens: %+v", snap2.Tokens)
	}
	if _, err := os.Stat(filepath.Join(dataDir, stateFileName)); err != nil {
		t.Fatalf("no se persistió el estado: %v", err)
	}

	// Append incremental de un mensaje nuevo dentro de 5h.
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(assistantLine("msg_3", now.Add(-2*time.Hour).Format(time.RFC3339Nano), 200, 100, 0, 0) + "\n")
	_ = f.Close()

	snap3 := p.ScanLocal(context.Background(), provider.Env{Home: home, DataDir: dataDir}, now)
	if snap3.Tokens == nil || snap3.Tokens.ShortWindow != 1450 || snap3.Tokens.LongWindow != 1565 {
		t.Fatalf("tras append tokens short/long = %+v, quiero 1450/1565", snap3.Tokens)
	}
	// El evento más viejo de la ventana corta ahora es msg_3 (now-2h), así que
	// el reset estimado pasa a now+3h.
	if snap3.ResetInSeconds == nil || *snap3.ResetInSeconds != 3*3600 {
		t.Fatalf("reset tras append = %v, quiero 10800", snap3.ResetInSeconds)
	}
}

func TestScanLocalWithoutBudgetsHasNoPct(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 12, 19, 15, 0, 0, 0, time.UTC)
	writeLines(t, filepath.Join(home, ".claude", "projects", "p", "s.jsonl"), []string{
		assistantLine("msg_1", now.Add(-30*time.Minute).Format(time.RFC3339Nano), 10, 5, 0, 0),
	})
	cfg := config.Default().Claude
	cfg.ShortBudget, cfg.LongBudget = 0, 0
	snap := New(cfg).ScanLocal(context.Background(), provider.Env{Home: home, DataDir: t.TempDir()}, now)
	if snap.Status != contract.StatusOK {
		t.Fatalf("status = %s", snap.Status)
	}
	if snap.ShortWindowPct != nil || snap.LongWindowPct != nil {
		t.Fatalf("sin presupuesto no debe haber pct: %v / %v", snap.ShortWindowPct, snap.LongWindowPct)
	}
	if snap.Confidence != contract.ConfidenceNone {
		t.Fatalf("confidence = %s, quiero none", snap.Confidence)
	}
	if snap.Tokens == nil || snap.Tokens.ShortWindow != 15 {
		t.Fatalf("tokens = %+v, quiero short 15", snap.Tokens)
	}
	// Sin pct pero con eventos, resets_at de la ventana rodante sigue disponible.
	if snap.ResetInSeconds == nil || *snap.ResetInSeconds != int64((4*time.Hour+30*time.Minute).Seconds()) {
		t.Fatalf("reset_in_seconds = %v", snap.ResetInSeconds)
	}
}

func TestScanLocalNotDetectedAndNoData(t *testing.T) {
	now := time.Date(2026, 12, 19, 15, 0, 0, 0, time.UTC)
	p := New(config.Default().Claude)

	snap := p.ScanLocal(context.Background(), provider.Env{Home: t.TempDir(), DataDir: t.TempDir()}, now)
	if snap.Status != contract.StatusNotDetected {
		t.Fatalf("status sin ~/.claude = %s, quiero not_detected", snap.Status)
	}
	if snap.ShortWindow != nil || snap.Tokens != nil || snap.ShortWindowPct != nil {
		t.Fatalf("not_detected no debe traer datos: %+v", snap)
	}

	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".claude", "projects"), 0o700); err != nil {
		t.Fatal(err)
	}
	snap = p.ScanLocal(context.Background(), provider.Env{Home: home, DataDir: t.TempDir()}, now)
	if snap.Status != contract.StatusNoData {
		t.Fatalf("status con projects vacío = %s, quiero no_data", snap.Status)
	}
	if snap.Tokens != nil {
		t.Fatalf("no_data no debe traer tokens: %+v", snap.Tokens)
	}
	// Por defecto no se estiman porcentajes (presupuestos en 0): sin límites
	// reales ni web, Claude queda solo tokens.
	if snap.ShortWindowPct != nil || snap.LongWindowPct != nil {
		t.Fatalf("sin presupuesto ni sub-meter no debe haber pct: %v / %v", snap.ShortWindowPct, snap.LongWindowPct)
	}
	if snap.Confidence != contract.ConfidenceNone {
		t.Fatalf("confidence = %s, quiero none", snap.Confidence)
	}
}

func writeSubMeter(t *testing.T, home, name, content string) {
	t.Helper()
	dir := filepath.Join(home, ".claude", "plugins", "store")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestScanLocalRealLimitsFromSubMeter(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 12, 19, 16, 0, 0, 0, time.UTC)
	at := now.Add(-5 * time.Second)
	atMs := at.UnixMilli()

	writeLines(t, filepath.Join(home, ".claude", "projects", "p", "s.jsonl"), []string{
		assistantLine("msg_1", now.Add(-30*time.Minute).Format(time.RFC3339Nano), 100, 50, 0, 1000),
	})
	// Uno viejo (se ignora) y uno nuevo (gana por `at`).
	writeSubMeter(t, home, "sub-meter_old.json", fmt.Sprintf(
		`{"at":%d,"limits":[{"kind":"five_hour","percentUsed":10,"resetsAt":%q},{"kind":"seven_day","percentUsed":20,"resetsAt":%q}]}`,
		now.Add(-time.Hour).UnixMilli(),
		now.Add(time.Hour).Format(time.RFC3339), now.Add(48*time.Hour).Format(time.RFC3339)))
	resetsShort := now.Add(2 * time.Hour)
	resetsLong := now.Add(4 * 24 * time.Hour)
	writeSubMeter(t, home, "sub-meter_better-claude-3857a38a4680.json", fmt.Sprintf(
		`{"at":%d,"limits":[{"kind":"five_hour","percentUsed":31,"resetsAt":%q},{"kind":"seven_day","percentUsed":81,"resetsAt":%q}]}`,
		atMs, resetsShort.Format(time.RFC3339), resetsLong.Format(time.RFC3339)))

	// Con la config por defecto (presupuestos en 0), los límites reales de
	// Claude Code dan porcentajes exactos; los logs siguen aportando tokens.
	snap := New(config.Default().Claude).ScanLocal(context.Background(), provider.Env{Home: home, DataDir: t.TempDir()}, now)
	if snap.Status != contract.StatusOK {
		t.Fatalf("status = %s (err=%+v)", snap.Status, snap.Error)
	}
	if snap.Confidence != contract.ConfidenceExact {
		t.Fatalf("confidence = %s, quiero exact", snap.Confidence)
	}
	if snap.Source != contract.SourceLocal {
		t.Fatalf("source = %s, quiero local", snap.Source)
	}
	approx(t, "short_window_pct", snap.ShortWindowPct, 31)
	approx(t, "long_window_pct", snap.LongWindowPct, 81)
	if snap.ResetInSeconds == nil || *snap.ResetInSeconds != 2*3600 {
		t.Fatalf("reset_in_seconds = %v, quiero 7200", snap.ResetInSeconds)
	}
	if snap.ShortWindow.ResetsAt == nil || !snap.ShortWindow.ResetsAt.Equal(resetsShort) {
		t.Fatalf("short resets_at = %v, quiero %v", snap.ShortWindow.ResetsAt, resetsShort)
	}
	if snap.LongWindow.ResetsAt == nil || !snap.LongWindow.ResetsAt.Equal(resetsLong) {
		t.Fatalf("long resets_at = %v, quiero %v", snap.LongWindow.ResetsAt, resetsLong)
	}
	if snap.Tokens == nil || snap.Tokens.ShortWindow != 1150 || snap.Tokens.LongWindow != 1150 {
		t.Fatalf("tokens = %+v, quiero 1150", snap.Tokens)
	}
	if snap.TokensUsed == nil || *snap.TokensUsed != 1150 {
		t.Fatalf("tokens_used = %v, quiero 1150", snap.TokensUsed)
	}
	if !snap.UpdatedAt.Equal(at.Truncate(time.Second)) {
		t.Fatalf("updated_at = %v, quiero %v", snap.UpdatedAt, at.Truncate(time.Second))
	}
	if !strings.Contains(snap.Detail, "sub-meter") {
		t.Fatalf("detail = %q, debe mencionar sub-meter", snap.Detail)
	}
	if snap.ShortWindow.WindowSeconds != 18000 || snap.LongWindow.WindowSeconds != 604800 {
		t.Fatalf("window_seconds = %d/%d", snap.ShortWindow.WindowSeconds, snap.LongWindow.WindowSeconds)
	}
	if snap.Plan != "" {
		t.Fatalf("plan = %q sin ~/.claude.json, quiero vacío", snap.Plan)
	}
}

func TestScanLocalPlanTagFromClaudeJSON(t *testing.T) {
	now := time.Date(2026, 12, 19, 16, 0, 0, 0, time.UTC)
	p := New(config.Default().Claude)

	// ~/.claude.json: se lee solo oauthAccount.organizationType; el resto de
	// los campos no se expone en el snapshot.
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".claude", "projects"), 0o700); err != nil {
		t.Fatal(err)
	}
	meta := `{"oauthAccount":{"organizationType":"claude_pro","emailAddress":"privado@example.com"},"mcpServers":{"x":{"env":{"TOKEN":"no-debe-salir"}}}}`
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(meta), 0o600); err != nil {
		t.Fatal(err)
	}
	snap := p.ScanLocal(context.Background(), provider.Env{Home: home, DataDir: t.TempDir()}, now)
	if snap.Plan != "claude pro" {
		t.Fatalf("plan = %q, quiero claude pro", snap.Plan)
	}
	joined := fmt.Sprintf("%+v", snap)
	for _, secret := range []string{"privado@example.com", "no-debe-salir"} {
		if strings.Contains(joined, secret) {
			t.Fatalf("el snapshot filtró un dato ajeno al plan: %q", secret)
		}
	}

	// Otro plan válido (max) se normaliza igual.
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(`{"oauthAccount":{"organizationType":"claude_max"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	snap = p.ScanLocal(context.Background(), provider.Env{Home: home, DataDir: t.TempDir()}, now)
	if snap.Plan != "claude max" {
		t.Fatalf("plan tras cambiar .claude.json = %q, quiero claude max", snap.Plan)
	}

	// JSON inválido o sin organizationType: sin tag.
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(`{roto`), 0o600); err != nil {
		t.Fatal(err)
	}
	snap = p.ScanLocal(context.Background(), provider.Env{Home: home, DataDir: t.TempDir()}, now)
	if snap.Plan != "" {
		t.Fatalf("plan con .claude.json inválido = %q, quiero vacío", snap.Plan)
	}

	// config.plan explícito tiene prioridad y se normaliza a minúsculas.
	cfg := config.Default().Claude
	cfg.Plan = "Claude Pro"
	snap = New(cfg).ScanLocal(context.Background(), provider.Env{Home: home, DataDir: t.TempDir()}, now)
	if snap.Plan != "claude pro" {
		t.Fatalf("plan override = %q, quiero claude pro", snap.Plan)
	}
}

func TestScanLocalSubMeterExpiredAndStale(t *testing.T) {
	now := time.Date(2026, 12, 19, 16, 0, 0, 0, time.UTC)
	p := New(config.Default().Claude)

	// 1. resetsAt en el pasado → la ventana se reinició: pct 0 sin reset.
	home := t.TempDir()
	writeSubMeter(t, home, "sub-meter_x.json", fmt.Sprintf(
		`{"at":%d,"limits":[{"kind":"five_hour","percentUsed":50,"resetsAt":%q},{"kind":"seven_day","percentUsed":81,"resetsAt":%q}]}`,
		now.Add(-2*time.Minute).UnixMilli(),
		now.Add(-1*time.Minute).Format(time.RFC3339), now.Add(4*24*time.Hour).Format(time.RFC3339)))
	snap := p.ScanLocal(context.Background(), provider.Env{Home: home, DataDir: t.TempDir()}, now)
	if snap.Status != contract.StatusOK || snap.Confidence != contract.ConfidenceExact {
		t.Fatalf("status/confidence = %s/%s", snap.Status, snap.Confidence)
	}
	approx(t, "short_window_pct expirada", snap.ShortWindowPct, 0)
	if snap.ShortWindow.ResetsAt != nil || snap.ShortWindow.ResetInSeconds != nil {
		t.Fatalf("ventana expirada no debe tener reset: %+v", snap.ShortWindow)
	}
	approx(t, "long_window_pct vigente", snap.LongWindowPct, 81)

	// 2. Lectura con 48 h de antigüedad: sigue siendo OK (la inactividad de
	// Claude Code no la marca como stale). La antigüedad queda en updated_at
	// para que el detalle muestre "actualizado hace X".
	home2 := t.TempDir()
	oldAt := now.Add(-48 * time.Hour)
	writeSubMeter(t, home2, "sub-meter_x.json", fmt.Sprintf(
		`{"at":%d,"limits":[{"kind":"five_hour","percentUsed":31,"resetsAt":%q},{"kind":"seven_day","percentUsed":81,"resetsAt":%q}]}`,
		oldAt.UnixMilli(),
		now.Add(time.Hour).Format(time.RFC3339), now.Add(48*time.Hour).Format(time.RFC3339)))
	snap = p.ScanLocal(context.Background(), provider.Env{Home: home2, DataDir: t.TempDir()}, now)
	if snap.Status != contract.StatusOK {
		t.Fatalf("status con lectura de hace 48h = %s, quiero ok (sin stale por inactividad)", snap.Status)
	}
	if snap.Confidence != contract.ConfidenceExact {
		t.Fatalf("confidence = %s, quiero exact", snap.Confidence)
	}
	if !snap.UpdatedAt.Equal(oldAt.Truncate(time.Second)) {
		t.Fatalf("updated_at = %v, quiero %v (antigüedad de la lectura)", snap.UpdatedAt, oldAt.Truncate(time.Second))
	}
	approx(t, "short_window_pct lectura vieja", snap.ShortWindowPct, 31)
	approx(t, "long_window_pct lectura vieja", snap.LongWindowPct, 81)
}
