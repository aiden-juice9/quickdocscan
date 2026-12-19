//go:build windows

package window

import (
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Der Ordnerdialog von Windows (IFileOpenDialog mit FOS_PICKFOLDERS),
// direkt über COM angesprochen.

var (
	ole32   = windows.NewLazySystemDLL("ole32.dll")
	shell32 = windows.NewLazySystemDLL("shell32.dll")

	procCoCreateInstance  = ole32.NewProc("CoCreateInstance")
	procItemFromParseName = shell32.NewProc("SHCreateItemFromParsingName")

	clsidFileOpenDialog = windows.GUID{Data1: 0xDC1C5A9C, Data2: 0xE88A, Data3: 0x4DDE, Data4: [8]byte{0xA5, 0xA1, 0x60, 0xF8, 0x2A, 0x20, 0xAE, 0xF7}}
	iidFileOpenDialog   = windows.GUID{Data1: 0xD57C7288, Data2: 0xD4AD, Data3: 0x4768, Data4: [8]byte{0xBE, 0x02, 0x9D, 0x96, 0x95, 0x32, 0xD9, 0x60}}
	iidShellItem        = windows.GUID{Data1: 0x43826D1E, Data2: 0xE718, Data3: 0x42EE, Data4: [8]byte{0xBC, 0x55, 0xA1, 0xE2, 0x61, 0xC3, 0x7B, 0xFE}}
)

const (
	clsctxInprocServer = 1

	// Plätze in den Funktionstabellen der COM-Schnittstellen.
	comRelease           = 2
	dialogShow           = 3
	dialogSetOptions     = 9
	dialogGetOptions     = 10
	dialogSetFolder      = 12
	dialogSetTitle       = 17
	dialogSetOkLabel     = 18
	dialogGetResult      = 20
	itemGetDisplayName   = 5
	fosPickFolders       = 0x20
	fosForceFileSystem   = 0x40
	fosPathMustExist     = 0x800
	sigdnFileSystemPath  = 0x80058000
	comTableSizeForIndex = 32
)

// comCall ruft die Funktion index der COM-Schnittstelle obj auf und
// meldet, ob sie gelungen ist.
func comCall(obj unsafe.Pointer, index int, args ...uintptr) bool {
	table := *(**[comTableSizeForIndex]uintptr)(obj)
	all := append([]uintptr{uintptr(obj)}, args...)
	hr, _, _ := syscall.SyscallN(table[index], all...)
	return int32(hr) >= 0
}

// pickFolder shows the folder dialog above the window owner. start is the
// folder the dialog opens in. title and okLabel are the texts of the
// dialog and of its button; if empty, the texts of Windows stay. ok is
// false when the user cancels.
func pickFolder(owner uintptr, start, title, okLabel string) (path string, ok bool) {
	var dialog unsafe.Pointer
	hr, _, _ := procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidFileOpenDialog)), 0, clsctxInprocServer,
		uintptr(unsafe.Pointer(&iidFileOpenDialog)), uintptr(unsafe.Pointer(&dialog)))
	if int32(hr) < 0 || dialog == nil {
		return "", false
	}
	defer comCall(dialog, comRelease)

	var options uint32
	comCall(dialog, dialogGetOptions, uintptr(unsafe.Pointer(&options)))
	comCall(dialog, dialogSetOptions, uintptr(options|fosPickFolders|fosForceFileSystem|fosPathMustExist))
	if title != "" {
		comCall(dialog, dialogSetTitle, uintptr(unsafe.Pointer(utf16(title))))
	}
	if okLabel != "" {
		comCall(dialog, dialogSetOkLabel, uintptr(unsafe.Pointer(utf16(okLabel))))
	}

	if start != "" {
		var item unsafe.Pointer
		hr, _, _ := procItemFromParseName.Call(uintptr(unsafe.Pointer(utf16(start))), 0,
			uintptr(unsafe.Pointer(&iidShellItem)), uintptr(unsafe.Pointer(&item)))
		if int32(hr) >= 0 && item != nil {
			comCall(dialog, dialogSetFolder, uintptr(item))
			comCall(item, comRelease)
		}
	}

	if !comCall(dialog, dialogShow, owner) {
		return "", false // abgebrochen
	}
	var result unsafe.Pointer
	if !comCall(dialog, dialogGetResult, uintptr(unsafe.Pointer(&result))) || result == nil {
		return "", false
	}
	defer comCall(result, comRelease)
	var name *uint16
	if !comCall(result, itemGetDisplayName, sigdnFileSystemPath, uintptr(unsafe.Pointer(&name))) || name == nil {
		return "", false
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(name))
	return windows.UTF16PtrToString(name), true
}
