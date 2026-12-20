// Package app is the service: it waits for the buttons on the scanner,
// feeds the stack, recognises text, drops blank pages, separates documents
// and writes the PDFs to the target folder.
package app

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"quickdocscan/internal/esci2"
	"quickdocscan/internal/i18n"
	"quickdocscan/internal/imaging"
	"quickdocscan/internal/ocr"
	"quickdocscan/internal/pdf"
	"quickdocscan/internal/sim"
)

// DeviceState is the state of the scanner as the interface shows it.
type DeviceState struct {
	State      string `json:"state"` // disconnected, idle, scanning
	Model      string `json:"model"`
	Serial     string `json:"serial"`
	Simulated  bool   `json:"simulated"`
	SimSheets  int    `json:"simSheets"`
	LastPacket string `json:"lastPacket"` // last button packet in hex
	Buttons    bool   `json:"buttons"`    // the buttons on the device are reported
	Shared     bool   `json:"shared"`     // the system passes the scan button to other software as well

	// Append mode: the next scan appends to AppendDoc. AppendUntil is the
	// deadline. The zero value means: open until the user finishes the
	// document.
	AppendDoc   string    `json:"appendDoc"`
	AppendUntil time.Time `json:"appendUntil"`
}

// Notice is a message to the user. App.Notice fills Text in the language
// that is effective at the time of the call.
type Notice struct {
	Seq   int       `json:"seq"`
	Level string    `json:"level"` // info, error
	Text  string    `json:"text"`
	Time  time.Time `json:"time"`

	msg i18n.Msg
}

// Opener opens the connection to the device.
type Opener func(cfg DeviceConfig) (esci2.Transport, error)

type App struct {
	dirs  Dirs
	log   *log.Logger
	texts *i18n.Bundle
	store *Store
	hub   *Hub
	ocr   ocr.Engine
	open  Opener
	sim   *sim.Device

	// ShowWindow opens the window when a scan starts.
	ShowWindow func()
	// Quit stops the service. The API offers this when it is set.
	Quit func()
	// TracePackets writes every protocol message to the log.
	TracePackets bool
	// ButtonShared reports whether the operating system passes the scan
	// button to other software as well. The service asks every twenty
	// seconds when it is set.
	ButtonShared func() bool
	// TakeButton makes the service the only receiver of the scan button.
	// The API offers this when it is set.
	TakeButton func() error

	mu      sync.Mutex
	cfg     Config
	dev     DeviceState
	notice  Notice
	cancel  context.CancelFunc // cancels the running scan
	waits   map[string]*sync.WaitGroup
	taken   map[string]bool // file names that are assigned but not yet written
	timers  map[string]*time.Timer
	scanReq chan struct{}

	scanDoc     string      // document the running scan adds pages to
	appendTimer *time.Timer // ends the append deadline
	appendGen   int         // number of the current append deadline

	sem chan struct{} // limits the number of pages processed at once
	// upright is the rotation of the last page whose rotation the text
	// settled.
	upright atomic.Int32
	writeMu sync.Mutex
}

func New(dirs Dirs, cfg Config, logger *log.Logger, open Opener, simulator *sim.Device) (*App, error) {
	a := &App{
		dirs: dirs, cfg: cfg, log: logger, open: open, sim: simulator,
		texts:   i18n.Default(),
		hub:     NewHub(),
		waits:   map[string]*sync.WaitGroup{},
		taken:   map[string]bool{},
		timers:  map[string]*time.Timer{},
		scanReq: make(chan struct{}, 1),
		sem:     make(chan struct{}, max(2, min(4, runtime.NumCPU()/2))),
		dev:     DeviceState{State: "disconnected", Simulated: simulator != nil},
	}
	st, err := OpenStore(dirs.Spool(), a.hub.Notify)
	if err != nil {
		return nil, err
	}
	a.store = st
	if cfg.OCR.Enabled {
		eng, err := ocr.New(dirs.Data, cfg.OCR.Language)
		if err != nil {
			logger.Printf("text recognition not available: %v", err)
		} else {
			a.ocr = eng
		}
	}
	if n := st.Expire(cfg.KeepDays); n > 0 {
		logger.Printf("%d old documents removed from the spool", n)
	}
	return a, nil
}

