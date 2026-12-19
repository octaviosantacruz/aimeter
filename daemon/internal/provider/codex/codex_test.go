package codex

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aimeter/daemon/internal/contract"
	"aimeter/daemon/internal/provider"
)

const testPlan = "plus"

func rateLine(ts string, primaryPct float64, primaryMin int, primaryReset int64, secondaryPct float64, secondaryMin int, secondaryReset int64) string {
	return fmt.Sprintf(
		`{"timestamp":%q,"type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"total_tokens":1}},"rate_limits":{"limit_id":"codex","limit_name":null,"primary":{"used_percent":%v,"window_minutes":%d,"resets_at":%d},"secondary":{"used_percent":%v,"window_minutes":%d,"resets_at":%d},"credits":{"has_credits":false,"unlimited":false,"balance":"0"},"plan_type":%q}}}`,
		ts, primaryPct, primaryMin, primaryReset, secondaryPct, secondaryMin, secondaryReset, testPlan,
	)
}

func usageLine(ts, responseID string, in, cached, cacheWrite, out, reasoning, total int64) string {
	return fmt.Sprintf(
		`{"timestamp":%q,"ordinal":1,"type":"token_usage_record","payload":{"response_id":%q,"model":"gpt-6.3-astra","usage":{"input_tokens":%d,"cached_input_tokens":%d,"cache_write_input_tokens":%d,"output_tokens":%d,"reasoning_output_tokens":%d,"total_tokens":%d}}}`,
		ts, responseID, in, cached, cacheWrite, out, reasoning, total,
	)
}

