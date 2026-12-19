package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadMissingReturnsDefaults(t *testing.T) {
	cfg, err := Load(t.TempDir())
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	def := Default()
	if cfg != def {
		t.Fatalf("cfg = %+v, quiero defaults %+v", cfg, def)
	}
}

func TestLoadPartialKeepsDefaults(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"claude":{"short_budget":123,"plan":"Claude Pro"},"opencode":{"long_budget":5000},"gemini":{"plan":"Gemini AI Pro","long_budget":4000}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Claude.ShortBudget != 123 {
		t.Fatalf("ShortBudget = %v, quiero 123", cfg.Claude.ShortBudget)
	}
	if cfg.Claude.LongBudget != DefaultClaudeLongBudget {
		t.Fatalf("LongBudget = %v, quiero default %v", cfg.Claude.LongBudget, DefaultClaudeLongBudget)
	}
	if cfg.Claude.Weights.CacheRead != 0.1 {
		t.Fatalf("CacheRead weight = %v, quiero default 0.1", cfg.Claude.Weights.CacheRead)
	}
	if cfg.OpenCode.LongBudget != 5000 || cfg.OpenCode.ShortBudget != 0 {
		t.Fatalf("OpenCode = %+v", cfg.OpenCode)
	}
	if cfg.Claude.Plan != "Claude Pro" || cfg.Gemini.Plan != "Gemini AI Pro" || cfg.Gemini.LongBudget != 4000 {
		t.Fatalf("planes = claude %q / gemini %q (long %v)", cfg.Claude.Plan, cfg.Gemini.Plan, cfg.Gemini.LongBudget)
	}
}

func TestLoadInvalidReturnsDefaultsAndError(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{not json`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(dir)
	if err == nil {
		t.Fatal("esperaba error de config inválida")
	}
	if cfg != Default() {
		t.Fatalf("cfg inválida debería volver a defaults, tuve %+v", cfg)
	}
}
