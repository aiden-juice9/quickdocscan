// mkicon zeichnet das Programmsymbol und schreibt es als ICO-Datei.
//
//	go run ./tools/mkicon internal/icon/app.ico
//
// Das Symbol ist das Zeichen aus der Oberfläche: ein Blatt mit Scanlinie,
// weiß auf blauer Fläche. Es wird für jede Größe neu gerechnet, damit die
// Striche auch bei 16 Punkten ganze Pixel treffen.
package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
)

// Farben aus web/style.css.
var (
	blue  = color.NRGBA{0x24, 0x59, 0xE6, 0xFF}
	white = color.NRGBA{0xFF, 0xFF, 0xFF, 0xFF}
)

type pt struct{ x, y float64 }

// shape liefert das Zeichen im 24er-Raster, wie #i-scan in
// web/index.html. gap ist der Abstand der beiden Blatthälften von der
// Scanlinie. Kleine Größen brauchen mehr davon, sonst läuft alles zu
// einem Fleck zusammen.
func shape(gap float64) [][]pt {
	top, bottom := 12-gap, 12+gap
	return [][]pt{
		{{7, top}, {7, 4}, {13.5, 4}, {17, 7.5}, {17, top}},
		{{7, bottom}, {7, 20}, {17, 20}, {17, bottom}},
		{{3.5, 12}, {20.5, 12}},
	}
}

// dist ist der Abstand von p zur Strecke ab.
func dist(p, a, b pt) float64 {
	dx, dy := b.x-a.x, b.y-a.y
	t := ((p.x-a.x)*dx + (p.y-a.y)*dy) / (dx*dx + dy*dy)
	t = math.Max(0, math.Min(1, t))
	return math.Hypot(p.x-(a.x+t*dx), p.y-(a.y+t*dy))
}

// inSquare prüft die blaue Fläche: ein Quadrat mit leicht gerundeten Ecken.
func inSquare(p pt, r float64) bool {
	x := math.Min(p.x, 24-p.x)
	y := math.Min(p.y, 24-p.y)
	if x < 0 || y < 0 {
		return false
	}
	if x >= r || y >= r {
		return true
	}
	return math.Hypot(r-x, r-y) <= r
}

func render(size int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	// Kleine Größen brauchen dickere Striche, sonst verschwinden sie.
	stroke, gap := 1.9, 3.0
	switch {
	case size <= 20:
		stroke, gap = 2.25, 4.5
	case size <= 32:
		stroke, gap = 2.2, 3.9
	}
	glyph := shape(gap)
	const sub = 5
	unit := 24 / float64(size)
	for py := 0; py < size; py++ {
		for px := 0; px < size; px++ {
			var nBlue, nWhite int
			for sy := 0; sy < sub; sy++ {
				for sx := 0; sx < sub; sx++ {
					p := pt{
						(float64(px) + (float64(sx)+0.5)/sub) * unit,
						(float64(py) + (float64(sy)+0.5)/sub) * unit,
					}
					if !inSquare(p, 3) {
						continue
					}
					hit := false
					for _, line := range glyph {
						for i := 0; i+1 < len(line) && !hit; i++ {
							hit = dist(p, line[i], line[i+1]) <= stroke/2
						}
					}
					if hit {
						nWhite++
					} else {
						nBlue++
					}
				}
			}
			n := nBlue + nWhite
			if n == 0 {
				continue
			}
			mix := func(a, b uint8) uint8 {
				return uint8((int(a)*nBlue + int(b)*nWhite + n/2) / n)
			}
			img.SetNRGBA(px, py, color.NRGBA{
				mix(blue.R, white.R), mix(blue.G, white.G), mix(blue.B, white.B),
				uint8((n*255 + sub*sub/2) / (sub * sub)),
			})
		}
	}
	return img
}

// dib schreibt das Bild so, wie Windows es in Symbolen erwartet: Kopf,
// Farben von unten nach oben als BGRA, danach die Maske.
func dib(img *image.NRGBA) []byte {
	size := img.Bounds().Dx()
	var b bytes.Buffer
	binary.Write(&b, binary.LittleEndian, struct {
		Size          uint32
		Width, Height int32
		Planes, Bits  uint16
		Compression   uint32
		ImageSize     uint32
		XPPM, YPPM    int32
		Used, Wanted  uint32
	}{Size: 40, Width: int32(size), Height: int32(size * 2), Planes: 1, Bits: 32})
	for y := size - 1; y >= 0; y-- {
		for x := 0; x < size; x++ {
			c := img.NRGBAAt(x, y)
			b.Write([]byte{c.B, c.G, c.R, c.A})
		}
	}
	// Maske: 1 Bit je Punkt, Zeilen auf 32 Bit aufgefüllt. Die
	// Deckkraft steht schon im Farbwert, die Maske bleibt leer.
	b.Write(make([]byte, (size+31)/32*4*size))
	return b.Bytes()
}

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "Aufruf: mkicon <Datei.ico>")
		os.Exit(2)
	}
	sizes := []int{16, 20, 24, 32, 40, 48, 64, 256}
	var images [][]byte
	for _, s := range sizes {
		img := render(s)
		if s < 256 {
			images = append(images, dib(img))
			continue
		}
		var b bytes.Buffer
		if err := png.Encode(&b, img); err != nil {
			panic(err)
		}
		images = append(images, b.Bytes())
	}

	var out bytes.Buffer
	binary.Write(&out, binary.LittleEndian, [3]uint16{0, 1, uint16(len(sizes))})
	offset := 6 + 16*len(sizes)
	for i, s := range sizes {
		binary.Write(&out, binary.LittleEndian, struct {
			W, H, Colors, Reserved uint8
			Planes, Bits           uint16
			Size, Offset           uint32
		}{W: uint8(s), H: uint8(s), Planes: 1, Bits: 32, Size: uint32(len(images[i])), Offset: uint32(offset)})
		offset += len(images[i])
	}
	for _, data := range images {
		out.Write(data)
	}
	if err := os.WriteFile(os.Args[1], out.Bytes(), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "mkicon:", err)
		os.Exit(1)
	}
}
