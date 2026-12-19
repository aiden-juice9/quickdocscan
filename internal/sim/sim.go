// Package sim ist ein nachgebauter DS-410 für Tests und für die
// Oberfläche ohne angeschlossenes Gerät. Er spricht dasselbe Protokoll
// wie das echte Gerät, soweit es der Treiber benutzt.
package sim

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"quickdocscan/internal/esci2"
)

// Sheet ist ein Blatt im Einzug. Back darf leer sein, dann liefert der
// Simulator eine weiße Rückseite.
type Sheet struct {
	Front, Back []byte // JPEG
}

// Tastenpakete, wie sie der echte DS-410 schickt (gemessen am 19.12.2026).
var (
	StartPacket = []byte{0x01, 0x01, 0, 0, 0, 0, 0, 0} // grüne Taste
	StopPacket  = []byte{0x02, 0x00, 0, 0, 0, 0, 0, 0} // rote Taste
)

type Device struct {
	mu   sync.Mutex
	cond *sync.Cond

	transfers [][]byte    // Antworten, je Eintrag eine USB-Übertragung
	intr      chan []byte // Tastenereignisse

	pendingCmd string // Befehl, dessen Parameterblock noch kommt
	locked     bool
	scanning   bool
	duplex     bool
	stop       bool
	closed     bool

	feeder []Sheet
	chunks []chunk // noch nicht abgeholte Bildblöcke des laufenden Blatts

	// SheetDelay ist die Zeit, die ein Blatt für den Einzug braucht.
	SheetDelay time.Duration
	ChunkSize  int
	Blank      []byte // Rückseite für Blätter ohne Back

	// LastParams ist der zuletzt empfangene Parameterblock.
	LastParams []byte

	// BusyAfterScan: So lange meldet das Gerät nach dem letzten Blatt
	// „beschäftigt“ und führt keinen Befehl aus, auch FIN nicht. Der
	// echte DS-410 tut das, während er das Blatt auswirft.
	BusyAfterScan time.Duration
	busyUntil     time.Time

	stray []byte // Bytes im ESC/I-2-Modus, die noch keinen Befehlskopf ergeben
}

// skipPayload markiert einen Parameterblock, den das Gerät verwirft, weil
// es den Befehl dazu abgelehnt hat.
const skipPayload = "\x00skip"

type chunk struct {
	header string
	data   []byte
	delay  time.Duration
}

func New() *Device {
	d := &Device{
		intr:       make(chan []byte, 16),
		SheetDelay: 0,
		ChunkSize:  256 * 1024,
	}
	d.cond = sync.NewCond(&d.mu)
	return d
}

// Load legt Blätter in den Einzug.
func (d *Device) Load(sheets ...Sheet) {
	d.mu.Lock()
	d.feeder = append(d.feeder, sheets...)
	d.mu.Unlock()
}

// Loaded liefert die Zahl der Blätter im Einzug.
func (d *Device) Loaded() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.feeder)
}

// Press drückt eine Taste am Gerät: "start" oder "stop".
func (d *Device) Press(button string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch button {
	case "start":
		if !d.scanning {
			select {
			case d.intr <- StartPacket:
			default:
			}
		}
	case "stop":
		if d.scanning {
			d.stop = true
		} else {
			select {
			case d.intr <- StopPacket:
			default:
			}
		}
	}
}

func (d *Device) push(b []byte) {
	d.transfers = append(d.transfers, b)
	d.cond.Broadcast()
}

func reply(cmd, tokens string, dataLen int) []byte {
	b := []byte(fmt.Sprintf("%-4.4sx%07X%s", cmd, dataLen, tokens))
	for len(b)+4 <= 64 {
		b = append(b, "#---"...)
	}
	for len(b) < 64 {
		b = append(b, 0)
	}
	if len(b) > 64 {
		panic("sim: Antwortkopf länger als 64 Byte: " + string(b))
	}
	return b
}

