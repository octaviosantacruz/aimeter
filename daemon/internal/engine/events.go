package engine

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"aimeter/daemon/internal/contract"
)

// Subscribe registra un suscriptor (SSE) y devuelve un canal con el estado
// actual ya encolado. Cada cambio relevante reemplaza el valor pendiente del
// canal (siempre se entrega el último estado). El segundo valor cancela.
func (e *Engine) Subscribe() (<-chan contract.UsageResponse, func()) {
	ch := make(chan contract.UsageResponse, 1)

	e.subMu.Lock()
	id := e.nextSub
	e.nextSub++
	e.subs[id] = ch
	e.subMu.Unlock()

	initial := e.Usage()
	select {
	case ch <- initial:
	default:
	}

	cancel := func() {
		e.subMu.Lock()
		if c, ok := e.subs[id]; ok {
			delete(e.subs, id)
			close(c)
		}
		e.subMu.Unlock()
	}
	return ch, cancel
}

// broadcastIfChanged compara una firma estable del estado (sin countdowns ni
// timestamps derivados) y, si cambió, empuja el estado nuevo a los SSE.
func (e *Engine) broadcastIfChanged() {
	u := e.Usage()
	sig := usageSignature(u)

	e.subMu.Lock()
	defer e.subMu.Unlock()
	if sig == e.lastSig {
		return
	}
	e.lastSig = sig
	for _, ch := range e.subs {
		select {
		case ch <- u:
		default:
			// El suscriptor todavía no consumió el estado anterior: lo
			// descartamos y dejamos el más reciente.
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- u:
			default:
			}
		}
	}
}

// usageSignature arma una representación estable de lo que el UI necesita:
// estado de extensión + datos de cada proveedor (sin reset_in_seconds,
// generated_at, updated_at ni last_scan, que cambian en cada scan).
func usageSignature(u contract.UsageResponse) string {
	var b strings.Builder
	fmt.Fprintf(&b, "ext:%t:%s;", u.Extension.Connected, u.Extension.Version)
	for _, p := range u.Providers {
		fmt.Fprintf(&b, "%s:%s:%s:%s:%s:[%s]:%s:%s:%s:%s:%s:%s:%s:%s|",
			p.ProviderID,
			p.Status,
			p.Source,
			p.Confidence,
			p.Plan,
			strings.Join(p.Sources, ","),
			pctKey(p.ShortWindowPct),
			pctKey(p.LongWindowPct),
			i64Key(p.TokensUsed),
			windowKey(p.ShortWindow),
			windowKey(p.LongWindow),
			windowKey(p.MonthlyWindow),
			tokensKey(p.Tokens),
			errorKey(p.Error),
		)
		// Incluir el detalle de los snapshots (p. ej. "Go mensual 15%" de
		// OpenCode) para que un cambio solo en el detalle también haga push.
		for _, s := range p.Snapshots {
			fmt.Fprintf(&b, "d:%s:%s:%s|", s.Source, s.Status, s.Detail)
		}
	}
	return b.String()
}

func pctKey(p *float64) string {
	if p == nil {
		return "n"
	}
	return strconv.FormatFloat(*p, 'g', -1, 64)
}

func i64Key(v *int64) string {
	if v == nil {
		return "n"
	}
	return strconv.FormatInt(*v, 10)
}

func timeKey(t *time.Time) string {
	if t == nil {
		return "n"
	}
	return t.UTC().Format(time.RFC3339)
}

func errorKey(e *contract.ErrorInfo) string {
	if e == nil {
		return "n"
	}
	return e.Code + ":" + e.Message
}

func windowKey(w *contract.WindowUsage) string {
	if w == nil {
		return "n"
	}
	return fmt.Sprintf("%s@%s/%d", pctKey(w.Pct), timeKey(w.ResetsAt), w.WindowSeconds)
}

func tokensKey(t *contract.TokenTotals) string {
	if t == nil {
		return "n"
	}
	s := fmt.Sprintf("%d:%d", t.ShortWindow, t.LongWindow)
	if b := t.LongBreakdown; b != nil {
		s += fmt.Sprintf(":%d:%d:%d:%d:%d", b.Input, b.Output, b.Reasoning, b.CacheRead, b.CacheWrite)
	}
	return s
}