func (a *App) Close() {
	if a.ocr != nil {
		a.ocr.Close()
	}
}

func (a *App) Config() Config {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg
}

// SetConfig applies new settings and saves them.
func (a *App) SetConfig(cfg Config) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	if err := os.MkdirAll(cfg.TargetDir, 0o755); err != nil {
		return i18n.E("error.target.create", "dir", cfg.TargetDir, "error", err)
	}
	a.mu.Lock()
	// The interface does not change these values.
	cfg.Listen, cfg.Device = a.cfg.Listen, a.cfg.Device
	a.cfg = cfg
	a.mu.Unlock()
	if cfg.Pages.AppendSeconds == 0 {
		a.FinishAppend()
	}
	a.hub.Notify()
	return SaveConfig(a.dirs.ConfigFile(), cfg)
}

func (a *App) Device() DeviceState {
	a.mu.Lock()
	defer a.mu.Unlock()
	d := a.dev
	if a.sim != nil {
		d.SimSheets = a.sim.Loaded()
	}
	return d
}

// CheckButton asks ButtonShared and stores the answer in the device
// state. A change goes to the log and to the listeners.
func (a *App) CheckButton() {
	if a.ButtonShared == nil {
		return
	}
	shared := a.ButtonShared()
	a.mu.Lock()
	changed := a.dev.Shared != shared
	a.dev.Shared = shared
	a.mu.Unlock()
	if !changed {
		return
	}
	if shared {
		a.log.Printf("the system passes the scan button to other software as well")
	} else {
		a.log.Printf("the scan button goes to this program only")
	}
	a.hub.Notify()
}

func (a *App) Notice() Notice {
	a.mu.Lock()
	n := a.notice
	a.mu.Unlock()
	if n.Seq > 0 {
		n.Text = a.texts.Text(a.Lang(), n.msg)
	}
	return n
}

func (a *App) setDevice(fn func(d *DeviceState)) {
	a.mu.Lock()
	fn(&a.dev)
	a.mu.Unlock()
	a.hub.Notify()
}

// notify stores m as the current notice and writes it to the log in
// i18n.LogLang.
func (a *App) notify(level string, m i18n.Msg) {
	a.log.Printf("%s: %s", level, a.texts.Text(i18n.LogLang, m))
	a.mu.Lock()
	a.notice = Notice{Seq: a.notice.Seq + 1, Level: level, msg: m, Time: time.Now()}
	a.mu.Unlock()
	a.hub.Notify()
}

// ---------- Device ----------

// Run keeps the connection to the scanner until ctx ends.
func (a *App) Run(ctx context.Context) {
	if a.ButtonShared != nil {
		go func() {
			t := time.NewTicker(20 * time.Second)
			defer t.Stop()
			for {
				a.CheckButton()
				select {
				case <-ctx.Done():
					return
				case <-t.C:
				}
			}
		}()
	}
	go func() {
		t := time.NewTicker(6 * time.Hour)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				a.store.Expire(a.Config().KeepDays)
			}
		}
	}()
	for ctx.Err() == nil {
		t, err := a.open(a.Config().Device)
		if err != nil {
			a.mu.Lock()
			was := a.dev.State
			a.mu.Unlock()
			if was != "disconnected" {
				a.setDevice(func(d *DeviceState) { d.State = "disconnected" })
			}
			sleep(ctx, 1500*time.Millisecond)
			continue
		}
		err = a.serve(ctx, t)
		if err != nil && ctx.Err() == nil {
			a.log.Printf("connection to the scanner closed: %v", err)
		}
		if a.sim == nil {
			t.Close()
		}
		a.setDevice(func(d *DeviceState) { d.State = "disconnected" })
		sleep(ctx, time.Second)
	}
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

