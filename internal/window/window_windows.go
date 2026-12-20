//go:build windows

// Package window shows the interface in a window of its own (WebView2).
//
// The window has no Windows title bar. The header bar of the page takes
// over its tasks: it moves the window and carries the buttons to
// minimise, maximise and close it (web/window.js).
//
// The window can be preloaded hidden (Options.Hidden) and stays loaded
// after it is closed (Options.KeepLoaded). A second call then only shows
// it.
package window

import (
	"encoding/json"
	"errors"
	"html"
	"os"
	"runtime"
	"strings"
	"time"
	"unsafe"

	"github.com/jchv/go-webview2/pkg/edge"
	"golang.org/x/sys/windows"

	"quickdocscan/internal/icon"
)

const title = "Quick Document Scan"

// Options controls how the window starts.
type Options struct {
	// Instance distinguishes several services on one machine, for
	// example the address the service listens on.
	Instance string
	// Hidden loads the window without showing it.
	Hidden bool
	// KeepLoaded hides the window on close and does not end it. The
	// next open then only shows it.
	KeepLoaded bool
	// Background is the colour of the empty window (0xRRGGBB) until the
	// page is drawn.
	Background uint32
	// Alive checks whether the own service answers at the address.
	// answered: something listens there. genuine: it is the own service.
	// The window asks every second. If the service stops answering or a
	// foreign program answers, it replaces the page with a notice. The
	// notice sends no requests and so no access cookie.
	Alive func() (answered, genuine bool)
	// Texts returns the texts the window shows outside the page. It is
	// called each time such a text is needed.
	Texts func() Texts
	// TakeButton lets the program take over the scan button and reports
	// whether that worked. The page starts it with the command
	// "take-button".
	TakeButton func() bool
}

// Texts are the texts outside the page: the notice shown without a
// connection to the service, and the folder dialog.
type Texts struct {
	Lang         string // language code for <html lang>
	OfflineTitle string
	OfflineText  string
	OfflineClose string
	FolderTitle  string // title of the folder dialog
	FolderOK     string // button of the folder dialog
}

// texts returns the current texts, or empty ones if Options.Texts is nil.
func texts() Texts {
	if textsFn == nil {
		return Texts{}
	}
	return textsFn()
}

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	gdi32    = windows.NewLazySystemDLL("gdi32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procFindWindow       = user32.NewProc("FindWindowW")
	procSetForeground    = user32.NewProc("SetForegroundWindow")
	procAllowForeground  = user32.NewProc("AllowSetForegroundWindow")
	procShowWindow       = user32.NewProc("ShowWindow")
	procUpdateWindow     = user32.NewProc("UpdateWindow")
	procIsIconic         = user32.NewProc("IsIconic")
	procIsZoomed         = user32.NewProc("IsZoomed")
	procIsWindowVisible  = user32.NewProc("IsWindowVisible")
	procRegisterClass    = user32.NewProc("RegisterClassExW")
	procCreateWindow     = user32.NewProc("CreateWindowExW")
	procDestroyWindow    = user32.NewProc("DestroyWindow")
	procSetWindowPos     = user32.NewProc("SetWindowPos")
	procDefWindowProc    = user32.NewProc("DefWindowProcW")
	procPostMessage      = user32.NewProc("PostMessageW")
	procPostQuitMessage  = user32.NewProc("PostQuitMessage")
	procGetMessage       = user32.NewProc("GetMessageW")
	procTranslateMessage = user32.NewProc("TranslateMessage")
	procDispatchMessage  = user32.NewProc("DispatchMessageW")
	procRegisterMessage  = user32.NewProc("RegisterWindowMessageW")
	procReleaseCapture   = user32.NewProc("ReleaseCapture")
	procSetFocus         = user32.NewProc("SetFocus")
	procGetForeground    = user32.NewProc("GetForegroundWindow")
	procGetCursorPos     = user32.NewProc("GetCursorPos")
	procGetDblClickTime  = user32.NewProc("GetDoubleClickTime")
	procGetDpiForWindow  = user32.NewProc("GetDpiForWindow")
	procGetDpiForSystem  = user32.NewProc("GetDpiForSystem")
	procMetricsForDpi    = user32.NewProc("GetSystemMetricsForDpi")
	procGetMetrics       = user32.NewProc("GetSystemMetrics")
	procSetDpiAwareness  = user32.NewProc("SetProcessDpiAwarenessContext")
	procSystemParameters = user32.NewProc("SystemParametersInfoW")
	procLoadCursor       = user32.NewProc("LoadCursorW")
	procLoadIcon         = user32.NewProc("LoadIconW")
	procCreateSolidBrush = gdi32.NewProc("CreateSolidBrush")
	procGetModuleHandle  = kernel32.NewProc("GetModuleHandleW")
)

