package app

import (
	"bytes"
	"compress/zlib"
	"context"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"quickdocscan/internal/esci2"
	"quickdocscan/internal/imaging"
	"quickdocscan/internal/sim"
)

type testEnv struct {
	t      *testing.T
	a      *App
	dev    *sim.Device
	target string
}

func start(t *testing.T, ocr bool) *testEnv {
	t.Helper()
	root := t.TempDir()
	dirs := Dirs{Config: root, Data: root}
	cfg := DefaultConfig()
	cfg.TargetDir = filepath.Join(root, "target")
	cfg.Scan.DPI = 150
	cfg.OCR.Enabled = ocr
	cfg.Language = "de"
	dev := sim.New()
	dev.Blank = sim.BlankPage(150)
	logger := log.New(io.Discard, "", 0)
	if testing.Verbose() {
		logger = log.New(os.Stderr, "", log.Lmicroseconds)
	}
	a, err := New(dirs, cfg, logger, func(DeviceConfig) (esci2.Transport, error) { return dev, nil }, dev)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { a.Run(ctx); close(done) }()
	t.Cleanup(func() {
		cancel()
		<-done
		a.Close()
	})
	e := &testEnv{t: t, a: a, dev: dev, target: cfg.TargetDir}
	e.until("scanner ready", func() bool { return a.Device().State == "idle" })
	return e
}

