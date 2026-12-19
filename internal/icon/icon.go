// Package icon holds the program icon for window and notification area.
//
// app.ico is generated with `go run ./tools/mkicon internal/icon/app.ico`.
// The same file is linked into the executable as a resource (build.sh).
package icon

import (
	_ "embed"
	"encoding/binary"
)

//go:embed app.ico
var ICO []byte

// Entry returns the image data of the entry closest to size, preferring
// one that is not smaller.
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
