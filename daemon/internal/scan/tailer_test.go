package scan

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func appendFile(t *testing.T, path, content string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatalf("open append %s: %v", path, err)
	}
	defer f.Close()
	if _, err := f.WriteString(content); err != nil {
		t.Fatalf("append %s: %v", path, err)
	}
}

func read(t *testing.T, path string, cur Cursor) (Cursor, []string) {
	t.Helper()
	var lines []string
	next, err := ReadNewLines(path, cur, func(line []byte) {
		lines = append(lines, string(line))
	})
	if err != nil {
		t.Fatalf("ReadNewLines: %v", err)
	}
	return next, lines
}

func TestReadNewLinesIncremental(t *testing.T) {
	p := filepath.Join(t.TempDir(), "log.jsonl")
	writeFile(t, p, "line1\nline2\npartial")

	cur, lines := read(t, p, Cursor{})
	if want := []string{"line1", "line2"}; !reflect.DeepEqual(lines, want) {
		t.Fatalf("primer read = %v, quiero %v", lines, want)
	}
	if cur.Offset != int64(len("line1\nline2\n")) {
		t.Fatalf("offset = %d, no debe consumir la línea parcial", cur.Offset)
	}

	// Sin cambios: no vuelve a entregar nada.
	cur2, lines := read(t, p, cur)
	if len(lines) != 0 {
		t.Fatalf("segundo read sin cambios = %v, quiero vacío", lines)
	}
	if cur2.Offset != cur.Offset {
		t.Fatalf("offset cambió sin datos nuevos: %d -> %d", cur.Offset, cur2.Offset)
	}

	// Se completa la línea parcial y se agrega otra.
	appendFile(t, p, " done\nline3\r\n")
	cur, lines = read(t, p, cur)
	if want := []string{"partial done", "line3"}; !reflect.DeepEqual(lines, want) {
		t.Fatalf("append read = %v, quiero %v", lines, want)
	}
	if cur.Offset != cur.Size {
		t.Fatalf("offset %d != size %d tras leer todo", cur.Offset, cur.Size)
	}

	// Truncado: relee desde cero.
	writeFile(t, p, "new\n")
	cur, lines = read(t, p, cur)
	if want := []string{"new"}; !reflect.DeepEqual(lines, want) {
		t.Fatalf("read tras truncar = %v, quiero %v", lines, want)
	}
}

func TestReadNewLinesReplacedFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "log.jsonl")
	writeFile(t, p, "a\nb\n")

	cur, lines := read(t, p, Cursor{})
	if want := []string{"a", "b"}; !reflect.DeepEqual(lines, want) {
		t.Fatalf("primer read = %v", lines)
	}

	// Rotación con el mismo tamaño: el inodo cambia y debe releer desde 0.
	old := filepath.Join(dir, "log.old")
	if err := os.Rename(p, old); err != nil {
		t.Fatalf("rename: %v", err)
	}
	writeFile(t, p, "c\nd\n")

	_, lines = read(t, p, cur)
	if want := []string{"c", "d"}; !reflect.DeepEqual(lines, want) {
		t.Fatalf("read tras rotar = %v, quiero %v", lines, want)
	}
}
