package api

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"aimeter/daemon/internal/contract"
	"aimeter/daemon/internal/engine"
	"aimeter/daemon/internal/provider"
)

const testToken = "test-token-secret-0123456789abcdef"

type stubProvider struct {
	mu    sync.Mutex
	id    string
	name  string
	snap  contract.UsageSnapshot
	scans int
}

func (s *stubProvider) ID() string   { return s.id }
func (s *stubProvider) Name() string { return s.name }

func (s *stubProvider) ScanLocal(_ context.Context, _ provider.Env, _ time.Time) contract.UsageSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.scans++
	return s.snap
}

func (s *stubProvider) scanCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.scans
}

type harness struct {
	t      *testing.T
	ts     *httptest.Server
	eng    *engine.Engine
	stub   *stubProvider
	now    time.Time
	engNow func() time.Time
	srvNow func() time.Time
	client *http.Client
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	now := time.Date(2026, 12, 19, 15, 0, 0, 0, time.UTC)

	short := &contract.WindowUsage{Pct: contract.FloatPtr(28.4), WindowSeconds: 18000}
	shortReset := now.Add(4 * time.Hour)
	short.ResetsAt = &shortReset
	long := &contract.WindowUsage{Pct: contract.FloatPtr(12.1), WindowSeconds: 604800}
	longReset := now.Add(6 * 24 * time.Hour)
	long.ResetsAt = &longReset
	tokens := &contract.TokenTotals{
		ShortWindow: 1150,
		LongWindow:  1265,
		LongBreakdown: &contract.TokenBreakdown{
			Input: 110, Output: 55, CacheWrite: 100, CacheRead: 1000,
		},
	}
	local := contract.UsageSnapshot{
		ProviderID:  "claude",
		Name:        "Claude",
		Source:      contract.SourceLocal,
		Status:      contract.StatusOK,
		Confidence:  contract.ConfidenceEstimated,
		UpdatedAt:   now,
		ShortWindow: short,
		LongWindow:  long,
		Tokens:      tokens,
		TokensUsed:  contract.Int64Ptr(1150),
	}
	contract.SyncSnapshot(&local)

	stub := &stubProvider{id: "claude", name: "Claude", snap: local}
	clock := func() time.Time { return now }
	eng := engine.New(engine.Options{
		Providers:    []provider.Provider{stub},
		DataDir:      t.TempDir(),
		Home:         t.TempDir(),
		Version:      "0.1.0",
		PID:          4711,
		ScanInterval: 30 * time.Second,
		Now:          clock,
	})
	srv := New(Config{
		Token:   testToken,
		Version: "0.1.0",
		Port:    48123,
		Engine:  eng,
		Now:     clock,
	})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	// El daemon real hace un primer scan al arrancar; el harness lo replica
	// para que el estado local exista antes de los requests.
	eng.Refresh(2 * time.Second)
	return &harness{t: t, ts: ts, eng: eng, stub: stub, now: now, engNow: clock, srvNow: clock, client: ts.Client()}
}

type reqOpts struct {
	token string
	body  string
	host  string
}

func (h *harness) do(method, path string, o reqOpts) (*http.Response, []byte) {
	h.t.Helper()
	var body io.Reader
	if o.body != "" {
		body = strings.NewReader(o.body)
	}
	req, err := http.NewRequest(method, h.ts.URL+path, body)
	if err != nil {
		h.t.Fatalf("NewRequest: %v", err)
	}
	if o.token != "" {
		req.Header.Set("Authorization", "Bearer "+o.token)
	}
	if o.body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if o.host != "" {
		req.Host = o.host
	}
	resp, err := h.client.Do(req)
	if err != nil {
		h.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		h.t.Fatalf("leyendo body: %v", err)
	}
	return resp, data
}

func errCode(t *testing.T, body []byte) string {
	t.Helper()
	var e struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &e); err != nil {
		t.Fatalf("error JSON inválido: %v (%s)", err, body)
	}
	return e.Error.Code
}

func decodeUsage(t *testing.T, body []byte) contract.UsageResponse {
	t.Helper()
	var u contract.UsageResponse
	if err := json.Unmarshal(body, &u); err != nil {
		t.Fatalf("UsageResponse inválido: %v", err)
	}
	return u
}

