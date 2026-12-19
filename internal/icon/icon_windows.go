package icon

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var procCreateIcon = windows.NewLazySystemDLL("user32.dll").NewProc("CreateIconFromResourceEx")

// Handle legt ein Windows-Symbol (HICON) in der gewünschten Kantenlänge
// an. Das Ergebnis ist 0, wenn das nicht gelingt.
func Handle(size int) uintptr {
	data := Entry(size)
	if len(data) == 0 {
		return 0
	}
	const version = 0x00030000
	h, _, _ := procCreateIcon.Call(
		uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)),
		1, version, uintptr(size), uintptr(size), 0)
	return h
}