const (
	wmDestroy       = 0x0002
	wmMove          = 0x0003
	wmSize          = 0x0005
	wmActivate      = 0x0006
	wmClose         = 0x0010
	wmGetMinMaxInfo = 0x0024
	wmNCCalcSize    = 0x0083
	wmNCLButtonDown = 0x00A1
	wmMoving        = 0x0216
	wmApp           = 0x8000
	wmOnline        = wmApp + 1 // wparam 1: the service answers, 0: it does not
	wmPickFolder    = wmApp + 2 // show the folder dialog
	wmButtonDone    = wmApp + 3 // wparam 1: the scan button was taken over, 0: it was not

	wsOverlappedWindow = 0x00CF0000

	htCaption = 2
	htTop     = 12

	swHide     = 0
	swShow     = 5
	swMaximize = 3
	swMinimize = 6
	swRestore  = 9

	swpFrameChanged = 0x0020
	swpNoMoveSizeZ  = 0x0001 | 0x0002 | 0x0004 | 0x0010 // size, position, order and activation stay

	smCYSizeFrame    = 33
	smCXPaddedBorder = 92
	spiGetWorkArea   = 0x0030
	idcArrow         = 32512
	idiApplication   = 32512

	dragSlopPixels    = 4
	defaultDblClickMS = 500
	baseWidth         = 1240
	baseHeight        = 860
	minWidth          = 760
	minHeight         = 520
)

// ErrNoRuntime means: the WebView2 runtime is missing.
var ErrNoRuntime = errors.New("window: WebView2 runtime not found")

type rect struct{ Left, Top, Right, Bottom int32 }
type point struct{ X, Y int32 }

type minMaxInfo struct {
	Reserved, MaxSize, MaxPosition, MinTrackSize, MaxTrackSize point
}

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

type message struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      point
}

// State of the one window. Everything runs on the window thread.
var (
	browser      *edge.Chromium
	hwnd         uintptr
	keepLoaded   bool
	msgShow      uint32
	msgQuit      uint32
	pageURL      string
	pickStart    string // folder in which the folder dialog starts
	online       = true
	background   uint32
	textsFn      func() Texts
	takeButtonFn func() bool
	lastDown     time.Time
	lastPos      point
)

func utf16(s string) *uint16 { p, _ := windows.UTF16PtrFromString(s); return p }

// className returns the window class name of a service. It is unique per
// service. Show and Quit find the window by it.
func className(instance string) string {
	clean := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' {
			return r
		}
		return '-'
	}, instance)
	return "quickdocscan-" + clean
}

// Show brings up the running window of a service. It reports whether it
// found one.
func Show(instance string) bool {
	h, _, _ := procFindWindow.Call(uintptr(unsafe.Pointer(utf16(className(instance)))), 0)
	if h == 0 {
		return false
	}
	msgID, _, _ := procRegisterMessage.Call(uintptr(unsafe.Pointer(utf16("quickdocscan-show"))))
	// The window brings itself to the foreground. Windows permits that
	// only if the caller allows it.
	procAllowForeground.Call(^uintptr(0))
	procPostMessage.Call(h, msgID, 0, 0)
	return true
}

// Quit ends the running window of a service, a preloaded one included.
func Quit(instance string) {
	h, _, _ := procFindWindow.Call(uintptr(unsafe.Pointer(utf16(className(instance)))), 0)
	if h == 0 {
		return
	}
	msgID, _, _ := procRegisterMessage.Call(uintptr(unsafe.Pointer(utf16("quickdocscan-quit"))))
	procPostMessage.Call(h, msgID, 0, 0)
}

