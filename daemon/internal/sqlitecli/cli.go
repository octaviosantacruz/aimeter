// Package sqlitecli consulta bases SQLite en modo solo lectura usando el
// binario /usr/bin/sqlite3 que trae macOS (con salida -json). Evita drivers
// externos y cgo en el daemon.
package sqlitecli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// ErrUnavailable indica que no se encontró el binario sqlite3.
var ErrUnavailable = errors.New("sqlite3 no está disponible")

func binary() string {
	for _, p := range []string{"/usr/bin/sqlite3", "/opt/homebrew/bin/sqlite3", "/usr/local/bin/sqlite3"} {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

// Query ejecuta sql en dbPath en modo -readonly, interpreta la salida -json y
// la decodifica en out. Si la consulta no devuelve filas, out no se modifica.
func Query(ctx context.Context, dbPath, sql string, out any) error {
	bin := binary()
	if bin == "" {
		return ErrUnavailable
	}
	// -cmd ".timeout 3000" aplica un busy timeout antes de correr la consulta.
	cmd := exec.CommandContext(ctx, bin, "-readonly", "-json", "-cmd", ".timeout 3000", dbPath, sql)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("sqlite3: %s", msg)
	}
	trimmed := bytes.TrimSpace(stdout)
	if len(trimmed) == 0 {
		return nil
	}
	if err := json.Unmarshal(trimmed, out); err != nil {
		return fmt.Errorf("sqlite3 salida JSON inválida: %w", err)
	}
	return nil
}

// Tables devuelve el conjunto de tablas existentes en la base.
func Tables(ctx context.Context, dbPath string) (map[string]bool, error) {
	var rows []struct {
		Name string `json:"name"`
	}
	if err := Query(ctx, dbPath, "SELECT name FROM sqlite_master WHERE type='table';", &rows); err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(rows))
	for _, r := range rows {
		out[r.Name] = true
	}
	return out, nil
}