func TestHealthAuthAndHostValidation(t *testing.T) {
	h := newHarness(t)

	resp, body := h.do(http.MethodGet, "/api/v1/health", reqOpts{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("health = %d %s", resp.StatusCode, body)
	}
	var health contract.HealthResponse
	if err := json.Unmarshal(body, &health); err != nil || !health.OK || health.Version != "0.1.0" {
		t.Fatalf("health body = %s", body)
	}

	// /usage sin token o con token incorrecto.
	for _, tok := range []string{"", "token-equivocado"} {
		resp, body = h.do(http.MethodGet, "/api/v1/usage", reqOpts{token: tok})
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("usage con token %q = %d, quiero 401", tok, resp.StatusCode)
		}
		if code := errCode(t, body); code != "unauthorized" {
			t.Fatalf("error code = %s", code)
		}
		if resp.Header.Get("WWW-Authenticate") == "" {
			t.Fatal("falta WWW-Authenticate en 401")
		}
	}

	// Host que no es loopback: 403 incluso con token válido (anti DNS rebinding).
	resp, body = h.do(http.MethodGet, "/api/v1/usage", reqOpts{token: testToken, host: "evil.example:48123"})
	if resp.StatusCode != http.StatusForbidden || errCode(t, body) != "forbidden_host" {
		t.Fatalf("host evil = %d %s", resp.StatusCode, body)
	}

	// Host localhost es válido.
	resp, body = h.do(http.MethodGet, "/api/v1/usage", reqOpts{token: testToken, host: "localhost:48123"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("host localhost = %d %s", resp.StatusCode, body)
	}

	resp, body = h.do(http.MethodGet, "/api/v1/usage", reqOpts{token: testToken})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("usage = %d %s", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("Content-Type = %q", ct)
	}
	u := decodeUsage(t, body)
	if u.SchemaVersion != 1 || len(u.Providers) != 1 {
		t.Fatalf("usage inesperado: schema=%d providers=%d", u.SchemaVersion, len(u.Providers))
	}
	if u.Daemon.Version != "0.1.0" || u.Daemon.ScanInProgress {
		t.Fatalf("daemon = %+v", u.Daemon)
	}
	if u.Extension.Connected {
		t.Fatalf("extensión no debería estar conectada: %+v", u.Extension)
	}

	// Refresh requiere token y dispara un scan.
	resp, _ = h.do(http.MethodPost, "/api/v1/refresh", reqOpts{})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("refresh sin token = %d", resp.StatusCode)
	}
	resp, body = h.do(http.MethodPost, "/api/v1/refresh", reqOpts{token: testToken})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("refresh = %d %s", resp.StatusCode, body)
	}
	u = decodeUsage(t, body)
	if h.stub.scanCount() == 0 || u.Daemon.LastScanAt == nil || u.Daemon.ScanInProgress {
		t.Fatalf("refresh no ejecutó scan: scans=%d daemon=%+v", h.stub.scanCount(), u.Daemon)
	}
	p := u.Providers[0]
	if p.ProviderID != "claude" || p.ShortWindowPct == nil || *p.ShortWindowPct != 28.4 {
		t.Fatalf("proveedor tras refresh = %+v", p)
	}
	if p.ResetInSeconds == nil || *p.ResetInSeconds != 4*3600 {
		t.Fatalf("reset = %v, quiero 14400", p.ResetInSeconds)
	}
}

func validWebJSON(captured time.Time) string {
	return fmt.Sprintf(`{
		"schema_version": 1,
		"client": "aimeter-extension/0.1.0",
		"snapshots": [{
			"provider_id": "claude",
			"source": "web",
			"plan": "max",
			"captured_at": %q,
			"origin": "https://claude.ai/settings/usage",
			"short_window": {"pct": 42.0, "window_seconds": 18000, "resets_at": %q},
			"long_window": {"pct": 31.0, "window_seconds": 604800, "resets_at": %q}
		}]
	}`, captured.Format(time.RFC3339), captured.Add(3*time.Hour).Format(time.RFC3339), captured.Add(5*24*time.Hour).Format(time.RFC3339))
}