func writeRollout(t *testing.T, home, name string, lines []string) string {
	t.Helper()
	dir := filepath.Join(home, ".codex", "sessions", "2026", "12", "19")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func appendLine(t *testing.T, path, line string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(line + "\n"); err != nil {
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

func TestScanLocalExactRateLimitsAndTokens(t *testing.T) {
	home := t.TempDir()
	dataDir := t.TempDir()
	now := time.Date(2026, 12, 19, 15, 0, 0, 0, time.UTC)

	rateTs := now.Add(-30 * time.Minute)
	path := writeRollout(t, home, "rollout-2026-12-19T10-00-00-abc.jsonl", []string{
		`{"timestamp":"2026-12-19T10:00:00Z","type":"session_meta","payload":{"id":"sess-1","cwd":"/tmp"}}`,
		usageLine(now.Add(-1*time.Hour).Format(time.RFC3339Nano), "resp_1", 100, 90, 0, 20, 5, 120),
		rateLine(rateTs.Format(time.RFC3339Nano), 52, 300, now.Add(2*time.Hour).Unix(), 65, 10080, now.Add(5*24*time.Hour).Unix()),
		usageLine(now.Add(-6*time.Hour).Format(time.RFC3339Nano), "resp_2", 40, 0, 0, 10, 0, 50),
		`{"timestamp":"2026-12-19T14:00:00Z","type":"response_item","payload":{"type":"message","content":"irrelevante"}}`,
		`linea corrupta`,
	})

	p := New()
	snap := p.ScanLocal(context.Background(), provider.Env{Home: home, DataDir: dataDir}, now)
	if snap.Status != contract.StatusOK {
		t.Fatalf("status = %s (err=%+v)", snap.Status, snap.Error)
	}
	if snap.Confidence != contract.ConfidenceExact || snap.Source != contract.SourceLocal {
		t.Fatalf("confidence/source = %s/%s, quiero exact/local", snap.Confidence, snap.Source)
	}
	if snap.Plan != "plus" {
		t.Fatalf("plan = %q, quiero plus", snap.Plan)
	}
	approx(t, "short_window_pct", snap.ShortWindowPct, 52)
	approx(t, "long_window_pct", snap.LongWindowPct, 65)
	if snap.ShortWindow.WindowSeconds != 18000 || snap.LongWindow.WindowSeconds != 604800 {
		t.Fatalf("window_seconds = %d/%d", snap.ShortWindow.WindowSeconds, snap.LongWindow.WindowSeconds)
	}
	if snap.ShortWindow.ResetsAt == nil || !snap.ShortWindow.ResetsAt.Equal(now.Add(2*time.Hour)) {
		t.Fatalf("short resets_at = %v", snap.ShortWindow.ResetsAt)
	}
	if snap.ResetInSeconds == nil || *snap.ResetInSeconds != 7200 {
		t.Fatalf("reset_in_seconds = %v, quiero 7200", snap.ResetInSeconds)
	}
	if !snap.UpdatedAt.Equal(rateTs.Truncate(time.Second)) {
		t.Fatalf("updated_at = %v, quiero %v", snap.UpdatedAt, rateTs.Truncate(time.Second))
	}
	if snap.Tokens == nil {
		t.Fatal("tokens = nil")
	}
	if snap.Tokens.ShortWindow != 120 || snap.Tokens.LongWindow != 170 {
		t.Fatalf("tokens short/long = %d/%d, quiero 120/170", snap.Tokens.ShortWindow, snap.Tokens.LongWindow)
	}
	b := snap.Tokens.LongBreakdown
	if b == nil || b.Input != 140 || b.Output != 30 || b.Reasoning != 5 || b.CacheRead != 90 || b.CacheWrite != 0 {
		t.Fatalf("breakdown = %+v", b)
	}
	if snap.TokensUsed == nil || *snap.TokensUsed != 120 {
		t.Fatalf("tokens_used = %v, quiero 120", snap.TokensUsed)
	}

	// Clasificación por window_minutes (no por posición): se invierten primary
	// y secondary y los porcentajes deben seguir mapeados a 5h / 7d.
	newRateTs := now.Add(-5 * time.Minute)
	appendLine(t, path, rateLine(newRateTs.Format(time.RFC3339Nano), 70, 10080, now.Add(6*24*time.Hour).Unix(), 40, 300, now.Add(1*time.Hour).Unix()))
	snap = p.ScanLocal(context.Background(), provider.Env{Home: home, DataDir: dataDir}, now)
	approx(t, "short_window_pct tras swap", snap.ShortWindowPct, 40)
	approx(t, "long_window_pct tras swap", snap.LongWindowPct, 70)
	if snap.ResetInSeconds == nil || *snap.ResetInSeconds != 3600 {
		t.Fatalf("reset_in_seconds tras swap = %v, quiero 3600", snap.ResetInSeconds)
	}

	// Ventana corta expirada (resets_at en el pasado): rollover a 0 sin reset.
	appendLine(t, path, rateLine(now.Add(-1*time.Minute).Format(time.RFC3339Nano), 88, 300, now.Add(-10*time.Second).Unix(), 70, 10080, now.Add(24*time.Hour).Unix()))
	snap = p.ScanLocal(context.Background(), provider.Env{Home: home, DataDir: dataDir}, now)
	approx(t, "short_window_pct expirada", snap.ShortWindowPct, 0)
	if snap.ShortWindow.ResetsAt != nil || snap.ShortWindow.ResetInSeconds != nil {
		t.Fatalf("ventana expirada no debe tener reset: %+v", snap.ShortWindow)
	}
	approx(t, "long_window_pct vigente", snap.LongWindowPct, 70)
	if snap.Confidence != contract.ConfidenceExact {
		t.Fatalf("confidence = %s, quiero exact", snap.Confidence)
	}

	// Estado persistido: un provider nuevo con el mismo dataDir da lo mismo
	// sin releer (los eventos están deduplicados por response_id).
	snap2 := New().ScanLocal(context.Background(), provider.Env{Home: home, DataDir: dataDir}, now)
	if snap2.Tokens == nil || snap2.Tokens.LongWindow != 170 {
		t.Fatalf("scan con estado persistido dio tokens %+v", snap2.Tokens)
	}
	approx(t, "long_window_pct con estado persistido", snap2.LongWindowPct, 70)
}

func TestScanLocalTokensWithoutRateLimits(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 12, 19, 15, 0, 0, 0, time.UTC)
	writeRollout(t, home, "rollout-2026-12-19T10-00-00-xyz.jsonl", []string{
		usageLine(now.Add(-10*time.Minute).Format(time.RFC3339Nano), "resp_9", 10, 0, 0, 5, 0, 15),
	})
	snap := New().ScanLocal(context.Background(), provider.Env{Home: home, DataDir: t.TempDir()}, now)
	if snap.Status != contract.StatusOK {
		t.Fatalf("status = %s, quiero ok", snap.Status)
	}
	if snap.ShortWindowPct != nil || snap.LongWindowPct != nil {
		t.Fatalf("sin rate_limits no debe haber pct: %v/%v", snap.ShortWindowPct, snap.LongWindowPct)
	}
	if snap.Confidence != contract.ConfidenceNone {
		t.Fatalf("confidence = %s, quiero none", snap.Confidence)
	}
	if snap.Tokens == nil || snap.Tokens.ShortWindow != 15 {
		t.Fatalf("tokens = %+v, quiero short 15", snap.Tokens)
	}
}

func TestScanLocalNotDetectedAndEmpty(t *testing.T) {
	now := time.Date(2026, 12, 19, 15, 0, 0, 0, time.UTC)
	p := New()
	snap := p.ScanLocal(context.Background(), provider.Env{Home: t.TempDir(), DataDir: t.TempDir()}, now)
	if snap.Status != contract.StatusNotDetected {
		t.Fatalf("sin ~/.codex: status = %s, quiero not_detected", snap.Status)
	}
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".codex", "sessions"), 0o700); err != nil {
		t.Fatal(err)
	}
	snap = p.ScanLocal(context.Background(), provider.Env{Home: home, DataDir: t.TempDir()}, now)
	if snap.Status != contract.StatusNoData {
		t.Fatalf("sessions vacío: status = %s, quiero no_data", snap.Status)
	}
	if snap.ShortWindow != nil || snap.LongWindow != nil || snap.Tokens != nil {
		t.Fatalf("no_data no debe traer datos: %+v", snap)
	}
}
