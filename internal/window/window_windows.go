//go:build windows

// Package window zeigt die Oberfläche in einem eigenen Fenster (WebView2).
package window

import (
	"errors"
	"runtime"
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
)

// ErrNoRuntime heißt: Die WebView2-Laufzeit fehlt.
var ErrNoRuntime = errors.New("window: WebView2-Laufzeit nicht gefunden")

// Open zeigt url in einem Fenster und kehrt zurück, wenn es geschlossen
// wird. Läuft schon ein Fenster, holt es dieses nach vorn.
func Open(url, dataDir string) error {
	name, _ := windows.UTF16PtrFromString("Local\\quickdocscan-fenster")
	mutex, err := windows.CreateMutex(nil, false, name)
	if err == windows.ERROR_ALREADY_EXISTS {
		t, _ := windows.UTF16PtrFromString(title)
		if hwnd, _, _ := procFindWindow.Call(0, uintptr(unsafe.Pointer(t))); hwnd != 0 {
			if iconic, _, _ := procIsIconic.Call(hwnd); iconic != 0 {
				procShowWindow.Call(hwnd, 9) // SW_RESTORE
			}
			procSetForeground.Call(hwnd)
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
	w.SetSize(760, 520, webview2.HintMin)
	w.Navigate(url)
	w.Run()
	return nil
}
