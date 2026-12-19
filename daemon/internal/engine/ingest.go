package engine

import (
	"math"
	"net/url"
	"strings"
	"time"
	"unicode"

	"aimeter/daemon/internal/contract"
)

// Ingest valida e incorpora los snapshots web enviados por la extensión.
// Los snapshots inválidos se rechazan individualmente sin afectar al resto.
func (e *Engine) Ingest(req contract.IngestRequest) contract.IngestResponse {
	now := e.now()
	resp := contract.IngestResponse{
		ReceivedAt: contract.TS(now),
		Errors:     []contract.IngestError{},
	}
	acceptedAny := false
	for i, s := range req.Snapshots {
		if code, msg := validateIngestSnapshot(s, now, e.names); code != "" {
			resp.Rejected++
			resp.Errors = append(resp.Errors, contract.IngestError{Index: i, Code: code, Message: msg})
			continue
		}
		entry := webEntry{
			Snapshot:   webSnapshotFromIngest(s, e.names[s.ProviderID]),
			CapturedAt: s.CapturedAt.UTC(),
			Origin:     strings.TrimSpace(s.Origin),
			ReceivedAt: now,
		}
		e.mu.Lock()
		e.web[s.ProviderID] = entry
		e.mu.Unlock()
		resp.Accepted++
		acceptedAny = true
	}
	if acceptedAny {
		e.persistState()
		e.broadcastIfChanged()
	}
	return resp
}

func validateIngestSnapshot(s contract.IngestSnapshot, now time.Time, names map[string]string) (string, string) {
	if _, ok := names[s.ProviderID]; !ok {
		return "unknown_provider", "provider_id desconocido"
	}
	if s.Source != contract.SourceWeb {
		return "bad_source", `source debe ser "web"`
	}
	if !originAllowed(s.ProviderID, s.Origin) {
		return "bad_origin", "origin no permitido para el proveedor"
	}
	if s.CapturedAt.IsZero() {
		return "bad_capture_time", "captured_at es requerido"
	}
	if s.CapturedAt.After(now.Add(captureSkewFuture)) {
		return "future_capture", "captured_at está en el futuro"
	}
	if s.CapturedAt.Before(now.Add(-captureSkewPast)) {
		return "stale_capture", "captured_at tiene más de 5 minutos"
	}
	if len([]rune(s.Plan)) > 64 {
		return "bad_plan", "plan demasiado largo (máx. 64)"
	}
	if s.ShortWindow == nil && s.LongWindow == nil {
		return "missing_windows", "se requiere short_window o long_window"
	}
	if code, msg := validateIngestWindow("short_window", s.ShortWindow, now); code != "" {
		return code, msg
	}
	if code, msg := validateIngestWindow("long_window", s.LongWindow, now); code != "" {
		return code, msg
	}
	return "", ""
}

func validateIngestWindow(name string, w *contract.IngestWindow, now time.Time) (string, string) {
	if w == nil {
		return "", ""
	}
	if w.Pct == nil || math.IsNaN(*w.Pct) || math.IsInf(*w.Pct, 0) {
		return "bad_pct", name + ".pct es requerido y debe ser finito"
	}
	if *w.Pct < 0 || *w.Pct > 1000 {
		return "bad_pct", name + ".pct fuera de rango (0..1000)"
	}
	if w.WindowSeconds < 60 || w.WindowSeconds > 31536000 {
		return "bad_window_seconds", name + ".window_seconds fuera de rango (60..31536000)"
	}
	if w.ResetsAt != nil {
		if w.ResetsAt.Before(now.AddDate(-1, 0, 0)) || w.ResetsAt.After(now.AddDate(1, 0, 0)) {
			return "bad_resets_at", name + ".resets_at fuera de rango"
		}
	}
	return "", ""
}

func originAllowed(providerID, origin string) bool {
	u, err := url.Parse(strings.TrimSpace(origin))
	if err != nil || u.Scheme != "https" || u.User != nil || u.Hostname() == "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	var allowed []string
	switch providerID {
	case "claude":
		allowed = []string{"claude.ai"}
	case "codex":
		allowed = []string{"chatgpt.com"}
	case "gemini":
		allowed = []string{"gemini.google.com"}
	default:
		return false
	}
	for _, a := range allowed {
		if host == a || strings.HasSuffix(host, "."+a) {
			return true
		}
	}
	return false
}

func webSnapshotFromIngest(s contract.IngestSnapshot, name string) contract.UsageSnapshot {
	snap := contract.UsageSnapshot{
		ProviderID:  s.ProviderID,
		Name:        name,
		Source:      contract.SourceWeb,
		Confidence:  contract.ConfidenceExact,
		Status:      contract.StatusOK,
		Plan:        sanitizePlan(s.Plan),
		ShortWindow: ingestWindowToWindow(s.ShortWindow),
		LongWindow:  ingestWindowToWindow(s.LongWindow),
		UpdatedAt:   contract.TS(s.CapturedAt),
		Detail:      "web · " + originLabel(s.Origin),
	}
	contract.SyncSnapshot(&snap)
	return snap
}

func ingestWindowToWindow(w *contract.IngestWindow) *contract.WindowUsage {
	if w == nil {
		return nil
	}
	out := &contract.WindowUsage{WindowSeconds: w.WindowSeconds}
	if w.Pct != nil {
		out.Pct = contract.FloatPtr(*w.Pct)
	}
	if w.ResetsAt != nil {
		t := contract.TS(*w.ResetsAt)
		out.ResetsAt = &t
	}
	return out
}

func sanitizePlan(plan string) string {
	plan = strings.TrimSpace(plan)
	var b strings.Builder
	for _, r := range plan {
		if unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
		if b.Len() >= 64 {
			break
		}
	}
	return strings.TrimSpace(b.String())
}

func originLabel(origin string) string {
	u, err := url.Parse(strings.TrimSpace(origin))
	if err != nil || u.Host == "" {
		return "web"
	}
	p := strings.TrimRight(u.Path, "/")
	if p == "" {
		return u.Host
	}
	return u.Host + p
}
