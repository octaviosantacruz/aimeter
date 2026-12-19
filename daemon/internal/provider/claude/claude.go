// Package claude implementa el proveedor local de Claude Code.
//
// Fuente principal de límites: el store del plugin sub-meter
// (~/.claude/plugins/store/sub-meter_*.json), que guarda los últimos límites
// medidos por Claude Code (five_hour / seven_day con percentUsed y resetsAt).
// Es el mismo dato que muestra Claude Code / claude.ai.
//
// Los logs de ~/.claude/projects aportan tokens por ventana rodante. Solo si
// se configura un presupuesto explícito en config.json (desactivado por
// defecto) se estima un porcentaje a partir de tokens ponderados; sin fuente
// real ni presupuesto, el proveedor devuelve solo tokens (confidence none).
package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"aimeter/daemon/internal/config"
	"aimeter/daemon/internal/contract"
	"aimeter/daemon/internal/fsutil"
	"aimeter/daemon/internal/provider"
	"aimeter/daemon/internal/scan"
)

const (
	ID            = "claude"
	Name          = "Claude"
	stateFileName = "claude-state.json"
	pruneMargin   = time.Hour
)

// Provider lee los transcripts de Claude Code.
type Provider struct {
	cfg config.ClaudeConfig

	// Caché del plan detectado en ~/.claude.json (stat-gated: solo se relee si
	// cambia tamaño o mtime). Nunca se leen credenciales (.credentials.json*).
	planMu     sync.Mutex
	planPath   string
	planSize   int64
	planMTime  int64
	planLoaded bool
	planValue  string
}

// New crea el proveedor Claude.
func New(cfg config.ClaudeConfig) *Provider { return &Provider{cfg: cfg} }

// ID implementa provider.Provider.
func (p *Provider) ID() string { return ID }

// Name implementa provider.Provider.
func (p *Provider) Name() string { return Name }

type fileCursor struct {
	scan.Cursor
	ModTimeNs int64 `json:"mtime_ns,omitempty"`
}

type state struct {
	SchemaVersion int                            `json:"schema_version"`
	Files         map[string]fileCursor          `json:"files"`
	Events        map[string]provider.UsageEvent `json:"events"`
}

func loadState(path string) *state {
	st := &state{
		SchemaVersion: contract.SchemaVersion,
		Files:         map[string]fileCursor{},
		Events:        map[string]provider.UsageEvent{},
	}
	if path == "" {
		return st
	}
	if err := fsutil.ReadJSON(path, st); err != nil {
		st.Files = map[string]fileCursor{}
		st.Events = map[string]provider.UsageEvent{}
	}
	if st.Files == nil {
		st.Files = map[string]fileCursor{}
	}
	if st.Events == nil {
		st.Events = map[string]provider.UsageEvent{}
	}
	return st
}

