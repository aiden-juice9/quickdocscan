// Package app ist der Dienst: Er wartet auf Tasten am Scanner, zieht den
// Stapel ein, erkennt Text, sortiert leere Seiten aus, trennt Dokumente
// und schreibt die PDFs in den Zielordner.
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

// DeviceState ist der Zustand des Scanners, wie ihn die Oberfläche zeigt.
type DeviceState struct {
	State      string `json:"state"` // disconnected, idle, scanning
	Model      string `json:"model"`
	Serial     string `json:"serial"`
	Simulated  bool   `json:"simulated"`
	SimSheets  int    `json:"simSheets"`
	LastPacket string `json:"lastPacket"` // letztes Tastenpaket in Hex
	Buttons    bool   `json:"buttons"`    // Tasten am Gerät werden gemeldet

	// Nachlege-Modus: An AppendDoc hängt der nächste Scan an. AppendUntil
	// ist das Ende der Frist. Der Nullwert heißt: offen, bis der Nutzer
	// abschließt.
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

// Opener stellt die Verbindung zum Gerät her.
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

	// ShowWindow öffnet das Fenster, wenn ein Scan beginnt.
	ShowWindow func()
	// Quit beendet den Dienst. Die Schnittstelle bietet das an, wenn es
	// gesetzt ist.
	Quit func()
	// TracePackets schreibt jede Protokollnachricht ins Protokoll.
	TracePackets bool

	mu      sync.Mutex
	cfg     Config
	dev     DeviceState
	notice  Notice
	cancel  context.CancelFunc // bricht den laufenden Scan ab
	waits   map[string]*sync.WaitGroup
	taken   map[string]bool // vergebene, noch nicht geschriebene Dateinamen
	timers  map[string]*time.Timer
	scanReq chan struct{}

	scanDoc     string      // Dokument, in das gerade gescannt wird
	appendTimer *time.Timer // beendet die Frist zum Nachlegen
	appendGen   int         // zählt die Fristen, damit ein alter Timer nichts schließt

	sem chan struct{} // begrenzt die gleichzeitige Seitenverarbeitung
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
			logger.Printf("Texterkennung nicht verfügbar: %v", err)
		} else {
			a.ocr = eng
		}
	}
	if n := st.Expire(cfg.KeepDays); n > 0 {
		logger.Printf("%d alte Dokumente aus dem Spool entfernt", n)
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

// SetConfig übernimmt neue Einstellungen und speichert sie.
func (a *App) SetConfig(cfg Config) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	if err := os.MkdirAll(cfg.TargetDir, 0o755); err != nil {
		return i18n.E("error.target.create", "dir", cfg.TargetDir, "error", err)
	}
	a.mu.Lock()
	// Diese Werte ändert die Oberfläche nicht.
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

// ---------- Gerät ----------

// Run hält die Verbindung zum Scanner, bis ctx endet.
func (a *App) Run(ctx context.Context) {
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
			a.log.Printf("Verbindung zum Scanner beendet: %v", err)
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
		// Das Gerät wacht aus dem Ruhezustand auf.
		sleep(ctx, 500*time.Millisecond)
	}
	return err
}

