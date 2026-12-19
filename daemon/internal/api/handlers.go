package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"aimeter/daemon/internal/contract"
)

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, contract.HealthResponse{
		OK:      true,
		Version: s.cfg.Version,
		PID:     os.Getpid(),
	})
}

func (s *Server) handleUsage(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.cfg.Engine.Usage())
}

func (s *Server) handleRefresh(w http.ResponseWriter, _ *http.Request) {
	// Hasta 8 s: un scan en frío puede incluir el primer fetch de agy (~4 s).
	writeJSON(w, http.StatusOK, s.cfg.Engine.Refresh(8*time.Second))
}

// handleEvents expone Server-Sent Events con el UsageResponse actualizado en
// tiempo real: un evento "usage" inicial y luego uno por cada cambio relevante
// (líneas locales, ingest web, heartbeat de la extensión, cuota de agy).
// Envía ": ping" cada 15 s para mantener viva la conexión.
func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming_unsupported", "streaming no soportado")
		return
	}
	// El stream es de larga duración: anular el WriteTimeout del server.
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})

	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-cache, no-transform")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)

	events, cancel := s.cfg.Engine.Subscribe()
	defer cancel()

	send := func(u contract.UsageResponse) bool {
		data, err := json.Marshal(u)
		if err != nil {
			return false
		}
		if _, err := fmt.Fprintf(w, "event: usage\ndata: %s\n\n", data); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}

	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case u, ok := <-events:
			if !ok {
				return
			}
			if !send(u) {
				return
			}
		case <-ping.C:
			if _, err := io.WriteString(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func (s *Server) handleIngest(w http.ResponseWriter, r *http.Request) {
	var req contract.IngestRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.SchemaVersion != contract.SchemaVersion {
		writeError(w, http.StatusBadRequest, "unsupported_schema", "schema_version no soportado")
		return
	}
	req.Client = strings.TrimSpace(req.Client)
	if req.Client == "" || len(req.Client) > 100 {
		writeError(w, http.StatusBadRequest, "bad_client", "client es requerido (máx. 100 caracteres)")
		return
	}
	if len(req.Snapshots) > 16 {
		writeError(w, http.StatusBadRequest, "too_many_snapshots", "máximo 16 snapshots por request")
		return
	}
	writeJSON(w, http.StatusOK, s.cfg.Engine.Ingest(req))
}

func (s *Server) handleHello(w http.ResponseWriter, r *http.Request) {
	var req contract.HelloRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	req.Version = strings.TrimSpace(req.Version)
	req.Client = strings.TrimSpace(req.Client)
	if req.Version == "" || len(req.Version) > 64 {
		writeError(w, http.StatusBadRequest, "bad_version", "version es requerido (máx. 64 caracteres)")
		return
	}
	if len(req.Client) > 100 {
		writeError(w, http.StatusBadRequest, "bad_client", "client demasiado largo")
		return
	}
	s.cfg.Engine.Hello(req.Version, req.Client)
	writeJSON(w, http.StatusOK, contract.OKResponse{OK: true, DaemonVersion: s.cfg.Version})
}
