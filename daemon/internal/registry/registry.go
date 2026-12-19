// Package registry arma la lista ordenada de proveedores locales soportados:
// claude, codex, opencode, gemini.
package registry

import (
	"aimeter/daemon/internal/config"
	"aimeter/daemon/internal/provider"
	"aimeter/daemon/internal/provider/claude"
	"aimeter/daemon/internal/provider/codex"
	"aimeter/daemon/internal/provider/gemini"
	"aimeter/daemon/internal/provider/opencode"
)

// New construye los proveedores en el orden que expone el contrato.
func New(cfg config.Config) []provider.Provider {
	return []provider.Provider{
		claude.New(cfg.Claude),
		codex.New(),
		opencode.New(cfg.OpenCode),
		gemini.New(cfg.Gemini),
	}
}
