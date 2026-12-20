// Quickdocscan is a driver and scan service for the Epson DS-410.
//
//	quickdocscan            open the window (starts the service if needed)
//	quickdocscan run        run the service in the background
//	quickdocscan probe      query the device and show button packets
//	quickdocscan quit       stop the running service
//	quickdocscan install    install: Start menu, autostart, "Installed apps"
//	quickdocscan uninstall  remove it again
//	quickdocscan button     show, take or give back the scan button
//
// A double click on a program file named …Setup.exe installs it.
package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"quickdocscan/internal/app"
	"quickdocscan/internal/esci2"
	"quickdocscan/internal/i18n"
	"quickdocscan/internal/sim"
	"quickdocscan/internal/tray"
	"quickdocscan/internal/window"
	"quickdocscan/web"
)

var version = "dev"

type options struct {
	data     string
	sim      bool
	trace    bool
	noWindow bool
	hidden   bool
}

func parse(name string, args []string) options {
	var o options
	fs := flag.NewFlagSet(name, flag.ExitOnError)
	fs.StringVar(&o.data, "data", "", "folder for settings and spool (default: user profile)")
	fs.BoolVar(&o.sim, "sim", false, "use the simulated scanner instead of the real device")
	fs.BoolVar(&o.trace, "trace", false, "write every protocol message to the log")
	fs.BoolVar(&o.noWindow, "no-window", false, "do not open a window when a scan starts")
	fs.BoolVar(&o.hidden, "hidden", false, "load the window without showing it")
	fs.Parse(args)
	return o
}

func (o options) dirs() (app.Dirs, error) {
	if o.data != "" {
		abs, err := filepath.Abs(o.data)
		if err != nil {
			return app.Dirs{}, err
		}
		return app.Dirs{Config: abs, Data: abs}, nil
	}
	return app.DefaultDirs()
}

// passthrough returns the flags a spawned child process inherits.
func (o options) passthrough() []string {
	var a []string
	if o.data != "" {
		a = append(a, "-data", o.data)
	}
	if o.sim {
		a = append(a, "-sim")
	}
	if o.trace {
		a = append(a, "-trace")
	}
	return a
}

func main() {
	cmd, args := "ui", os.Args[1:]
	if len(args) > 0 && args[0] != "" && args[0][0] != '-' {
		cmd, args = args[0], args[1:]
	}
	var err error
	switch cmd {
	case "run":
		err = runDaemon(parse(cmd, args))
	case "ui":
		if isSetup() && len(args) == 0 {
			err = setup()
		} else {
			err = runUI(parse(cmd, args))
		}
	case "quit":
		err = quitService(parse(cmd, args))
	case "probe":
		err = probe(args)
	case "install":
		err = install(args)
	case "uninstall":
		err = uninstall(args)
	case "button":
		err = buttonCmd(args)
	case "version":
		fmt.Println("quickdocscan", version)
	default:
		err = fmt.Errorf("unknown command %q (run, ui, quit, probe, install, uninstall, button, version)", cmd)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "quickdocscan:", err)
		os.Exit(1)
	}
}