func lockRetry(ctx context.Context, sc *esci2.Scanner) error {
	var err error
	for try := 0; try < 20 && ctx.Err() == nil; try++ {
		if err = sc.Lock(); err == nil || !errors.Is(err, esci2.ErrBusy) {
			return err
		}
		// The device is waking up from sleep.
		sleep(ctx, 500*time.Millisecond)
	}
	return err
}

func (a *App) serve(ctx context.Context, t esci2.Transport) error {
	sc := esci2.New(t)
	if a.TracePackets {
		sc.Trace = func(dir string, b []byte) {
			if len(b) > 96 {
				a.log.Printf("%s %q… (%d bytes)", dir, b[:96], len(b))
			} else {
				a.log.Printf("%s %q", dir, b)
			}
		}
	}
	if err := lockRetry(ctx, sc); err != nil {
		return fmt.Errorf("the device does not answer: %w", err)
	}
	info, err := sc.Info()
	if err != nil {
		return err
	}
	caps, err := sc.Capabilities()
	if err != nil {
		return err
	}
	if err := sc.Unlock(); err != nil {
		return err
	}
	a.log.Printf("scanner connected: %s, firmware %s, serial number %s", info.Product, info.Version, info.Serial)
	a.setDevice(func(d *DeviceState) {
		d.State, d.Model, d.Serial, d.Buttons = "idle", info.Product, info.Serial, true
	})

	events := make(chan []byte, 16)
	ictx, stopReader := context.WithCancel(ctx)
	defer stopReader()
	readerErr := make(chan error, 1)
	startReader := func() {
		go func() {
			buf := make([]byte, 64)
			fails := 0
			for ictx.Err() == nil {
				n, err := t.ReadInterrupt(buf, time.Second)
				if errors.Is(err, esci2.ErrTimeout) {
					fails = 0
					continue
				}
				if err != nil {
					if fails++; fails >= 3 {
						readerErr <- err
						return
					}
					sleep(ictx, 300*time.Millisecond)
					continue
				}
				fails = 0
				if n > 0 {
					pkt := append([]byte(nil), buf[:n]...)
					select {
					case events <- pkt:
					default:
					}
				}
			}
		}()
	}
	startReader()

	// The device keeps button presses until someone fetches them. What
	// arrives in the first half second dates from before the start and
	// triggers no scan.
	// The simulator has no old button presses.
	if a.sim == nil {
		stale := time.After(500 * time.Millisecond)
	drain:
		for {
			select {
			case <-ctx.Done():
				return nil
			case pkt := <-events:
				a.log.Printf("stale button packet %s discarded", hex.EncodeToString(pkt))
			case <-stale:
				break drain
			}
		}
	}

	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-readerErr:
			// Checks whether only the event channel fails or the device
			// is gone.
			if lerr := lockRetry(ctx, sc); lerr != nil {
				return fmt.Errorf("the device is no longer reachable: %w", err)
			}
			if uerr := sc.Unlock(); uerr != nil {
				return uerr
			}
			a.log.Printf("button events not readable (%v), next attempt in 10 seconds", err)
			a.setDevice(func(d *DeviceState) { d.Buttons = false })
			time.AfterFunc(10*time.Second, func() {
				if ictx.Err() == nil {
					a.setDevice(func(d *DeviceState) { d.Buttons = true })
					startReader()
				}
			})
		case pkt := <-events:
			kind := a.classify(pkt)
			a.log.Printf("button packet %s (%s)", hex.EncodeToString(pkt), kind)
			switch kind {
			case "start":
				if err := a.runScan(ctx, sc, info, caps, events, "button on the device"); err != nil {
					return err
				}
			case "stop":
				// Outside a scan the red button finishes the open
				// document.
				a.FinishAppend()
			}
		case <-a.scanReq:
			if err := a.runScan(ctx, sc, info, caps, events, "interface"); err != nil {
				return err
			}
		}
	}
}

