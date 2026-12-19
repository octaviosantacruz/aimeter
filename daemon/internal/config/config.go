// Package config carga la configuración opcional del daemon
// (~/Library/Application Support/AIMeter/config.json).
//
// Los presupuestos (budgets) son tokens ponderados por ventana y solo se usan
// para estimaciones locales cuando no hay un porcentaje oficial de la web.
// Un presupuesto <= 0 desactiva el porcentaje estimado (se muestran solo
// tokens).
package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

const (
	// Por defecto NO se estiman porcentajes para Claude: sin una fuente real
	// (límites medidos por Claude Code o web) se muestran solo tokens. Los
	// presupuestos quedan como opt-in explícito en config.json y son una
	// heurística editable, nunca cifras oficiales de Anthropic.
	DefaultClaudeShortBudget = 0
	DefaultClaudeLongBudget  = 0
)

// ClaudeWeights pondera cada tipo de token para la estimación local opt-in de
// Claude (los cache reads cuentan menos).
type ClaudeWeights struct {
	Input      float64 `json:"input"`
	Output     float64 `json:"output"`
	CacheWrite float64 `json:"cache_write"`
	CacheRead  float64 `json:"cache_read"`
}

// ClaudeConfig es la configuración del proveedor Claude.
type ClaudeConfig struct {
	Weights     ClaudeWeights `json:"weights"`
	ShortBudget float64       `json:"short_budget"`
	LongBudget  float64       `json:"long_budget"`
	// Plan permite fijar la etiqueta visible del plan (p. ej. "claude pro");
	// si está vacío se detecta desde ~/.claude.json (oauthAccount.organizationType).
	Plan string `json:"plan,omitempty"`
}

// Budgets es la configuración de un proveedor con ventanas rodantes por tokens.
type Budgets struct {
	ShortBudget float64 `json:"short_budget"`
	LongBudget  float64 `json:"long_budget"`
	// Plan es una etiqueta opcional del plan para proveedores cuya fuente de
	// cuota no lo informa (p. ej. Gemini: "gemini ai pro").
	Plan string `json:"plan,omitempty"`
}

// Config es la configuración completa del daemon.
type Config struct {
	Claude   ClaudeConfig `json:"claude"`
	OpenCode Budgets      `json:"opencode"`
	Gemini   Budgets      `json:"gemini"`
}

// Default devuelve la configuración por defecto.
func Default() Config {
	return Config{
		Claude: ClaudeConfig{
			Weights: ClaudeWeights{
				Input:      1.0,
				Output:     1.0,
				CacheWrite: 1.0,
				CacheRead:  0.1,
			},
			ShortBudget: DefaultClaudeShortBudget,
			LongBudget:  DefaultClaudeLongBudget,
		},
		OpenCode: Budgets{},
		Gemini:   Budgets{},
	}
}

// Path devuelve la ruta del archivo de configuración para dataDir.
func Path(dataDir string) string {
	return filepath.Join(dataDir, "config.json")
}

// Load lee config.json si existe y lo aplica sobre los defaults (los campos
// ausentes conservan el valor por defecto). Si el archivo no existe devuelve
// los defaults sin error. Si es inválido devuelve los defaults junto con el
// error para que el llamador pueda advertir y continuar.
func Load(dataDir string) (Config, error) {
	cfg := Default()
	data, err := os.ReadFile(Path(dataDir))
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return cfg, err
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Default(), fmt.Errorf("config.json inválido: %w", err)
	}
	return cfg, nil
}
