//go:build windows

// Package usbscan spricht mit dem Scanner über den Windows-Kerneltreiber
// usbscan.sys. Der Treiber gehört zu Windows und stellt das Gerät als
// Datei \\.\UsbscanN bereit: ReadFile und WriteFile gehen an die
// Bulk-Endpunkte, ein IOCTL wartet auf den Interrupt-Endpunkt.
package usbscan

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"quickdocscan/internal/esci2"
)

// IOCTL-Nummern aus usbscan.h (FILE_DEVICE_USB_SCAN = 0x8000, Index 0x800).
const (
	ioctlWaitOnDeviceEvent    = 0x80002008
	ioctlGetDeviceDescriptor  = 0x80002018
	ioctlGetPipeConfiguration = 0x80002028
)

type deviceDescriptor struct {
	VendorID, ProductID, BcdDevice, LanguageID uint16
}

// ID beschreibt ein gefundenes Gerät.
type ID struct {
	Path      string
	VendorID  uint16
	ProductID uint16
}

// Pipe beschreibt einen USB-Endpunkt des Geräts.
type Pipe struct {
	Type      string // control, isochronous, bulk-in, bulk-out, interrupt
	Address   uint8
	MaxPacket uint16
}

type Device struct {
	ID    ID
	Pipes []Pipe

	h     windows.Handle // Bulk-Übertragungen
	hIntr windows.Handle // eigener Zugriff für Tastenereignisse

	closeOnce sync.Once
}

var _ esci2.Transport = (*Device)(nil)

func openPath(path string) (windows.Handle, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	return windows.CreateFile(p,
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OVERLAPPED, 0)
}

// List liefert alle Geräte, die usbscan.sys gerade bereitstellt.
func List() []ID {
	var out []ID
	for i := 0; i < 32; i++ {
		path := fmt.Sprintf(`\\.\Usbscan%d`, i)
		h, err := openPath(path)
		if err != nil {
			continue
		}
		raw := heap(int(unsafe.Sizeof(deviceDescriptor{})))
		n, err := ioctl(h, ioctlGetDeviceDescriptor, raw, 2*time.Second)
		windows.CloseHandle(h)
		if err != nil || int(n) < len(raw) {
			continue
		}
		dd := *(*deviceDescriptor)(unsafe.Pointer(&raw[0]))
		out = append(out, ID{Path: path, VendorID: dd.VendorID, ProductID: dd.ProductID})
	}
	return out
}

// ErrNotFound heißt: Das Gerät ist nicht angeschlossen oder aus.
var ErrNotFound = errors.New("usbscan: Scanner nicht gefunden")

// Open öffnet das erste Gerät mit dieser Hersteller- und Produktnummer.
// productID 0 nimmt jedes Gerät des Herstellers.
func Open(vendorID, productID uint16) (*Device, error) {
	for _, id := range List() {
		if id.VendorID != vendorID || (productID != 0 && id.ProductID != productID) {
			continue
		}
		h, err := openPath(id.Path)
		if err != nil {
			return nil, fmt.Errorf("usbscan: %s lässt sich nicht öffnen: %w", id.Path, err)
		}
		d := &Device{ID: id, h: h}
		d.Pipes = d.readPipes()
		// Ein zweiter Zugriff nur für Ereignisse, damit ein Abbruch dort
		// keine laufende Bildübertragung trifft.
		if hi, err := openPath(id.Path); err == nil {
			d.hIntr = hi
		} else {
			d.hIntr = h
		}
		return d, nil
	}
	return nil, ErrNotFound
}

func (d *Device) readPipes() []Pipe {
	// USBSCAN_PIPE_CONFIGURATION: ULONG Anzahl, danach je Endpunkt
	// USHORT MaximumPacketSize, UCHAR EndpointAddress, UCHAR Interval,
	// ULONG PipeType.
	buf := heap(4 + 8*8)
	n, err := ioctl(d.h, ioctlGetPipeConfiguration, buf, 2*time.Second)
	if err != nil || n < 4 {
		return nil
	}
	count := int(*(*uint32)(unsafe.Pointer(&buf[0])))
	var out []Pipe
	for i := 0; i < count && 4+(i+1)*8 <= int(n); i++ {
		e := buf[4+i*8:]
		typ := *(*uint32)(unsafe.Pointer(&e[4]))
		p := Pipe{MaxPacket: uint16(e[0]) | uint16(e[1])<<8, Address: e[2]}
		switch typ {
		case 0:
			p.Type = "control"
		case 1:
			p.Type = "isochronous"
		case 2:
			if p.Address&0x80 != 0 {
				p.Type = "bulk-in"
			} else {
				p.Type = "bulk-out"
			}
		case 3:
			p.Type = "interrupt"
		default:
			p.Type = fmt.Sprintf("typ%d", typ)
		}
		out = append(out, p)
	}
	return out
}