// ScanLocal implementa provider.Provider.
func (p *Provider) ScanLocal(ctx context.Context, env provider.Env, now time.Time) contract.UsageSnapshot {
	snap := provider.NewSnapshot(ID, Name, now)
	snap.Plan = p.planFor(env.Home)
	projectsDir := filepath.Join(env.Home, ".claude", "projects")
	projectsExist := false
	if fi, err := os.Stat(projectsDir); err == nil && fi.IsDir() {
		projectsExist = true
	}
	real := readSubMeterLimits(env.Home, now)
	if !projectsExist && real == nil {
		snap.Status = contract.StatusNotDetected
		snap.Detail = "~/.claude/projects no existe"
		return snap
	}

	statePath := ""
	if env.DataDir != "" {
		statePath = filepath.Join(env.DataDir, stateFileName)
	}
	st := loadState(statePath)
	dirty := false

	// Podar eventos que ya no pueden caer en la ventana larga.
	pruneCutoff := now.Add(-provider.LongWindow - pruneMargin)
	for k, ev := range st.Events {
		if ev.Timestamp.Before(pruneCutoff) {
			delete(st.Events, k)
			dirty = true
		}
	}

	activeFiles := 0
	if projectsExist {
		walkErr := filepath.WalkDir(projectsDir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() || !strings.HasSuffix(d.Name(), ".jsonl") {
				return nil
			}
			if cerr := ctx.Err(); cerr != nil {
				return cerr
			}
			fi, ierr := d.Info()
			if ierr != nil {
				return nil
			}
			// Un archivo sin modificaciones en 7 días no puede aportar eventos
			// a la ventana; se evita abrirlo.
			if fi.ModTime().Before(pruneCutoff) {
				return nil
			}
			activeFiles++
			cur := st.Files[path]
			if cur.Identity != "" && cur.Size == fi.Size() && cur.ModTimeNs == fi.ModTime().UnixNano() {
				return nil
			}
			newCur, rerr := scan.ReadNewLines(path, cur.Cursor, func(line []byte) {
				parseLine(line, st.Events)
			})
			if rerr != nil {
				// Archivo ilegible o borrado a mitad del scan: se ignora y se
				// reintenta en el próximo ciclo.
				return nil
			}
			if newCur.Offset != cur.Offset || newCur.Identity != cur.Identity || newCur.Size != cur.Size {
				dirty = true
			}
			st.Files[path] = fileCursor{Cursor: newCur, ModTimeNs: fi.ModTime().UnixNano()}
			return nil
		})
		if errors.Is(walkErr, context.Canceled) || errors.Is(walkErr, context.DeadlineExceeded) {
			snap.Status = contract.StatusError
			snap.Error = &contract.ErrorInfo{Code: "canceled", Message: walkErr.Error()}
			return snap
		}
	}

	if dirty && statePath != "" {
		_ = fsutil.WriteJSONAtomic(statePath, st, 0o600)
	}

	w := p.cfg.Weights
	weight := func(ev provider.UsageEvent) float64 {
		return float64(ev.Input)*w.Input +
			float64(ev.Output)*w.Output +
			float64(ev.CacheWrite)*w.CacheWrite +
			float64(ev.CacheRead)*w.CacheRead
	}
	shortAgg := provider.Aggregate(st.Events, now, provider.ShortWindow, weight)
	longAgg := provider.Aggregate(st.Events, now, provider.LongWindow, weight)

	// 1. Límites reales medidos por Claude Code (plugin sub-meter).
	if real != nil {
		snap.ShortWindow = real.shortWindow(now)
		snap.LongWindow = real.longWindow(now)
		snap.Tokens = provider.BuildTokens(shortAgg, longAgg)
		if snap.Tokens != nil {
			snap.TokensUsed = contract.Int64Ptr(snap.Tokens.ShortWindow)
		}
		snap.Confidence = contract.ConfidenceExact
		snap.UpdatedAt = contract.TS(real.at)
		detail := "cuota Claude Code (sub-meter)"
		if longAgg.Count > 0 {
			detail = fmt.Sprintf("%s · %d archivos · %d mensajes (7d)", detail, activeFiles, longAgg.Count)
		}
		snap.Detail = detail
		// La inactividad de Claude Code no marca el dato como stale: la última
		// medición sigue siendo válida (las ventanas hacen rollover por
		// resets_at) y la antigüedad se expone vía updated_at en el detalle.
		snap.Status = contract.StatusOK
		contract.SyncSnapshot(&snap)
		return snap
	}

	// 2. Sin fuente real: tokens siempre; porcentaje solo si el usuario
	// configuró un presupuesto explícito (estimación opt-in).
	provider.ApplyRolling(&snap, shortAgg, longAgg, now, p.cfg.ShortBudget, p.cfg.LongBudget)
	if longAgg.Count == 0 {
		snap.Status = contract.StatusNoData
		snap.Detail = "sin mensajes en los últimos 7 días"
	} else {
		snap.Status = contract.StatusOK
		snap.Detail = fmt.Sprintf("%d archivos · %d mensajes únicos (7d)", activeFiles, longAgg.Count)
	}
	return snap
}

// planFor devuelve la etiqueta del plan: config.plan si está definido; si no,
// la detecta desde ~/.claude.json leyendo SOLO oauthAccount.organizationType
// (p. ej. "claude_pro" → "claude pro"). El archivo .credentials.json* nunca
// se lee.
func (p *Provider) planFor(home string) string {
	if override := provider.NormalizePlanLabel(p.cfg.Plan); override != "" {
		return override
	}
	if home == "" {
		return ""
	}
	path := filepath.Join(home, ".claude.json")
	fi, err := os.Stat(path)
	if err != nil || fi.IsDir() {
		return ""
	}
	size, mtime := fi.Size(), fi.ModTime().UnixNano()

	p.planMu.Lock()
	defer p.planMu.Unlock()
	if p.planLoaded && p.planPath == path && p.planSize == size && p.planMTime == mtime {
		return p.planValue
	}

	var meta struct {
		OauthAccount struct {
			OrganizationType string `json:"organizationType"`
		} `json:"oauthAccount"`
	}
	value := ""
	if data, err := os.ReadFile(path); err == nil && json.Unmarshal(data, &meta) == nil {
		value = claudePlanFromOrgType(meta.OauthAccount.OrganizationType)
	}
	p.planPath = path
	p.planSize = size
	p.planMTime = mtime
	p.planLoaded = true
	p.planValue = value
	return value
}

func claudePlanFromOrgType(orgType string) string {
	label := provider.NormalizePlanLabel(strings.NewReplacer("_", " ", "-", " ").Replace(orgType))
	if !strings.HasPrefix(label, "claude ") {
		return ""
	}
	return label
}

type subMeterLimit struct {
	Kind        string   `json:"kind"`
	PercentUsed *float64 `json:"percentUsed"`
	ResetsAt    *string  `json:"resetsAt"`
}

type subMeterFile struct {
	At     int64           `json:"at"`
	Limits []subMeterLimit `json:"limits"`
}

type realLimits struct {
	at         time.Time
	shortPct   *float64
	shortReset *time.Time
	longPct    *float64
	longReset  *time.Time
}

