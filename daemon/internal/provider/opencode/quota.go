package opencode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"aimeter/daemon/internal/contract"
	"aimeter/daemon/internal/fsutil"
	"aimeter/daemon/internal/provider"
)

const (
	quotaStateFileName = "opencode-state.json"
	quotaRefreshTTL    = 30 * time.Second
	quotaHTTPTimeout   = 3 * time.Second
	quotaCLITimeout    = 8 * time.Second
	quotaUsagePath     = "/api/experimental/usage/limits"
)

// quotaHTTPClient: timeout corto y sin redirecciones (para no filtrar el
// Basic auth del servicio local a otro host).
var quotaHTTPClient = &http.Client{
	Timeout: quotaHTTPTimeout,
	CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

// quotaWindowState es una ventana de la cuota OpenCode Go tal como la devuelve
// el servicio local (percent = % usado).
type quotaWindowState struct {
	Pct      float64   `json:"pct"`
	ResetsAt time.Time `json:"resets_at,omitempty"`
	Limited  bool      `json:"limited,omitempty"`
}

// openCodeState es la caché persistida en opencode-state.json.
type openCodeState struct {
	SchemaVersion int               `json:"schema_version"`
	FetchedAt     time.Time         `json:"fetched_at,omitempty"`
	LastAttemptAt time.Time         `json:"last_attempt_at,omitempty"`
	LastError     string            `json:"last_error,omitempty"`
	Source        string            `json:"source,omitempty"` // "http" | "cli"
	SignedOut     bool              `json:"signed_out,omitempty"`
	Short         *quotaWindowState `json:"short,omitempty"`   // rolling (5h)
	Long          *quotaWindowState `json:"long,omitempty"`    // weekly (7d)
	Monthly       *quotaWindowState `json:"monthly,omitempty"` // 30d (monthly_window)
}

type quotaResult struct {
	Source    string
	SignedOut bool
	Short     *quotaWindowState
	Long      *quotaWindowState
	Monthly   *quotaWindowState
}

// SetUpdateHook registra un callback que se invoca cuando termina un refresco
// asincrónico de la cuota (el engine lo usa para re-escanear y empujar por SSE).
func (p *Provider) SetUpdateHook(fn func()) {
	p.quotaMu.Lock()
	p.updateHook = fn
	p.quotaMu.Unlock()
}

func (p *Provider) quotaUpdateHook() func() {
	p.quotaMu.Lock()
	defer p.quotaMu.Unlock()
	return p.updateHook
}

func (p *Provider) tryBeginQuotaFetch() bool {
	p.quotaMu.Lock()
	defer p.quotaMu.Unlock()
	if p.quotaFetching {
		return false
	}
	p.quotaFetching = true
	return true
}

func (p *Provider) endQuotaFetch() {
	p.quotaMu.Lock()
	p.quotaFetching = false
	p.quotaMu.Unlock()
}

func loadQuotaState(path string) openCodeState {
	st := openCodeState{SchemaVersion: contract.SchemaVersion}
	if path == "" {
		return st
	}
	if err := fsutil.ReadJSON(path, &st); err != nil {
		return openCodeState{SchemaVersion: contract.SchemaVersion}
	}
	return st
}

func saveQuotaState(path string, st openCodeState) {
	if path == "" {
		return
	}
	st.SchemaVersion = contract.SchemaVersion
	_ = fsutil.WriteJSONAtomic(path, st, 0o600)
}

func cloneQuotaWindow(w *quotaWindowState) *quotaWindowState {
	if w == nil {
		return nil
	}
	c := *w
	return &c
}

func stateFromQuotaResult(res quotaResult, now time.Time) openCodeState {
	ts := now.UTC()
	return openCodeState{
		SchemaVersion: contract.SchemaVersion,
		FetchedAt:     ts,
		LastAttemptAt: ts,
		Source:        res.Source,
		SignedOut:     res.SignedOut,
		Short:         cloneQuotaWindow(res.Short),
		Long:          cloneQuotaWindow(res.Long),
		Monthly:       cloneQuotaWindow(res.Monthly),
	}
}

// shouldAttemptQuota espacia los intentos (exitosos o fallidos) cada 30 s.
func shouldAttemptQuota(st openCodeState, now time.Time) bool {
	last := st.FetchedAt
	if st.LastAttemptAt.After(last) {
		last = st.LastAttemptAt
	}
	if last.IsZero() {
		return true
	}
	return now.Sub(last) >= quotaRefreshTTL
}

// quotaStateForScan devuelve la caché de cuota aplicable y, si corresponde,
// dispara el fetch: sincrónico cuando todavía no hay cupo cacheado (primer
// arranque o sesión Go ausente) y asincrónico cada 30 s cuando ya hay caché.
func (p *Provider) quotaStateForScan(ctx context.Context, env provider.Env, now time.Time) openCodeState {
	statePath := ""
	if env.DataDir != "" {
		statePath = filepath.Join(env.DataDir, quotaStateFileName)
	}
	st := loadQuotaState(statePath)
	if !shouldAttemptQuota(st, now) {
		return st
	}

	hasQuota := st.Short != nil || st.Long != nil
	if !hasQuota {
		if !p.tryBeginQuotaFetch() {
			return st
		}
		res, err := p.fetchQuota(ctx, env)
		p.endQuotaFetch()
		if err != nil {
			st.LastAttemptAt = now.UTC()
			st.LastError = truncateQuotaError(err.Error())
			saveQuotaState(statePath, st)
			return st
		}
		st = stateFromQuotaResult(res, now)
		saveQuotaState(statePath, st)
		return st
	}

	// Con cupo cacheado: refresco en segundo plano; la UI sigue viendo la
	// última cuota y el hook dispara re-scan + push SSE al terminar.
	if p.tryBeginQuotaFetch() {
		go p.refreshQuotaAsync(env, statePath, now)
	}
	return st
}

func (p *Provider) refreshQuotaAsync(env provider.Env, statePath string, now time.Time) {
	defer p.endQuotaFetch()
	ctx, cancel := context.WithTimeout(context.Background(), quotaCLITimeout+quotaHTTPTimeout+time.Second)
	defer cancel()
	res, err := p.fetchQuota(ctx, env)

	st := loadQuotaState(statePath)
	if err != nil {
		st.LastAttemptAt = now.UTC()
		st.LastError = truncateQuotaError(err.Error())
		saveQuotaState(statePath, st)
	} else {
		st = stateFromQuotaResult(res, now)
		saveQuotaState(statePath, st)
	}
	if hook := p.quotaUpdateHook(); hook != nil {
		hook()
	}
}

// fetchQuota intenta primero HTTP directo al servidor local de OpenCode
// (service.json + Basic auth) y, si falla o no existe, cae al CLI
// `opencode api GET /api/experimental/usage/limits`.
func (p *Provider) fetchQuota(ctx context.Context, env provider.Env) (quotaResult, error) {
	httpRes, httpErr := fetchQuotaHTTP(ctx, env.Home)
	if httpErr == nil {
		return httpRes, nil
	}
	cliRes, cliErr := p.fetchQuotaCLI(ctx)
	if cliErr == nil {
		return cliRes, nil
	}
	return quotaResult{}, fmt.Errorf("http: %v; cli: %v", httpErr, cliErr)
}

type openCodeServiceFile struct {
	URL      string `json:"url"`
	Password string `json:"password"`
}

func fetchQuotaHTTP(ctx context.Context, home string) (quotaResult, error) {
	path := filepath.Join(home, ".local", "state", "opencode", "service.json")
	var svc openCodeServiceFile
	if err := fsutil.ReadJSON(path, &svc); err != nil {
		return quotaResult{}, fmt.Errorf("service.json: %w", err)
	}
	rawURL := strings.TrimSpace(svc.URL)
	if rawURL == "" || svc.Password == "" {
		return quotaResult{}, errors.New("service.json sin url o password")
	}
	base, err := url.Parse(rawURL)
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" {
		return quotaResult{}, errors.New("service.json con url inválida")
	}
	switch strings.ToLower(base.Hostname()) {
	case "127.0.0.1", "localhost", "::1":
	default:
		return quotaResult{}, fmt.Errorf("service.json con url no loopback (%s)", base.Hostname())
	}

	endpoint := strings.TrimRight(rawURL, "/") + quotaUsagePath
	reqCtx, cancel := context.WithTimeout(ctx, quotaHTTPTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return quotaResult{}, err
	}
	req.SetBasicAuth("opencode", svc.Password)
	req.Header.Set("Accept", "application/json")

	resp, err := quotaHTTPClient.Do(req)
	if err != nil {
		return quotaResult{}, fmt.Errorf("GET %s: %w", quotaUsagePath, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return quotaResult{}, fmt.Errorf("leyendo respuesta: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return quotaResult{}, fmt.Errorf("GET %s: HTTP %d", quotaUsagePath, resp.StatusCode)
	}
	res, err := parseQuotaJSON(body, "http")
	if err != nil {
		return quotaResult{}, err
	}
	return res, nil
}

func (p *Provider) effectiveOpencodeBin() string {
	if p.opencodeBinFixed {
		return p.opencodeBin
	}
	if v, ok := os.LookupEnv("AIMETER_OPENCODE_BIN"); ok {
		v = strings.TrimSpace(v)
		if v == "" || v == "off" || v == "-" {
			return ""
		}
		if isExecutableFile(v) {
			return v
		}
	}
	if path, err := exec.LookPath("opencode"); err == nil && isExecutableFile(path) {
		return path
	}
	for _, candidate := range []string{"/opt/homebrew/bin/opencode", "/usr/local/bin/opencode"} {
		if isExecutableFile(candidate) {
			return candidate
		}
	}
	return ""
}

func isExecutableFile(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0
}

func (p *Provider) fetchQuotaCLI(ctx context.Context) (quotaResult, error) {
	bin := p.effectiveOpencodeBin()
	if bin == "" {
		return quotaResult{}, errors.New("binario opencode no encontrado")
	}
	runCtx, cancel := context.WithTimeout(ctx, quotaCLITimeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, bin, "api", "GET", quotaUsagePath)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			return quotaResult{}, fmt.Errorf("opencode api: timeout tras %s", quotaCLITimeout)
		}
		msg := lastNonEmptyLine(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return quotaResult{}, fmt.Errorf("opencode api: %s", msg)
	}
	return parseQuotaJSON(stdout.Bytes(), "cli")
}

type quotaEnvelope struct {
	Data *struct {
		Go *struct {
			Rolling *quotaBucket `json:"rolling"`
			Weekly  *quotaBucket `json:"weekly"`
			Monthly *quotaBucket `json:"monthly"`
		} `json:"go"`
	} `json:"data"`
}

type quotaBucket struct {
	Percent  *float64 `json:"percent"`
	Limited  bool     `json:"limited"`
	ResetsAt *float64 `json:"resetsAt"`
}

// parseQuotaJSON interpreta la respuesta de /api/experimental/usage/limits.
// Si data o data.go son null, el workspace no tiene sesión Go: SignedOut=true
// y el proveedor cae a solo tokens.
func parseQuotaJSON(raw []byte, source string) (quotaResult, error) {
	var env quotaEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return quotaResult{}, fmt.Errorf("respuesta JSON inválida: %w", err)
	}
	res := quotaResult{Source: source}
	if env.Data == nil || env.Data.Go == nil {
		res.SignedOut = true
		return res, nil
	}
	res.Short = convertQuotaBucket(env.Data.Go.Rolling)
	res.Long = convertQuotaBucket(env.Data.Go.Weekly)
	res.Monthly = convertQuotaBucket(env.Data.Go.Monthly)
	return res, nil
}