// classify sorts a button packet into start, stop or unknown.
func (a *App) classify(pkt []byte) string {
	h := hex.EncodeToString(pkt)
	a.setDevice(func(d *DeviceState) { d.LastPacket = h })
	cfg := a.Config().Device
	match := func(list []string) bool {
		for _, p := range list {
			p = strings.ToLower(strings.TrimSpace(p))
			if p != "" && strings.HasPrefix(h, p) {
				return true
			}
		}
		return false
	}
	switch {
	case match(cfg.StopPackets):
		return "stop"
	case len(cfg.StartPackets) == 0 || match(cfg.StartPackets):
		return "start"
	}
	return "unknown"
}

// RequestScan starts a scan from the interface.
func (a *App) RequestScan() error {
	if a.Device().State != "idle" {
		return i18n.E("error.scanner.busy")
	}
	select {
	case a.scanReq <- struct{}{}:
	default:
	}
	return nil
}

// StopScan cancels the running scan.
func (a *App) StopScan() {
	a.mu.Lock()
	c := a.cancel
	a.mu.Unlock()
	if c != nil {
		c()
	}
}

func (a *App) params() esci2.Params { return a.Config().Scan.Params() }

// ---------- Append mode ----------

// openAppend keeps a document open after the scan. The next scan appends
// its pages to it and starts no new document.
func (a *App) openAppend(docID string) {
	secs := a.Config().Pages.AppendSeconds
	if secs == 0 {
		return
	}
	a.mu.Lock()
	if a.appendTimer != nil {
		a.appendTimer.Stop()
		a.appendTimer = nil
	}
	a.appendGen++
	gen := a.appendGen
	a.dev.AppendDoc, a.dev.AppendUntil = docID, time.Time{}
	if secs > 0 {
		wait := time.Duration(secs) * time.Second
		a.dev.AppendUntil = time.Now().Add(wait)
		a.appendTimer = time.AfterFunc(wait, func() { a.closeAppend(gen) })
	}
	a.mu.Unlock()
	a.hub.Notify()
}

// FinishAppend finishes the open document. The next scan starts a new
// one.
func (a *App) FinishAppend() { a.closeAppend(0) }

// closeAppend ends the deadline. gen 0 ends any deadline, another value
// only the one with this number.
func (a *App) closeAppend(gen int) {
	a.mu.Lock()
	if a.dev.AppendDoc == "" || (gen != 0 && gen != a.appendGen) {
		a.mu.Unlock()
		return
	}
	if a.appendTimer != nil {
		a.appendTimer.Stop()
		a.appendTimer = nil
	}
	a.dev.AppendDoc, a.dev.AppendUntil = "", time.Time{}
	a.mu.Unlock()
	a.hub.Notify()
}

// takeAppend returns the document a new scan appends to, if one is open
// and has the same resolution.
func (a *App) takeAppend(dpi int) (Doc, bool) {
	a.mu.Lock()
	id, until := a.dev.AppendDoc, a.dev.AppendUntil
	a.mu.Unlock()
	if id == "" || (!until.IsZero() && time.Now().After(until)) {
		return Doc{}, false
	}
	d, ok := a.store.Get(id)
	if !ok || d.DPI != dpi {
		return Doc{}, false
	}
	return d, true
}

// moveAppend transfers the deadline to another document, for example to
// the last one after a split at a separator sheet.
func (a *App) moveAppend(from, to string) {
	a.mu.Lock()
	moved := a.dev.AppendDoc == from
	if moved {
		a.dev.AppendDoc = to
	}
	a.mu.Unlock()
	if moved {
		a.hub.Notify()
	}
}

func (a *App) scanning(docID string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.scanDoc == docID
}

