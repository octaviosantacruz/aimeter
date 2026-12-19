package runtime

import (
	"os"
	"testing"
	"time"
)

func TestEnsureTokenPersistsWith0600(t *testing.T) {
	dir := t.TempDir()
	tok, err := EnsureToken(dir)
	if err != nil {
		t.Fatalf("EnsureToken: %v", err)
	}
	if len(tok) != 43 {
		t.Fatalf("largo del token = %d, quiero 43 (32 bytes base64url)", len(tok))
	}
	info, err := os.Stat(TokenPath(dir))
	if err != nil {
		t.Fatalf("stat token: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("permisos del token = %o, quiero 600", perm)
	}
	tok2, err := EnsureToken(dir)
	if err != nil {
		t.Fatalf("EnsureToken (2): %v", err)
	}
	if tok2 != tok {
		t.Fatalf("el token rotó entre llamadas: %q != %q", tok, tok2)
	}
}

func TestEnsureTokenRegeneratesCorrupt(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(TokenPath(dir), []byte("corto\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tok, err := EnsureToken(dir)
	if err != nil {
		t.Fatalf("EnsureToken: %v", err)
	}
	if len(tok) != 43 {
		t.Fatalf("esperaba token nuevo de 43 chars, tuve %d", len(tok))
	}
}

func TestWriteAndRemoveInfo(t *testing.T) {
	dir := t.TempDir()
	if err := WriteInfo(dir, Info{
		Version:   "0.1.0",
		PID:       1234,
		Port:      48123,
		StartedAt: time.Date(2026, 12, 19, 15, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatalf("WriteInfo: %v", err)
	}
	info, err := os.Stat(RuntimePath(dir))
	if err != nil {
		t.Fatalf("stat runtime: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("permisos runtime.json = %o, quiero 600", perm)
	}
	// Otro PID no debe borrar el runtime de este proceso.
	RemoveInfo(dir, 9999)
	if _, err := os.Stat(RuntimePath(dir)); err != nil {
		t.Fatalf("RemoveInfo con PID ajeno borró el archivo: %v", err)
	}
	RemoveInfo(dir, 1234)
	if _, err := os.Stat(RuntimePath(dir)); !os.IsNotExist(err) {
		t.Fatalf("RemoveInfo con PID propio no borró el archivo (err=%v)", err)
	}
}

func TestDefaultDataDirEnvOverride(t *testing.T) {
	t.Setenv("AIMETER_DATA_DIR", "/tmp/aimeter-custom")
	if got := DefaultDataDir("/Users/alguien"); got != "/tmp/aimeter-custom" {
		t.Fatalf("DefaultDataDir con env = %q", got)
	}
	t.Setenv("AIMETER_DATA_DIR", "")
	if got := DefaultDataDir("/Users/alguien"); got != "/Users/alguien/Library/Application Support/AIMeter" {
		t.Fatalf("DefaultDataDir = %q", got)
	}
}
