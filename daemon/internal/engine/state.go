package engine

import (
	"path/filepath"
	"time"

	"aimeter/daemon/internal/contract"
	"aimeter/daemon/internal/fsutil"
)

const engineStateFile = "engine-state.json"

type extState struct {
	Client     string     `json:"client,omitempty"`
	Version    string     `json:"version,omitempty"`
	LastSeenAt *time.Time `json:"last_seen_at,omitempty"`
}

type engineState struct {
	SchemaVersion int                 `json:"schema_version"`
	Web           map[string]webEntry `json:"web,omitempty"`
	Extension     extState            `json:"extension"`
}

func (e *Engine) statePath() string {
	if e.opts.DataDir == "" {
		return ""
	}
	return filepath.Join(e.opts.DataDir, engineStateFile)
}

func (e *Engine) persistState() {
	path := e.statePath()
	if path == "" {
		return
	}
	e.mu.RLock()
	st := engineState{
		SchemaVersion: contract.SchemaVersion,
		Web:           make(map[string]webEntry, len(e.web)),
		Extension:     e.ext,
	}
	for k, v := range e.web {
		st.Web[k] = v
	}
	e.mu.RUnlock()

	e.persistMu.Lock()
	defer e.persistMu.Unlock()
	_ = fsutil.WriteJSONAtomic(path, st, 0o600)
}

func (e *Engine) loadState() {
	path := e.statePath()
	if path == "" {
		return
	}
	var st engineState
	if err := fsutil.ReadJSON(path, &st); err != nil {
		return
	}
	for id, entry := range st.Web {
		if _, ok := e.names[id]; !ok {
			continue
		}
		if entry.Snapshot.ProviderID != id || entry.CapturedAt.IsZero() {
			continue
		}
		e.web[id] = entry
	}
	e.ext = st.Extension
}
