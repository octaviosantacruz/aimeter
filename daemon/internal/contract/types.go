// Package contract define el contrato JSON entre el daemon (Go), la app
// (Swift) y la extensión de navegador. Es la única fuente de verdad de los
// nombres de campos y valores enumerados.
package contract

import "time"

const (
	SchemaVersion = 1

	SourceLocal = "local"
	SourceWeb   = "web"
	SourceNone  = "none"

	StatusOK          = "ok"
	StatusStale       = "stale"
	StatusNoData      = "no_data"
	StatusNotDetected = "not_detected"
	StatusError       = "error"

	ConfidenceExact     = "exact"
	ConfidenceEstimated = "estimated"
	ConfidenceNone      = "none"
)

// TS normaliza un timestamp a UTC con precisión de segundos, que es como se
// serializa en el contrato (RFC 3339 con sufijo Z).
func TS(t time.Time) time.Time {
	return t.UTC().Truncate(time.Second)
}

// WindowUsage describe una ventana de consumo (corta: 5h, larga: 7d).
type WindowUsage struct {
	Pct            *float64   `json:"pct"`
	WindowSeconds  int        `json:"window_seconds"`
	ResetsAt       *time.Time `json:"resets_at"`
	ResetInSeconds *int64     `json:"reset_in_seconds"`
}

// TokenBreakdown es el desglose de tokens de la ventana larga.
type TokenBreakdown struct {
	Input      int64 `json:"input"`
	Output     int64 `json:"output"`
	Reasoning  int64 `json:"reasoning"`
	CacheRead  int64 `json:"cache_read"`
	CacheWrite int64 `json:"cache_write"`
}

// TokenTotals son totales crudos de tokens (nunca dinero).
type TokenTotals struct {
	ShortWindow   int64           `json:"short_window"`
	LongWindow    int64           `json:"long_window"`
	LongBreakdown *TokenBreakdown `json:"long_breakdown"`
}

// ErrorInfo es un error estructurado y apto para mostrar en el UI.
type ErrorInfo struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// UsageSnapshot es una medición de una fuente (local o web) para un proveedor.
type UsageSnapshot struct {
	ProviderID     string       `json:"provider_id"`
	Name           string       `json:"name"`
	Source         string       `json:"source"`
	Confidence     string       `json:"confidence"`
	Status         string       `json:"status"`
	Plan           string       `json:"plan"`
	ShortWindowPct *float64     `json:"short_window_pct"`
	LongWindowPct  *float64     `json:"long_window_pct"`
	ResetInSeconds *int64       `json:"reset_in_seconds"`
	TokensUsed     *int64       `json:"tokens_used"`
	ShortWindow    *WindowUsage `json:"short_window"`
	LongWindow     *WindowUsage `json:"long_window"`
	// MonthlyWindow es una tercera ventana opcional (30d) usada por OpenCode Go.
	MonthlyWindow *WindowUsage `json:"monthly_window,omitempty"`
	Tokens        *TokenTotals `json:"tokens"`
	UpdatedAt     time.Time    `json:"updated_at"`
	Detail        string       `json:"detail,omitempty"`
	Error         *ErrorInfo   `json:"error"`
}

// SyncSnapshot copia los valores de las ventanas a los campos de nivel
// superior de un UsageSnapshot.
func SyncSnapshot(s *UsageSnapshot) {
	s.ShortWindowPct = nil
	s.LongWindowPct = nil
	s.ResetInSeconds = nil
	if s.ShortWindow != nil {
		s.ShortWindowPct = s.ShortWindow.Pct
		s.ResetInSeconds = s.ShortWindow.ResetInSeconds
	}
	if s.LongWindow != nil {
		s.LongWindowPct = s.LongWindow.Pct
	}
}

// ProviderUsage es la vista agregada (merge local + web) de un proveedor.
type ProviderUsage struct {
	ProviderID     string          `json:"provider_id"`
	Name           string          `json:"name"`
	Status         string          `json:"status"`
	Source         string          `json:"source"`
	Sources        []string        `json:"sources"`
	Confidence     string          `json:"confidence"`
	Plan           string          `json:"plan"`
	ShortWindowPct *float64        `json:"short_window_pct"`
	LongWindowPct  *float64        `json:"long_window_pct"`
	ResetInSeconds *int64          `json:"reset_in_seconds"`
	TokensUsed     *int64          `json:"tokens_used"`
	ShortWindow    *WindowUsage    `json:"short_window"`
	LongWindow     *WindowUsage    `json:"long_window"`
	MonthlyWindow  *WindowUsage    `json:"monthly_window,omitempty"`
	Tokens         *TokenTotals    `json:"tokens"`
	UpdatedAt      time.Time       `json:"updated_at"`
	Error          *ErrorInfo      `json:"error"`
	Snapshots      []UsageSnapshot `json:"snapshots"`
}