// Params translates the settings into scan parameters.
func (c ScanConfig) Params() esci2.Params {
	p := esci2.Params{
		Duplex: c.Duplex, Mode: esci2.Color, DPI: c.DPI, JPEGQuality: c.JPEGQuality,
		WidthMM: c.PageWidthMM, HeightMM: c.PageHeightMM, Skew: c.Deskew,
	}
	if c.Color == "gray" {
		p.Mode = esci2.Gray
	}
	return p
}

// runScan feeds a stack. A returned error means: the connection is
// broken and has to be set up again.
func (a *App) runScan(ctx context.Context, sc *esci2.Scanner, info esci2.Info, caps esci2.Caps, events <-chan []byte, source string) error {
	began := time.Now()
	if err := lockRetry(ctx, sc); err != nil {
		a.notify("error", i18n.M("notice.scanner.silent"))
		return err
	}
	st, err := sc.Status()
	if err != nil {
		return err
	}
	if st.Err != nil {
		if st.Err.IsPaperEmpty() {
			a.notify("info", i18n.M("notice.paper.empty"))
		} else {
			a.notify("error", deviceMsg(st.Err))
		}
		return sc.Unlock()
	}

	cfg := a.Config()
	params := a.params()
	if !caps.Duplex {
		params.Duplex = false
	}
	// Append mode: if the last document is still open, the pages are
	// appended to it.
	sheet, appended := 0, false
	var docID string
	if prev, ok := a.takeAppend(params.DPI); ok {
		docID, appended = prev.ID, true
		for _, p := range prev.Pages {
			sheet = max(sheet, p.Sheet)
		}
		a.mu.Lock()
		// The finalize call of the first pass still waits for its
		// pages. The new pages get a group of their own.
		a.waits[docID] = &sync.WaitGroup{}
		a.scanDoc = docID
		a.mu.Unlock()
		a.store.Update(docID, func(d *Doc) error { d.State, d.Error = StateScanning, ""; return nil })
	} else {
		nd, err := a.store.NewDoc(params.DPI, StateScanning)
		if err != nil {
			a.notify("error", i18n.M("notice.spool", "error", err))
			return sc.Unlock()
		}
		docID = nd.ID
		a.mu.Lock()
		a.scanDoc = docID
		a.mu.Unlock()
	}
	a.closeAppend(0)
	doc := struct{ ID string }{docID}

	sctx, cancel := context.WithCancel(ctx)
	a.mu.Lock()
	a.cancel = cancel
	a.mu.Unlock()
	a.setDevice(func(d *DeviceState) { d.State = "scanning" })
	if cfg.ShowWindowOnScan && a.ShowWindow != nil && a.hub.Clients() == 0 {
		go a.ShowWindow()
	}

	// The stop button can also arrive as a packet of its own.
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-done:
				return
			case pkt := <-events:
				if a.classify(pkt) == "stop" {
					cancel()
				}
			}
		}
	}()

	count := 0
	var first time.Duration
	outcome, scanErr := sc.Scan(sctx, params, info, caps, func(p esci2.Page) {
		if count == 0 {
			first = time.Since(began)
		}
		count++
		if !p.Back {
			sheet++
		}
		esci2.FixJPEGHeight(p.JPEG, p.Height)
		w, h, _ := esci2.JPEGSize(p.JPEG)
		rot := 0
		if p.Back {
			rot = cfg.Scan.BackRotate
		}
		pg, err := a.store.AddPage(doc.ID, Page{Sheet: sheet, Back: p.Back, Width: w, Height: h, Rotate: rot}, p.JPEG)
		if err != nil {
			a.log.Printf("page not saved: %v", err)
			return
		}
		a.enqueue(doc.ID, pg.ID)
	})
	close(done)
	cancel()
	a.mu.Lock()
	a.cancel = nil
	a.mu.Unlock()

	unlockErr := sc.Unlock()
	a.setDevice(func(d *DeviceState) { d.State = "idle" })
	a.log.Printf("scan (%s): %d pages in %.1f s, first page after %.2f s",
		source, count, time.Since(began).Seconds(), first.Seconds())

	var devErr *esci2.DeviceError
	switch {
	case errors.As(scanErr, &devErr):
		a.notify("error", i18n.M("notice.scan.device", "error", deviceMsg(devErr)))
		scanErr = nil
	case scanErr != nil:
		a.notify("error", i18n.M("notice.scan.aborted", "error", scanErr))
	case outcome == esci2.Cancelled:
		a.notify("info", i18n.M("notice.scan.stopped"))
	}
	a.store.Update(doc.ID, func(d *Doc) error { d.State = StateProcessing; return nil })
	a.mu.Lock()
	a.scanDoc = ""
	a.mu.Unlock()
	// After a stop or a connection error the document is finished. After
	// a paper jam it stays open for more pages.
	if scanErr == nil && outcome != esci2.Cancelled && (count > 0 || appended) {
		a.openAppend(doc.ID)
	}
	go a.finalize(doc.ID, a.wait(doc.ID))
	if scanErr != nil {
		return scanErr
	}
	return unlockErr
}