func TestIngestHelloAndMergeThroughHTTP(t *testing.T) {
	h := newHarness(t)

	resp, _ := h.do(http.MethodPost, "/api/v1/ingest", reqOpts{body: validWebJSON(h.now.Add(-time.Minute))})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("ingest sin token = %d, quiero 401", resp.StatusCode)
	}

	// Hello de la extensión + estado conectado.
	resp, body := h.do(http.MethodPost, "/api/v1/extension/hello", reqOpts{
		token: testToken,
		body:  `{"client":"aimeter-extension","version":"0.1.0"}`,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("hello = %d %s", resp.StatusCode, body)
	}
	var okResp contract.OKResponse
	if err := json.Unmarshal(body, &okResp); err != nil || !okResp.OK {
		t.Fatalf("hello body = %s", body)
	}

	resp, body = h.do(http.MethodPost, "/api/v1/extension/hello", reqOpts{token: testToken, body: `{"client":"x"}`})
	if resp.StatusCode != http.StatusBadRequest || errCode(t, body) != "bad_version" {
		t.Fatalf("hello sin version = %d %s", resp.StatusCode, body)
	}

	// Ingest válido.
	resp, body = h.do(http.MethodPost, "/api/v1/ingest", reqOpts{token: testToken, body: validWebJSON(h.now.Add(-time.Minute))})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("ingest = %d %s", resp.StatusCode, body)
	}
	var ing contract.IngestResponse
	if err := json.Unmarshal(body, &ing); err != nil || ing.Accepted != 1 || ing.Rejected != 0 {
		t.Fatalf("ingest response = %s", body)
	}

	// El merge por HTTP: web fresca gana pct, local aporta tokens, extensión conectada.
	resp, body = h.do(http.MethodGet, "/api/v1/usage", reqOpts{token: testToken})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("usage = %d", resp.StatusCode)
	}
	u := decodeUsage(t, body)
	if !u.Extension.Connected || u.Extension.Version != "0.1.0" || u.Extension.LastSeenAt == nil {
		t.Fatalf("extension = %+v", u.Extension)
	}
	p := u.Providers[0]
	if p.Source != contract.SourceWeb || p.Confidence != contract.ConfidenceExact || p.Plan != "max" {
		t.Fatalf("merge: source %s confidence %s plan %s", p.Source, p.Confidence, p.Plan)
	}
	if p.ShortWindowPct == nil || *p.ShortWindowPct != 42 || p.LongWindowPct == nil || *p.LongWindowPct != 31 {
		t.Fatalf("pcts = %v / %v", p.ShortWindowPct, p.LongWindowPct)
	}
	if p.TokensUsed == nil || *p.TokensUsed != 1150 || p.Tokens == nil || p.Tokens.LongWindow != 1265 {
		t.Fatalf("tokens = %v / %+v", p.TokensUsed, p.Tokens)
	}
	if len(p.Sources) != 2 || p.Sources[0] != "local" || p.Sources[1] != "web" {
		t.Fatalf("sources = %v", p.Sources)
	}
	// El snapshot web se capturó hace 1 minuto con reset a las 3 h de capturado.
	if p.ResetInSeconds == nil || *p.ResetInSeconds != 3*3600-60 {
		t.Fatalf("reset = %v, quiero %d", p.ResetInSeconds, 3*3600-60)
	}

	// Validaciones de envelope y de snapshot.
	badEnvelopes := []struct {
		name string
		body string
		code string
		http int
	}{
		{"schema", `{"schema_version":2,"client":"x","snapshots":[]}`, "unsupported_schema", http.StatusBadRequest},
		{"client", `{"schema_version":1,"client":"  ","snapshots":[]}`, "bad_client", http.StatusBadRequest},
		{"json", `{"schema_version":1,`, "bad_request", http.StatusBadRequest},
		{"doble", `{"schema_version":1,"client":"x","snapshots":[]} {"extra":1}`, "bad_request", http.StatusBadRequest},
		{"muchos", fmt.Sprintf(`{"schema_version":1,"client":"x","snapshots":[%s]}`, strings.TrimSuffix(strings.Repeat("{},", 17), ",")), "too_many_snapshots", http.StatusBadRequest},
	}
	for _, tc := range badEnvelopes {
		resp, body := h.do(http.MethodPost, "/api/v1/ingest", reqOpts{token: testToken, body: tc.body})
		if resp.StatusCode != tc.http || errCode(t, body) != tc.code {
			t.Errorf("%s: %d %s, quiero %d %s", tc.name, resp.StatusCode, body, tc.http, tc.code)
		}
	}

	// Snapshot inválido dentro de un envelope válido: rejected con detalle.
	badSnap := fmt.Sprintf(`{"schema_version":1,"client":"x","snapshots":[{"provider_id":"claude","source":"web","origin":"https://evil.example/x","captured_at":%q,"short_window":{"pct":10,"window_seconds":18000}}]}`,
		h.now.Format(time.RFC3339))
	resp, body = h.do(http.MethodPost, "/api/v1/ingest", reqOpts{token: testToken, body: badSnap})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("ingest con snapshot inválido = %d %s", resp.StatusCode, body)
	}
	var badResp contract.IngestResponse
	_ = json.Unmarshal(body, &badResp)
	if badResp.Accepted != 0 || badResp.Rejected != 1 || len(badResp.Errors) != 1 || badResp.Errors[0].Code != "bad_origin" || badResp.Errors[0].Index != 0 {
		t.Fatalf("ingest bad snapshot = %+v", badResp)
	}

	// Body mayor a 64 KB → 413.
	huge := `{"schema_version":1,"client":"x","snapshots":[],"pad":"` + strings.Repeat("a", 70_000) + `"}`
	resp, body = h.do(http.MethodPost, "/api/v1/ingest", reqOpts{token: testToken, body: huge})
	if resp.StatusCode != http.StatusRequestEntityTooLarge || errCode(t, body) != "body_too_large" {
		t.Fatalf("body gigante = %d %s", resp.StatusCode, body)
	}
}

