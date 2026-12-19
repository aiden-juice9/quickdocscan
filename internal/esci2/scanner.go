package esci2

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Transport is the connection to the device. Write and Read use the bulk
// endpoints, ReadInterrupt the interrupt endpoint (buttons).
type Transport interface {
	Write(p []byte) error
	// Read reads at most len(p) bytes from one transfer.
	Read(p []byte, timeout time.Duration) (int, error)
	// ReadInterrupt waits for an event packet. Without an event it
	// returns ErrTimeout.
	ReadInterrupt(p []byte, timeout time.Duration) (int, error)
	Close() error
}

var (
	ErrTimeout = errors.New("esci2: Zeitüberschreitung")
	ErrBusy    = errors.New("esci2: Gerät beschäftigt")
)

// DeviceError is an error reported by the device, such as a paper jam.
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

// IsPaperEmpty reports whether the feeder is empty.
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

// Scanner runs commands on a Transport.
type Scanner struct {
	t      Transport
	locked bool

	// Trace, if set, receives every message sent and received.
	Trace func(dir string, data []byte)

	IOTimeout time.Duration
	// BusyTimeout is how long the scanner repeats a command that the
	// device answers with nrdBUSY. The DS-410 answers that way while it
	// ejects the last sheet after a scan.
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

// Lock switches the device into ESC/I-2 mode (FS X).
//
// A device that does not answer with ACK is usually still in a session
// that was never ended. Lock then runs resync and sends FS X once more.
func (s *Scanner) Lock() error {
	if s.locked {
		return nil
	}
	err := s.enter(2 * time.Second)
	if err == nil || errors.Is(err, ErrBusy) {
		return err
	}
	s.trace("!", []byte("neu aufsetzen: "+err.Error()))
	s.resync()
	return s.enter(5 * time.Second)
}

// enter sends FS X and waits for the acknowledgement.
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

// drain reads and discards what the device still has to send.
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

// resync returns a device that is still in ESC/I-2 mode to its idle
// state.
//
// In ESC/I-2 mode the device reads headers of 12 bytes. A partial header
// (for example the 2 bytes of an FS X) shifts everything that follows.
// resync sends single bytes until the device answers, which completes
// the partial header, and then ends the session with FIN.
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
	// Repeats FIN while the device answers nrdBUSY.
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

// Unlock ends ESC/I-2 mode (FIN). Outside that mode the device reports
// button presses and can go to sleep.
func (s *Scanner) Unlock() error {
	if !s.locked {
		return nil
	}
	_, err := s.command("FIN ", nil, s.IOTimeout)
	s.locked = false
	return err
}

// Reply is the answer to a command.
type Reply struct {
	Header []Token // entries of the 64-byte header block
	Data   []byte  // data block (entries or image data)
}

func (r *Reply) find(tokens []Token, name string) (Token, bool) {
	for _, t := range tokens {
		if t.Name == name {
			return t, true
		}
	}
	return Token{}, false
}

// command runs a command. While the device answers nrdBUSY, it repeats
// the command for up to BusyTimeout. IMG is not repeated; its ErrBusy
// goes back to the caller.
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

// Info holds the fixed properties of the device.
type Info struct {
	Product string
	Version string
	Serial  string

	HasADF    bool
	Duplex    bool   // both sides in one pass
	Alignment string // LEFT, CNTR, RIGT
	// Largest scan area of the feeder in 1/100 inch.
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

// Caps holds the configurable capabilities of the device.
type Caps struct {
	Duplex     bool
	Skew       bool // skew correction in the device
	Crop       bool // cropping in the device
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

// Status is the current device state.
type Status struct {
	Err *DeviceError // nil if the device reports no error
	Raw []Token
}

// PaperLoaded reports whether paper is in the feeder.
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

// SetParams sends the scan parameters without starting the feeder.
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

// Start sets the scan parameters and starts the feeder.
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

// Cancel aborts the running scan. The device ejects the sheet.
func (s *Scanner) Cancel() error {
	_, err := s.command("CAN ", nil, s.IOTimeout)
	return err
}

// Page is a completely transferred page.
type Page struct {
	Back   bool   // back side of the sheet
	JPEG   []byte // image data as delivered by the device
	Width  int    // actual width in pixels as reported by the device, 0 if unknown
	Height int    // actual height in pixels as reported by the device, 0 if unknown
}

// Outcome describes why a scan ended.
type Outcome int

const (
	Finished  Outcome = iota // feeder empty
	Cancelled                // stop button or cancelled by the program
)

// Scan feeds all sheets and calls onPage for each page as soon as it is
// completely transferred. The scanner must be locked (Lock). When ctx is
// cancelled, the feeder stops after the current data block.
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

	// In a duplex scan both sides of a sheet arrive interleaved. Which one
	// completes first depends on the amount of data. deliver passes them
	// on in a fixed order: front side first, then back side.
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
		// Sheet complete.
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