func convertQuotaBucket(b *quotaBucket) *quotaWindowState {
	if b == nil || b.Percent == nil {
		return nil
	}
	pct := *b.Percent
	if math.IsNaN(pct) || math.IsInf(pct, 0) {
		return nil
	}
	if pct < 0 {
		pct = 0
	}
	w := &quotaWindowState{Pct: pct, Limited: b.Limited}
	if b.ResetsAt != nil {
		ms := int64(math.Round(*b.ResetsAt))
		if ms > 0 {
			w.ResetsAt = time.UnixMilli(ms).UTC()
		}
	}
	return w
}

// buildQuotaWindow convierte una ventana cacheada en la ventana del contrato.
// Si resets_at ya pasó, la ventana se considera reiniciada (0 %, sin reset).
func buildQuotaWindow(q *quotaWindowState, windowSeconds int, now time.Time) *contract.WindowUsage {
	w := &contract.WindowUsage{WindowSeconds: windowSeconds}
	if q == nil {
		return w
	}
	pct := q.Pct
	if pct < 0 {
		pct = 0
	}
	if q.ResetsAt.IsZero() {
		w.Pct = contract.FloatPtr(pct)
		return w
	}
	rt := contract.TS(q.ResetsAt)
	if !rt.After(now) {
		w.Pct = contract.FloatPtr(0)
		return w
	}
	w.ResetsAt = &rt
	secs := int64(rt.Sub(now).Seconds())
	if secs < 0 {
		secs = 0
	}
	w.ResetInSeconds = &secs
	w.Pct = contract.FloatPtr(pct)
	return w
}