func (d *Device) replyData(cmd, tokens string, data []byte) {
	d.push(reply(cmd, tokens, len(data)))
	if len(data) > 0 {
		d.push(data)
	}
}

func (d *Device) Write(p []byte) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return fmt.Errorf("sim: Gerät geschlossen")
	}
	if d.pendingCmd != "" {
		cmd := d.pendingCmd
		d.pendingCmd = ""
		if cmd != skipPayload {
			d.handle(cmd, p)
		}
		return nil
	}
	if !d.locked {
		if len(p) == 2 && p[0] == 0x1C {
			if p[1] == 'X' {
				d.locked = true
				d.push([]byte{0x06})
			} else {
				d.push([]byte{0x15})
			}
		}
		// Auf alles andere antwortet das Gerät außerhalb des
		// ESC/I-2-Modus nicht.
		return nil
	}
	// Im ESC/I-2-Modus liest das Gerät stur Köpfe von 12 Byte. Was kein
	// Befehl ist, sammelt es, bis 12 Byte beisammen sind, und antwortet
	// dann mit UNKN. So verhält sich der echte DS-410, wenn mitten in
	// einer Sitzung noch einmal FS X kommt.
	if len(d.stray) > 0 || len(p) != 12 || p[4] != 'x' {
		d.stray = append(d.stray, p...)
		for len(d.stray) >= 12 {
			d.stray = d.stray[12:]
			d.push(reply("UNKN", d.busyToken(), 0))
		}
		return nil
	}
	cmd := string(p[:4])
	n, err := strconv.ParseUint(string(p[5:12]), 16, 32)
	if err != nil {
		d.push(reply("UNKN", d.busyToken(), 0))
		return nil
	}
	if cmd != "IMG " && time.Now().Before(d.busyUntil) {
		d.push(reply(cmd, "#nrdBUSY", 0))
		if n > 0 {
			d.pendingCmd = skipPayload
		}
		return nil
	}
	if n > 0 {
		d.pendingCmd = cmd
		return nil
	}
	d.handle(cmd, nil)
	return nil
}

func (d *Device) busyToken() string {
	if time.Now().Before(d.busyUntil) {
		return "#nrdBUSY"
	}
	return ""
}

func (d *Device) handle(cmd string, payload []byte) {
	switch cmd {
	case "FIN ":
		d.locked = false
		d.scanning = false
		d.chunks = nil
		d.replyData(cmd, "", nil)
	case "INFO":
		data := "#PRDh010DS-410          " +
			"#VERh008FW01.23 " +
			"#S/Nh00CSIM000000001" +
			"#ADFTYPEFEED#ADFDPLX1SCN#ADFFORDPF1N#ADFALGNCNTR" +
			"#ADFAREAi0000850i0012000#ADFRESOi0000600"
		d.replyData(cmd, "", []byte(data))
	case "CAPA":
		data := "#ADFDPLXPEDTDFL1SKEW" +
			"#COLLISTC024M008M001" +
			"#FMTRAW JPG " +
			"#JPGRANGd001d100" +
			"#RSMRANGd050i0000600"
		d.replyData(cmd, "", []byte(data))
	case "RESA":
		d.replyData(cmd, "", nil)
	case "STAT":
		if len(d.feeder) == 0 {
			d.replyData(cmd, "#ERRADF PE  ", nil)
		} else {
			d.replyData(cmd, "", nil)
		}
	case "PARA":
		d.LastParams = append([]byte(nil), payload...)
		d.duplex = bytes.HasPrefix(payload, []byte("#ADFDPLX"))
		d.replyData(cmd, "#parOK  ", nil)
	case "TRDT":
		d.scanning = true
		d.stop = false
		d.chunks = nil
		d.replyData(cmd, "", nil)
	case "CAN ":
		d.scanning = false
		d.stop = false
		d.chunks = nil
		d.replyData(cmd, "", nil)
	case "IMG ":
		d.image()
	default:
		d.push(reply("UNKN", "", 0))
	}
}

