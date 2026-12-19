package icon

import (
	"encoding/binary"
	"testing"
)

func TestEntry(t *testing.T) {
	// 16 Punkte: Eintrag als DIB, Breite 16, Höhe doppelt (Bild und Maske).
	e := Entry(16)
	if len(e) < 40 {
		t.Fatalf("kein Eintrag für 16 Punkte")
	}
	if w := binary.LittleEndian.Uint32(e[4:]); w != 16 {
		t.Errorf("Breite %d statt 16", w)
	}
	// 18 Punkte gibt es nicht, dann der nächstgrößere.
	if w := binary.LittleEndian.Uint32(Entry(18)[4:]); w != 20 {
		t.Errorf("für 18 Punkte kam Breite %d statt 20", w)
	}
	// 256 Punkte liegen als PNG vor.
	if e := Entry(256); len(e) < 8 || string(e[1:4]) != "PNG" {
		t.Errorf("Eintrag für 256 Punkte ist kein PNG")
	}
	// Größer als alles: der größte Eintrag.
	if e := Entry(1000); len(e) < 8 || string(e[1:4]) != "PNG" {
		t.Errorf("für 1000 Punkte kam nicht der größte Eintrag")
	}
}
