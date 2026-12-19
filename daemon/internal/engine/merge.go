package engine

import (
	"time"

	"aimeter/daemon/internal/contract"
)

// webEntry es el último snapshot web recibido para un proveedor.
type webEntry struct {
	Snapshot   contract.UsageSnapshot `json:"snapshot"`
	CapturedAt time.Time              `json:"captured_at"`
	Origin     string                 `json:"origin"`
	ReceivedAt time.Time              `json:"received_at"`
}

type pctChoice struct {
	snap    contract.UsageSnapshot
	fromWeb bool
	stale   bool
}

// mergeProvider aplica las reglas de merge local/web para un proveedor:
//
//  1. Web fresca (<= 15 min) manda para pct/resets/plan, salvo que exista un
//     dato local EXACTO (Codex) más nuevo que la captura web.
//  2. Local estimado (Claude/OpenCode/Gemini) solo aporta pct si no hay web
//     fresca; siempre aporta tokens.
//  3. Web stale (> 15 min, <= 24 h) solo se usa como fallback si no hay datos
//     locales utilizables; queda con status "stale".
//  4. Los porcentajes nunca se suman ni promedian.
func mergeProvider(id, name string, local contract.UsageSnapshot, web webEntry, hasWeb bool, now time.Time) contract.ProviderUsage {
	out := contract.ProviderUsage{
		ProviderID: id,
		Name:       name,
		Sources:    []string{},
		Snapshots:  []contract.UsageSnapshot{},
		Confidence: contract.ConfidenceNone,
		Source:     contract.SourceNone,
		Status:     contract.StatusNoData,
	}

	hasLocal := local.ProviderID != ""
	localUsable := hasLocal &&
		(local.Status == contract.StatusOK || local.Status == contract.StatusStale) &&
		snapshotHasData(local)

	webFresh, webStale, webHasPct := false, false, false
	if hasWeb {
		webAge := now.Sub(web.CapturedAt)
		webHasPct = snapshotHasPct(web.Snapshot)
		webFresh = webAge <= webSnapshotTTL && webAge >= -captureSkewFuture
		webStale = !webFresh && webAge <= webSnapshotMaxAge
	}

	// 1. Elegir la fuente de porcentajes.
	var choice *pctChoice
	switch {
	case webFresh && webHasPct:
		if localUsable && local.Confidence == contract.ConfidenceExact &&
			snapshotHasPct(local) && local.UpdatedAt.After(web.CapturedAt) {
			choice = &pctChoice{snap: local}
		} else {
			choice = &pctChoice{snap: web.Snapshot, fromWeb: true}
		}
	case localUsable && snapshotHasPct(local):
		choice = &pctChoice{snap: local}
	case webStale && webHasPct && !localUsable:
		choice = &pctChoice{snap: web.Snapshot, fromWeb: true, stale: true}
	}

	// 2. Tokens: siempre de local (la web nunca envía tokens).
	if localUsable && local.Tokens != nil {
		out.Tokens = cloneTokens(local.Tokens)
		if local.TokensUsed != nil {
			out.TokensUsed = contract.Int64Ptr(*local.TokensUsed)
		} else {
			out.TokensUsed = contract.Int64Ptr(local.Tokens.ShortWindow)
		}
	}

	// 3. Ventanas, plan y confianza.
	if choice != nil {
		out.ShortWindow = cloneWindow(choice.snap.ShortWindow)
		out.LongWindow = cloneWindow(choice.snap.LongWindow)
		out.MonthlyWindow = cloneWindow(choice.snap.MonthlyWindow)
		out.Plan = choice.snap.Plan
		out.Confidence = choice.snap.Confidence
	} else if localUsable {
		out.ShortWindow = cloneWindow(local.ShortWindow)
		out.LongWindow = cloneWindow(local.LongWindow)
		out.MonthlyWindow = cloneWindow(local.MonthlyWindow)
		out.Plan = local.Plan
		out.Confidence = local.Confidence
	}
	if out.Confidence == "" {
		out.Confidence = contract.ConfidenceNone
	}
	normalizeWindow(out.ShortWindow, now)
	normalizeWindow(out.LongWindow, now)
	normalizeWindow(out.MonthlyWindow, now)
	if out.Plan == "" && localUsable {
		out.Plan = local.Plan
	}
	syncProviderWindows(&out)

	// 4. Fuentes que efectivamente aportaron.
	localContributes := localUsable && ((choice != nil && !choice.fromWeb) || local.Tokens != nil)
	webContributes := choice != nil && choice.fromWeb
	if localContributes {
		out.Sources = append(out.Sources, contract.SourceLocal)
	}
	if webContributes {
		out.Sources = append(out.Sources, contract.SourceWeb)
	}
	switch {
	case choice != nil && choice.fromWeb:
		out.Source = contract.SourceWeb
	case choice != nil:
		out.Source = contract.SourceLocal
	case localUsable && local.Tokens != nil:
		out.Source = contract.SourceLocal
	default:
		out.Source = contract.SourceNone
	}

	// 5. Estado y error.
	switch {
	case choice != nil && choice.fromWeb && choice.stale:
		out.Status = contract.StatusStale
	case choice != nil && choice.fromWeb:
		out.Status = contract.StatusOK
	case hasLocal:
		out.Status = local.Status
		if out.Status == "" {
			out.Status = contract.StatusNoData
		}
	default:
		out.Status = contract.StatusNotDetected
	}
	if choice != nil && choice.fromWeb {
		// La web (fresca o stale) no arrastra el error local.
		out.Error = nil
	} else if out.Status != contract.StatusOK && hasLocal {
		out.Error = cloneError(local.Error)
	}

	// 6. updated_at = evidencia más nueva que aportó al agregado.
	switch {
	case choice != nil && choice.fromWeb:
		out.UpdatedAt = contract.TS(web.CapturedAt)
		if localContributes && local.UpdatedAt.After(out.UpdatedAt) {
			out.UpdatedAt = contract.TS(local.UpdatedAt)
		}
	case hasLocal:
		out.UpdatedAt = contract.TS(local.UpdatedAt)
	case hasWeb:
		out.UpdatedAt = contract.TS(web.CapturedAt)
	default:
		out.UpdatedAt = contract.TS(now)
	}
	if out.UpdatedAt.IsZero() {
		out.UpdatedAt = contract.TS(now)
	}

	// 7. Snapshots crudos por fuente (máximo 2: local y web). Se incluye
	// siempre el local (aunque sea not_detected/no_data/error) para que el UI
	// pueda mostrar su detalle de diagnóstico; "sources" indica qué aportó.
	if hasLocal {
		out.Snapshots = append(out.Snapshots, cloneSnapshot(local))
	}
	if choice != nil && choice.fromWeb {
		ws := cloneSnapshot(web.Snapshot)
		ws.ShortWindow = cloneWindow(out.ShortWindow)
		ws.LongWindow = cloneWindow(out.LongWindow)
		if choice.stale && ws.Status == contract.StatusOK {
			ws.Status = contract.StatusStale
		}
		contract.SyncSnapshot(&ws)
		out.Snapshots = append(out.Snapshots, ws)
	}

	return out
}

