// Package engine orquesta los scans locales, el merge con los snapshots web,
// la persistencia de estado y el ciclo de escaneo incremental.
package engine

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"aimeter/daemon/internal/contract"
	"aimeter/daemon/internal/provider"
)

const (
	// ScanIntervalDefault es el intervalo entre scans incrementales locales.
	// 1 s: los proveedores chequean mtime/stat y solo releen lo que cambió, así
	// los cambios locales se reflejan casi en tiempo real y se empujan por SSE.
	ScanIntervalDefault = 1 * time.Second
	providerScanTimeout = 30 * time.Second

	webSnapshotTTL     = 15 * time.Minute
	webSnapshotMaxAge  = 24 * time.Hour
	captureSkewPast    = 5 * time.Minute
	captureSkewFuture  = 5 * time.Minute
	extensionTTL       = 180 * time.Second
	extensionFutureLag = 5 * time.Second
)

// Options configura el Engine.
type Options struct {
	Providers    []provider.Provider
	DataDir      string
	Home         string
	Version      string
	PID          int
	ScanInterval time.Duration
	Now          func() time.Time
}

// Engine es el núcleo del daemon.
type Engine struct {
	opts      Options
	providers []provider.Provider
	names     map[string]string
	env       provider.Env

	mu         sync.RWMutex
	local      map[string]contract.UsageSnapshot
	web        map[string]webEntry
	ext        extState
	startedAt  time.Time
	lastScanAt *time.Time
	lastScanMS int64

	scanning  atomic.Bool
	scanMu    sync.Mutex
	persistMu sync.Mutex

	// Pub/sub para SSE (GET /api/v1/events).
	subMu   sync.Mutex
	subs    map[int]chan contract.UsageResponse
	nextSub int
	lastSig string
}

// New crea un Engine, carga el estado persistido y deja placeholders locales
// hasta que termine el primer scan.
func New(opts Options) *Engine {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.ScanInterval <= 0 {
		opts.ScanInterval = ScanIntervalDefault
	}
	e := &Engine{
		opts:      opts,
		providers: opts.Providers,
		names:     make(map[string]string, len(opts.Providers)),
		env:       provider.Env{Home: opts.Home, DataDir: opts.DataDir},
		local:     make(map[string]contract.UsageSnapshot, len(opts.Providers)),
		web:       map[string]webEntry{},
		subs:      map[int]chan contract.UsageResponse{},
		startedAt: contract.TS(opts.Now()),
	}
	for _, p := range opts.Providers {
		e.names[p.ID()] = p.Name()
		e.local[p.ID()] = contract.UsageSnapshot{
			ProviderID: p.ID(),
			Name:       p.Name(),
			Source:     contract.SourceLocal,
			Confidence: contract.ConfidenceNone,
			Status:     contract.StatusNoData,
			UpdatedAt:  e.startedAt,
			Detail:     "esperando primer scan",
		}
	}
	// Proveedores con refresco asincrónico (p. ej. Gemini/agy): al terminar
	// disparan un scan inmediato para empujar el dato nuevo por SSE.
	for _, p := range opts.Providers {
		if hookable, ok := p.(interface{ SetUpdateHook(func()) }); ok {
			hookable.SetUpdateHook(func() { e.TryStartScan() })
		}
	}
	e.loadState()
	return e
}

func (e *Engine) now() time.Time { return e.opts.Now().UTC() }

// TryStartScan lanza un scan en segundo plano si no hay uno en curso. Devuelve
// true si este llamado inició el scan.
func (e *Engine) TryStartScan() bool {
	if !e.scanning.CompareAndSwap(false, true) {
		return false
	}
	go func() {
		defer e.scanning.Store(false)
		e.scanMu.Lock()
		defer e.scanMu.Unlock()
		e.runScan()
	}()
	return true
}

// Refresh dispara un scan y espera hasta wait a que termine. Siempre devuelve
// el estado actual (con daemon.scan_in_progress indicando si sigue corriendo).
func (e *Engine) Refresh(wait time.Duration) contract.UsageResponse {
	e.TryStartScan()
	e.WaitScan(wait)
	return e.Usage()
}

// WaitScan espera hasta timeout a que termine el scan en curso (si lo hay).
// Devuelve true si no queda ningún scan corriendo.
func (e *Engine) WaitScan(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for e.scanning.Load() && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	return !e.scanning.Load()
}