// ---------- Pages ----------

func (a *App) wait(docID string) *sync.WaitGroup {
	a.mu.Lock()
	defer a.mu.Unlock()
	wg := a.waits[docID]
	if wg == nil {
		wg = &sync.WaitGroup{}
		a.waits[docID] = wg
	}
	return wg
}

// enqueue processes a page in the background: thumbnail, ink measurement,
// text recognition, blank page decision.
func (a *App) enqueue(docID, pageID string) {
	wg := a.wait(docID)
	wg.Add(1)
	go func() {
		defer wg.Done()
		a.sem <- struct{}{}
		defer func() { <-a.sem }()
		a.process(docID, pageID)
	}()
}

func (a *App) process(docID, pageID string) {
	cfg := a.Config()
	d, ok := a.store.Get(docID)
	if !ok {
		return
	}
	pg := d.page(pageID)
	if pg == nil {
		return
	}
	file := a.store.PageFile(docID, pageID)
	data, err := os.ReadFile(file)
	if err != nil {
		a.log.Printf("page %s/%s not readable: %v", docID, pageID, err)
		return
	}
	res, err := imaging.Analyze(data, pg.Rotate, 440)
	if err != nil {
		a.log.Printf("page %s/%s: %v", docID, pageID, err)
	}
	firstRun := !pg.Ready && pg.Version == 0
	rotate, oriented := pg.Rotate, pg.Oriented
	var words []pdf.Word
	if a.ocr != nil {
		// Only the first run on a page with ink looks for the upright
		// rotation.
		if firstRun && cfg.Pages.AutoRotate && res.Thumb != nil && res.Ink >= cfg.Pages.BlankInkPercent {
			var sure bool
			rotate, words, sure, err = ocr.Orient(a.ocr, file, pg.Rotate, int(a.upright.Load()))
			if sure {
				oriented = true
				a.upright.Store(int32(rotate))
			}
		} else {
			words, err = a.ocr.Recognize(file, pg.Rotate)
		}
		if err != nil {
			a.log.Printf("text recognition %s/%s: %v", docID, pageID, err)
			words = nil
		}
		// An empty result is stored as well. It replaces the word
		// positions from before a rotation.
		a.store.SaveWords(docID, pageID, words)
	}
	if res.Thumb != nil {
		if rotate != pg.Rotate {
			if turned, err := imaging.Turn(res.Thumb, rotate-pg.Rotate, 82); err == nil {
				res.Thumb = turned
			} else {
				a.log.Printf("page %s/%s: %v", docID, pageID, err)
				rotate = pg.Rotate
			}
		}
		os.WriteFile(a.store.ThumbFile(docID, pageID), res.Thumb, 0o644)
	}
	letters := 0
	for _, w := range words {
		letters += len([]rune(w.Text))
	}
	// A page is blank only if it carries almost no ink AND the text
	// recognition finds nothing. Without text recognition the ink alone
	// decides.
	blank := res.Thumb != nil && res.Ink < cfg.Pages.BlankInkPercent && letters < 3
	a.store.Update(docID, func(d *Doc) error {
		p := d.page(pageID)
		if p == nil {
			return nil
		}
		// A rotation that changed during processing stays as it is.
		if p.Rotate == pg.Rotate {
			p.Rotate, p.Oriented = rotate, oriented
		}
		p.Ready, p.Ink, p.Words, p.Blank = true, res.Ink, len(words), blank
		p.Version++
		// Only the first run decides whether the page is dropped. Later
		// runs keep what the user has set.
		if firstRun && blank && cfg.Pages.DropBlank {
			p.Removed = true
		}
		return nil
	})
}

