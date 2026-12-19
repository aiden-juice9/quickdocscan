package ocr

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"

	"quickdocscan/internal/pdf"
	"quickdocscan/internal/sim"
)

// turn returns the JPEG rotated clockwise by a multiple of 90 degrees.
func turn(t *testing.T, data []byte, degrees int) []byte {
	t.Helper()
	src, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	var dst *image.RGBA
	if degrees%180 == 0 {
		dst = image.NewRGBA(image.Rect(0, 0, w, h))
	} else {
		dst = image.NewRGBA(image.Rect(0, 0, h, w))
	}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := src.At(b.Min.X+x, b.Min.Y+y)
			switch degrees {
			case 0:
				dst.Set(x, y, c)
			case 90:
				dst.Set(h-1-y, x, c)
			case 180:
				dst.Set(w-1-x, h-1-y, c)
			case 270:
				dst.Set(y, w-1-x, c)
			}
		}
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestScore(t *testing.T) {
	words := []pdf.Word{{Text: "Invoice"}, {Text: "No."}, {Text: "2026-1047"}, {Text: "/(uenuef"}, {Text: "Åq"}, {Text: "TOTAL:"}}
	plainCount, total := Score(words)
	// Invoice 7, 2026-1047 8 and TOTAL: 5 are plain; No. 2, /(uenuef 6 and Åq 2 are not.
	if plainCount != 20 || total != 30 {
		t.Errorf("Score = %d plain of %d, want 20 of 30", plainCount, total)
	}
}

func TestOrient(t *testing.T) {
	dir := t.TempDir()
	eng, err := New(dir, "de-DE")
	if err != nil {
		t.Skip(err)
	}
	defer eng.Close()
	stack := sim.DemoStack(200)
	for _, sheet := range []int{0, 1, 3} {
		for _, scanned := range []int{0, 90, 180, 270} {
			file := filepath.Join(dir, fmt.Sprintf("page%d-%d.jpg", sheet, scanned))
			if err := os.WriteFile(file, turn(t, stack[sheet].Front, scanned), 0o644); err != nil {
				t.Fatal(err)
			}
			rotate, words, sure, err := Orient(eng, file, 0)
			if err != nil {
				t.Fatal(err)
			}
			want := (360 - scanned) % 360
			plainCount, _ := Score(words)
			if rotate != want || !sure || plainCount < 100 {
				t.Errorf("sheet %d scanned at %d: rotate %d (sure %v, %d plain characters), want %d", sheet, scanned, rotate, sure, plainCount, want)
			}
		}
	}

	// A blank page keeps its rotation.
	file := filepath.Join(dir, "blank.jpg")
	os.WriteFile(file, sim.BlankPage(200), 0o644)
	rotate, _, sure, err := Orient(eng, file, 180)
	if err != nil {
		t.Fatal(err)
	}
	if rotate != 180 || sure {
		t.Errorf("blank page: rotate %d, sure %v, want 180 and not sure", rotate, sure)
	}
}