func TestEventsStreamAuthAndPush(t *testing.T) {
	h := newHarness(t)

	// Sin token → 401.
	resp, _ := h.do(http.MethodGet, "/api/v1/events", reqOpts{})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("events sin token = %d, quiero 401", resp.StatusCode)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.ts.URL+"/api/v1/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+testToken)
	streamResp, err := h.client.Do(req)
	if err != nil {
		t.Fatalf("GET /events: %v", err)
	}
	defer streamResp.Body.Close()
	if streamResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /events = %d", streamResp.StatusCode)
	}
	if ct := streamResp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("Content-Type = %q", ct)
	}

	type event struct {
		usage contract.UsageResponse
		err   error
	}
	events := make(chan event, 8)
	go func() {
		reader := bufio.NewReader(streamResp.Body)
		var dataLines []string
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				events <- event{err: err}
				return
			}
			line = strings.TrimRight(line, "\r\n")
			if line == "" {
				if len(dataLines) == 0 {
					continue
				}
				payload := strings.Join(dataLines, "\n")
				dataLines = dataLines[:0]
				var u contract.UsageResponse
				if err := json.Unmarshal([]byte(payload), &u); err != nil {
					events <- event{err: err}
					return
				}
				events <- event{usage: u}
				continue
			}
			if strings.HasPrefix(line, "data:") {
				value := strings.TrimPrefix(line, "data:")
				value = strings.TrimPrefix(value, " ")
				dataLines = append(dataLines, value)
			}
		}
	}()
	next := func() contract.UsageResponse {
		t.Helper()
		select {
		case ev := <-events:
			if ev.err != nil {
				t.Fatalf("stream SSE: %v", ev.err)
			}
			return ev.usage
		case <-time.After(3 * time.Second):
			t.Fatal("timeout esperando un evento SSE")
			return contract.UsageResponse{}
		}
	}

	// Primer evento: estado actual (stub local 28.4 %).
	first := next()
	if len(first.Providers) != 1 || first.Providers[0].ShortWindowPct == nil || *first.Providers[0].ShortWindowPct != 28.4 {
		t.Fatalf("primer evento inesperado: %+v", first.Providers)
	}

	// Un ingest dispara el push inmediato del estado mergeado.
	resp, body := h.do(http.MethodPost, "/api/v1/ingest", reqOpts{token: testToken, body: validWebJSON(h.now.Add(-time.Minute))})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("ingest = %d %s", resp.StatusCode, body)
	}
	second := next()
	p := second.Providers[0]
	if p.Source != contract.SourceWeb || p.ShortWindowPct == nil || *p.ShortWindowPct != 42 {
		t.Fatalf("evento tras ingest inesperado: %+v", p)
	}
	if len(p.Sources) != 2 {
		t.Fatalf("sources = %v, quiero [local web]", p.Sources)
	}

	// Cerrar el cliente libera el handler sin colgarse.
	cancel()
	_ = streamResp.Body.Close()
}

