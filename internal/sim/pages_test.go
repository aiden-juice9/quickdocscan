package sim

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"quickdocscan/internal/esci2"
)

func TestDemoStack(t *testing.T) {
	stack := DemoStack(150)
	if len(stack) != 4 {
		t.Fatalf("%d Blätter", len(stack))
	}
	for i, sh := range stack {
		for _, img := range [][]byte{sh.Front, sh.Back} {
			w, h, c := esci2.JPEGSize(img)
			if w != 1240 || h != 1754 || c != 3 {
				t.Errorf("Blatt %d: %d x %d, %d Kanäle", i, w, h, c)
			}
		}
	}
	// QUICKDOCSCAN_DUMP=<Ordner> legt die Seiten in 300 dpi zum Ansehen ab.
	if dir := os.Getenv("QUICKDOCSCAN_DUMP"); dir != "" {
		for i, sh := range DemoStack(300) {
			os.WriteFile(filepath.Join(dir, fmt.Sprintf("blatt%d-a.jpg", i+1)), sh.Front, 0o644)
			os.WriteFile(filepath.Join(dir, fmt.Sprintf("blatt%d-b.jpg", i+1)), sh.Back, 0o644)
		}
	}
}