// Open shows url in a window and returns when the window ends. If a
// window for this service is already running, the call shows it and
// returns at once.
func Open(url, dataDir string, o Options) error {
	class := className(o.Instance)
	msgID, _, _ := procRegisterMessage.Call(uintptr(unsafe.Pointer(utf16("quickdocscan-show"))))
	msgShow = uint32(msgID)
	msgID, _, _ = procRegisterMessage.Call(uintptr(unsafe.Pointer(utf16("quickdocscan-quit"))))
	msgQuit = uint32(msgID)

	mutex, err := windows.CreateMutex(nil, false, utf16("Local\\"+class))
	if err == windows.ERROR_ALREADY_EXISTS {
		if o.Hidden {
			return nil
		}
		for try := 0; try < 50; try++ {
			if Show(o.Instance) {
				return nil
			}
			time.Sleep(100 * time.Millisecond) // the other window is just starting
		}
		return errors.New("window: running window not found")
	}
	if mutex != 0 {
		defer windows.CloseHandle(mutex)
	}

	runtime.LockOSThread()
	keepLoaded, pageURL, background, textsFn = o.KeepLoaded, url, o.Background, o.Texts
	takeButtonFn = o.TakeButton
	procSetDpiAwareness.Call(^uintptr(3)) // PER_MONITOR_AWARE_V2

	instance, _, _ := procGetModuleHandle.Call(0)
	cursor, _, _ := procLoadCursor.Call(0, idcArrow)
	// Large icon for Alt+Tab, small one for the taskbar.
	const smCxIcon, smCxSmIcon = 11, 49
	large, _, _ := procGetMetrics.Call(smCxIcon)
	small, _, _ := procGetMetrics.Call(smCxSmIcon)
	iconLarge, iconSmall := icon.Handle(int(large)), icon.Handle(int(small))
	if iconLarge == 0 || iconSmall == 0 {
		iconLarge, _, _ = procLoadIcon.Call(0, idiApplication)
		iconSmall = iconLarge
	}
	// COLORREF is 0x00BBGGRR.
	bg := o.Background
	brush, _, _ := procCreateSolidBrush.Call(uintptr(bg>>16&0xFF | bg&0xFF00 | bg&0xFF<<16))
	wc := wndClassEx{
		WndProc: windows.NewCallback(wndProc), Instance: instance,
		Icon: iconLarge, IconSm: iconSmall, Cursor: cursor, Background: brush,
		ClassName: utf16(class),
	}
	wc.Size = uint32(unsafe.Sizeof(wc))
	procRegisterClass.Call(uintptr(unsafe.Pointer(&wc)))

	// Centred in the work area of the primary monitor and never larger
	// than it.
	dpi, _, _ := procGetDpiForSystem.Call()
	if dpi == 0 {
		dpi = 96
	}
	work := rect{0, 0, 1280, 720}
	procSystemParameters.Call(spiGetWorkArea, 0, uintptr(unsafe.Pointer(&work)), 0)
	width := min(int32(baseWidth*dpi/96), work.Right-work.Left)
	height := min(int32(baseHeight*dpi/96), work.Bottom-work.Top)
	x := work.Left + (work.Right-work.Left-width)/2
	y := work.Top + (work.Bottom-work.Top-height)/2

	hwnd, _, _ = procCreateWindow.Call(0,
		uintptr(unsafe.Pointer(utf16(class))), uintptr(unsafe.Pointer(utf16(title))),
		wsOverlappedWindow, uintptr(x), uintptr(y), uintptr(width), uintptr(height),
		0, 0, instance, 0)
	if hwnd == 0 {
		return errors.New("window: cannot create the window")
	}
	// Makes Windows recalculate the frame without the title bar.
	procSetWindowPos.Call(hwnd, 0, 0, 0, 0, 0, swpFrameChanged|swpNoMoveSizeZ)
	// The first ShowWindow call of a process follows the settings of
	// the parent process and not the caller. This call uses that one
	// up; later calls take effect as given.
	procShowWindow.Call(hwnd, swHide)
	if !o.Hidden {
		// Shows the window at once. The empty area has the colour of the page.
		procShowWindow.Call(hwnd, swShow)
		procUpdateWindow.Call(hwnd)
		procSetForeground.Call(hwnd)
	}

	b := edge.NewChromium()
	b.DataPath = dataDir
	b.MessageCallback = onMessage
	b.NavigationCompletedCallback = func(*edge.ICoreWebView2, *edge.ICoreWebView2NavigationCompletedEventArgs) {
		pushState()
	}
	if !b.Embed(hwnd) {
		procDestroyWindow.Call(hwnd)
		return ErrNoRuntime
	}
	browser = b
	if s, err := b.GetSettings(); err == nil {
		s.PutAreDefaultContextMenusEnabled(false)
		s.PutAreDevToolsEnabled(false)
		s.PutIsStatusBarEnabled(false)
		s.PutIsZoomControlEnabled(false)
	}
	if c2 := b.GetController().GetICoreWebView2Controller2(); c2 != nil {
		c2.PutDefaultBackgroundColor(edge.COREWEBVIEW2_COLOR{A: 255, R: uint8(bg >> 16), G: uint8(bg >> 8), B: uint8(bg)})
	}
	// The page detects the window by this function.
	b.Init(`window.winAction = (name) => window.chrome.webview.postMessage("win:" + name);`)
	b.Resize()
	if o.Hidden {
		b.Hide()
	} else {
		b.Focus()
	}
	b.Navigate(url)
	if o.Alive != nil {
		go watch(o.Alive)
	}

	var msg message
	for {
		r, _, _ := procGetMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(r) <= 0 {
			return nil
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		procDispatchMessage.Call(uintptr(unsafe.Pointer(&msg)))
	}
}

func wndProc(h, msg, wparam, lparam uintptr) uintptr {
	switch uint32(msg) {
	case wmNCCalcSize:
		// In both variants of the message lparam points first to the
		// rectangle of the window.
		// Windows subtracts the invisible resize border on the left,
		// right and bottom. Nothing is subtracted at the top: the page
		// reaches the edge of the window.
		r := (*rect)(pointer(lparam))
		top := r.Top
		procDefWindowProc.Call(h, msg, wparam, lparam)
		r.Top = top
		if zoomed, _, _ := procIsZoomed.Call(h); zoomed != 0 {
			// A maximised window extends beyond the screen by the
			// frame width.
			r.Top += frameHeight(h)
		}
		return 0
	case wmSize:
		if browser != nil {
			browser.Resize()
			pushState()
		}
		return 0
	case wmMove, wmMoving:
		if browser != nil {
			browser.NotifyParentWindowPositionChanged()
		}
	case wmActivate:
		if browser != nil {
			if wparam&0xFFFF != 0 {
				browser.Focus()
			}
			pushState()
		}
	case wmNCLButtonDown:
		procSetFocus.Call(h)
	case wmGetMinMaxInfo:
		dpi := windowDPI(h)
		m := (*minMaxInfo)(pointer(lparam))
		m.MinTrackSize = point{int32(minWidth * dpi / 96), int32(minHeight * dpi / 96)}
		return 0
	case wmClose:
		if keepLoaded {
			hide()
		} else {
			procDestroyWindow.Call(h)
		}
		return 0
	case wmDestroy:
		procPostQuitMessage.Call(0)
		return 0
	case msgShow:
		show()
		return 0
	case msgQuit:
		procDestroyWindow.Call(h)
		return 0
	case wmOnline:
		setOnline(wparam != 0)
		return 0
	case wmButtonDone:
		if browser != nil {
			browser.Eval("window.__buttonTaken&&window.__buttonTaken(" + boolJS(wparam != 0) + ")")
		}
		return 0
	case wmPickFolder:
		t := texts()
		if path, ok := pickFolder(h, pickStart, t.FolderTitle, t.FolderOK); ok && browser != nil {
			quoted, _ := json.Marshal(path)
			browser.Eval("window.__folderPicked&&window.__folderPicked(" + string(quoted) + ")")
		}
		return 0
	}
	ret, _, _ := procDefWindowProc.Call(h, msg, wparam, lparam)
	return ret
}

// watch runs beside the window and tells it whether the own service
// answers. A foreign program on the port counts at once, a missing
// answer only the second time.
func watch(alive func() (answered, genuine bool)) {
	misses := 0
	for {
		time.Sleep(time.Second)
		answered, genuine := alive()
		switch {
		case genuine:
			misses = 0
			procPostMessage.Call(hwnd, wmOnline, 1, 0)
		case answered:
			procPostMessage.Call(hwnd, wmOnline, 0, 0)
		default:
			if misses++; misses >= 2 {
				procPostMessage.Call(hwnd, wmOnline, 0, 0)
			}
		}
	}
}

// setOnline switches between the page of the service and the notice.
func setOnline(now bool) {
	if now == online || browser == nil {
		return
	}
	online = now
	if now {
		browser.Navigate(pageURL)
		return
	}
	browser.NavigateToString(offlinePage(background, texts()))
}

// offlinePage returns the page shown without a connection to the service.
// It can be dragged and closed. The texts in t are HTML-escaped.
func offlinePage(bg uint32, t Texts) string {
	color := "#" + strings.ToUpper(hex6(bg))
	esc := html.EscapeString
	return `<!doctype html><html lang="` + esc(t.Lang) + `"><meta charset="utf-8"><title>` + title + `</title>
<style>
html,body{height:100%;margin:0}
body{background:` + color + `;color:#e8ecf6;font:15px/1.5 "Segoe UI",system-ui,sans-serif;display:grid;place-items:center;user-select:none}
main{text-align:center;max-width:30em;padding:24px}
h1{font-size:20px;margin:0 0 8px}
p{margin:0 0 20px}
button{font:inherit;padding:8px 18px;border:1px solid currentColor;border-radius:6px;background:none;color:inherit;cursor:pointer}
</style>
<body><main><h1>` + esc(t.OfflineTitle) + `</h1>
<p>` + esc(t.OfflineText) + `</p>
<button id="x">` + esc(t.OfflineClose) + `</button></main>
<script>
document.getElementById("x").onclick = () => window.winAction("quit");
document.addEventListener("mousedown", (e) => { if (e.button === 0 && !e.target.closest("button")) window.winAction("drag"); });
</script></body></html>`
}

func hex6(v uint32) string {
	const digits = "0123456789abcdef"
	out := make([]byte, 6)
	for i := 5; i >= 0; i-- {
		out[i] = digits[v&0xF]
		v >>= 4
	}
	return string(out)
}

func show() {
	if browser != nil {
		browser.Show()
	}
	if iconic, _, _ := procIsIconic.Call(hwnd); iconic != 0 {
		procShowWindow.Call(hwnd, swRestore)
	} else {
		procShowWindow.Call(hwnd, swShow)
	}
	procSetForeground.Call(hwnd)
	if browser != nil {
		browser.Focus()
	}
}

func hide() {
	procShowWindow.Call(hwnd, swHide)
	if browser != nil {
		browser.Hide() // the page stops drawing
	}
}

// pointer turns a pointer that Windows passes as a number back into a
// pointer.
func pointer(p uintptr) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&p)) }