func TestPairFlowOverHTTP(t *testing.T) {
	h := newHarness(t)

	resp, _ := h.do(http.MethodPost, "/api/v1/pair/code", reqOpts{})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("pair/code sin token = %d", resp.StatusCode)
	}

	resp, body := h.do(http.MethodPost, "/api/v1/pair/code", reqOpts{token: testToken})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("pair/code = %d %s", resp.StatusCode, body)
	}
	var pc contract.PairCodeResponse
	if err := json.Unmarshal(body, &pc); err != nil {
		t.Fatalf("pair/code body: %v", err)
	}
	if len(pc.Code) != 9 || pc.Code[4] != '-' {
		t.Fatalf("formato de código inesperado: %q", pc.Code)
	}
	wantURL := "http://127.0.0.1:48123/pair#code=" + pc.Code
	if pc.PairURL != wantURL {
		t.Fatalf("pair_url = %q, quiero %q", pc.PairURL, wantURL)
	}
	if !pc.ExpiresAt.Equal(h.now.Add(120 * time.Second)) {
		t.Fatalf("expires_at = %v, quiero %v", pc.ExpiresAt, h.now.Add(120*time.Second))
	}

	// Página de pairing.
	resp, body = h.do(http.MethodGet, "/pair", reqOpts{})
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("GET /pair = %d %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	page := string(body)
	for _, want := range []string{"AIMeter", "data-aimeter-pair", "history.replaceState", "code="} {
		if !strings.Contains(page, want) {
			t.Errorf("página de pairing no contiene %q", want)
		}
	}
	if strings.Contains(page, testToken) {
		t.Error("la página de pairing no debe contener el token")
	}

	// Canje con el código en minúsculas y sin guion (se normaliza).
	lower := strings.ToLower(strings.ReplaceAll(pc.Code, "-", ""))
	exchangeBody := fmt.Sprintf(`{"code":%q,"client":"aimeter-extension/0.1.0"}`, lower)
	resp, body = h.do(http.MethodPost, "/api/v1/pair/exchange", reqOpts{body: exchangeBody})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("exchange = %d %s", resp.StatusCode, body)
	}
	var ex contract.PairExchangeResponse
	if err := json.Unmarshal(body, &ex); err != nil || ex.Token != testToken || ex.ServerURL != "http://127.0.0.1:48123" {
		t.Fatalf("exchange body = %s", body)
	}

	// El código es de un solo uso.
	resp, body = h.do(http.MethodPost, "/api/v1/pair/exchange", reqOpts{body: exchangeBody})
	if resp.StatusCode != http.StatusUnauthorized || errCode(t, body) != "invalid_code" {
		t.Fatalf("reuso de código = %d %s", resp.StatusCode, body)
	}

	// Rate limit: tras suficientes códigos inválidos responde 429.
	saw429 := false
	var last *http.Response
	for i := 0; i < 15; i++ {
		resp, body = h.do(http.MethodPost, "/api/v1/pair/exchange", reqOpts{body: `{"code":"ZZZZ-ZZZZ","client":"x"}`})
		if resp.StatusCode == http.StatusTooManyRequests {
			saw429 = true
			if errCode(t, body) != "rate_limited" || resp.Header.Get("Retry-After") == "" {
				t.Fatalf("429 sin detalle: %s", body)
			}
			break
		}
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("código inválido = %d, quiero 401", resp.StatusCode)
		}
		last = resp
	}
	_ = last
	if !saw429 {
		t.Fatal("no se activó el rate limit tras 15 intentos inválidos")
	}
}

func TestPairStoreExpiryAndNormalization(t *testing.T) {
	now := time.Date(2026, 12, 19, 15, 0, 0, 0, time.UTC)
	cur := now
	store := newPairStore(func() time.Time { return cur })

	code, exp := store.Mint()
	if !exp.Equal(now.Add(pairCodeTTL)) {
		t.Fatalf("exp = %v", exp)
	}
	// 121 s después el código expiró.
	cur = now.Add(121 * time.Second)
	if store.Exchange(code) {
		t.Fatal("el código expirado no debe canjearse")
	}

	// Un código nuevo se canjea una sola vez.
	code2, _ := store.Mint()
	if !store.Exchange(strings.ToLower(code2)) {
		t.Fatal("el código nuevo debería canjearse (con normalización)")
	}
	if store.Exchange(code2) {
		t.Fatal("el código ya usado no debe canjearse de nuevo")
	}

	// 10 fallos en un minuto activan el rate limit; al pasar el minuto se limpia.
	cur = cur.Add(2 * time.Minute)
	for i := 0; i < pairMaxFailsPerMinute; i++ {
		if store.rateLimited() {
			t.Fatalf("rate limit activado prematuramente en el intento %d", i)
		}
		if store.Exchange("AAAA-AAAA") {
			t.Fatal("código inexistente no debe canjearse")
		}
	}
	if !store.rateLimited() {
		t.Fatal("rate limit debería estar activo tras 10 fallos")
	}
	cur = cur.Add(61 * time.Second)
	if store.rateLimited() {
		t.Fatal("rate limit debería limpiarse después de un minuto")
	}

	cases := map[string]string{
		"abcd-efgh":   "ABCD-EFGH",
		" abcd efgh ": "ABCD-EFGH",
		"ABCDEFGH":    "ABCD-EFGH",
		"corto":       "",
		"ABCD-EFG1":   "",
		"ABCD-EFG0":   "",
	}
	for in, want := range cases {
		if got := normalizePairCode(in); got != want {
			t.Errorf("normalizePairCode(%q) = %q, quiero %q", in, got, want)
		}
	}
}