func (r *realLimits) shortWindow(now time.Time) *contract.WindowUsage {
	return buildRealWindow(r.shortPct, r.shortReset, 18000, now)
}

func (r *realLimits) longWindow(now time.Time) *contract.WindowUsage {
	return buildRealWindow(r.longPct, r.longReset, 604800, now)
}

func buildRealWindow(pct *float64, resets *time.Time, windowSeconds int, now time.Time) *contract.WindowUsage {
	w := &contract.WindowUsage{WindowSeconds: windowSeconds}
	if pct == nil {
		return w
	}
	p := *pct
	if math.IsNaN(p) || math.IsInf(p, 0) {
		return w
	}
	if resets != nil {
		rt := contract.TS(*resets)
		if !rt.After(now) {
			// La ventana ya se reinició: el consumo de la nueva ventana es 0
			// hasta que Claude Code reporte una medición nueva.
			w.Pct = contract.FloatPtr(0)
			return w
		}
		w.ResetsAt = &rt
		secs := int64(rt.Sub(now).Seconds())
		if secs < 0 {
			secs = 0
		}
		w.ResetInSeconds = &secs
	}
	w.Pct = contract.FloatPtr(p)
	return w
}

// readSubMeterLimits busca el store más reciente del plugin sub-meter de
// Claude Code (~/.claude/plugins/store/sub-meter_*.json). Devuelve nil si no
// hay ninguna medición válida.
func readSubMeterLimits(home string, now time.Time) *realLimits {
	pattern := filepath.Join(home, ".claude", "plugins", "store", "sub-meter_*.json")
	files, _ := filepath.Glob(pattern)
	var best *realLimits
	var bestAt int64
	for _, path := range files {
		var sf subMeterFile
		if err := fsutil.ReadJSON(path, &sf); err != nil || sf.At <= 0 || len(sf.Limits) == 0 {
			continue
		}
		if best != nil && sf.At <= bestAt {
			continue
		}
		rl := &realLimits{at: time.UnixMilli(sf.At).UTC()}
		for _, lim := range sf.Limits {
			if lim.PercentUsed == nil {
				continue
			}
			p := *lim.PercentUsed
			if math.IsNaN(p) || math.IsInf(p, 0) {
				continue
			}
			var reset *time.Time
			if lim.ResetsAt != nil && *lim.ResetsAt != "" {
				if t, err := time.Parse(time.RFC3339Nano, *lim.ResetsAt); err == nil {
					u := t.UTC()
					reset = &u
				}
			}
			switch lim.Kind {
			case "five_hour":
				rl.shortPct = &p
				rl.shortReset = reset
			case "seven_day":
				rl.longPct = &p
				rl.longReset = reset
			}
		}
		if rl.shortPct == nil && rl.longPct == nil {
			continue
		}
		if rl.at.After(now.Add(5 * time.Minute)) {
			rl.at = now.UTC()
		}
		best = rl
		bestAt = sf.At
	}
	return best
}

type rawUsage struct {
	InputTokens              int64 `json:"input_tokens"`
	OutputTokens             int64 `json:"output_tokens"`
	CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
}

type rawLine struct {
	Type      string `json:"type"`
	Timestamp string `json:"timestamp"`
	RequestID string `json:"requestId"`
	UUID      string `json:"uuid"`
	Message   struct {
		ID    string    `json:"id"`
		Model string    `json:"model"`
		Usage *rawUsage `json:"usage"`
	} `json:"message"`
}

// parseLine procesa una línea del transcript. Solo interesan las líneas
// "assistant" con usage; se deduplica por message.id (un mismo mensaje se
// repite una vez por bloque de contenido con el mismo usage; la última línea
// gana).
func parseLine(line []byte, events map[string]provider.UsageEvent) {
	if len(line) == 0 || line[0] != '{' {
		return
	}
	if !bytes.Contains(line, []byte(`"type":"assistant"`)) && !bytes.Contains(line, []byte(`"type": "assistant"`)) {
		return
	}
	var raw rawLine
	if err := json.Unmarshal(line, &raw); err != nil {
		return
	}
	if raw.Type != "assistant" || raw.Message.Usage == nil {
		return
	}
	u := raw.Message.Usage
	total := u.InputTokens + u.OutputTokens + u.CacheCreationInputTokens + u.CacheReadInputTokens
	if total <= 0 {
		return
	}
	ts, err := time.Parse(time.RFC3339Nano, raw.Timestamp)
	if err != nil {
		return
	}
	key := raw.Message.ID
	if key == "" {
		key = raw.RequestID
	}
	if key == "" {
		key = raw.UUID
	}
	if key == "" {
		return
	}
	events[key] = provider.UsageEvent{
		Key:        key,
		Timestamp:  ts.UTC(),
		Total:      total,
		Input:      u.InputTokens,
		Output:     u.OutputTokens,
		CacheWrite: u.CacheCreationInputTokens,
		CacheRead:  u.CacheReadInputTokens,
	}
}