// HasInterrupt meldet, ob das Gerät einen Interrupt-Endpunkt hat.
func (d *Device) HasInterrupt() bool {
	for _, p := range d.Pipes {
		if p.Type == "interrupt" {
			return true
		}
	}
	return false
}

// overlapped führt eine asynchrone Operation mit Frist aus. Der Kernel
// behält Zeiger auf ov und den Puffer, bis die Operation endet. ov geht
// an einen Funktionswert und liegt deshalb auf dem Heap (siehe
// `go build -gcflags=-m`), der Stack darf wachsen.
func overlapped(h windows.Handle, timeout time.Duration, start func(ov *windows.Overlapped) error) (uint32, error) {
	ev, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(ev)
	ov := new(windows.Overlapped)
	ov.HEvent = ev
	defer runtime.KeepAlive(ov)

	err = start(ov)
	if err != nil && !errors.Is(err, windows.ERROR_IO_PENDING) {
		return 0, err
	}
	if err != nil {
		ms := uint32(timeout / time.Millisecond)
		if timeout <= 0 {
			ms = windows.INFINITE
		}
		r, werr := windows.WaitForSingleObject(ev, ms)
		if werr != nil {
			return 0, werr
		}
		if r == uint32(windows.WAIT_TIMEOUT) {
			windows.CancelIoEx(h, ov)
			var n uint32
			// Warten, bis der Kernel den Abbruch bestätigt und ov freigibt.
			gerr := windows.GetOverlappedResult(h, ov, &n, true)
			if gerr == nil && n > 0 {
				// Die Daten kamen genau im Moment des Abbruchs noch an.
				return n, nil
			}
			return 0, esci2.ErrTimeout
		}
	}
	var n uint32
	if err := windows.GetOverlappedResult(h, ov, &n, true); err != nil {
		return n, err
	}
	return n, nil
}

// heap liefert einen Puffer, der sicher auf dem Heap liegt. Ein Puffer auf
// dem Stack könnte umziehen, während der Kernel noch hineinschreibt.
//
//go:noinline
func heap(n int) []byte { return make([]byte, n) }

// ioctl erwartet einen Puffer von heap().
func ioctl(h windows.Handle, code uint32, out []byte, timeout time.Duration) (uint32, error) {
	return overlapped(h, timeout, func(ov *windows.Overlapped) error {
		var n uint32
		return windows.DeviceIoControl(h, code, nil, 0, &out[0], uint32(len(out)), &n, ov)
	})
}

func (d *Device) Write(p []byte) error {
	buf := heap(len(p))
	copy(buf, p)
	n, err := overlapped(d.h, 30*time.Second, func(ov *windows.Overlapped) error {
		var done uint32
		return windows.WriteFile(d.h, buf, &done, ov)
	})
	if err != nil {
		return fmt.Errorf("usbscan: Schreiben: %w", err)
	}
	if int(n) != len(p) {
		return fmt.Errorf("usbscan: nur %d von %d Byte geschrieben", n, len(p))
	}
	return nil
}

func (d *Device) Read(p []byte, timeout time.Duration) (int, error) {
	// Kleine Puffer können beim Aufrufer auf dem Stack liegen. Große
	// (Bilddaten) liegen immer auf dem Heap und werden direkt gefüllt.
	buf := p
	if len(p) <= 4096 {
		buf = heap(len(p))
	}
	n, err := overlapped(d.h, timeout, func(ov *windows.Overlapped) error {
		var done uint32
		return windows.ReadFile(d.h, buf, &done, ov)
	})
	if errors.Is(err, esci2.ErrTimeout) {
		return 0, err
	}
	if len(p) <= 4096 {
		copy(p, buf[:n])
	}
	if err != nil {
		return int(n), fmt.Errorf("usbscan: Lesen: %w", err)
	}
	return int(n), nil
}

func (d *Device) ReadInterrupt(p []byte, timeout time.Duration) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	buf := heap(len(p))
	n, err := ioctl(d.hIntr, ioctlWaitOnDeviceEvent, buf, timeout)
	if errors.Is(err, esci2.ErrTimeout) {
		return 0, err
	}
	if err != nil {
		return 0, fmt.Errorf("usbscan: Warten auf Tastenereignis: %w", err)
	}
	return copy(p, buf[:n]), nil
}

func (d *Device) Close() error {
	d.closeOnce.Do(func() {
		windows.CancelIoEx(d.h, nil)
		if d.hIntr != d.h {
			windows.CancelIoEx(d.hIntr, nil)
			windows.CloseHandle(d.hIntr)
		}
		windows.CloseHandle(d.h)
	})
	return nil
}