func (e *testEnv) until(what string, cond func() bool) {
	e.t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			e.t.Fatalf("timeout: %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// settled waits until no document is in progress any more.
func (e *testEnv) settled(want int) []Doc {
	e.t.Helper()
	var docs []Doc
	e.until("documents done", func() bool {
		docs = e.a.Store().Snapshot(100)
		if len(docs) < want || e.a.Device().State != "idle" {
			return false
		}
		for _, d := range docs {
			if d.State == StateScanning || d.State == StateProcessing {
				return false
			}
		}
		return true
	})
	// Snapshot returns the newest first, the tests count in scan order.
	for i, j := 0, len(docs)-1; i < j; i, j = i+1, j-1 {
		docs[i], docs[j] = docs[j], docs[i]
	}
	return docs
}

var streamRe = regexp.MustCompile(`(?s)/FlateDecode /Length \d+ >>\nstream\n(.*?)\nendstream`)

// pdfText extracts the invisible text from the PDF.
func pdfText(t *testing.T, path string) (text string, pages int) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(b, []byte("%PDF-1.4")) || !bytes.HasSuffix(b, []byte("%%EOF\n")) {
		t.Fatalf("%s is not a complete PDF", path)
	}
	pages = bytes.Count(b, []byte("/Type /Page /Parent"))
	for _, m := range streamRe.FindAllSubmatch(b, -1) {
		r, err := zlib.NewReader(bytes.NewReader(m[1]))
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(r)
		for _, w := range regexp.MustCompile(`\((.*?) \) Tj`).FindAllSubmatch(raw, -1) {
			text += string(w[1]) + " "
		}
	}
	return text, pages
}

func kept(d Doc) int {
	n := 0
	for _, p := range d.Pages {
		if !p.Removed {
			n++
		}
	}
	return n
}

func TestStackBecomesTwoDocuments(t *testing.T) {
	e := start(t, false)
	e.dev.Load(sim.DemoStack(150)...)
	e.dev.Press("start")
	docs := e.settled(2)
	if len(docs) != 2 {
		t.Fatalf("%d documents, want 2", len(docs))
	}

	// Invoice: 2 sheets with a blank back, followed by the separator sheet.
	if n := len(docs[0].Pages); n != 6 || kept(docs[0]) != 2 {
		t.Errorf("document 1: %d pages, %d in the PDF", n, kept(docs[0]))
	}
	// Rental agreement: 1 sheet, printed on both sides.
	if n := len(docs[1].Pages); n != 2 || kept(docs[1]) != 2 {
		t.Errorf("document 2: %d pages, %d in the PDF", n, kept(docs[1]))
	}
	for i, d := range docs {
		for _, p := range d.Pages {
			t.Logf("document %d %s sheet %d back=%v ink=%.3f %% blank=%v", i+1, p.ID, p.Sheet, p.Back, p.Ink, p.Blank)
		}
		if d.State != StateSaved {
			t.Errorf("document %d: state %s (%s)", i+1, d.State, d.Error)
		}
		_, pages := pdfText(t, d.Path)
		if pages != kept(d) {
			t.Errorf("document %d: the PDF has %d pages, want %d", i+1, pages, kept(d))
		}
	}
	today := time.Now().Format("02012006")
	if docs[0].Name != "img"+today+"_0001" || docs[1].Name != "img"+today+"_0002" {
		t.Errorf("names: %q, %q", docs[0].Name, docs[1].Name)
	}
	if left, _ := filepath.Glob(filepath.Join(e.target, "*.tmp")); len(left) != 0 {
		t.Errorf("temporary files left in the target folder: %v", left)
	}
}

func TestEditing(t *testing.T) {
	e := start(t, false)
	e.dev.Load(sim.DemoStack(150)[:2]...) // only the invoice
	if err := e.a.RequestScan(); err != nil {
		t.Fatal(err)
	}
	docs := e.settled(1)
	if len(docs) != 1 || kept(docs[0]) != 2 {
		t.Fatalf("initial state: %d documents", len(docs))
	}
	id := docs[0].ID

	// Restoring a blank back: the PDF then has three pages.
	if err := e.a.SetRemoved(id, "p0002", false); err != nil {
		t.Fatal(err)
	}
	e.until("PDF with three pages", func() bool {
		d, _ := e.a.Store().Get(id)
		// The file cannot be opened while the service replaces it.
		b, err := os.ReadFile(d.Path)
		return err == nil && bytes.Count(b, []byte("/Type /Page /Parent")) == 3
	})

	// Rotating changes the page size in the PDF.
	if err := e.a.Rotate(id, "p0001", true); err != nil {
		t.Fatal(err)
	}
	e.until("rotated page", func() bool {
		d, _ := e.a.Store().Get(id)
		b, _ := os.ReadFile(d.Path)
		return d.Pages[0].Ready && bytes.Contains(b, []byte("/MediaBox [0 0 841.92 595.20]"))
	})

	// Renaming moves the file.
	old := docs[0].Path
	if err := e.a.Rename(id, `Invoice: Utilities?.pdf`); err != nil {
		t.Fatal(err)
	}
	d, _ := e.a.Store().Get(id)
	if d.Name != "Invoice Utilities" || filepath.Base(d.Path) != "Invoice Utilities.pdf" {
		t.Errorf("after renaming: %q, %q", d.Name, d.Path)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Errorf("the old file %s is still there", old)
	}

	// Splitting before sheet 2: two documents, two files.
	if err := e.a.Split(id, "p0003"); err != nil {
		t.Fatal(err)
	}
	e.until("two PDFs after the split", func() bool {
		all := e.a.Store().Snapshot(10)
		if len(all) != 2 {
			return false
		}
		for _, x := range all {
			if x.State != StateSaved {
				return false
			}
			if _, err := os.Stat(x.Path); err != nil {
				return false
			}
		}
		return true
	})
	all := e.a.Store().Snapshot(10)
	if len(all[0].Pages) != 2 || len(all[1].Pages) != 2 || all[1].ID != id {
		t.Errorf("after the split: %d and %d pages", len(all[1].Pages), len(all[0].Pages))
	}

	// Dropping all pages: the PDF is deleted, the pages stay.
	second := all[0]
	for _, p := range second.Pages {
		e.a.SetRemoved(second.ID, p.ID, true)
	}
	e.until("empty document", func() bool {
		x, _ := e.a.Store().Get(second.ID)
		return x.State == StateEmpty
	})
	if _, err := os.Stat(second.Path); !os.IsNotExist(err) {
		t.Errorf("the PDF of the empty document is still there")
	}

	// Deleting removes the PDF and the spool entry.
	d, _ = e.a.Store().Get(id)
	if err := e.a.Delete(id); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(d.Path); !os.IsNotExist(err) {
		t.Errorf("the PDF is still there after deleting")
	}
}

func TestEmptyFeederMakesNoDocument(t *testing.T) {
	e := start(t, false)
	e.dev.Press("start")
	e.until("notice", func() bool { return e.a.Notice().Seq > 0 })
	if n := e.a.Notice(); !strings.Contains(n.Text, "Kein Papier") {
		t.Errorf("notice: %q", n.Text)
	}
	if docs := e.a.Store().Snapshot(10); len(docs) != 0 {
		t.Errorf("%d documents without paper", len(docs))
	}
}

func TestStopKeepsScannedPages(t *testing.T) {
	e := start(t, false)
	e.dev.SheetDelay = 150 * time.Millisecond
	stack := sim.DemoStack(150)
	e.dev.Load(stack[0], stack[1], stack[3], stack[0], stack[1])
	e.dev.Press("start")
	e.until("first page", func() bool {
		d := e.a.Store().Snapshot(1)
		return len(d) == 1 && len(d[0].Pages) >= 1
	})
	e.a.StopScan()
	docs := e.settled(1)
	if n := len(docs[0].Pages); n == 0 || n >= 10 {
		t.Errorf("%d pages after the stop", n)
	}
	if docs[0].State != StateSaved {
		t.Errorf("state %s", docs[0].State)
	}
}

func TestOCRTextLayer(t *testing.T) {
	e := start(t, true)
	if e.a.ocr == nil {
		t.Skip("no text recognition on this system")
	}
	e.dev.Load(sim.DemoStack(150)[3]) // rental agreement, both sides
	e.dev.Press("start")
	docs := e.settled(1)
	text, pages := pdfText(t, docs[0].Path)
	if pages != 2 {
		t.Fatalf("%d pages", pages)
	}
	for _, want := range []string{"rental", "Garage", "landlord", "remote"} {
		if !strings.Contains(text, want) {
			t.Errorf("text %q is missing in the PDF. Recognised: %.300s", want, text)
		}
	}
}

func TestNextName(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 19, 8, 5, 0, 0, time.Local)
	if got := NextName("img{DD}{MM}{YYYY}_{NNNN}", dir, now, nil); got != "img19122026_0001" {
		t.Errorf("first name: %s", got)
	}
	os.WriteFile(filepath.Join(dir, "img19122026_0001.pdf"), nil, 0o644)
	taken := map[string]bool{"img19122026_0002": true}
	if got := NextName("img{DD}{MM}{YYYY}_{NNNN}", dir, now, taken); got != "img19122026_0003" {
		t.Errorf("third name: %s", got)
	}
	if got := NextName("Scan {YYYY}-{MM}-{DD}", dir, now, nil); got != "Scan 2026-12-19_0001" {
		t.Errorf("pattern without counter: %s", got)
	}
}

