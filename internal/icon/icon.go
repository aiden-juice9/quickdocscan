// Package icon hält das Programmsymbol für Fenster und Infobereich.
//
// app.ico entsteht mit `go run ./tools/mkicon internal/icon/app.ico`.
// Dieselbe Datei steckt als Ressource in der Programmdatei (build.sh).
package icon

import (
	_ "embed"
	"encoding/binary"
)

//go:embed app.ico
var ICO []byte

// Entry liefert die Bilddaten des Eintrags, der size am nächsten kommt
// und möglichst nicht kleiner ist.
func Entry(size int) []byte {
	if len(ICO) < 6 {
		return nil
	}
	count := int(binary.LittleEndian.Uint16(ICO[4:]))
	best, bestSize := -1, 0
	for i := 0; i < count; i++ {
		e := ICO[6+16*i:]
		s := int(e[0])
		if s == 0 {
			s = 256
		}
		better := best < 0 ||
			(bestSize < size && s > bestSize) ||
			(s >= size && s < bestSize)
		if better {
			best, bestSize = i, s
		}
	}
	if best < 0 {
		return nil
	}
	e := ICO[6+16*best:]
	n := int(binary.LittleEndian.Uint32(e[8:]))
	off := int(binary.LittleEndian.Uint32(e[12:]))
	if off+n > len(ICO) {
		return nil
	}
	return ICO[off : off+n]
}
