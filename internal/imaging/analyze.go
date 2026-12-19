// Package imaging erzeugt Vorschaubilder und misst, wie viel Tinte auf
// einer Seite ist.
package imaging

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
)

// Result ist das Ergebnis für eine Seite.
type Result struct {
	Thumb []byte // JPEG, bereits gedreht
	// Ink ist der Anteil dunkler Fläche in Prozent, ohne die Ränder.
	Ink float64
}

// small ist die verkleinerte Seite: Helligkeit je Bildpunkt und Farbe.
type small struct {
	w, h int
	y    []uint8
	rgb  []color.RGBA
}

func shrink(img image.Image, maxW int) small {
	b := img.Bounds()
	f := (b.Dx() + maxW - 1) / maxW
	if f < 1 {
		f = 1
	}
	s := small{w: b.Dx() / f, h: b.Dy() / f}
	s.y = make([]uint8, s.w*s.h)
	s.rgb = make([]color.RGBA, s.w*s.h)

	// Jeder zweite Bildpunkt eines Blocks reicht für den Mittelwert.
	step := 1
	if f >= 4 {
		step = 2
	}
	switch src := img.(type) {
	case *image.YCbCr:
		for oy := 0; oy < s.h; oy++ {
			for ox := 0; ox < s.w; ox++ {
				sum, n := 0, 0
				for dy := 0; dy < f; dy += step {
					row := src.YOffset(b.Min.X+ox*f, b.Min.Y+oy*f+dy)
					for dx := 0; dx < f; dx += step {
						sum += int(src.Y[row+dx])
						n++
					}
				}
				yy := uint8(sum / n)
				ci := src.COffset(b.Min.X+ox*f+f/2, b.Min.Y+oy*f+f/2)
				r, g, bl := color.YCbCrToRGB(yy, src.Cb[ci], src.Cr[ci])
				s.y[oy*s.w+ox] = yy
				s.rgb[oy*s.w+ox] = color.RGBA{r, g, bl, 255}
			}
		}
	case *image.Gray:
		for oy := 0; oy < s.h; oy++ {
			for ox := 0; ox < s.w; ox++ {
				sum, n := 0, 0
				for dy := 0; dy < f; dy += step {
					row := src.PixOffset(b.Min.X+ox*f, b.Min.Y+oy*f+dy)
					for dx := 0; dx < f; dx += step {
						sum += int(src.Pix[row+dx])
						n++
					}
				}
				yy := uint8(sum / n)
				s.y[oy*s.w+ox] = yy
				s.rgb[oy*s.w+ox] = color.RGBA{yy, yy, yy, 255}
			}
		}
	default:
		for oy := 0; oy < s.h; oy++ {
			for ox := 0; ox < s.w; ox++ {
				r, g, bl, _ := img.At(b.Min.X+ox*f+f/2, b.Min.Y+oy*f+f/2).RGBA()
				c := color.RGBA{uint8(r >> 8), uint8(g >> 8), uint8(bl >> 8), 255}
				s.y[oy*s.w+ox] = uint8((299*int(c.R) + 587*int(c.G) + 114*int(c.B)) / 1000)
				s.rgb[oy*s.w+ox] = c
			}
		}
	}
	return s
}

// ink misst den Anteil der Bildpunkte, die deutlich dunkler als das
// Papier sind. Die Ränder zählen nicht mit: Dort liegen Lochungen und
// Schatten der Blattkante.
func (s small) ink() float64 {
	x0, x1 := s.w*8/100, s.w-s.w*8/100
	y0, y1 := s.h*5/100, s.h-s.h*5/100
	if x1 <= x0 || y1 <= y0 {
		return 0
	}
	var hist [256]int
	total := 0
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			hist[s.y[y*s.w+x]]++
			total++
		}
	}
	// Papierhelligkeit: der Wert, den 90 % der Fläche unterschreiten.
	paper, seen := 255, 0
	for v := 0; v < 256; v++ {
		seen += hist[v]
		if seen*10 >= total*9 {
			paper = v
			break
		}
	}
	limit := paper * 80 / 100
	dark := 0
	for v := 0; v < limit; v++ {
		dark += hist[v]
	}
	return float64(dark) * 100 / float64(total)
}

func (s small) image(rotate int) image.Image {
	rotate = ((rotate % 360) + 360) % 360
	w, h := s.w, s.h
	if rotate == 90 || rotate == 270 {
		w, h = s.h, s.w
	}
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < s.h; y++ {
		for x := 0; x < s.w; x++ {
			var dx, dy int
			switch rotate {
			case 90:
				dx, dy = s.h-1-y, x
			case 180:
				dx, dy = s.w-1-x, s.h-1-y
			case 270:
				dx, dy = y, s.w-1-x
			default:
				dx, dy = x, y
			}
			out.SetRGBA(dx, dy, s.rgb[y*s.w+x])
		}
	}
	return out
}

// Analyze liest eine gescannte Seite, erzeugt die Vorschau (höchstens
// maxW Bildpunkte breit vor dem Drehen) und misst die Tinte.
func Analyze(page []byte, rotate, maxW int) (Result, error) {
	img, err := jpeg.Decode(bytes.NewReader(page))
	if err != nil {
		return Result{}, fmt.Errorf("imaging: Seite nicht lesbar: %w", err)
	}
	s := shrink(img, maxW)
	if s.w == 0 || s.h == 0 {
		return Result{}, fmt.Errorf("imaging: Seite zu klein")
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, s.image(rotate), &jpeg.Options{Quality: 82}); err != nil {
		return Result{}, err
	}
	return Result{Thumb: b.Bytes(), Ink: s.ink()}, nil
}