// Append mode: the second scan within the deadline appends its pages to
// the first document. After finishing, a new one starts.
func TestAppendMode(t *testing.T) {
	e := start(t, false)
	cfg := e.a.Config()
	cfg.Pages.AppendSeconds = 60
	cfg.Pages.SeparatorSheet = false
	if err := e.a.SetConfig(cfg); err != nil {
		t.Fatal(err)
	}
	stack := sim.DemoStack(150)

	e.dev.Load(stack[0])
	e.dev.Press("start")
	docs := e.settled(1)
	if kept(docs[0]) != 1 || docs[0].State != StateSaved {
		t.Fatalf("first pass: %d pages in the PDF, state %s", kept(docs[0]), docs[0].State)
	}
	first := docs[0]
	if dev := e.a.Device(); dev.AppendDoc != first.ID || dev.AppendUntil.IsZero() {
		t.Fatalf("document not open: %+v", dev)
	}

	// Second pass: same file, two pages, sheet 2.
	e.dev.Load(stack[1])
	e.dev.Press("start")
	e.until("second pass done", func() bool {
		d, _ := e.a.Store().Get(first.ID)
		return e.a.Device().State == "idle" && d.State == StateSaved && kept(d) == 2
	})
	docs = e.settled(1)
	if len(docs) != 1 {
		t.Fatalf("%d documents, want 1", len(docs))
	}
	d := docs[0]
	if d.Path != first.Path || d.Name != first.Name {
		t.Errorf("the file has changed: %q -> %q", first.Path, d.Path)
	}
	if last := d.Pages[len(d.Pages)-1]; last.Sheet != 2 {
		t.Errorf("the last page belongs to sheet %d, want 2", last.Sheet)
	}
	if _, pages := pdfText(t, d.Path); pages != 2 {
		t.Errorf("the PDF has %d pages, want 2", pages)
	}
	if files, _ := filepath.Glob(filepath.Join(e.target, "*.pdf")); len(files) != 1 {
		t.Errorf("%d PDFs in the target folder, want 1", len(files))
	}

	// The red button outside a scan finishes the document.
	e.dev.Press("stop")
	e.until("finished", func() bool { return e.a.Device().AppendDoc == "" })
	e.dev.Load(stack[3])
	e.dev.Press("start")
	if docs = e.settled(2); len(docs) != 2 {
		t.Fatalf("%d documents after finishing, want 2", len(docs))
	}
}

