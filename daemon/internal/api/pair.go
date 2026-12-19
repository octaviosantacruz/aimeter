package api

import (
	"crypto/rand"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"aimeter/daemon/internal/contract"
)

const (
	pairCodeTTL           = 120 * time.Second
	pairCodeLen           = 8
	pairAlphabet          = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"
	pairMaxActiveCodes    = 16
	pairMaxFailsPerMinute = 10
)

// pairStore guarda códigos de vinculación efímeros, de un solo uso.
type pairStore struct {
	mu    sync.Mutex
	now   func() time.Time
	codes map[string]time.Time
	fails []time.Time
}

func newPairStore(now func() time.Time) *pairStore {
	return &pairStore{now: now, codes: map[string]time.Time{}}
}

// Mint genera un código nuevo con formato XXXX-XXXX y TTL de 120 s.
func (p *pairStore) Mint() (string, time.Time) {
	raw := make([]byte, pairCodeLen)
	_, _ = rand.Read(raw)
	var b strings.Builder
	for i, v := range raw {
		if i == 4 {
			b.WriteByte('-')
		}
		b.WriteByte(pairAlphabet[int(v)%len(pairAlphabet)])
	}
	code := b.String()

	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	for k, exp := range p.codes {
		if !exp.After(now) {
			delete(p.codes, k)
		}
	}
	if len(p.codes) >= pairMaxActiveCodes {
		for k := range p.codes {
			delete(p.codes, k)
			break
		}
	}
	exp := p.now().UTC().Add(pairCodeTTL).Truncate(time.Second)
	p.codes[code] = exp
	return code, exp
}

func (p *pairStore) rateLimited() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	cutoff := p.now().Add(-time.Minute)
	kept := p.fails[:0]
	for _, t := range p.fails {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	p.fails = kept
	return len(p.fails) >= pairMaxFailsPerMinute
}

// Exchange canjea un código por el token persistente. El código se consume
// siempre (un solo uso), exista o no, y los fallos alimentan el rate limit.
func (p *pairStore) Exchange(code string) bool {
	norm := normalizePairCode(code)
	if norm == "" {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	exp, ok := p.codes[norm]
	delete(p.codes, norm)
	if !ok || !exp.After(now) {
		p.fails = append(p.fails, now)
		return false
	}
	return true
}

func normalizePairCode(code string) string {
	s := strings.ToUpper(strings.TrimSpace(code))
	s = strings.NewReplacer("-", "", " ", "").Replace(s)
	if len(s) != pairCodeLen {
		return ""
	}
	for _, r := range s {
		if !strings.ContainsRune(pairAlphabet, r) {
			return ""
		}
	}
	return s[:4] + "-" + s[4:]
}

func (s *Server) handlePairCode(w http.ResponseWriter, _ *http.Request) {
	code, exp := s.pair.Mint()
	writeJSON(w, http.StatusOK, contract.PairCodeResponse{
		Code:      code,
		ExpiresAt: exp,
		PairURL:   fmt.Sprintf("http://127.0.0.1:%d/pair#code=%s", s.cfg.Port, code),
	})
}

func (s *Server) handlePairExchange(w http.ResponseWriter, r *http.Request) {
	var req contract.PairExchangeRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if s.pair.rateLimited() {
		w.Header().Set("Retry-After", "60")
		writeError(w, http.StatusTooManyRequests, "rate_limited", "demasiados intentos; esperá un minuto")
		return
	}
	if !s.pair.Exchange(req.Code) {
		writeError(w, http.StatusUnauthorized, "invalid_code", "código inválido o expirado")
		return
	}
	writeJSON(w, http.StatusOK, contract.PairExchangeResponse{
		Token:     s.cfg.Token,
		ServerURL: fmt.Sprintf("http://127.0.0.1:%d", s.cfg.Port),
	})
}