func windowDPI(h uintptr) uintptr {
	dpi, _, _ := procGetDpiForWindow.Call(h)
	if dpi == 0 {
		dpi = 96
	}
	return dpi
}

func frameHeight(h uintptr) int32 {
	dpi := windowDPI(h)
	frame, _, _ := procMetricsForDpi.Call(smCYSizeFrame, dpi)
	pad, _, _ := procMetricsForDpi.Call(smCXPaddedBorder, dpi)
	return int32(frame + pad)
}

// pushState tells the page whether the window is maximised and active.
func pushState() {
	if browser == nil {
		return
	}
	zoomed, _, _ := procIsZoomed.Call(hwnd)
	fg, _, _ := procGetForeground.Call()
	js := "window.__winState&&window.__winState({maximized:" + boolJS(zoomed != 0) + ",active:" + boolJS(fg == hwnd) + "})"
	browser.Eval(js)
}

func boolJS(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func toggleMaximize() {
	if zoomed, _, _ := procIsZoomed.Call(hwnd); zoomed != 0 {
		procShowWindow.Call(hwnd, swRestore)
	} else {
		procShowWindow.Call(hwnd, swMaximize)
	}
}

// onMessage executes a window command of the page.
func onMessage(msg string) {
	name, ok := strings.CutPrefix(msg, "win:")
	if !ok {
		return
	}
	if start, ok := strings.CutPrefix(name, "pick-folder:"); ok {
		// Only the page of the service may open the dialog, and the
		// start folder must be an existing local folder. Windows logs
		// in to the server of a network path.
		if !online {
			return
		}
		pickStart = localDir(start)
		// The dialog has a message loop of its own. It starts after
		// this message of the page has been handled.
		procPostMessage.Call(hwnd, wmPickFolder, 0, 0)
		return
	}
	switch name {
	case "take-button":
		// Only the page of the service may start the step. It runs
		// beside the message loop, and the page learns the result
		// through __buttonTaken.
		if !online || takeButtonFn == nil {
			return
		}
		go func() {
			var done uintptr
			if takeButtonFn() {
				done = 1
			}
			procPostMessage.Call(hwnd, wmButtonDone, done, 0)
		}()
	case "min":
		procShowWindow.Call(hwnd, swMinimize)
	case "max":
		toggleMaximize()
	case "close":
		procPostMessage.Call(hwnd, wmClose, 0, 0)
	case "quit":
		procDestroyWindow.Call(hwnd)
	case "drag":
		// Two presses in quick succession at the same spot are a
		// double click. Moving the window swallows the second release,
		// and the page receives no dblclick event.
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

// localDir returns path if it is an existing folder on a local drive
// (drive letter, no network path), and an empty string otherwise.
func localDir(path string) string {
	if len(path) < 3 || path[1] != ':' || (path[2] != '\\' && path[2] != '/') {
		return ""
	}
	if c := path[0] | 0x20; c < 'a' || c > 'z' {
		return ""
	}
	if strings.Contains(path[2:], `\\`) || strings.Contains(path[2:], "//") {
		return ""
	}
	if st, err := os.Stat(path); err != nil || !st.IsDir() {
		return ""
	}
	return path
}

func abs(v int32) int32 {
	if v < 0 {
		return -v
	}
	return v
}
