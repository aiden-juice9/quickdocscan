package ocr

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"quickdocscan/internal/imaging"
	"quickdocscan/internal/pdf"
	"quickdocscan/internal/sim"
)

// counter counts the calls to an engine.
type counter struct {
	Engine
	calls int
}

func (c *counter) Recognize(path string, rotate int) ([]pdf.Word, error) {
	c.calls++
	return c.Engine.Recognize(path, rotate)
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
	real, err := New(dir, "de-DE")
	if err != nil {
		t.Skip(err)
	}
	defer real.Close()
	eng := &counter{Engine: real}
	stack := sim.DemoStack(200)
	for _, sheet := range []int{0, 1, 3} {
		for _, scanned := range []int{0, 90, 180, 270} {
			page, err := imaging.Turn(stack[sheet].Front, scanned, 85)
			if err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(dir, fmt.Sprintf("page%d-%d.jpg", sheet, scanned))
			if err := os.WriteFile(file, page, 0o644); err != nil {
				t.Fatal(err)
			}
			want := (360 - scanned) % 360
			for _, first := range []int{0, want} {
				eng.calls = 0
				rotate, words, sure, err := Orient(eng, file, 0, first)
				if err != nil {
					t.Fatal(err)
				}
				plainCount, _ := Score(words)
				if rotate != want || !sure || plainCount < 100 {
					t.Errorf("sheet %d scanned at %d, first %d: rotate %d (sure %v, %d plain characters), want %d", sheet, scanned, first, rotate, sure, plainCount, want)
				}
				if first == want && eng.calls != 1 {
					t.Errorf("sheet %d scanned at %d, first %d: %d calls, want 1", sheet, scanned, first, eng.calls)
				}
			}
		}
	}

	// A blank page keeps its rotation.
	file := filepath.Join(dir, "blank.jpg")
	os.WriteFile(file, sim.BlankPage(200), 0o644)
	rotate, _, sure, err := Orient(eng, file, 180, 0)
	if err != nil {
		t.Fatal(err)
	}
	if rotate != 180 || sure {
		t.Errorf("blank page: rotate %d, sure %v, want 180 and not sure", rotate, sure)
	}
}
