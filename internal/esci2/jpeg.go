package esci2

import (
	"encoding/binary"
	"errors"
)

var errNoSOF = errors.New("esci2: JPEG without frame header")

// sofOffset finds the frame header (SOF0–SOF2) and returns the offset of
// its height field.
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

// JPEGSize reads width, height and channel count from the frame header.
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

// FixJPEGHeight writes the actual page height into the frame header and
// reports whether it changed the header. The scanner writes the requested
// height there at the start of a page and reports the actual height at
// the end of the sheet.
func FixJPEGHeight(jpeg []byte, height int) bool {
	o, err := sofOffset(jpeg)
	if err != nil || height <= 0 || height > 0xFFFF {
		return false
	}
	// Only shortens: a 0 in the header means "height follows later", any
	// other value is the requested upper limit.
	if cur := int(binary.BigEndian.Uint16(jpeg[o:])); cur != 0 && height >= cur {
		return false
	}
	binary.BigEndian.PutUint16(jpeg[o:], uint16(height))
	return true
}