func syncProviderWindows(out *contract.ProviderUsage) {
	out.ShortWindowPct = nil
	out.LongWindowPct = nil
	out.ResetInSeconds = nil
	if out.ShortWindow != nil {
		if out.ShortWindow.Pct != nil {
			out.ShortWindowPct = contract.FloatPtr(*out.ShortWindow.Pct)
		}
		if out.ShortWindow.ResetInSeconds != nil {
			out.ResetInSeconds = contract.Int64Ptr(*out.ShortWindow.ResetInSeconds)
		}
	}
	if out.LongWindow != nil && out.LongWindow.Pct != nil {
		out.LongWindowPct = contract.FloatPtr(*out.LongWindow.Pct)
	}
}

// normalizeWindow recalcula reset_in_seconds y aplica el rollover: si
// resets_at ya pasó, la ventana arrancó de cero (pct 0, sin reset conocido).
func normalizeWindow(w *contract.WindowUsage, now time.Time) {
	if w == nil {
		return
	}
	if w.ResetsAt == nil {
		w.ResetInSeconds = nil
		return
	}
	rt := w.ResetsAt.UTC()
	if !rt.After(now) {
		// Rollover: si había un porcentaje, la ventana nueva arranca en 0.
		// Si pct era nil (proveedor sin porcentajes, p. ej. solo tokens) debe
		// seguir nil: no inventar un 0%.
		if w.Pct != nil {
			w.Pct = contract.FloatPtr(0)
		}
		w.ResetsAt = nil
		w.ResetInSeconds = nil
		return
	}
	t := contract.TS(rt)
	w.ResetsAt = &t
	secs := int64(rt.Sub(now).Seconds())
	if secs < 0 {
		secs = 0
	}
	w.ResetInSeconds = &secs
}

func snapshotHasPct(s contract.UsageSnapshot) bool {
	if s.ShortWindow != nil && s.ShortWindow.Pct != nil {
		return true
	}
	if s.LongWindow != nil && s.LongWindow.Pct != nil {
		return true
	}
	if s.MonthlyWindow != nil && s.MonthlyWindow.Pct != nil {
		return true
	}
	return false
}

func snapshotHasData(s contract.UsageSnapshot) bool {
	return s.Tokens != nil || snapshotHasPct(s)
}

func cloneWindow(w *contract.WindowUsage) *contract.WindowUsage {
	if w == nil {
		return nil
	}
	c := *w
	if w.Pct != nil {
		c.Pct = contract.FloatPtr(*w.Pct)
	}
	if w.ResetsAt != nil {
		t := *w.ResetsAt
		c.ResetsAt = &t
	}
	if w.ResetInSeconds != nil {
		c.ResetInSeconds = contract.Int64Ptr(*w.ResetInSeconds)
	}
	return &c
}

func cloneTokens(t *contract.TokenTotals) *contract.TokenTotals {
	if t == nil {
		return nil
	}
	c := *t
	if t.LongBreakdown != nil {
		b := *t.LongBreakdown
		c.LongBreakdown = &b
	}
	return &c
}

func cloneError(e *contract.ErrorInfo) *contract.ErrorInfo {
	if e == nil {
		return nil
	}
	c := *e
	return &c
}

func cloneSnapshot(s contract.UsageSnapshot) contract.UsageSnapshot {
	c := s
	c.ShortWindow = cloneWindow(s.ShortWindow)
	c.LongWindow = cloneWindow(s.LongWindow)
	c.MonthlyWindow = cloneWindow(s.MonthlyWindow)
	c.Tokens = cloneTokens(s.Tokens)
	c.Error = cloneError(s.Error)
	if s.ShortWindowPct != nil {
		c.ShortWindowPct = contract.FloatPtr(*s.ShortWindowPct)
	}
	if s.LongWindowPct != nil {
		c.LongWindowPct = contract.FloatPtr(*s.LongWindowPct)
	}
	if s.ResetInSeconds != nil {
		c.ResetInSeconds = contract.Int64Ptr(*s.ResetInSeconds)
	}
	if s.TokensUsed != nil {
		c.TokensUsed = contract.Int64Ptr(*s.TokensUsed)
	}
	return c
}