// finalize runs after the scan: it waits until all pages are processed,
// splits at separator sheets and writes the PDFs.
func (a *App) finalize(docID string, pages *sync.WaitGroup) {
	pages.Wait()
	if a.scanning(docID) {
		// Another pass is appending pages. It finalizes the document
		// itself.
		return
	}

	if a.Config().Pages.AutoRotate && a.alignPages(docID) {
		a.wait(docID).Wait()
		if a.scanning(docID) {
			return
		}
	}

	ids := []string{docID}
	if a.Config().Pages.SeparatorSheet {
		ids = a.splitAtSeparators(docID)
	}
	if last := ids[len(ids)-1]; last != docID {
		a.moveAppend(docID, last)
	}
	for _, id := range ids {
		a.writeDoc(id)
	}
}

// alignPages settles the rotation of the pages with ink whose text did
// not settle it. Such a page takes the rotation of the other side of its
// sheet if that is settled, otherwise the most frequent rotation among
// the settled pages of the document. Without a settled page nothing
// changes. Pages with a new rotation are queued for processing; the
// result reports whether there are any.
func (a *App) alignPages(docID string) bool {
	var turned []string
	a.store.Update(docID, func(d *Doc) error {
		sheet := map[int]int{}
		count := map[int]int{}
		for _, p := range d.Pages {
			if p.Oriented {
				sheet[p.Sheet] = p.Rotate
				count[p.Rotate]++
			}
		}
		if len(count) == 0 {
			return nil
		}
		usual := -1
		for _, r := range []int{0, 90, 180, 270} {
			if count[r] > 0 && (usual < 0 || count[r] > count[usual]) {
				usual = r
			}
		}
		for _, p := range d.Pages {
			if p.Oriented || p.Blank || !p.Ready {
				continue
			}
			target, ok := sheet[p.Sheet]
			if !ok {
				target = usual
			}
			p.Oriented = true
			if p.Rotate != target {
				p.Rotate = target
				p.Ready = false
				turned = append(turned, p.ID)
			}
		}
		return nil
	})
	for _, id := range turned {
		a.enqueue(docID, id)
	}
	return len(turned) > 0
}

// splitAtSeparators splits a document at sheets that are blank on all
// sides. The separator sheet itself stays with the front document as a
// dropped page.
func (a *App) splitAtSeparators(docID string) []string {
	ids := []string{docID}
	cur := docID
	for {
		d, ok := a.store.Get(cur)
		if !ok {
			return ids
		}
		blankSheet := map[int]bool{}
		for _, p := range d.Pages {
			if _, seen := blankSheet[p.Sheet]; !seen {
				blankSheet[p.Sheet] = true
			}
			if !p.Blank {
				blankSheet[p.Sheet] = false
			}
		}
		cut := -1
		content := false
		for i, p := range d.Pages {
			if blankSheet[p.Sheet] {
				continue
			}
			// First page with content after a separator sheet that
			// itself follows content.
			if content && i > 0 && blankSheet[d.Pages[i-1].Sheet] {
				cut = i
				break
			}
			content = true
		}
		if cut < 0 {
			return ids
		}
		nd, err := a.store.MovePages(cur, cut)
		if err != nil {
			a.log.Printf("splitting %s: %v", cur, err)
			return ids
		}
		ids = append(ids, nd.ID)
		cur = nd.ID
	}
}