// buildQuotaDetail arma el texto de detail: "OpenCode Go · 4035 mensajes
// (7d)". Los porcentajes (incluido el mensual) viven en las ventanas del
// contrato; si no hay sesión Go o falló la consulta, cae a solo tokens.
func buildQuotaDetail(st openCodeState, hasQuota, tokenOK bool, tokenCount int) string {
	parts := make([]string, 0, 3)
	if hasQuota {
		label := "OpenCode Go"
		if (st.Short != nil && st.Short.Limited) || (st.Long != nil && st.Long.Limited) || (st.Monthly != nil && st.Monthly.Limited) {
			label += " · límite alcanzado"
		}
		parts = append(parts, label)
	} else if st.SignedOut {
		parts = append(parts, "sin sesión Go")
	} else if st.LastError != "" && st.FetchedAt.IsZero() {
		parts = append(parts, "cuota Go no disponible")
	}
	if tokenOK {
		parts = append(parts, fmt.Sprintf("%d mensajes (7d)", tokenCount))
	} else if !hasQuota {
		parts = append(parts, "sin mensajes con tokens en 7d")
	}
	return strings.Join(parts, " · ")
}

func lastNonEmptyLine(s string) string {
	lines := strings.Split(s, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if line := strings.TrimSpace(lines[i]); line != "" {
			return line
		}
	}
	return ""
}

func truncateQuotaError(s string) string {
	s = strings.TrimSpace(s)
	runes := []rune(s)
	if len(runes) <= 300 {
		return s
	}
	return string(runes[:300]) + "…"
}
