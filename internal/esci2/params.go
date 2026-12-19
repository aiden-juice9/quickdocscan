package esci2

import (
	"bytes"
	"fmt"
)

type ColorMode string

const (
	Color ColorMode = "color"
	Gray  ColorMode = "gray"
)

// Params beschreibt einen Scanauftrag über den Einzug.
type Params struct {
	Duplex      bool
	Mode        ColorMode
	DPI         int
	JPEGQuality int // 1–100
	// Scanfläche in Millimetern. Kürzere Blätter beendet das Gerät selbst
	// und meldet die tatsächliche Höhe.
	WidthMM  float64
	HeightMM float64
	Skew     bool // Schräglagenkorrektur, wenn das Gerät sie kann
}

// Pixels liefert die angeforderte Fläche in Pixeln. Die Breite ist ein
// Vielfaches von 8, wie es das Gerät verlangt.
func (p Params) Pixels() (w, h int) {
	w = int(p.WidthMM/25.4*float64(p.DPI)+0.5) &^ 7
	h = int(p.HeightMM/25.4*float64(p.DPI) + 0.5)
	return w, h
}

func (p Params) encode(info Info, caps Caps) []byte {
	var b bytes.Buffer
	b.WriteString("#ADF")
	if p.Duplex {
		b.WriteString("DPLX")
	}
	if p.Skew && caps.Skew {
		b.WriteString("SKEW")
	}
	if p.Mode == Gray {
		b.WriteString("#COLM008")
	} else {
		b.WriteString("#COLC024")
	}
	q := p.JPEGQuality
	if q < 1 || q > 100 {
		q = 90
	}
	fmt.Fprintf(&b, "#FMTJPG #JPGd%03d", q)
	b.WriteString("#GMMUG18")
	fmt.Fprintf(&b, "#RSM%s#RSS%s", encodeInt(p.DPI), encodeInt(p.DPI))
	b.WriteString("#BSZi1048576")

	w, h := p.Pixels()
	left := 0
	if info.MaxWidth > 0 {
		maxW := info.MaxWidth * p.DPI / 100
		if w > maxW {
			w = maxW &^ 7
		}
		switch info.Alignment {
		case "CNTR":
			left = (maxW - w) / 2
		case "RIGT":
			left = maxW - w
		}
	}
	if info.MaxHeight > 0 {
		if maxH := info.MaxHeight * p.DPI / 100; h > maxH {
			h = maxH
		}
	}
	fmt.Fprintf(&b, "#ACQi%07di%07di%07di%07d", left, 0, w, h)

	// Der DS-410 hat keine eingebaute Farbkorrektur. Ohne diese Tabellen
	// kommen die Bilder dunkel und farbstichig.
	if p.Mode == Gray {
		b.WriteString("#GMTMONOh100")
		b.Write(gammaMonoDS410[:])
	} else {
		b.WriteString("#GMTRED h100")
		b.Write(gammaRedDS410[:])
		b.WriteString("#GMTGRN h100")
		b.Write(gammaGreenDS410[:])
		b.WriteString("#GMTBLU h100")
		b.Write(gammaBlueDS410[:])
		b.WriteString("#CMXUM08h009")
		b.Write(colorMatrixDS410[:])
		b.Write([]byte{0, 0, 0})
	}
	return b.Bytes()
}