func size(jpeg []byte) (w, h int) {
	w, h, _ = esci2.JPEGSize(jpeg)
	return w, h
}

// feed zieht das nächste Blatt ein und legt seine Bildblöcke bereit.
// Vorder- und Rückseite kommen abwechselnd, wie beim echten Gerät.
func (d *Device) feed() {
	sh := d.feeder[0]
	d.feeder = d.feeder[1:]
	sides := [][]byte{sh.Front}
	if d.duplex {
		back := sh.Back
		if len(back) == 0 {
			back = d.Blank
		}
		if len(back) == 0 {
			back = sh.Front
		}
		sides = append(sides, back)
	}
	offs := make([]int, len(sides))
	first := true
	for {
		done := true
		for i, img := range sides {
			if offs[i] >= len(img) {
				continue
			}
			done = false
			end := min(offs[i]+d.ChunkSize, len(img))
			w, h := size(img)
			hdr := "#typIMGA"
			if i == 1 {
				hdr = "#typIMGB"
			}
			if offs[i] == 0 {
				hdr += fmt.Sprintf("#psti%07di%07di%07d", w, 0, h)
			}
			c := chunk{header: hdr, data: img[offs[i]:end]}
			if first {
				c.delay = d.SheetDelay
				first = false
			}
			d.chunks = append(d.chunks, c)
			if end == len(img) {
				// Das Seitenende kommt als eigene Antwort ohne Bilddaten.
				side := hdr[:8]
				d.chunks = append(d.chunks, chunk{header: side + fmt.Sprintf("#peni%07di%07d", w, h)})
			}
			offs[i] = end
		}
		if done {
			break
		}
	}
	if len(d.feeder) == 0 {
		d.chunks[len(d.chunks)-1].header += "#lftd000"
	}
}

func (d *Device) image() {
	if !d.scanning {
		d.push(reply("INVD", "", 0))
		return
	}
	if d.stop {
		d.stop = false
		d.replyData("IMG ", "#atnCAN ", nil)
		return
	}
	if len(d.chunks) == 0 {
		if len(d.feeder) == 0 {
			d.scanning = false
			d.busyUntil = time.Now().Add(d.BusyAfterScan)
			d.replyData("IMG ", "#errADF PE  ", nil)
			return
		}
		d.feed()
	}
	c := d.chunks[0]
	d.chunks = d.chunks[1:]
	if c.delay > 0 {
		d.mu.Unlock()
		time.Sleep(c.delay)
		d.mu.Lock()
	}
	if strings.Contains(c.header, "#lftd000") {
		d.busyUntil = time.Now().Add(d.BusyAfterScan)
	}
	d.replyData("IMG ", c.header, c.data)
}

func (d *Device) Read(p []byte, timeout time.Duration) (int, error) {
	deadline := time.Now().Add(timeout)
	d.mu.Lock()
	defer d.mu.Unlock()
	for len(d.transfers) == 0 {
		if d.closed {
			return 0, fmt.Errorf("sim: Gerät geschlossen")
		}
		if !time.Now().Before(deadline) {
			return 0, esci2.ErrTimeout
		}
		// sync.Cond kennt keine Frist, deshalb weckt ein Timer die Schleife.
		t := time.AfterFunc(20*time.Millisecond, d.cond.Broadcast)
		d.cond.Wait()
		t.Stop()
	}
	n := copy(p, d.transfers[0])
	if n < len(d.transfers[0]) {
		d.transfers[0] = d.transfers[0][n:]
	} else {
		d.transfers = d.transfers[1:]
	}
	return n, nil
}

func (d *Device) ReadInterrupt(p []byte, timeout time.Duration) (int, error) {
	select {
	case b := <-d.intr:
		return copy(p, b), nil
	case <-time.After(timeout):
		return 0, esci2.ErrTimeout
	}
}

func (d *Device) Close() error {
	d.mu.Lock()
	d.closed = true
	d.cond.Broadcast()
	d.mu.Unlock()
	return nil
}
