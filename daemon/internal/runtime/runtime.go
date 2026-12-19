// Package runtime administra los archivos de ejecución del daemon en
// ~/Library/Application Support/AIMeter: token persistente (0600) y
// runtime.json (pid, puerto, versión).
package runtime

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"aimeter/daemon/internal/contract"
	"aimeter/daemon/internal/fsutil"
)

const (
	DirName     = "AIMeter"
	TokenFile   = "token"
	RuntimeFile = "runtime.json"
	envDataDir  = "AIMETER_DATA_DIR"
)

// DefaultDataDir devuelve ~/Library/Application Support/AIMeter (o el valor
// de AIMETER_DATA_DIR si está definido).
func DefaultDataDir(home string) string {
	if v := strings.TrimSpace(os.Getenv(envDataDir)); v != "" {
		return v
	}
	return filepath.Join(home, "Library", "Application Support", DirName)
}

// TokenPath devuelve la ruta del token persistente.
func TokenPath(dataDir string) string {
	return filepath.Join(dataDir, TokenFile)
}

// RuntimePath devuelve la ruta de runtime.json.
func RuntimePath(dataDir string) string {
	return filepath.Join(dataDir, RuntimeFile)
}

// EnsureToken devuelve el token persistente del daemon. Si no existe (o está
// corrupto/corto) genera uno nuevo de 32 bytes aleatorios en base64url y lo
// guarda con permisos 0600. El token no rota entre reinicios.
func EnsureToken(dataDir string) (string, error) {
	path := TokenPath(dataDir)
	if b, err := os.ReadFile(path); err == nil {
		tok := strings.TrimSpace(string(b))
		if len(tok) >= 32 && isTokenCharset(tok) {
			return tok, nil
		}
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generando token: %w", err)
	}
	tok := base64.RawURLEncoding.EncodeToString(buf)
	if err := fsutil.WriteFileAtomic(path, []byte(tok+"\n"), 0o600); err != nil {
		return "", fmt.Errorf("guardando token: %w", err)
	}
	return tok, nil
}

func isTokenCharset(s string) bool {
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
		default:
			return false
		}
	}
	return true
}

// Info es el contenido de runtime.json.
type Info struct {
	SchemaVersion int       `json:"schema_version"`
	Version       string    `json:"version"`
	PID           int       `json:"pid"`
	Port          int       `json:"port"`
	StartedAt     time.Time `json:"started_at"`
}

// WriteInfo escribe runtime.json con permisos 0600.
func WriteInfo(dataDir string, info Info) error {
	info.SchemaVersion = contract.SchemaVersion
	info.StartedAt = contract.TS(info.StartedAt)
	return fsutil.WriteJSONAtomic(RuntimePath(dataDir), info, 0o600)
}

// RemoveInfo borra runtime.json solo si pertenece al PID indicado.
func RemoveInfo(dataDir string, pid int) {
	var cur Info
	if err := fsutil.ReadJSON(RuntimePath(dataDir), &cur); err != nil {
		return
	}
	if cur.PID == pid {
		_ = os.Remove(RuntimePath(dataDir))
	}
}
