package esci2

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Transport ist die Verbindung zum Gerät. Write und Read gehen über die
// Bulk-Endpunkte, ReadInterrupt über den Interrupt-Endpunkt (Tasten).
type Transport interface {
	Write(p []byte) error
	// Read liest höchstens len(p) Byte aus einer Übertragung.
	Read(p []byte, timeout time.Duration) (int, error)
	// ReadInterrupt wartet auf ein Ereignispaket. Ohne Ereignis endet es
	// mit ErrTimeout.
	ReadInterrupt(p []byte, timeout time.Duration) (int, error)
	Close() error
}

var (
	ErrTimeout = errors.New("esci2: Zeitüberschreitung")
	ErrBusy    = errors.New("esci2: Gerät beschäftigt")
)

// DeviceError ist ein vom Gerät gemeldeter Fehler, etwa Papierstau.
type DeviceError struct {
	Part  string // ADF, FB, TPU
	Cause string // PE, PJ, OPN, DFED, …
}

func (e *DeviceError) Error() string {
	text := map[string]string{
		"PE":   "kein Papier im Einzug",
		"PJ":   "Papierstau",
		"OPN":  "Abdeckung offen",
		"DFED": "Doppeleinzug erkannt",
		"DTCL": "Glas verschmutzt",
		"LOCK": "Transportsicherung aktiv",
		"ERR":  "Gerätefehler",
	}[e.Cause]
	if text == "" {
		text = "Fehler " + e.Cause
	}
	return fmt.Sprintf("Scanner: %s (%s)", text, e.Part)
}

// IsPaperEmpty meldet, ob der Einzug leer ist.
func (e *DeviceError) IsPaperEmpty() bool { return e.Cause == "PE" }

func parseDeviceError(t Token) *DeviceError {
	u := t.Units()
	e := &DeviceError{}
	if len(u) > 0 {
		e.Part = strings.TrimSpace(string(u[0]))
	}
	if len(u) > 1 {
		e.Cause = strings.TrimSpace(string(u[1]))
	}
	return e
}

// Scanner führt Befehle auf einem Transport aus.
type Scanner struct {
	t      Transport
	locked bool

	// Trace bekommt jede gesendete und empfangene Nachricht, wenn gesetzt.
	Trace func(dir string, data []byte)

	IOTimeout time.Duration
	// BusyTimeout: So lange wiederholt der Scanner einen Befehl, auf den
	// das Gerät mit „beschäftigt“ antwortet. Nach einem Scan wirft der
	// DS-410 noch das Blatt aus und nimmt so lange nichts an.
	BusyTimeout time.Duration
}

func New(t Transport) *Scanner {
	return &Scanner{t: t, IOTimeout: 30 * time.Second, BusyTimeout: 60 * time.Second}
}

func (s *Scanner) Transport() Transport { return s.t }

func (s *Scanner) trace(dir string, b []byte) {
	if s.Trace != nil {
		s.Trace(dir, b)
	}
}

func (s *Scanner) write(b []byte) error {
	s.trace(">", b)
	return s.t.Write(b)
}

func (s *Scanner) readFull(n int, timeout time.Duration) ([]byte, error) {
	buf := make([]byte, n)
	got := 0
	for got < n {
		k, err := s.t.Read(buf[got:], timeout)
		if err != nil {
			return buf[:got], err
		}
		if k == 0 {
			return buf[:got], fmt.Errorf("esci2: Gerät lieferte %d statt %d Byte", got, n)
		}
		got += k
	}
	return buf, nil
}

// Lock schaltet das Gerät in den ESC/I-2-Modus (FS X).
//
// Antwortet das Gerät nicht mit ACK, steckt es meist noch in einer alten
// Sitzung, die nicht sauber beendet wurde. Dann räumt Lock auf (resync)
// und versucht es noch einmal.
func (s *Scanner) Lock() error {
	if s.locked {
		return nil
	}
	// Im Normalfall kostet das keine Wartezeit: Die erste Antwort ist
	// das ACK.
	err := s.enter(2 * time.Second)
	if err == nil || errors.Is(err, ErrBusy) {
		return err
	}
	s.trace("!", []byte("neu aufsetzen: "+err.Error()))
	s.resync()
	return s.enter(5 * time.Second)
}

