// Package sim simulates a DS-410 for tests and for running the user
// interface without a connected device. It speaks the same protocol as
// the real device, as far as the driver uses it.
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

// Sheet is one sheet in the feeder. Back may be empty; the simulator
// then delivers Device.Blank as the back side.
type Sheet struct {
	Front, Back []byte // JPEG
}

// Button packets as sent by the real DS-410.
var (
	StartPacket = []byte{0x01, 0x01, 0, 0, 0, 0, 0, 0} // green button
	StopPacket  = []byte{0x02, 0x00, 0, 0, 0, 0, 0, 0} // red button
)

type Device struct {
	mu   sync.Mutex
	cond *sync.Cond

	transfers [][]byte    // replies, one USB transfer per entry
	intr      chan []byte // button events

	pendingCmd string // command whose parameter block is still to come
	locked     bool
	scanning   bool
	duplex     bool
	stop       bool
	closed     bool

	feeder []Sheet
	chunks []chunk // image blocks of the current sheet not yet fetched

	// SheetDelay is the time one sheet takes to feed.
	SheetDelay time.Duration
	ChunkSize  int
	Blank      []byte // back side for sheets without Back

	// LastParams is the most recently received parameter block.
	LastParams []byte

	// BusyAfterScan is how long the device answers nrdBUSY after the
	// last sheet and runs no command, not even FIN. The real DS-410 does
	// so while it ejects the sheet.
	BusyAfterScan time.Duration
	busyUntil     time.Time

	stray []byte // bytes in ESC/I-2 mode that do not yet form a command header
}

// skipPayload marks a parameter block that the device discards after it
// has rejected the command it belongs to.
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

// Load puts sheets into the feeder.
func (d *Device) Load(sheets ...Sheet) {
	d.mu.Lock()
	d.feeder = append(d.feeder, sheets...)
	d.mu.Unlock()
}

// Loaded returns the number of sheets in the feeder.
func (d *Device) Loaded() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.feeder)
}

// Press presses a button on the device: "start" or "stop".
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
		// Outside ESC/I-2 mode the device does not answer anything
		// else.
		return nil
	}
	// In ESC/I-2 mode the device reads headers of 12 bytes. It collects
	// whatever is not a command until 12 bytes are complete and then
	// answers UNKN. The real DS-410 behaves this way when FS X arrives
	// in the middle of a session.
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

// feed pulls in the next sheet and queues its image blocks. Front and
// back side alternate, as on the real device.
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
				// The end of a page is a separate reply without image data.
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
		// sync.Cond has no timeout. A timer wakes the loop every 20 ms.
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