// DaemonInfo describe al proceso del daemon.
type DaemonInfo struct {
	Version             string     `json:"version"`
	PID                 int        `json:"pid"`
	StartedAt           time.Time  `json:"started_at"`
	ScanIntervalSeconds int        `json:"scan_interval_seconds"`
	LastScanAt          *time.Time `json:"last_scan_at"`
	LastScanMS          int64      `json:"last_scan_ms"`
	ScanInProgress      bool       `json:"scan_in_progress"`
}

// ExtensionInfo describe el último heartbeat de la extensión.
type ExtensionInfo struct {
	Connected  bool       `json:"connected"`
	Version    string     `json:"version"`
	LastSeenAt *time.Time `json:"last_seen_at"`
}

// UsageResponse es la respuesta de GET /api/v1/usage y POST /api/v1/refresh.
type UsageResponse struct {
	SchemaVersion int             `json:"schema_version"`
	GeneratedAt   time.Time       `json:"generated_at"`
	Daemon        DaemonInfo      `json:"daemon"`
	Extension     ExtensionInfo   `json:"extension"`
	Providers     []ProviderUsage `json:"providers"`
}

// IngestWindow es una ventana reportada por la extensión (porcentaje real).
type IngestWindow struct {
	Pct           *float64   `json:"pct"`
	WindowSeconds int        `json:"window_seconds"`
	ResetsAt      *time.Time `json:"resets_at"`
}

// IngestSnapshot es un snapshot web enviado por la extensión.
type IngestSnapshot struct {
	ProviderID  string        `json:"provider_id"`
	Source      string        `json:"source"`
	Plan        string        `json:"plan"`
	CapturedAt  time.Time     `json:"captured_at"`
	Origin      string        `json:"origin"`
	ShortWindow *IngestWindow `json:"short_window"`
	LongWindow  *IngestWindow `json:"long_window"`
}

// IngestRequest es el cuerpo de POST /api/v1/ingest.
type IngestRequest struct {
	SchemaVersion int              `json:"schema_version"`
	Client        string           `json:"client"`
	Snapshots     []IngestSnapshot `json:"snapshots"`
}

// IngestError describe el rechazo de un snapshot individual.
type IngestError struct {
	Index   int    `json:"index"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// IngestResponse es la respuesta de POST /api/v1/ingest.
type IngestResponse struct {
	Accepted   int           `json:"accepted"`
	Rejected   int           `json:"rejected"`
	ReceivedAt time.Time     `json:"received_at"`
	Errors     []IngestError `json:"errors"`
}

// HelloRequest es el heartbeat de la extensión.
type HelloRequest struct {
	Client  string `json:"client"`
	Version string `json:"version"`
}

// OKResponse es una respuesta genérica.
type OKResponse struct {
	OK            bool   `json:"ok"`
	DaemonVersion string `json:"daemon_version,omitempty"`
}

// HealthResponse es la respuesta de GET /api/v1/health.
type HealthResponse struct {
	OK      bool   `json:"ok"`
	Version string `json:"version"`
	PID     int    `json:"pid"`
}

// PairCodeResponse es la respuesta de POST /api/v1/pair/code.
type PairCodeResponse struct {
	Code      string    `json:"code"`
	ExpiresAt time.Time `json:"expires_at"`
	PairURL   string    `json:"pair_url"`
}

// PairExchangeRequest es el cuerpo de POST /api/v1/pair/exchange.
type PairExchangeRequest struct {
	Code   string `json:"code"`
	Client string `json:"client"`
}

// PairExchangeResponse es la respuesta de POST /api/v1/pair/exchange.
type PairExchangeResponse struct {
	Token     string `json:"token"`
	ServerURL string `json:"server_url"`
}

// FloatPtr devuelve un puntero a v.
func FloatPtr(v float64) *float64 { return &v }

// Int64Ptr devuelve un puntero a v.
func Int64Ptr(v int64) *int64 { return &v }

// StringPtr devuelve un puntero a v.
func StringPtr(v string) *string { return &v }
