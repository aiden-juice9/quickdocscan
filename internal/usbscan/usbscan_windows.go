//go:build windows

// Package usbscan talks to the scanner through the Windows kernel driver
// usbscan.sys. The driver is part of Windows and exposes the device as
// the file \\.\UsbscanN: ReadFile and WriteFile go to the bulk
// endpoints, an IOCTL waits on the interrupt endpoint.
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

// IOCTL codes from usbscan.h (FILE_DEVICE_USB_SCAN = 0x8000, index 0x800).
const (
	ioctlWaitOnDeviceEvent    = 0x80002008
	ioctlGetDeviceDescriptor  = 0x80002018
	ioctlGetPipeConfiguration = 0x80002028
)

type deviceDescriptor struct {
	VendorID, ProductID, BcdDevice, LanguageID uint16
}

// ID describes a device that was found.
type ID struct {
	Path      string
	VendorID  uint16
	ProductID uint16
}

// Pipe describes a USB endpoint of the device.
type Pipe struct {
	Type      string // control, isochronous, bulk-in, bulk-out, interrupt
	Address   uint8
	MaxPacket uint16
}

type Device struct {
	ID    ID
	Pipes []Pipe

	h     windows.Handle // bulk transfers
	hIntr windows.Handle // separate handle for button events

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

// List returns all devices that usbscan.sys currently exposes.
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

// ErrNotFound means the device is not connected or switched off.
var ErrNotFound = errors.New("usbscan: Scanner nicht gefunden")

// Open opens the first device with this vendor and product ID.
// productID 0 matches any device of the vendor.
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
		// A second handle for events only. Cancelling I/O on it does not
		// affect a running image transfer on h.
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
	// USBSCAN_PIPE_CONFIGURATION: ULONG count, then per endpoint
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

// HasInterrupt reports whether the device has an interrupt endpoint.
func (d *Device) HasInterrupt() bool {
	for _, p := range d.Pipes {
		if p.Type == "interrupt" {
			return true
		}
	}
	return false
}

// overlapped runs an asynchronous operation with a timeout. The kernel
// keeps pointers to ov and to the buffer until the operation ends. ov is
// heap-allocated (it is passed to a function value, see
// `go build -gcflags=-m`) and does not move when the stack grows.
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
			// Waits until the kernel confirms the cancellation and releases ov.
			gerr := windows.GetOverlappedResult(h, ov, &n, true)
			if gerr == nil && n > 0 {
				// The data arrived at the moment of the cancellation.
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

// heap returns a buffer that is allocated on the heap. A buffer on the
// stack can move while the kernel still writes into it.
//
//go:noinline
func heap(n int) []byte { return make([]byte, n) }

// ioctl expects a buffer from heap().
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
	// Buffers up to 4096 bytes may live on the caller's stack and get a
	// heap copy. Larger ones (image data) are on the heap, filled directly.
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
