package opencode

import (
	"context"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aimeter/daemon/internal/config"
	"aimeter/daemon/internal/contract"
	"aimeter/daemon/internal/provider"
)

const sqliteBin = "/usr/bin/sqlite3"

func execSQL(t *testing.T, dbPath, sql string) {
	t.Helper()
	if _, err := os.Stat(sqliteBin); err != nil {
		t.Skip("sqlite3 no disponible")
	}
	cmd := exec.Command(sqliteBin, dbPath, sql)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("sqlite3: %v\n%s", err, out)
	}
}

func dbPathFor(home string) string {
	return filepath.Join(home, ".local", "share", "opencode", "opencode.db")
}

func ensureDir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
}

func assistantData(model string, in, out, reasoning, cacheRead, cacheWrite int64) string {
	return fmt.Sprintf(
		`{"model":{"id":%q,"providerID":"opencode-go","variant":"max"},"tokens":{"input":%d,"output":%d,"reasoning":%d,"cache":{"read":%d,"write":%d}},"cost":0}`,
		model, in, out, reasoning, cacheRead, cacheWrite,
	)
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

// newTokenOnlyProvider desactiva el fallback CLI para los tests de tokens:
// sin service.json en el home temporal, la consulta de cuota falla y el
// proveedor queda en modo solo tokens.
func newTokenOnlyProvider(cfg config.Budgets) *Provider {
	p := New(cfg)
	p.opencodeBinFixed = true
	p.opencodeBin = ""
	return p
}

func TestScanLocalNewSchema(t *testing.T) {
	home := t.TempDir()
	db := dbPathFor(home)
	ensureDir(t, db)
	now := time.Date(2026, 12, 19, 15, 0, 0, 0, time.UTC)
	ms := func(d time.Duration) int64 { return now.Add(d).UnixMilli() }

	execSQL(t, db, `
CREATE TABLE session_message (
  id TEXT PRIMARY KEY, session_id TEXT, type TEXT, seq INTEGER,
  time_created INTEGER, time_updated INTEGER, data TEXT
);
CREATE TABLE session (id TEXT PRIMARY KEY, time_created INTEGER);
`)
	// Dentro de 5h: total 100+50+1000+5 = 1155.
	execSQL(t, db, fmt.Sprintf(
		`INSERT INTO session_message VALUES ('m1','s1','assistant',1,%d,%d,'%s');`,
		ms(-1*time.Hour), ms(-1*time.Hour), assistantData("deepseek-v4.1-flash", 100, 50, 10, 1000, 5)))
	// Dentro de 7d pero fuera de 5h: total 10.
	execSQL(t, db, fmt.Sprintf(
		`INSERT INTO session_message VALUES ('m2','s1','assistant',2,%d,%d,'%s');`,
		ms(-6*time.Hour), ms(-6*time.Hour), assistantData("deepseek-v4.1-flash", 10, 0, 0, 0, 0)))
	// Fuera de 7d: no cuenta.
	execSQL(t, db, fmt.Sprintf(
		`INSERT INTO session_message VALUES ('m3','s1','assistant',3,%d,%d,'%s');`,
		ms(-8*24*time.Hour), ms(-8*24*time.Hour), assistantData("deepseek-v4.1-flash", 99999, 99999, 0, 0, 0)))
	// Mensaje de usuario con tokens en el JSON: no cuenta (type != assistant).
	execSQL(t, db, fmt.Sprintf(
		`INSERT INTO session_message VALUES ('m4','s1','user',4,%d,%d,'%s');`,
		ms(-30*time.Minute), ms(-30*time.Minute), assistantData("deepseek-v4.1-flash", 7777, 7777, 0, 0, 0)))
	// Assistant sin tokens: no cuenta.
	execSQL(t, db, fmt.Sprintf(
		`INSERT INTO session_message VALUES ('m5','s1','assistant',5,%d,%d,'{"model":{"id":"x"},"content":[]}');`,
		ms(-2*time.Hour), ms(-2*time.Hour)))

	cfg := config.Budgets{ShortBudget: 100000, LongBudget: 1000000}
	snap := newTokenOnlyProvider(cfg).ScanLocal(context.Background(), provider.Env{Home: home, DataDir: t.TempDir()}, now)
	if snap.Status != contract.StatusOK {
		t.Fatalf("status = %s (err=%+v)", snap.Status, snap.Error)
	}
	if snap.Source != contract.SourceLocal || snap.Confidence != contract.ConfidenceEstimated {
		t.Fatalf("source/confidence = %s/%s", snap.Source, snap.Confidence)
	}
	approx(t, "short_window_pct", snap.ShortWindowPct, 1155.0/100000*100)
	approx(t, "long_window_pct", snap.LongWindowPct, 1165.0/1000000*100)
	if snap.Tokens == nil {
		t.Fatal("tokens = nil")
	}
	if snap.Tokens.ShortWindow != 1155 || snap.Tokens.LongWindow != 1165 {
		t.Fatalf("tokens short/long = %d/%d, quiero 1155/1165", snap.Tokens.ShortWindow, snap.Tokens.LongWindow)
	}
	b := snap.Tokens.LongBreakdown
	if b == nil || b.Input != 110 || b.Output != 50 || b.Reasoning != 10 || b.CacheRead != 1000 || b.CacheWrite != 5 {
		t.Fatalf("breakdown = %+v", b)
	}
	if snap.TokensUsed == nil || *snap.TokensUsed != 1155 {
		t.Fatalf("tokens_used = %v, quiero 1155", snap.TokensUsed)
	}
	if snap.ShortWindow.WindowSeconds != 18000 || snap.LongWindow.WindowSeconds != 604800 {
		t.Fatalf("window_seconds = %d/%d", snap.ShortWindow.WindowSeconds, snap.LongWindow.WindowSeconds)
	}
	// Reset estimado: evento más viejo de la ventana corta (now-1h) + 5h.
	if snap.ResetInSeconds == nil || *snap.ResetInSeconds != 4*3600 {
		t.Fatalf("reset_in_seconds = %v, quiero 14400", snap.ResetInSeconds)
	}
	if snap.ShortWindow.ResetsAt == nil || !snap.ShortWindow.ResetsAt.Equal(now.Add(4*time.Hour)) {
		t.Fatalf("short resets_at = %v", snap.ShortWindow.ResetsAt)
	}
	if !snap.UpdatedAt.Equal(now) {
		t.Fatalf("updated_at = %v, quiero %v", snap.UpdatedAt, now)
	}
	if !strings.Contains(snap.Detail, "2 mensajes (7d)") {
		t.Fatalf("detail = %q", snap.Detail)
	}

	// Sin presupuesto: solo tokens, sin pct.
	snapNoBudget := newTokenOnlyProvider(config.Budgets{}).ScanLocal(context.Background(), provider.Env{Home: home, DataDir: t.TempDir()}, now)
	if snapNoBudget.ShortWindowPct != nil || snapNoBudget.LongWindowPct != nil {
		t.Fatalf("sin presupuesto no debe haber pct: %v/%v", snapNoBudget.ShortWindowPct, snapNoBudget.LongWindowPct)
	}
	if snapNoBudget.Confidence != contract.ConfidenceNone {
		t.Fatalf("confidence = %s, quiero none", snapNoBudget.Confidence)
	}
	if snapNoBudget.Tokens == nil || snapNoBudget.Tokens.ShortWindow != 1155 {
		t.Fatalf("tokens sin presupuesto = %+v", snapNoBudget.Tokens)
	}
}

func TestScanLocalLegacyMessageTable(t *testing.T) {
	home := t.TempDir()
	db := dbPathFor(home)
	ensureDir(t, db)
	now := time.Date(2026, 12, 19, 15, 0, 0, 0, time.UTC)
	ts := now.Add(-2 * time.Hour).UnixMilli()

	execSQL(t, db, `
CREATE TABLE message (
  id TEXT PRIMARY KEY, session_id TEXT, time_created INTEGER, time_updated INTEGER, data TEXT
);
`)
	execSQL(t, db, fmt.Sprintf(
		`INSERT INTO message VALUES ('m1','s1',%d,%d,'%s');`,
		ts, ts, `{"role":"assistant","modelID":"claude-sonnet","tokens":{"input":40,"output":10,"reasoning":0,"cache":{"read":200,"write":0}}}`))
	execSQL(t, db, fmt.Sprintf(
		`INSERT INTO message VALUES ('m2','s1',%d,%d,'{"role":"user","content":"hola"}');`,
		ts, ts))

	snap := newTokenOnlyProvider(config.Budgets{}).ScanLocal(context.Background(), provider.Env{Home: home, DataDir: t.TempDir()}, now)
	if snap.Status != contract.StatusOK {
		t.Fatalf("status = %s (err=%+v)", snap.Status, snap.Error)
	}
	if snap.Tokens == nil || snap.Tokens.ShortWindow != 250 || snap.Tokens.LongWindow != 250 {
		t.Fatalf("tokens legacy = %+v, quiero 250", snap.Tokens)
	}
	if snap.Tokens.LongBreakdown == nil || snap.Tokens.LongBreakdown.Input != 40 || snap.Tokens.LongBreakdown.Output != 10 || snap.Tokens.LongBreakdown.CacheRead != 200 {
		t.Fatalf("breakdown legacy = %+v", snap.Tokens.LongBreakdown)
	}
}

func TestScanLocalNoDBAndEmptyDB(t *testing.T) {
	now := time.Date(2026, 12, 19, 15, 0, 0, 0, time.UTC)
	snap := newTokenOnlyProvider(config.Budgets{}).ScanLocal(context.Background(), provider.Env{Home: t.TempDir(), DataDir: t.TempDir()}, now)
	if snap.Status != contract.StatusNotDetected {
		t.Fatalf("sin DB: status = %s, quiero not_detected", snap.Status)
	}

	home := t.TempDir()
	db := dbPathFor(home)
	ensureDir(t, db)
	execSQL(t, db, `CREATE TABLE session_message (id TEXT PRIMARY KEY, session_id TEXT, type TEXT, seq INTEGER, time_created INTEGER, time_updated INTEGER, data TEXT);`)
	snap = newTokenOnlyProvider(config.Budgets{}).ScanLocal(context.Background(), provider.Env{Home: home, DataDir: t.TempDir()}, now)
	if snap.Status != contract.StatusNoData {
		t.Fatalf("DB vacía: status = %s, quiero no_data (err=%+v)", snap.Status, snap.Error)
	}
	if snap.Tokens != nil || snap.ShortWindowPct != nil {
		t.Fatalf("no_data no debe traer datos: %+v", snap)
	}

	// DB sin tablas conocidas: error estructurado, no panic.
	home2 := t.TempDir()
	db2 := dbPathFor(home2)
	ensureDir(t, db2)
	execSQL(t, db2, `CREATE TABLE otra (id TEXT);`)
	snap = newTokenOnlyProvider(config.Budgets{}).ScanLocal(context.Background(), provider.Env{Home: home2, DataDir: t.TempDir()}, now)
	if snap.Status != contract.StatusError || snap.Error == nil || snap.Error.Code != "schema_unsupported" {
		t.Fatalf("schema desconocido: %+v", snap)
	}
}
