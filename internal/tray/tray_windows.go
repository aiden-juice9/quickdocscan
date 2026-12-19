// Package tray shows the program in the notification area of the taskbar.
package tray

import (
	"context"
	"errors"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"

	"quickdocscan/internal/icon"
)

// Item is an entry in the menu of the icon.
type Item struct {
	Label     string
	Default   bool // bold; the same action as a left click
	Separator bool
	Do        func()
}

// Options describes the icon.
type Options struct {
	Tip     string // text shown on hover
	OnClick func() // left click
	// Items returns the menu for a right click. It is called each time
	// the menu opens.
	Items func() []Item
}

var (
	user32  = windows.NewLazySystemDLL("user32.dll")
	shell32 = windows.NewLazySystemDLL("shell32.dll")

	procRegisterClass   = user32.NewProc("RegisterClassExW")
	procCreateWindow    = user32.NewProc("CreateWindowExW")
	procDestroyWindow   = user32.NewProc("DestroyWindow")
	procDefWindowProc   = user32.NewProc("DefWindowProcW")
	procPostMessage     = user32.NewProc("PostMessageW")
	procPostQuitMessage = user32.NewProc("PostQuitMessage")
	procGetMessage      = user32.NewProc("GetMessageW")
	procTranslate       = user32.NewProc("TranslateMessage")
	procDispatch        = user32.NewProc("DispatchMessageW")
	procRegisterMessage = user32.NewProc("RegisterWindowMessageW")
	procCreatePopupMenu = user32.NewProc("CreatePopupMenu")
	procAppendMenu      = user32.NewProc("AppendMenuW")
	procSetMenuDefault  = user32.NewProc("SetMenuDefaultItem")
	procTrackPopupMenu  = user32.NewProc("TrackPopupMenu")
	procDestroyMenu     = user32.NewProc("DestroyMenu")
	procGetCursorPos    = user32.NewProc("GetCursorPos")
	procSetForeground   = user32.NewProc("SetForegroundWindow")
	procGetMetrics      = user32.NewProc("GetSystemMetrics")
	procDestroyIcon     = user32.NewProc("DestroyIcon")
	procSetDpiAwareness = user32.NewProc("SetProcessDpiAwarenessContext")
	procNotifyIcon      = shell32.NewProc("Shell_NotifyIconW")
	procGetModuleHandle = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetModuleHandleW")
)

const (
	wmNull      = 0x0000
	wmDestroy   = 0x0002
	wmClose     = 0x0010
	wmLButtonUp = 0x0202
	wmRButtonUp = 0x0205
	wmTray      = 0x8000 + 1 // WM_APP + 1: messages of the icon

	nimAdd    = 0
	nimDelete = 2
	nifMsg    = 1
	nifIcon   = 2
	nifTip    = 4

	mfString    = 0x0000
	mfSeparator = 0x0800

	tpmRightButton = 0x0002
	tpmNoNotify    = 0x0080
	tpmReturnCmd   = 0x0100

	smCxSmIcon = 49
)

type wndClassEx struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	IconSm     uintptr
}

type point struct{ X, Y int32 }

type message struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      point
}

// notifyIconData is NOTIFYICONDATAW.
type notifyIconData struct {
	Size            uint32
	Hwnd            uintptr
	ID              uint32
	Flags           uint32
	CallbackMessage uint32
	Icon            uintptr
	Tip             [128]uint16
	State           uint32
	StateMask       uint32
	Info            [256]uint16
	Version         uint32
	InfoTitle       [64]uint16
	InfoFlags       uint32
	GuidItem        windows.GUID
	BalloonIcon     uintptr
}

// State of the one icon. Everything runs on the thread of Run.
var (
	opts           Options
	hwnd           uintptr
	hicon          uintptr
	taskbarCreated uint32
)

func utf16(s string) *uint16 { p, _ := windows.UTF16PtrFromString(s); return p }

func data() *notifyIconData {
	d := &notifyIconData{Hwnd: hwnd, ID: 1}
	d.Size = uint32(unsafe.Sizeof(*d))
	return d
}

