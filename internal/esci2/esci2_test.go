package esci2_test

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"strings"
	"testing"
	"time"

	"quickdocscan/internal/esci2"
	"quickdocscan/internal/sim"
)

func testJPEG(t testing.TB, w, h int, shade uint8) []byte {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = shade
	}
	img.SetGray(w/2, h/2, color.Gray{Y: 0})
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func open(t *testing.T, d *sim.Device) (*esci2.Scanner, esci2.Info, esci2.Caps) {
	t.Helper()
	s := esci2.New(d)
	s.IOTimeout = 2 * time.Second
	if err := s.Lock(); err != nil {
		t.Fatal(err)
	}
	info, err := s.Info()
	if err != nil {
		t.Fatal(err)
	}
	caps, err := s.Capabilities()
	if err != nil {
		t.Fatal(err)
	}
	return s, info, caps
}

var a4 = esci2.Params{Duplex: true, Mode: esci2.Color, DPI: 300, JPEGQuality: 90, WidthMM: 210, HeightMM: 297, Skew: true}

func TestInfoAndCaps(t *testing.T) {
	_, info, caps := open(t, sim.New())
	if info.Product != "DS-410" || info.Serial != "SIM000000001" {
		t.Errorf("Info = %+v", info)
	}
	if !info.Duplex || info.Alignment != "CNTR" || info.MaxWidth != 850 || info.MaxHeight != 12000 {
		t.Errorf("Einzug falsch gelesen: %+v", info)
	}
	if !caps.Duplex || !caps.Skew || !caps.JPEG || caps.MinDPI != 50 || caps.MaxDPI != 600 {
		t.Errorf("Caps = %+v", caps)
	}
}

func TestScanDuplexStack(t *testing.T) {
	d := sim.New()
	d.ChunkSize = 700 // forces several blocks per page
	d.Blank = testJPEG(t, 64, 96, 250)
	fronts := [][]byte{testJPEG(t, 64, 96, 10), testJPEG(t, 64, 96, 60), testJPEG(t, 64, 96, 120)}
	back := testJPEG(t, 64, 96, 200)
	d.Load(sim.Sheet{Front: fronts[0]}, sim.Sheet{Front: fronts[1], Back: back}, sim.Sheet{Front: fronts[2]})

	s, info, caps := open(t, d)
	var pages []esci2.Page
	out, err := s.Scan(context.Background(), a4, info, caps, func(p esci2.Page) { pages = append(pages, p) })
	if err != nil || out != esci2.Finished {
		t.Fatalf("Scan = %v, %v", out, err)
	}
	if len(pages) != 6 {
		t.Fatalf("%d Seiten statt 6", len(pages))
	}
	want := [][]byte{fronts[0], d.Blank, fronts[1], back, fronts[2], d.Blank}
	for i, p := range pages {
		if p.Back != (i%2 == 1) {
			t.Errorf("Seite %d: Back = %v", i, p.Back)
		}
		if !bytes.Equal(p.JPEG, want[i]) {
			t.Errorf("Seite %d: Bilddaten weichen ab (%d statt %d Byte)", i, len(p.JPEG), len(want[i]))
		}
		if p.Width != 64 || p.Height != 96 {
			t.Errorf("Seite %d: %dx%d", i, p.Width, p.Height)
		}
	}
	if err := s.Unlock(); err != nil {
		t.Fatal(err)
	}
	// Second stack right after the first, without a restart.
	d.Load(sim.Sheet{Front: fronts[0]})
	if err := s.Lock(); err != nil {
		t.Fatal(err)
	}
	pages = nil
	if out, err = s.Scan(context.Background(), a4, info, caps, func(p esci2.Page) { pages = append(pages, p) }); err != nil || len(pages) != 2 {
		t.Fatalf("zweiter Stapel: %v, %v, %d Seiten", out, err, len(pages))
	}
}

