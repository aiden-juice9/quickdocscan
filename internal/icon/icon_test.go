package icon

import (
	"encoding/binary"
	"testing"
)

func TestEntry(t *testing.T) {
	// 16 pixels: entry is a DIB, width 16, height doubled (image and mask).
	e := Entry(16)
	if len(e) < 40 {
		t.Fatalf("no entry for 16 pixels")
	}
	if w := binary.LittleEndian.Uint32(e[4:]); w != 16 {
		t.Errorf("width %d instead of 16", w)
	}
	// There is no 18-pixel entry; the next larger one is returned.
	if w := binary.LittleEndian.Uint32(Entry(18)[4:]); w != 20 {
		t.Errorf("width %d instead of 20 for 18 pixels", w)
	}
	// The 256-pixel entry is a PNG.
	if e := Entry(256); len(e) < 8 || string(e[1:4]) != "PNG" {
		t.Errorf("entry for 256 pixels is not a PNG")
	}
	// Larger than every entry: the largest one.
	if e := Entry(1000); len(e) < 8 || string(e[1:4]) != "PNG" {
		t.Errorf("did not get the largest entry for 1000 pixels")
	}
}
