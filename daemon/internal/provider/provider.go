// Package provider define la interfaz común de los proveedores locales y los
// helpers compartidos para ventanas rodantes por tokens.
package provider

import (
	"context"
	"math"
	"strings"
	"time"

	"aimeter/daemon/internal/contract"
)

const (
	// ShortWindow es la ventana corta (5 horas) para estimaciones rodantes.
	ShortWindow = 5 * time.Hour
	// LongWindow es la ventana larga (7 días) para estimaciones rodantes.
	LongWindow = 7 * 24 * time.Hour
)

// Env es el entorno de escaneo local.
type Env struct {
	Home    string
	DataDir string
}

// Provider es la interfaz común de los proveedores locales.
type Provider interface {
	ID() string
	Name() string
	// ScanLocal devuelve siempre un UsageSnapshot (incluso not_detected,
	// no_data o error). Nunca debe entrar en pánico; el engine lo protege
	// igualmente.
	ScanLocal(ctx context.Context, env Env, now time.Time) contract.UsageSnapshot
}

// UsageEvent es un evento de consumo atómico, deduplicado por Key.
type UsageEvent struct {
	Key        string    `json:"key"`
	Timestamp  time.Time `json:"ts"`
	Total      int64     `json:"total"`
	Input      int64     `json:"input,omitempty"`
	Output     int64     `json:"output,omitempty"`
	Reasoning  int64     `json:"reasoning,omitempty"`
	CacheRead  int64     `json:"cache_read,omitempty"`
	CacheWrite int64     `json:"cache_write,omitempty"`
}

// Breakdown acumula el desglose por tipo de token.
type Breakdown struct {
	Input      int64
	Output     int64
	Reasoning  int64
	CacheRead  int64
	CacheWrite int64
}

// WindowAggregate es el resultado de agregar eventos en una ventana.
type WindowAggregate struct {
	Count    int
	Total    int64
	Weighted float64
	Oldest   time.Time
	Breakdown
}

// NormalizePlanLabel limpia la etiqueta visible del plan (minúsculas, espacios
// simples y como máximo 64 runas, igual que el límite del contrato).
func NormalizePlanLabel(s string) string {
	s = strings.ToLower(strings.Join(strings.Fields(s), " "))
	r := []rune(s)
	if len(r) > 64 {
		s = string(r[:64])
	}
	return s
}

// NewSnapshot crea un snapshot local base con los campos mínimos.
func NewSnapshot(id, name string, now time.Time) contract.UsageSnapshot {
	return contract.UsageSnapshot{
		ProviderID: id,
		Name:       name,
		Source:     contract.SourceLocal,
		Confidence: contract.ConfidenceNone,
		Status:     contract.StatusNoData,
		UpdatedAt:  contract.TS(now),
	}
}

// Aggregate suma los eventos cuya marca de tiempo cae dentro de la ventana
// rodante que termina en now. weight == nil usa el total crudo de tokens.
func Aggregate(events map[string]UsageEvent, now time.Time, window time.Duration, weight func(UsageEvent) float64) WindowAggregate {
	cutoff := now.Add(-window)
	var agg WindowAggregate
	for _, ev := range events {
		if ev.Timestamp.Before(cutoff) {
			continue
		}
		agg.Count++
		agg.Total += ev.Total
		agg.Input += ev.Input
		agg.Output += ev.Output
		agg.Reasoning += ev.Reasoning
		agg.CacheRead += ev.CacheRead
		agg.CacheWrite += ev.CacheWrite
		if weight != nil {
			agg.Weighted += weight(ev)
		} else {
			agg.Weighted += float64(ev.Total)
		}
		if agg.Oldest.IsZero() || ev.Timestamp.Before(agg.Oldest) {
			agg.Oldest = ev.Timestamp
		}
	}
	return agg
}

// RollingWindow arma la ventana de contrato a partir de una agregación
// rodante. Si budget > 0 calcula el porcentaje estimado; si hay eventos,
// resets_at es el momento en que el evento más viejo sale de la ventana.
func RollingWindow(agg WindowAggregate, now time.Time, window time.Duration, budget float64) *contract.WindowUsage {
	w := &contract.WindowUsage{WindowSeconds: int(window.Seconds())}
	if budget > 0 {
		p := agg.Weighted / budget * 100.0
		if p < 0 || math.IsNaN(p) || math.IsInf(p, 0) {
			p = 0
		}
		w.Pct = contract.FloatPtr(p)
	}
	if agg.Count > 0 && !agg.Oldest.IsZero() {
		rt := contract.TS(agg.Oldest.Add(window))
		w.ResetsAt = &rt
		secs := int64(rt.Sub(now).Seconds())
		if secs < 0 {
			secs = 0
		}
		w.ResetInSeconds = &secs
	}
	return w
}

// BuildTokens arma los totales de tokens; devuelve nil si no hubo eventos.
func BuildTokens(short, long WindowAggregate) *contract.TokenTotals {
	if short.Count == 0 && long.Count == 0 {
		return nil
	}
	return &contract.TokenTotals{
		ShortWindow: short.Total,
		LongWindow:  long.Total,
		LongBreakdown: &contract.TokenBreakdown{
			Input:      long.Input,
			Output:     long.Output,
			Reasoning:  long.Reasoning,
			CacheRead:  long.CacheRead,
			CacheWrite: long.CacheWrite,
		},
	}
}

// ApplyRolling completa un snapshot con ventanas y tokens rodantes.
func ApplyRolling(s *contract.UsageSnapshot, short, long WindowAggregate, now time.Time, shortBudget, longBudget float64) {
	s.ShortWindow = RollingWindow(short, now, ShortWindow, shortBudget)
	s.LongWindow = RollingWindow(long, now, LongWindow, longBudget)
	s.Tokens = BuildTokens(short, long)
	if s.Tokens != nil {
		s.TokensUsed = contract.Int64Ptr(s.Tokens.ShortWindow)
	} else {
		s.TokensUsed = nil
	}
	if shortBudget > 0 || longBudget > 0 {
		s.Confidence = contract.ConfidenceEstimated
	} else {
		s.Confidence = contract.ConfidenceNone
	}
	contract.SyncSnapshot(s)
}