// enter schickt FS X und wartet auf die Bestätigung.
func (s *Scanner) enter(timeout time.Duration) error {
	if err := s.write([]byte{0x1C, 'X'}); err != nil {
		return err
	}
	b, err := s.readFull(1, timeout)
	if err != nil {
		return fmt.Errorf("esci2: keine Antwort auf FS X: %w", err)
	}
	s.trace("<", b)
	switch b[0] {
	case 0x06:
		s.locked = true
		return nil
	case 0x15:
		return ErrBusy
	}
	return fmt.Errorf("esci2: unerwartete Antwort 0x%02x auf FS X", b[0])
}

// drain liest weg, was das Gerät noch senden wollte.
func (s *Scanner) drain() int {
	buf := make([]byte, 4096)
	total := 0
	for total < 1<<20 {
		n, err := s.t.Read(buf, 150*time.Millisecond)
		if n > 0 {
			s.trace("~", buf[:n])
		}
		total += n
		if err != nil || n == 0 {
			break
		}
	}
	return total
}

// resync bringt ein Gerät, das noch im ESC/I-2-Modus steckt, in den
// Grundzustand zurück.
//
// Im ESC/I-2-Modus liest das Gerät Köpfe von 12 Byte. Liegt dort ein
// angefangener Kopf (zum Beispiel die 2 Byte eines FS X), verschiebt sich
// alles, was folgt. resync füllt deshalb byteweise auf, bis das Gerät
// antwortet. Dann stimmt die Grenze wieder und FIN beendet die Sitzung.
func (s *Scanner) resync() {
	s.drain()
	for i := 0; i < headerLen; i++ {
		if s.t.Write([]byte{' '}) != nil {
			return
		}
		if s.drain() > 0 {
			break
		}
	}
	// FIN wiederholen, solange das Gerät beschäftigt ist.
	deadline := time.Now().Add(s.BusyTimeout)
	for {
		if s.write(buildHeader("FIN ", 0)) != nil {
			return
		}
		head, err := s.readFull(replyLen, 2*time.Second)
		if err != nil {
			s.drain()
			return
		}
		s.trace("<", head)
		busy := false
		for _, t := range parseTokens(head[headerLen:]) {
			busy = busy || (t.Name == "nrd" && t.Is("BUSY"))
		}
		if !busy || !time.Now().Before(deadline) {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	s.drain()
}

// Unlock beendet den ESC/I-2-Modus (FIN). Danach kann das Gerät wieder
// Tasten melden und in den Ruhezustand gehen.
func (s *Scanner) Unlock() error {
	if !s.locked {
		return nil
	}
	_, err := s.command("FIN ", nil, s.IOTimeout)
	s.locked = false
	return err
}

// Reply ist die Antwort auf einen Befehl.
type Reply struct {
	Header []Token // Einträge aus dem 64-Byte-Kopfblock
	Data   []byte  // Datenblock (Einträge oder Bilddaten)
}

func (r *Reply) find(tokens []Token, name string) (Token, bool) {
	for _, t := range tokens {
		if t.Name == name {
			return t, true
		}
	}
	return Token{}, false
}

// command führt einen Befehl aus. Meldet das Gerät „beschäftigt“,
// wiederholt es ihn bis zu BusyTimeout lang. Bilddaten (IMG) sind davon
// ausgenommen, dort entscheidet die Scan-Schleife.
func (s *Scanner) command(cmd string, payload []byte, timeout time.Duration) (*Reply, error) {
	deadline := time.Now().Add(s.BusyTimeout)
	for {
		rep, err := s.once(cmd, payload, timeout)
		if !errors.Is(err, ErrBusy) || cmd == "IMG " || !time.Now().Before(deadline) {
			return rep, err
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func (s *Scanner) once(cmd string, payload []byte, timeout time.Duration) (*Reply, error) {
	if err := s.write(buildHeader(cmd, len(payload))); err != nil {
		return nil, err
	}
	if len(payload) > 0 {
		if err := s.write(payload); err != nil {
			return nil, err
		}
	}
	head, err := s.readFull(replyLen, timeout)
	if err != nil {
		return nil, fmt.Errorf("esci2: %s: %w", strings.TrimSpace(cmd), err)
	}
	s.trace("<", head)
	name, more, err := parseHeader(head)
	if err != nil {
		return nil, err
	}
	rep := &Reply{Header: parseTokens(head[headerLen:])}
	if more > 0 {
		rep.Data, err = s.readFull(more, timeout)
		if err != nil {
			return nil, fmt.Errorf("esci2: %s Datenblock: %w", strings.TrimSpace(cmd), err)
		}
		if cmd != "IMG " {
			s.trace("<", rep.Data)
		}
	}
	if name != cmd {
		switch name {
		case "UNKN":
			return rep, fmt.Errorf("esci2: Gerät kennt den Befehl %q nicht", cmd)
		case "INVD":
			return rep, fmt.Errorf("esci2: Befehl %q ist in diesem Zustand ungültig", cmd)
		}
		return rep, fmt.Errorf("esci2: Antwort %q auf Befehl %q", name, cmd)
	}
	if t, ok := rep.find(rep.Header, "nrd"); ok && t.Is("BUSY") {
		return rep, ErrBusy
	}
	return rep, nil
}

// Info sind die festen Geräteeigenschaften.
type Info struct {
	Product string
	Version string
	Serial  string

	HasADF    bool
	Duplex    bool   // beide Seiten in einem Durchzug
	Alignment string // LEFT, CNTR, RIGT
	// Größte Scanfläche des Einzugs in 1/100 Zoll.
	MaxWidth, MaxHeight int

	Raw []Token
}

func (s *Scanner) Info() (Info, error) {
	var rep *Reply
	var err error
	for try := 0; try < 4; try++ {
		rep, err = s.command("INFO", nil, s.IOTimeout)
		if !errors.Is(err, ErrBusy) {
			break
		}
		time.Sleep(2 * time.Second)
	}
	if err != nil {
		return Info{}, err
	}
	in := Info{Raw: parseTokens(rep.Data), Alignment: "CNTR"}
	for _, t := range in.Raw {
		switch t.Name {
		case "PRD":
			in.Product = t.Text()
		case "VER":
			in.Version = t.Text()
		case "S/N":
			in.Serial = t.Text()
		case "ADF":
			in.HasADF = true
			switch {
			case t.Is("DPLX1SCN"):
				in.Duplex = true
			case t.Is("ALGN"):
				in.Alignment = strings.TrimSpace(string(t.Value[4:]))
			case t.Is("AREA"):
				if n := t.Ints(); len(n) == 2 {
					in.MaxWidth, in.MaxHeight = n[0], n[1]
				}
			}
		}
	}
	return in, nil
}

// Caps sind die einstellbaren Fähigkeiten.
type Caps struct {
	Duplex     bool
	Skew       bool // Schräglagenkorrektur im Gerät
	Crop       bool // Zuschnitt im Gerät
	DoubleFeed bool
	JPEG       bool
	MinDPI     int
	MaxDPI     int

	Raw []Token
}

func (s *Scanner) Capabilities() (Caps, error) {
	rep, err := s.command("CAPA", nil, s.IOTimeout)
	if err != nil {
		return Caps{}, err
	}
	c := Caps{Raw: parseTokens(rep.Data)}
	for _, t := range c.Raw {
		switch t.Name {
		case "ADF":
			for _, u := range t.Units() {
				switch string(u) {
				case "DPLX":
					c.Duplex = true
				case "SKEW":
					c.Skew = true
				case "CRP ":
					c.Crop = true
				case "DFL1", "DFL2":
					c.DoubleFeed = true
				}
			}
		case "FMT":
			for _, u := range t.Units() {
				if string(u) == "JPG " {
					c.JPEG = true
				}
			}
		case "RSM":
			if t.Is("RANG") {
				if n := t.Ints(); len(n) == 2 {
					c.MinDPI, c.MaxDPI = n[0], n[1]
				}
			}
		}
	}
	return c, nil
}

// Status ist der aktuelle Gerätezustand.
type Status struct {
	Err *DeviceError // nil, wenn alles in Ordnung ist
	Raw []Token
}

// PaperLoaded meldet, ob Papier im Einzug liegt.
func (st Status) PaperLoaded() bool { return st.Err == nil || !st.Err.IsPaperEmpty() }

func (s *Scanner) Status() (Status, error) {
	rep, err := s.command("STAT", nil, s.IOTimeout)
	if err != nil {
		return Status{}, err
	}
	st := Status{Raw: append(rep.Header, parseTokens(rep.Data)...)}
	for _, t := range st.Raw {
		if t.Name == "ERR" {
			st.Err = parseDeviceError(t)
		}
	}
	return st, nil
}

// SetParams überträgt die Scanparameter, ohne den Einzug zu starten.
func (s *Scanner) SetParams(p Params, info Info, caps Caps) error {
	rep, err := s.command("PARA", p.encode(info, caps), s.IOTimeout)
	if err != nil {
		return err
	}
	if t, ok := rep.find(rep.Header, "par"); ok && !t.Is("OK") {
		return fmt.Errorf("esci2: Gerät lehnt die Scanparameter ab (%s)", t)
	}
	return nil
}

// Start setzt die Scanparameter und beginnt den Einzug.
func (s *Scanner) Start(p Params, info Info, caps Caps) error {
	if err := s.SetParams(p, info, caps); err != nil {
		return err
	}
	rep, err := s.command("TRDT", nil, s.IOTimeout)
	if err != nil {
		return err
	}
	if t, ok := rep.find(rep.Header, "err"); ok {
		return parseDeviceError(t)
	}
	return nil
}

// Cancel bricht den laufenden Scan ab. Das Gerät wirft das Blatt aus.
func (s *Scanner) Cancel() error {
	_, err := s.command("CAN ", nil, s.IOTimeout)
	return err
}

// Page ist eine fertig übertragene Seite.
type Page struct {
	Back   bool   // Rückseite des Blatts
	JPEG   []byte // Bilddaten wie vom Gerät geliefert
	Width  int    // tatsächliche Breite in Pixeln laut Gerät, 0 wenn unbekannt
	Height int    // tatsächliche Höhe in Pixeln laut Gerät, 0 wenn unbekannt
}

// Outcome beschreibt, warum ein Scan endete.
type Outcome int

const (
	Finished  Outcome = iota // Einzug leer
	Cancelled                // Stopp-Taste oder Abbruch durch das Programm
)

// Scan zieht alle Blätter ein und ruft onPage für jede Seite auf, sobald
// sie vollständig übertragen ist. Der Scanner muss gesperrt sein (Lock).
// Wird ctx abgebrochen, stoppt der Einzug nach dem laufenden Datenblock.
func (s *Scanner) Scan(ctx context.Context, p Params, info Info, caps Caps, onPage func(Page)) (Outcome, error) {
	if err := s.Start(p, info, caps); err != nil {
		return Finished, err
	}
	perSheet := 1
	if p.Duplex {
		perSheet = 2
	}
	var bufs [2][]byte
	var started [2]bool
	side := 0
	ended := 0
	last := false

	// Beim beidseitigen Scan laufen beide Seiten eines Blatts gleichzeitig
	// ein. Welche zuerst fertig ist, hängt von der Datenmenge ab. Nach
	// außen gilt immer: erst die Vorderseite, dann die Rückseite.
	frontDone := false
	var heldBack *Page
	deliver := func(pg Page) {
		if !p.Duplex {
			if len(pg.JPEG) > 0 {
				onPage(pg)
			}
			return
		}
		if pg.Back && !frontDone {
			heldBack = &pg
			return
		}
		if len(pg.JPEG) > 0 {
			onPage(pg)
		}
		if !pg.Back {
			frontDone = true
			if heldBack == nil {
				return
			}
			if len(heldBack.JPEG) > 0 {
				onPage(*heldBack)
			}
		}
		// Blatt vollständig.
		frontDone, heldBack = false, nil
	}

	for {
		if ctx.Err() != nil {
			return Cancelled, s.Cancel()
		}
		rep, err := s.command("IMG ", nil, s.IOTimeout)
		if err != nil {
			return Finished, err
		}
		var pen *Token
		var devErr *DeviceError
		cancel := false
		for i, t := range rep.Header {
			switch t.Name {
			case "typ":
				if t.Is("IMGB") {
					side = 1
				} else {
					side = 0
				}
			case "pst":
				started[side] = true
			case "pen":
				pen = &rep.Header[i]
			case "err":
				devErr = parseDeviceError(t)
			case "atn":
				cancel = cancel || t.Is("CAN")
			case "lft":
				if n := t.Ints(); len(n) == 1 && n[0] == 0 {
					last = true
				}
			}
		}
		if len(rep.Data) > 0 {
			started[side] = true
			bufs[side] = append(bufs[side], rep.Data...)
		}
		if pen != nil {
			pg := Page{Back: side == 1, JPEG: bufs[side]}
			if n := pen.Ints(); len(n) == 2 {
				pg.Width, pg.Height = n[0], n[1]
			}
			bufs[side] = nil
			started[side] = false
			ended++
			deliver(pg)
		}
		if devErr != nil {
			if devErr.IsPaperEmpty() {
				return Finished, nil
			}
			return Finished, devErr
		}
		if cancel {
			return Cancelled, s.Cancel()
		}
		if last && !started[0] && !started[1] && ended%perSheet == 0 {
			return Finished, nil
		}
	}
}