func (e *Engine) runScan() {
	start := e.now()

	// Escanear los proveedores en paralelo: un fetch lento (agy ~4 s) no frena
	// a Claude/Codex/OpenCode. El orden del contrato se conserva por índice.
	results := make([]contract.UsageSnapshot, len(e.providers))
	var wg sync.WaitGroup
	for i, p := range e.providers {
		wg.Add(1)
		go func(idx int, prov provider.Provider) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), providerScanTimeout)
			defer cancel()
			results[idx] = e.safeScan(ctx, prov, start)
		}(i, p)
	}
	wg.Wait()

	for i, p := range e.providers {
		snap := results[i]
		e.mu.Lock()
		prev, ok := e.local[p.ID()]
		if snap.Status == contract.StatusError && ok &&
			(prev.Status == contract.StatusOK || prev.Status == contract.StatusStale) &&
			snapshotHasData(prev) {
			// Conservar el último dato bueno, marcado como stale.
			kept := prev
			kept.Status = contract.StatusStale
			kept.Error = snap.Error
			snap = kept
		}
		e.local[p.ID()] = snap
		e.mu.Unlock()
	}
	end := e.now()
	e.mu.Lock()
	t := end
	e.lastScanAt = &t
	ms := end.Sub(start).Milliseconds()
	if ms < 0 {
		ms = 0
	}
	e.lastScanMS = ms
	e.mu.Unlock()

	e.broadcastIfChanged()
}

func (e *Engine) safeScan(ctx context.Context, p provider.Provider, now time.Time) (snap contract.UsageSnapshot) {
	defer func() {
		if r := recover(); r != nil {
			snap = contract.UsageSnapshot{
				ProviderID: p.ID(),
				Name:       p.Name(),
				Source:     contract.SourceLocal,
				Confidence: contract.ConfidenceNone,
				Status:     contract.StatusError,
				UpdatedAt:  contract.TS(now),
				Error:      &contract.ErrorInfo{Code: "panic", Message: fmt.Sprintf("panic en scan local: %v", r)},
			}
		}
	}()
	snap = p.ScanLocal(ctx, e.env, now)
	snap.ProviderID = p.ID()
	snap.Name = p.Name()
	snap.Source = contract.SourceLocal
	if snap.UpdatedAt.IsZero() {
		snap.UpdatedAt = contract.TS(now)
	}
	if snap.Confidence == "" {
		snap.Confidence = contract.ConfidenceNone
	}
	if snap.Status == "" {
		snap.Status = contract.StatusNoData
	}
	return snap
}

// Usage arma la respuesta completa GET /api/v1/usage.
func (e *Engine) Usage() contract.UsageResponse {
	now := e.now()

	e.mu.RLock()
	local := make(map[string]contract.UsageSnapshot, len(e.local))
	for k, v := range e.local {
		local[k] = v
	}
	web := make(map[string]webEntry, len(e.web))
	for k, v := range e.web {
		web[k] = v
	}
	ext := e.ext
	var lastScanAt *time.Time
	if e.lastScanAt != nil {
		t := *e.lastScanAt
		lastScanAt = &t
	}
	lastScanMS := e.lastScanMS
	e.mu.RUnlock()

	providers := make([]contract.ProviderUsage, 0, len(e.providers))
	for _, p := range e.providers {
		w, hasWeb := web[p.ID()]
		providers = append(providers, mergeProvider(p.ID(), p.Name(), local[p.ID()], w, hasWeb, now))
	}

	extInfo := contract.ExtensionInfo{Version: ext.Version}
	if ext.LastSeenAt != nil {
		seen := contract.TS(*ext.LastSeenAt)
		extInfo.LastSeenAt = &seen
		age := now.Sub(*ext.LastSeenAt)
		extInfo.Connected = age >= -extensionFutureLag && age <= extensionTTL
	}

	var lastScanOut *time.Time
	if lastScanAt != nil {
		t := contract.TS(*lastScanAt)
		lastScanOut = &t
	}

	return contract.UsageResponse{
		SchemaVersion: contract.SchemaVersion,
		GeneratedAt:   contract.TS(now),
		Daemon: contract.DaemonInfo{
			Version:             e.opts.Version,
			PID:                 e.opts.PID,
			StartedAt:           contract.TS(e.startedAt),
			ScanIntervalSeconds: int(e.opts.ScanInterval.Seconds()),
			LastScanAt:          lastScanOut,
			LastScanMS:          lastScanMS,
			ScanInProgress:      e.scanning.Load(),
		},
		Extension: extInfo,
		Providers: providers,
	}
}

// Hello registra el heartbeat de la extensión.
func (e *Engine) Hello(version, client string) {
	now := e.now()
	e.mu.Lock()
	e.ext.Version = version
	e.ext.Client = client
	t := now
	e.ext.LastSeenAt = &t
	e.mu.Unlock()
	e.persistState()
	e.broadcastIfChanged()
}

// Now expone el reloj del engine (útil en tests de la capa API).
func (e *Engine) Now() time.Time { return e.now() }