func runDaemon(o options) error {
	dirs, err := o.dirs()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dirs.Data, 0o755); err != nil {
		return err
	}
	cfg, err := app.LoadConfig(dirs.ConfigFile())
	if err != nil {
		return err
	}

	// The port is also the lock against a second service. After a restart
	// Windows sometimes releases the port a moment late. Listen is retried
	// for up to 15 seconds.
	ln, err := net.Listen("tcp", cfg.Listen)
	for try := 0; err != nil && try < 30; try++ {
		time.Sleep(500 * time.Millisecond)
		ln, err = net.Listen("tcp", cfg.Listen)
	}
	if err != nil {
		return fmt.Errorf("%s is in use, the service is probably running already: %w", cfg.Listen, err)
	}

	rotate(dirs.LogFile())
	logFile, err := os.OpenFile(dirs.LogFile(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer logFile.Close()
	logger := log.New(io.MultiWriter(logFile, os.Stderr), "", log.LstdFlags|log.Lmicroseconds)
	logger.Printf("quickdocscan %s starting, interface on http://%s, target folder %s", version, cfg.Listen, cfg.TargetDir)

	open := app.Opener(openDevice)
	var simulator *sim.Device
	if o.sim {
		simulator = sim.New()
		simulator.SheetDelay = 1200 * time.Millisecond
		simulator.Blank = sim.BlankPage(cfg.Scan.DPI)
		open = func(app.DeviceConfig) (esci2.Transport, error) { return simulator, nil }
		logger.Printf("simulator active, no real device")
	}

	a, err := app.New(dirs, cfg, logger, open, simulator)
	if err == nil && buttonControl && !o.sim {
		a.ButtonShared = func() bool {
			dev := a.Config().Device
			return windowsListens(dev.VendorID, dev.ProductID)
		}
		a.TakeButton = func() error {
			dev := a.Config().Device
			return takeButton(dev.VendorID, dev.ProductID)
		}
	}
	if err != nil {
		return err
	}
	defer a.Close()
	a.TracePackets = o.trace
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	a.Quit = stop
	if !o.noWindow {
		a.ShowWindow = func() {
			// Shows the preloaded window if there is one. Otherwise
			// starts a window process.
			if window.Show(cfg.Listen) {
				return
			}
			if err := spawn(append([]string{"ui"}, o.passthrough()...)...); err != nil {
				logger.Printf("window not opened: %v", err)
			}
		}
	}

	token, err := app.LoadToken(dirs)
	if err != nil {
		return fmt.Errorf("access token: %w", err)
	}
	srv := &http.Server{Handler: a.Handler(web.Files, openPath, token), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Printf("HTTP server: %v", err)
		}
	}()
	// Preloads the window hidden. The first scan or click only has to
	// show it.
	if !o.noWindow && cfg.KeepWindowLoaded {
		if err := spawn(append([]string{"ui", "-hidden"}, o.passthrough()...)...); err != nil {
			logger.Printf("window not preloaded: %v", err)
		}
	}

	if !o.noWindow && cfg.TrayIcon {
		go func() {
			err := tray.Run(ctx, tray.Options{
				Tip:     "Quick Document Scan",
				OnClick: a.ShowWindow,
				// Called on every right click. The labels are in the
				// language that is effective at that moment.
				Items: func() []tray.Item {
					return []tray.Item{
						{Label: a.T("tray.open"), Default: true, Do: a.ShowWindow},
						{Label: a.T("tray.scan"), Do: func() {
							if err := a.RequestScan(); err != nil {
								logger.Printf("scan from the tray icon: %v", err)
							}
						}},
						{Label: a.T("tray.folder"), Do: func() {
							if err := openPath(a.Config().TargetDir, false); err != nil {
								logger.Printf("scan folder: %v", err)
							}
						}},
						{Separator: true},
						{Label: a.T("tray.quit"), Do: stop},
					}
				},
			})
			if err != nil {
				logger.Printf("tray icon: %v", err)
			}
		}()
	}
	a.Run(ctx)
	// The window ends with the service, the preloaded one included.
	window.Quit(cfg.Listen)
	shutdown, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	srv.Shutdown(shutdown)
	logger.Printf("quickdocscan stopped")
	return nil
}