// TestBackFinishesBeforeFront checks that the front side is delivered
// first when the smaller back side completes its transfer earlier.
func TestBackFinishesBeforeFront(t *testing.T) {
	d := sim.New()
	big := testJPEG(t, 400, 600, 90)
	small := testJPEG(t, 16, 16, 250)
	d.ChunkSize = len(small) + 10
	if len(big) < 3*d.ChunkSize {
		t.Fatalf("Testbild zu klein: %d Byte", len(big))
	}
	d.Load(sim.Sheet{Front: big, Back: small}, sim.Sheet{Front: big, Back: small})
	s, info, caps := open(t, d)
	var order []bool
	if _, err := s.Scan(context.Background(), a4, info, caps, func(p esci2.Page) {
		order = append(order, p.Back)
		if want := map[bool][]byte{false: big, true: small}[p.Back]; !bytes.Equal(p.JPEG, want) {
			t.Errorf("Seite %d: falsche Bilddaten", len(order))
		}
	}); err != nil {
		t.Fatal(err)
	}
	if len(order) != 4 || order[0] || !order[1] || order[2] || !order[3] {
		t.Fatalf("Reihenfolge (true = Rückseite): %v", order)
	}
}

func TestScanSimplex(t *testing.T) {
	d := sim.New()
	d.Load(sim.Sheet{Front: testJPEG(t, 32, 32, 0)}, sim.Sheet{Front: testJPEG(t, 32, 32, 9)})
	s, info, caps := open(t, d)
	p := a4
	p.Duplex = false
	n := 0
	if _, err := s.Scan(context.Background(), p, info, caps, func(esci2.Page) { n++ }); err != nil || n != 2 {
		t.Fatalf("%d Seiten, %v", n, err)
	}
}

func TestStopButtonCancels(t *testing.T) {
	d := sim.New()
	d.ChunkSize = 300
	img := testJPEG(t, 64, 96, 30)
	d.Load(sim.Sheet{Front: img}, sim.Sheet{Front: img}, sim.Sheet{Front: img})
	s, info, caps := open(t, d)
	n := 0
	out, err := s.Scan(context.Background(), a4, info, caps, func(esci2.Page) {
		n++
		if n == 2 {
			d.Press("stop")
		}
	})
	if err != nil || out != esci2.Cancelled {
		t.Fatalf("Scan = %v, %v", out, err)
	}
	if n < 2 || n >= 6 {
		t.Errorf("%d Seiten vor dem Stopp", n)
	}
}

func TestContextCancels(t *testing.T) {
	d := sim.New()
	img := testJPEG(t, 64, 96, 30)
	d.Load(sim.Sheet{Front: img}, sim.Sheet{Front: img})
	s, info, caps := open(t, d)
	ctx, stop := context.WithCancel(context.Background())
	out, err := s.Scan(ctx, a4, info, caps, func(esci2.Page) { stop() })
	if err != nil || out != esci2.Cancelled {
		t.Fatalf("Scan = %v, %v", out, err)
	}
}

func TestEmptyFeeder(t *testing.T) {
	d := sim.New()
	s, info, caps := open(t, d)
	st, err := s.Status()
	if err != nil || st.PaperLoaded() {
		t.Fatalf("Status = %+v, %v", st, err)
	}
	n := 0
	out, err := s.Scan(context.Background(), a4, info, caps, func(esci2.Page) { n++ })
	if err != nil || out != esci2.Finished || n != 0 {
		t.Fatalf("Scan = %v, %v, %d Seiten", out, err, n)
	}
}

