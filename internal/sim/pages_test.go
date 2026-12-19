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
		t.Fatalf("%d sheets", len(stack))
	}
	for i, sh := range stack {
		for _, img := range [][]byte{sh.Front, sh.Back} {
			w, h, c := esci2.JPEGSize(img)
			if w != 1240 || h != 1754 || c != 3 {
				t.Errorf("sheet %d: %d x %d, %d channels", i, w, h, c)
			}
		}
	}
	// QUICKDOCSCAN_DUMP=<dir> writes the pages at 300 dpi for inspection.
	if dir := os.Getenv("QUICKDOCSCAN_DUMP"); dir != "" {
		for i, sh := range DemoStack(300) {
			os.WriteFile(filepath.Join(dir, fmt.Sprintf("sheet%d-a.jpg", i+1)), sh.Front, 0o644)
			os.WriteFile(filepath.Join(dir, fmt.Sprintf("sheet%d-b.jpg", i+1)), sh.Back, 0o644)
		}
	}
}