func (a *App) serve(ctx context.Context, t esci2.Transport) error {
	sc := esci2.New(t)
	if a.TracePackets {
		sc.Trace = func(dir string, b []byte) {
			if len(b) > 96 {
				a.log.Printf("%s %q… (%d Byte)", dir, b[:96], len(b))
			} else {
				a.log.Printf("%s %q", dir, b)
			}
		}
	}
	if err := lockRetry(ctx, sc); err != nil {
		return fmt.Errorf("Gerät antwortet nicht: %w", err)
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
	a.log.Printf("Scanner verbunden: %s, Firmware %s, Seriennummer %s", info.Product, info.Version, info.Serial)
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

	// Das Gerät hebt Tastendrücke auf, solange niemand sie abholt. Was
	// in der ersten halben Sekunde kommt, stammt aus der Zeit vor dem
	// Start und löst keinen Scan aus.
	// Der Simulator kennt keine alten Tastendrücke.
	if a.sim == nil {
		stale := time.After(500 * time.Millisecond)
	drain:
		for {
			select {
			case <-ctx.Done():
				return nil
			case pkt := <-events:
				a.log.Printf("Altes Tastenpaket %s verworfen", hex.EncodeToString(pkt))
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
			// Ist nur der Ereigniskanal gestört oder das Gerät weg?
			if lerr := lockRetry(ctx, sc); lerr != nil {
				return fmt.Errorf("Gerät nicht mehr erreichbar: %w", err)
			}
			if uerr := sc.Unlock(); uerr != nil {
				return uerr
			}
			a.log.Printf("Tastenereignisse nicht lesbar (%v), neuer Versuch in 10 Sekunden", err)
			a.setDevice(func(d *DeviceState) { d.Buttons = false })
			time.AfterFunc(10*time.Second, func() {
				if ictx.Err() == nil {
					a.setDevice(func(d *DeviceState) { d.Buttons = true })
					startReader()
				}
			})
		case pkt := <-events:
			kind := a.classify(pkt)
			a.log.Printf("Tastenpaket %s (%s)", hex.EncodeToString(pkt), kind)
			switch kind {
			case "start":
				if err := a.runScan(ctx, sc, info, caps, events, "Taste am Gerät"); err != nil {
					return err
				}
			case "stop":
				// Außerhalb eines Scans schließt die rote Taste das
				// offene Dokument ab.
				a.FinishAppend()
			}
		case <-a.scanReq:
			if err := a.runScan(ctx, sc, info, caps, events, "Oberfläche"); err != nil {
				return err
			}
		}
	}
}

// classify ordnet ein Tastenpaket ein: start, stop oder unknown.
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

// RequestScan startet einen Scan aus der Oberfläche.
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

// StopScan bricht den laufenden Scan ab.
func (a *App) StopScan() {
	a.mu.Lock()
	c := a.cancel
	a.mu.Unlock()
	if c != nil {
		c()
	}
}

func (a *App) params() esci2.Params { return a.Config().Scan.Params() }

// ---------- Nachlegen ----------

// openAppend hält ein Dokument nach dem Scan offen. Der nächste Scan
// hängt seine Seiten daran an, statt ein neues Dokument zu beginnen.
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

// FinishAppend schließt das offene Dokument ab. Der nächste Scan beginnt
// ein neues.
func (a *App) FinishAppend() { a.closeAppend(0) }

// closeAppend beendet die Frist. gen 0 beendet jede, sonst nur die mit
// dieser Nummer.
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

// takeAppend liefert das Dokument, an das ein neuer Scan anhängt, wenn
// eins offen ist und zur Auflösung passt.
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

// moveAppend überträgt die Frist auf ein anderes Dokument, zum Beispiel
// auf das letzte nach dem Teilen an einem Trennblatt.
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

// Params übersetzt die Einstellungen in Scanparameter.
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

// runScan zieht einen Stapel ein. Ein Rückgabefehler heißt: Die
// Verbindung ist gestört und muss neu aufgebaut werden.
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
	// Nachlege-Modus: Ist das letzte Dokument noch offen, kommen die
	// Seiten dort hinten dran.
	sheet, appended := 0, false
	var docID string
	if prev, ok := a.takeAppend(params.DPI); ok {
		docID, appended = prev.ID, true
		for _, p := range prev.Pages {
			sheet = max(sheet, p.Sheet)
		}
		a.mu.Lock()
		// Auf die Seiten des ersten Durchgangs wartet noch dessen
		// Abschluss. Die neuen bekommen eine eigene Gruppe.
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

	// Die Stopp-Taste kann auch als eigenes Paket kommen.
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
			a.log.Printf("Seite nicht gespeichert: %v", err)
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
	a.log.Printf("Scan (%s): %d Seiten in %.1f s, erste Seite nach %.2f s",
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
	// Nach einem Stopp oder einem Verbindungsfehler ist das Dokument
	// abgeschlossen. Nach einem Papierstau kann es weitergehen.
	if scanErr == nil && outcome != esci2.Cancelled && (count > 0 || appended) {
		a.openAppend(doc.ID)
	}
	go a.finalize(doc.ID, a.wait(doc.ID))
	if scanErr != nil {
		return scanErr
	}
	return unlockErr
}

// ---------- Seiten ----------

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

// enqueue verarbeitet eine Seite im Hintergrund: Vorschau, Tintenmessung,
// Texterkennung, Leerseiten-Entscheidung.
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
		a.log.Printf("Seite %s/%s nicht lesbar: %v", docID, pageID, err)
		return
	}
	res, err := imaging.Analyze(data, pg.Rotate, 440)
	if err != nil {
		a.log.Printf("Seite %s/%s: %v", docID, pageID, err)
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
			a.log.Printf("Texterkennung %s/%s: %v", docID, pageID, err)
			words = nil
		}
		// Auch ein leeres Ergebnis ablegen: Nach dem Drehen passen die
		// alten Wortpositionen nicht mehr.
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
	// Leer ist eine Seite nur, wenn fast keine Tinte darauf ist UND die
	// Texterkennung nichts findet. Ohne Texterkennung entscheidet die
	// Tinte allein.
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
		// Nur beim ersten Durchlauf entscheidet der Dienst über das
		// Aussortieren. Danach gilt, was der Nutzer eingestellt hat.
		if firstRun && blank && cfg.Pages.DropBlank {
			p.Removed = true
		}
		return nil
	})
}

// finalize läuft nach dem Scan: warten, bis alle Seiten verarbeitet
// sind, an Trennblättern teilen, PDFs schreiben.
func (a *App) finalize(docID string, pages *sync.WaitGroup) {
	pages.Wait()
	if a.scanning(docID) {
		// Ein weiterer Durchgang hängt gerade Seiten an. Er schließt
		// das Dokument selbst ab.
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

// splitAtSeparators teilt ein Dokument an Blättern, die auf allen Seiten
// leer sind. Das Trennblatt selbst bleibt als aussortierte Seite beim
// vorderen Dokument.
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
			// Erste Inhaltsseite nach einem Trennblatt, vor dem schon
			// Inhalt lag.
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
			a.log.Printf("Trennen von %s: %v", cur, err)
			return ids
		}
		ids = append(ids, nd.ID)
		cur = nd.ID
	}
}

// writeDoc schreibt das PDF eines Dokuments neu.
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
		// Nichts übrig: Ein früher geschriebenes PDF verschwindet.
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
	// Erst vollständig unter einem Namen schreiben, den OneDrive nicht
	// hochlädt, dann umbenennen. So sieht niemand ein halbes PDF.
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0o644); err != nil {
		fail(err)
		return
	}
	// Hat ein anderes Programm das alte PDF gerade offen, scheitert das
	// Ersetzen. Kurz warten hilft, wenn nur OneDrive oder ein Virenscanner
	// hineinschaut. Ein PDF-Betrachter hält die Datei länger fest.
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
		// Läuft schon der nächste Durchgang, bleibt der Zustand stehen.
		if d.State != StateScanning {
			d.State = StateSaved
		}
		return nil
	})
	a.log.Printf("PDF geschrieben: %s (%d Seiten, %d kB)", path, len(pages), buf.Len()/1024)
}

// scheduleWrite schreibt das PDF kurz nach der letzten Änderung neu.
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