// quitService stops the running service through its API. It is not an
// error if none is running.
func quitService(o options) error {
	dirs, err := o.dirs()
	if err != nil {
		return err
	}
	cfg, err := app.LoadConfig(dirs.ConfigFile())
	if err != nil {
		return err
	}
	token, err := app.LoadToken(dirs)
	if err != nil {
		return err
	}
	// The token is sent only to the own service.
	if _, genuine := check(cfg.Listen, token); !genuine {
		return nil
	}
	req, err := http.NewRequest(http.MethodPost, "http://"+cfg.Listen+"/api/quit", strings.NewReader("{}"))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Quickdocscan", "1")
	req.Header.Set("Content-Type", "application/json")
	res, err := (&http.Client{Timeout: 2 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("the service answers with %s", res.Status)
	}
	return nil
}

// rotate renames a log larger than 5 MiB to .1.
func rotate(path string) {
	if st, err := os.Stat(path); err == nil && st.Size() > 5<<20 {
		os.Rename(path, path+".1")
	}
}

// uiLang is the effective language as the service reported it with its
// last ping answer. The window process reads the language from here.
var uiLang atomic.Value // string

// windowTexts returns the texts the window shows outside the page, in the
// language of uiLang. Without a known language they are in i18n.Source.
func windowTexts() window.Texts {
	b := i18n.Default()
	lang, _ := uiLang.Load().(string)
	if !b.Has(lang) {
		lang = i18n.Source
	}
	return window.Texts{
		Lang:         lang,
		OfflineTitle: b.T(lang, "offline.title"),
		OfflineText:  b.T(lang, "offline.text"),
		OfflineClose: b.T(lang, "offline.close"),
		FolderTitle:  b.T(lang, "folder.title"),
		FolderOK:     b.T(lang, "folder.ok"),
	}
}

// check sends a ping to the port. answered: something listens there.
// genuine: the answer is the HMAC of the nonce under the token, which
// only the own service can compute. A genuine answer also carries the
// effective language in the Content-Language header; check stores it in
// uiLang.
func check(addr, token string) (answered, genuine bool) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return false, false
	}
	nonce := hex.EncodeToString(raw)
	c := http.Client{Timeout: 400 * time.Millisecond}
	res, err := c.Get("http://" + addr + "/api/ping?n=" + nonce)
	if err != nil {
		return false, false
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 128))
	want := app.PingProof(token, nonce)
	genuine = res.StatusCode == http.StatusOK && hmac.Equal(body, []byte(want))
	if lang := res.Header.Get("Content-Language"); genuine && lang != "" {
		uiLang.Store(lang)
	}
	return true, genuine
}

// windowBackground is the colour of the window before the page is drawn.
// It equals --bar, the colour of the header bar in web/style.css.
const windowBackground = 0x070B16

func runUI(o options) error {
	dirs, err := o.dirs()
	if err != nil {
		return err
	}
	cfg, err := app.LoadConfig(dirs.ConfigFile())
	if err != nil {
		return err
	}
	token, err := app.LoadToken(dirs)
	if err != nil {
		return fmt.Errorf("access token: %w", err)
	}
	foreign := fmt.Errorf("a foreign program answers on %s, not the own service. "+
		"Enter another port in %s (listen) or quit that program", cfg.Listen, dirs.ConfigFile())
	answered, genuine := check(cfg.Listen, token)
	if answered && !genuine {
		return foreign
	}
	if !answered {
		if err := spawn(append([]string{"run"}, o.passthrough()...)...); err != nil {
			return fmt.Errorf("the service does not start: %w", err)
		}
		deadline := time.Now().Add(8 * time.Second)
		for !genuine {
			if time.Now().After(deadline) {
				if answered {
					return foreign
				}
				return fmt.Errorf("the service does not answer on %s, see %s", cfg.Listen, dirs.LogFile())
			}
			time.Sleep(100 * time.Millisecond)
			answered, genuine = check(cfg.Listen, token)
		}
	}
	// The token goes to the port only after the check has passed. The
	// window hands it over once and receives a cookie in return.
	url := "http://" + cfg.Listen + "/?t=" + token
	err = window.Open(url, filepath.Join(dirs.Data, "webview"), window.Options{
		Instance:   cfg.Listen,
		Hidden:     o.hidden,
		KeepLoaded: cfg.KeepWindowLoaded,
		Background: windowBackground,
		Alive:      func() (bool, bool) { return check(cfg.Listen, token) },
		Texts:      windowTexts,
		TakeButton: func() bool {
			return buttonControl && takeButton(cfg.Device.VendorID, cfg.Device.ProductID) == nil
		},
	})
	if err != nil && !o.hidden {
		// Without WebView2 the default browser opens the page.
		return openURL(url)
	}
	return err
}
