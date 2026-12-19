// Package api expone el servidor HTTP local del daemon en 127.0.0.1 con
// net/http puro: auth Bearer, validación de Host loopback, body limitado y
// endpoints de pairing para la extensión.
package api

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"aimeter/daemon/internal/engine"
)

const maxBodyBytes = 64 << 10

// Config configura el servidor HTTP.
type Config struct {
	Token   string
	Version string
	Port    int
	Engine  *engine.Engine
	Now     func() time.Time
	Logger  *slog.Logger
}

// Server es el servidor HTTP del daemon.
type Server struct {
	cfg  Config
	mux  *http.ServeMux
	pair *pairStore
	now  func() time.Time
}

// New crea el servidor y registra las rutas.
func New(cfg Config) *Server {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	s := &Server{
		cfg:  cfg,
		mux:  http.NewServeMux(),
		pair: newPairStore(cfg.Now),
		now:  cfg.Now,
	}
	s.routes()
	return s
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /api/v1/health", s.handleHealth)
	s.mux.HandleFunc("GET /api/v1/usage", s.requireAuth(s.handleUsage))
	s.mux.HandleFunc("GET /api/v1/events", s.requireAuth(s.handleEvents))
	s.mux.HandleFunc("POST /api/v1/refresh", s.requireAuth(s.handleRefresh))
	s.mux.HandleFunc("POST /api/v1/ingest", s.requireAuth(s.handleIngest))
	s.mux.HandleFunc("POST /api/v1/extension/hello", s.requireAuth(s.handleHello))
	s.mux.HandleFunc("POST /api/v1/pair/code", s.requireAuth(s.handlePairCode))
	s.mux.HandleFunc("POST /api/v1/pair/exchange", s.handlePairExchange)
	s.mux.HandleFunc("GET /pair", s.handlePairPage)
}

// Handler devuelve el handler HTTP completo con validación de Host y recovery.
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !validHost(r.Host) {
			writeError(w, http.StatusForbidden, "forbidden_host", "host no permitido (solo loopback)")
			return
		}
		defer func() {
			if rec := recover(); rec != nil {
				s.cfg.Logger.Error("panic en handler HTTP", "err", rec, "path", r.URL.Path)
				writeError(w, http.StatusInternalServerError, "internal_error", "error interno")
			}
		}()
		s.mux.ServeHTTP(w, r)
	})
}

// validHost acepta únicamente 127.0.0.1 o localhost (con o sin puerto), lo que
// bloquea DNS rebinding contra el daemon.
func validHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.ToLower(strings.Trim(host, "[]"))
	return host == "127.0.0.1" || host == "localhost"
}

func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		const prefix = "Bearer "
		header := r.Header.Get("Authorization")
		authorized := false
		if s.cfg.Token != "" && strings.HasPrefix(header, prefix) {
			got := strings.TrimSpace(strings.TrimPrefix(header, prefix))
			authorized = subtle.ConstantTimeCompare([]byte(got), []byte(s.cfg.Token)) == 1
		}
		if !authorized {
			w.Header().Set("WWW-Authenticate", `Bearer realm="aimeter"`)
			writeError(w, http.StatusUnauthorized, "unauthorized", "falta o es inválido el token Bearer")
			return
		}
		next(w, r)
	}
}

type httpError struct {
	Error errorBody `json:"error"`
}

type errorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, httpError{Error: errorBody{Code: code, Message: message}})
}

// decodeJSON lee un único objeto JSON del body con límite de 64 KB.
func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "body_too_large", "body mayor a 64 KB")
			return false
		}
		writeError(w, http.StatusBadRequest, "bad_request", "JSON inválido")
		return false
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		writeError(w, http.StatusBadRequest, "bad_request", "se esperaba un único objeto JSON")
		return false
	}
	return true
}