// The deadline expires by itself.
func TestAppendWindowExpires(t *testing.T) {
	e := start(t, false)
	cfg := e.a.Config()
	cfg.Pages.AppendSeconds = 1
	if err := e.a.SetConfig(cfg); err != nil {
		t.Fatal(err)
	}
	stack := sim.DemoStack(150)
	e.dev.Load(stack[0])
	e.dev.Press("start")
	e.settled(1)
	e.until("deadline expired", func() bool { return e.a.Device().AppendDoc == "" })
	e.dev.Load(stack[1])
	e.dev.Press("start")
	if docs := e.settled(2); len(docs) != 2 {
		t.Fatalf("%d documents after the deadline, want 2", len(docs))
	}
}

// Without append mode every scan makes a document of its own.
func TestNoAppendByDefault(t *testing.T) {
	e := start(t, false)
	stack := sim.DemoStack(150)
	e.dev.Load(stack[0])
	e.dev.Press("start")
	e.settled(1)
	if id := e.a.Device().AppendDoc; id != "" {
		t.Errorf("document %s is open although the mode is off", id)
	}
	e.dev.Load(stack[1])
	e.dev.Press("start")
	if docs := e.settled(2); len(docs) != 2 {
		t.Fatalf("%d documents, want 2", len(docs))
	}
}

// upsideDown returns the sheets turned by 180 degrees.
func upsideDown(t *testing.T, sheets ...sim.Sheet) []sim.Sheet {
	t.Helper()
	turn := func(page []byte) []byte {
		if page == nil {
			return nil
		}
		out, err := imaging.Turn(page, 180, 90)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	var out []sim.Sheet
	for _, s := range sheets {
		out = append(out, sim.Sheet{Front: turn(s.Front), Back: turn(s.Back)})
	}
	return out
}

// A stack that went in upside down comes out upright. Pages with too
// little text to decide follow the other side of their sheet or the rest
// of the document.
func TestAutoRotate(t *testing.T) {
	e := start(t, true)
	if e.a.ocr == nil {
		t.Skip("no text recognition on this system")
	}
	cfg := e.a.Config()
	cfg.Pages.SeparatorSheet = false
	if err := e.a.SetConfig(cfg); err != nil {
		t.Fatal(err)
	}
	demo := sim.DemoStack(150)
	short := sim.TextPage(150, "Enclosure", nil)
	e.dev.Load(upsideDown(t,
		demo[0], // text, blank back
		demo[3], // text on both sides
		sim.Sheet{Front: short, Back: demo[3].Back},       // short text, text on the back
		sim.Sheet{Front: short, Back: sim.BlankPage(150)}, // short text, blank back
	)...)
	e.dev.Press("start")
	docs := e.settled(1)
	if len(docs[0].Pages) != 8 {
		t.Fatalf("%d pages, want 8", len(docs[0].Pages))
	}
	for i, p := range docs[0].Pages {
		if p.Blank {
			continue
		}
		if p.Rotate != 180 || !p.Oriented {
			t.Errorf("page %d (sheet %d, back %v): rotate %d, oriented %v, want 180 and oriented", i+1, p.Sheet, p.Back, p.Rotate, p.Oriented)
		}
	}
	text, pages := pdfText(t, docs[0].Path)
	if pages != 6 {
		t.Errorf("%d pages in the PDF, want 6", pages)
	}
	for _, want := range []string{"Invoice", "rental", "landlord", "Enclosure"} {
		if !strings.Contains(text, want) {
			t.Errorf("text %q is missing in the PDF. Recognized: %.300s", want, text)
		}
	}
}

// Without the setting the pages keep the rotation of the scan.
func TestNoAutoRotate(t *testing.T) {
	e := start(t, true)
	if e.a.ocr == nil {
		t.Skip("no text recognition on this system")
	}
	cfg := e.a.Config()
	cfg.Pages.AutoRotate = false
	if err := e.a.SetConfig(cfg); err != nil {
		t.Fatal(err)
	}
	e.dev.Load(upsideDown(t, sim.DemoStack(150)[3])...)
	e.dev.Press("start")
	docs := e.settled(1)
	for i, p := range docs[0].Pages {
		if p.Rotate != 0 || p.Oriented {
			t.Errorf("page %d: rotate %d, oriented %v, want 0 and not oriented", i+1, p.Rotate, p.Oriented)
		}
	}
}