func TestParameterBlock(t *testing.T) {
	d := sim.New()
	d.Load(sim.Sheet{Front: testJPEG(t, 8, 8, 0)})
	s, info, caps := open(t, d)
	if _, err := s.Scan(context.Background(), a4, info, caps, func(esci2.Page) {}); err != nil {
		t.Fatal(err)
	}
	got := string(d.LastParams)
	// A4 at 300 dpi: 2480 x 3508 pixels, centered in 8.5 inches (2550 pixels).
	for _, want := range []string{
		"#ADFDPLXSKEW", "#COLC024", "#FMTJPG #JPGd090", "#GMMUG18",
		"#RSMd300#RSSd300", "#BSZi1048576",
		"#ACQi0000035i0000000i0002480i0003508",
		"#GMTRED h100", "#GMTGRN h100", "#GMTBLU h100", "#CMXUM08h009",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("Parameterblock enthält %q nicht", want)
		}
	}
	if len(d.LastParams)%4 != 0 {
		t.Errorf("Parameterblock ist %d Byte lang, kein Vielfaches von 4", len(d.LastParams))
	}
}

func TestFixJPEGHeight(t *testing.T) {
	img := testJPEG(t, 40, 100, 80)
	if w, h, c := esci2.JPEGSize(img); w != 40 || h != 100 || c != 1 {
		t.Fatalf("JPEGSize = %d x %d, %d Kanäle", w, h, c)
	}
	if esci2.FixJPEGHeight(img, 120) {
		t.Error("Höhe darf nicht wachsen")
	}
	if !esci2.FixJPEGHeight(img, 64) {
		t.Fatal("Höhe nicht gekürzt")
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(img))
	if err != nil || cfg.Height != 64 || cfg.Width != 40 {
		t.Fatalf("nach dem Kürzen: %+v, %v", cfg, err)
	}
	if _, err := jpeg.Decode(bytes.NewReader(img)); err != nil {
		t.Fatalf("gekürztes JPEG nicht lesbar: %v", err)
	}
}

// TestBusyAfterScan checks that a session ends without error and the next
// scan runs right away while the device answers nrdBUSY after the last
// sheet. The DS-410 answers FIN that way too.
func TestBusyAfterScan(t *testing.T) {
	dev := sim.New()
	dev.BusyAfterScan = 700 * time.Millisecond
	sc := esci2.New(dev)
	for round := 1; round <= 2; round++ {
		dev.Load(sim.Sheet{Front: sim.BlankPage(75)})
		if err := sc.Lock(); err != nil {
			t.Fatalf("Runde %d: Lock: %v", round, err)
		}
		info, err := sc.Info()
		if err != nil {
			t.Fatalf("Runde %d: INFO: %v", round, err)
		}
		caps, _ := sc.Capabilities()
		pages := 0
		p := esci2.Params{Duplex: true, Mode: esci2.Color, DPI: 75, JPEGQuality: 80, WidthMM: 210, HeightMM: 297}
		if _, err := sc.Scan(context.Background(), p, info, caps, func(esci2.Page) { pages++ }); err != nil {
			t.Fatalf("Runde %d: Scan: %v", round, err)
		}
		if pages != 2 {
			t.Errorf("Runde %d: %d Seiten", round, pages)
		}
		if err := sc.Unlock(); err != nil {
			t.Fatalf("Runde %d: FIN direkt nach dem Scan: %v", round, err)
		}
	}
}

// TestLockRecoversStaleSession checks that a new Scanner can lock a
// device that is still in ESC/I-2 mode from a session that was never
// ended and has already received stray FS X bytes.
func TestLockRecoversStaleSession(t *testing.T) {
	dev := sim.New()
	old := esci2.New(dev)
	if err := old.Lock(); err != nil {
		t.Fatal(err)
	}
	// The old session stays open and stray bytes are pending.
	dev.Write([]byte{0x1C, 'X'})
	dev.Write([]byte{0x1C, 'X'})

	sc := esci2.New(dev)
	if err := sc.Lock(); err != nil {
		t.Fatalf("Lock nach verwaister Sitzung: %v", err)
	}
	if _, err := sc.Info(); err != nil {
		t.Fatalf("INFO nach dem Neuaufsetzen: %v", err)
	}
	if err := sc.Unlock(); err != nil {
		t.Fatal(err)
	}
}