func add() {
	d := data()
	d.Flags = nifMsg | nifIcon | nifTip
	d.CallbackMessage = wmTray
	d.Icon = hicon
	tip, _ := windows.UTF16FromString(opts.Tip)
	copy(d.Tip[:len(d.Tip)-1], tip)
	procNotifyIcon.Call(nimAdd, uintptr(unsafe.Pointer(d)))
}

// Run shows the icon until ctx ends.
func Run(ctx context.Context, o Options) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	opts = o
	procSetDpiAwareness.Call(^uintptr(3)) // PER_MONITOR_AWARE_V2

	size, _, _ := procGetMetrics.Call(smCxSmIcon)
	if size == 0 {
		size = 16
	}
	hicon = icon.Handle(int(size))
	if hicon == 0 {
		return errors.New("tray: Symbol lässt sich nicht anlegen")
	}
	defer procDestroyIcon.Call(hicon)

	// An invisible window receives the messages of the icon.
	instance, _, _ := procGetModuleHandle.Call(0)
	class := utf16("quickdocscan-tray")
	wc := wndClassEx{WndProc: windows.NewCallback(wndProc), Instance: instance, ClassName: class}
	wc.Size = uint32(unsafe.Sizeof(wc))
	procRegisterClass.Call(uintptr(unsafe.Pointer(&wc)))
	hwnd, _, _ = procCreateWindow.Call(0, uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(utf16(o.Tip))),
		0, 0, 0, 0, 0, 0, 0, instance, 0)
	if hwnd == 0 {
		return errors.New("tray: Fenster für das Symbol lässt sich nicht anlegen")
	}
	// When Explorer restarts, the icon is gone. Explorer then sends this
	// message.
	id, _, _ := procRegisterMessage.Call(uintptr(unsafe.Pointer(utf16("TaskbarCreated"))))
	taskbarCreated = uint32(id)
	add()

	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			procPostMessage.Call(hwnd, wmClose, 0, 0)
		case <-done:
		}
	}()

	var msg message
	for {
		r, _, _ := procGetMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(r) <= 0 {
			return nil
		}
		procTranslate.Call(uintptr(unsafe.Pointer(&msg)))
		procDispatch.Call(uintptr(unsafe.Pointer(&msg)))
	}
}

func wndProc(h, msg, wparam, lparam uintptr) uintptr {
	switch uint32(msg) {
	case wmTray:
		switch lparam & 0xFFFF {
		case wmLButtonUp:
			if opts.OnClick != nil {
				go opts.OnClick()
			}
		case wmRButtonUp:
			menu(h)
		}
		return 0
	case taskbarCreated:
		add()
		return 0
	case wmClose:
		procDestroyWindow.Call(h)
		return 0
	case wmDestroy:
		procNotifyIcon.Call(nimDelete, uintptr(unsafe.Pointer(data())))
		procPostQuitMessage.Call(0)
		return 0
	}
	ret, _, _ := procDefWindowProc.Call(h, msg, wparam, lparam)
	return ret
}

func menu(h uintptr) {
	m, _, _ := procCreatePopupMenu.Call()
	if m == 0 {
		return
	}
	defer procDestroyMenu.Call(m)
	var items []Item
	if opts.Items != nil {
		items = opts.Items()
	}
	for i, it := range items {
		if it.Separator {
			procAppendMenu.Call(m, mfSeparator, 0, 0)
			continue
		}
		procAppendMenu.Call(m, mfString, uintptr(i+1), uintptr(unsafe.Pointer(utf16(it.Label))))
		if it.Default {
			procSetMenuDefault.Call(m, uintptr(i+1), 0)
		}
	}
	var p point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&p)))
	// SetForegroundWindow before and WM_NULL after TrackPopupMenu make
	// the menu close on a click beside it.
	procSetForeground.Call(h)
	cmd, _, _ := procTrackPopupMenu.Call(m, tpmRightButton|tpmNoNotify|tpmReturnCmd,
		uintptr(p.X), uintptr(p.Y), 0, h, 0)
	procPostMessage.Call(h, wmNull, 0, 0)
	if i := int(cmd) - 1; i >= 0 && i < len(items) && items[i].Do != nil {
		go items[i].Do()
	}
}
