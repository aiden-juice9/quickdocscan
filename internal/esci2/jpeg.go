package esci2

import (
	"encoding/binary"
	"errors"
)

var errNoSOF = errors.New("esci2: JPEG ohne Bildkopf")

// sofOffset sucht den Bildkopf (SOF0–SOF2) und liefert die Position der
// Höhenangabe.
func sofOffset(jpeg []byte) (int, error) {
	if len(jpeg) < 4 || jpeg[0] != 0xFF || jpeg[1] != 0xD8 {
		return 0, errNoSOF
	}
	p := 2
	for p+4 <= len(jpeg) {
		if jpeg[p] != 0xFF {
			return 0, errNoSOF
		}
		m := jpeg[p+1]
		if m == 0xFF {
			p++
			continue
		}
		if m == 0xD8 || (m >= 0xD0 && m <= 0xD7) || m == 0x01 {
			p += 2
			continue
		}
		seg := int(binary.BigEndian.Uint16(jpeg[p+2:]))
		if m >= 0xC0 && m <= 0xC2 {
			if p+9 > len(jpeg) {
				return 0, errNoSOF
			}
			return p + 5, nil
		}
		if m == 0xDA {
			break
		}
		p += 2 + seg
	}
	return 0, errNoSOF
}

// JPEGSize liest Breite, Höhe und Kanalzahl aus dem Bildkopf.
func JPEGSize(jpeg []byte) (w, h, channels int) {
	o, err := sofOffset(jpeg)
	if err != nil {
		return 0, 0, 0
	}
	h = int(binary.BigEndian.Uint16(jpeg[o:]))
	w = int(binary.BigEndian.Uint16(jpeg[o+2:]))
	channels = int(jpeg[o+4])
	return w, h, channels
}

// FixJPEGHeight trägt die tatsächliche Seitenhöhe in den Bildkopf ein.
// Der Scanner schreibt beim Start die angeforderte Höhe hinein und kennt
// die echte erst am Blattende. Kürzere Blätter hätten sonst einen grauen
// Rest am unteren Rand.
func FixJPEGHeight(jpeg []byte, height int) bool {
	o, err := sofOffset(jpeg)
	if err != nil || height <= 0 || height > 0xFFFF {
		return false
	}
	// Nur kürzen: Eine 0 im Kopf heißt „Höhe folgt später“, alles andere
	// ist die angeforderte Obergrenze.
	if cur := int(binary.BigEndian.Uint16(jpeg[o:])); cur != 0 && height >= cur {
		return false
	}
	binary.BigEndian.PutUint16(jpeg[o:], uint16(height))
	return true
}
