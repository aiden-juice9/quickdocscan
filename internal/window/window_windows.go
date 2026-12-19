//go:build windows

// Package window zeigt die Oberfläche in einem eigenen Fenster (WebView2).
//
// Das Fenster hat keine Titelleiste von Windows. Die Kopfzeile der Seite
// übernimmt deren Aufgaben: Sie verschiebt das Fenster und trägt die
// Knöpfe zum Minimieren, Maximieren und Schließen (web/window.js).
package window

import (
	"errors"
	"runtime"
	"time"
	"unsafe"

	webview2 "github.com/jchv/go-webview2"
	"golang.org/x/sys/windows"
)

const title = "Quick Document Scan"

var (
	user32              = windows.NewLazySystemDLL("user32.dll")
	procFindWindow      = user32.NewProc("FindWindowW")
	procSetForeground   = user32.NewProc("SetForegroundWindow")
	procShowWindow      = user32.NewProc("ShowWindow")
	procIsIconic        = user32.NewProc("IsIconic")
	procIsZoomed        = user32.NewProc("IsZoomed")
	procSetWindowLong   = user32.NewProc("SetWindowLongPtrW")
	procCallWindowProc  = user32.NewProc("CallWindowProcW")
	procSetWindowPos    = user32.NewProc("SetWindowPos")
	procPostMessage     = user32.NewProc("PostMessageW")
	procReleaseCapture  = user32.NewProc("ReleaseCapture")
	procGetForeground   = user32.NewProc("GetForegroundWindow")
	procGetCursorPos    = user32.NewProc("GetCursorPos")
	procGetDblClickTime = user32.NewProc("GetDoubleClickTime")
	procGetDpiForWindow = user32.NewProc("GetDpiForWindow")
	procMetricsForDpi   = user32.NewProc("GetSystemMetricsForDpi")
)

const (
	wmSize          = 0x0005
	wmActivate      = 0x0006
	wmClose         = 0x0010
	wmNCCalcSize    = 0x0083
	wmNCLButtonDown = 0x00A1

	htCaption = 2
	htTop     = 12

	swMaximize = 3
	swMinimize = 6
	swRestore  = 9

	smCXSizeFrame     = 32
	smCYSizeFrame     = 33
	smCXPaddedBorder  = 92
	swpFrameChanged   = 0x0020
	swpNoMoveSizeZ    = 0x0001 | 0x0002 | 0x0004
	gwlpWndProc       = ^uintptr(3) // -4
	sizeMaximized     = 2
	dragSlopPixels    = 4
	defaultDblClickMS = 500
)

// ErrNoRuntime heißt: Die WebView2-Laufzeit fehlt.
var ErrNoRuntime = errors.New("window: WebView2-Laufzeit nicht gefunden")

type rect struct{ Left, Top, Right, Bottom int32 }
type point struct{ X, Y int32 }

// Zustand des einen Fensters. Alles läuft auf dem Fenster-Thread.
var (
	view     webview2.WebView
	hwnd     uintptr
	oldProc  uintptr
	lastDown time.Time
	lastPos  point
)

// Open zeigt url in einem Fenster und kehrt zurück, wenn es geschlossen
// wird. Läuft schon ein Fenster, holt es dieses nach vorn.
func Open(url, dataDir string) error {
	name, _ := windows.UTF16PtrFromString("Local\\quickdocscan-fenster")
	mutex, err := windows.CreateMutex(nil, false, name)
	if err == windows.ERROR_ALREADY_EXISTS {
		t, _ := windows.UTF16PtrFromString(title)
		if h, _, _ := procFindWindow.Call(0, uintptr(unsafe.Pointer(t))); h != 0 {
			if iconic, _, _ := procIsIconic.Call(h); iconic != 0 {
				procShowWindow.Call(h, swRestore)
			}
			procSetForeground.Call(h)
		}
		return nil
	}
	if mutex != 0 {
		defer windows.CloseHandle(mutex)
	}

	runtime.LockOSThread()
	w := webview2.NewWithOptions(webview2.WebViewOptions{
		DataPath:  dataDir,
		AutoFocus: true,
		WindowOptions: webview2.WindowOptions{
			Title: title, Width: 1240, Height: 860, Center: true,
		},
	})
	if w == nil {
		return ErrNoRuntime
	}
	defer w.Destroy()
	view, hwnd = w, uintptr(w.Window())

	// Die Seite ruft diese Funktionen aus web/window.js auf.
	w.Bind("winAction", action)
	w.Bind("winState", state)

	// Eigene Fensterprozedur vor die der Bibliothek setzen und Windows
	// den Rahmen neu berechnen lassen.
	oldProc, _, _ = procSetWindowLong.Call(hwnd, gwlpWndProc, windows.NewCallback(wndProc))
	procSetWindowPos.Call(hwnd, 0, 0, 0, 0, 0, swpFrameChanged|swpNoMoveSizeZ)

	w.SetSize(760, 520, webview2.HintMin)
	w.Navigate(url)
	w.Run()
	return nil
}