// writeDoc rewrites the PDF of a document.
func (a *App) writeDoc(docID string) {
	a.writeMu.Lock()
	defer a.writeMu.Unlock()
	cfg := a.Config()
	d, ok := a.store.Get(docID)
	if !ok {
		return
	}
	fail := func(err error) {
		a.notify("error", i18n.M("notice.pdf.failed", "error", err))
		a.store.Update(docID, func(d *Doc) error {
			d.State, d.Error, d.ErrMsg = StateError, err.Error(), a.texts.Stored(err)
			return nil
		})
	}

	var pages []pdf.Page
	for _, p := range d.Pages {
		if p.Removed {
			continue
		}
		data, err := os.ReadFile(a.store.PageFile(docID, p.ID))
		if err != nil {
			fail(err)
			return
		}
		pages = append(pages, pdf.Page{JPEG: data, DPI: d.DPI, Rotate: p.Rotate, Words: a.store.LoadWords(docID, p.ID)})
	}

	if len(pages) == 0 {
		// Nothing left: a PDF written earlier is deleted.
		if d.Path != "" {
			os.Remove(d.Path)
		}
		a.store.Update(docID, func(d *Doc) error {
			d.State, d.Path, d.Bytes, d.Error = StateEmpty, "", 0, ""
			return nil
		})
		return
	}

	if err := os.MkdirAll(cfg.TargetDir, 0o755); err != nil {
		fail(err)
		return
	}
	name, path := d.Name, d.Path
	if path == "" {
		a.mu.Lock()
		if name == "" {
			name = NextName(cfg.NamePattern, cfg.TargetDir, d.Created, a.taken)
		}
		a.taken[strings.ToLower(name)] = true
		a.mu.Unlock()
		defer func() {
			a.mu.Lock()
			delete(a.taken, strings.ToLower(name))
			a.mu.Unlock()
		}()
		path = filepath.Join(cfg.TargetDir, name+".pdf")
	}

	var buf bytes.Buffer
	if err := pdf.Write(&buf, pages, pdf.Meta{Title: name, Created: d.Created}); err != nil {
		fail(err)
		return
	}
	// Writes the complete file under a .tmp name, which OneDrive does not
	// upload, then renames it.
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0o644); err != nil {
		fail(err)
		return
	}
	// Replacing fails while another program has the old PDF open. OneDrive
	// and virus scanners release it within moments, a PDF viewer holds it
	// longer. Rename is retried for two seconds.
	var renameErr error
	for try := 0; try < 10; try++ {
		if renameErr = os.Rename(tmp, path); renameErr == nil {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if renameErr != nil {
		os.Remove(tmp)
		fail(i18n.E("error.pdf.locked", "file", filepath.Base(path)))
		return
	}
	a.store.Update(docID, func(d *Doc) error {
		d.Name, d.Path, d.Bytes, d.Error = name, path, int64(buf.Len()), ""
		// While the next pass is running, the state stays as it is.
		if d.State != StateScanning {
			d.State = StateSaved
		}
		return nil
	})
	a.log.Printf("PDF written: %s (%d pages, %d kB)", path, len(pages), buf.Len()/1024)
}

// scheduleWrite rewrites the PDF shortly after the last change.
func (a *App) scheduleWrite(docID string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if t := a.timers[docID]; t != nil {
		t.Stop()
	}
	a.timers[docID] = time.AfterFunc(350*time.Millisecond, func() {
		a.wait(docID).Wait()
		a.writeDoc(docID)
	})
}
