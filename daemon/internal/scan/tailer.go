// Package scan implementa lectura incremental de archivos JSONL por cursor
// (offset + identidad de inodo), sin dependencias externas.
package scan

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"syscall"
)

// Cursor recuerda hasta dónde se leyó un archivo y cuál era su identidad.
type Cursor struct {
	Size     int64  `json:"size,omitempty"`
	Offset   int64  `json:"offset,omitempty"`
	Identity string `json:"identity,omitempty"`
}

// Identity devuelve una identidad estable del archivo (dev:inode).
func Identity(info os.FileInfo) string {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return fmt.Sprintf("%d:%d", st.Dev, st.Ino)
	}
	return ""
}

// ReadNewLines lee las líneas completas agregadas a path desde prev y llama a
// fn con cada una (sin el '\n' final). Una línea final incompleta (sin '\n')
// no se entrega y no avanza el offset, para reintentarla en el próximo scan.
// Si el archivo fue truncado, rotado o es nuevo, relee desde el principio; la
// deduplicación por clave en cada proveedor hace idempotente la relectura.
func ReadNewLines(path string, prev Cursor, fn func(line []byte)) (Cursor, error) {
	f, err := os.Open(path)
	if err != nil {
		return prev, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return prev, err
	}
	id := Identity(info)
	offset := prev.Offset
	if prev.Identity == "" || prev.Identity != id || info.Size() < offset || offset < 0 {
		offset = 0
	}
	if offset > 0 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return prev, err
		}
	}
	reader := bufio.NewReaderSize(f, 256*1024)
	pos := offset
	for {
		line, rerr := reader.ReadBytes('\n')
		if len(line) > 0 {
			if line[len(line)-1] == '\n' {
				fn(bytes.TrimRight(line[:len(line)-1], "\r"))
				pos += int64(len(line))
			} else if rerr == io.EOF {
				// Línea incompleta al final: no consumir.
				break
			}
		}
		if rerr != nil {
			if rerr == io.EOF {
				break
			}
			return Cursor{Size: info.Size(), Offset: pos, Identity: id}, rerr
		}
	}
	return Cursor{Size: info.Size(), Offset: pos, Identity: id}, nil
}