func wndProc(h, msg, wparam, lparam uintptr) uintptr {
	switch msg {
	case wmNCCalcSize:
		if wparam == 0 {
			break
		}
		// Windows rechnet links, rechts und unten den unsichtbaren
		// Rand zum Größenziehen ab. Oben bleibt nichts stehen: Die
		// Seite reicht bis an die Fensterkante.
		r := (*rect)(pointer(lparam))
		top := r.Top
		procCallWindowProc.Call(oldProc, h, msg, wparam, lparam)
		r.Top = top
		if zoomed, _, _ := procIsZoomed.Call(h); zoomed != 0 {
			// Ein maximiertes Fenster ragt um die Rahmenbreite über
			// den Bildschirm hinaus.
			r.Top += frameHeight(h)
		}
		return 0
	case wmSize, wmActivate:
		ret, _, _ := procCallWindowProc.Call(oldProc, h, msg, wparam, lparam)
		pushState()
		return ret
	}
	ret, _, _ := procCallWindowProc.Call(oldProc, h, msg, wparam, lparam)
	return ret
}

// pointer macht aus einem Zeiger, den Windows als Zahl übergibt, wieder
// einen Zeiger.
func pointer(p uintptr) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&p)) }

func frameHeight(h uintptr) int32 {
	dpi, _, _ := procGetDpiForWindow.Call(h)
	if dpi == 0 {
		dpi = 96
	}
	frame, _, _ := procMetricsForDpi.Call(smCYSizeFrame, dpi)
	pad, _, _ := procMetricsForDpi.Call(smCXPaddedBorder, dpi)
	return int32(frame + pad)
}

func state() map[string]bool {
	zoomed, _, _ := procIsZoomed.Call(hwnd)
	fg, _, _ := procGetForeground.Call()
	return map[string]bool{"maximized": zoomed != 0, "active": fg == hwnd}
}

func pushState() {
	if view == nil {
		return
	}
	s := state()
	js := "window.__winState&&window.__winState({maximized:false,active:false})"
	switch {
	case s["maximized"] && s["active"]:
		js = "window.__winState&&window.__winState({maximized:true,active:true})"
	case s["maximized"]:
		js = "window.__winState&&window.__winState({maximized:true,active:false})"
	case s["active"]:
		js = "window.__winState&&window.__winState({maximized:false,active:true})"
	}
	view.Eval(js)
}

func toggleMaximize() {
	if zoomed, _, _ := procIsZoomed.Call(hwnd); zoomed != 0 {
		procShowWindow.Call(hwnd, swRestore)
	} else {
		procShowWindow.Call(hwnd, swMaximize)
	}
}

// action führt einen Fensterbefehl der Seite aus.
func action(name string) {
	switch name {
	case "min":
		procShowWindow.Call(hwnd, swMinimize)
	case "max":
		toggleMaximize()
	case "close":
		procPostMessage.Call(hwnd, wmClose, 0, 0)
	case "drag":
		// Zwei Drücke kurz nacheinander an derselben Stelle sind ein
		// Doppelklick. Das Verschieben schluckt das zweite Loslassen,
		// deshalb erkennt die Seite den Doppelklick nicht selbst.
		var p point
		procGetCursorPos.Call(uintptr(unsafe.Pointer(&p)))
		limit, _, _ := procGetDblClickTime.Call()
		if limit == 0 {
			limit = defaultDblClickMS
		}
		near := abs(p.X-lastPos.X) <= dragSlopPixels && abs(p.Y-lastPos.Y) <= dragSlopPixels
		if near && time.Since(lastDown) < time.Duration(limit)*time.Millisecond {
			lastDown = time.Time{}
			toggleMaximize()
			return
		}
		lastDown, lastPos = time.Now(), p
		procReleaseCapture.Call()
		procPostMessage.Call(hwnd, wmNCLButtonDown, htCaption, 0)
	case "resize-top":
		procReleaseCapture.Call()
		procPostMessage.Call(hwnd, wmNCLButtonDown, htTop, 0)
	}
}

func abs(v int32) int32 {
	if v < 0 {
		return -v
	}
	return v
}
