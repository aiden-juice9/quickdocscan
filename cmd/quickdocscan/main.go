// quickdocscan ist ein eigener Treiber und Scan-Dienst für den Epson DS-410.
//
//	quickdocscan            Fenster öffnen (startet den Dienst, falls nötig)
//	quickdocscan run        Dienst im Hintergrund
//	quickdocscan probe      Gerät abfragen und Tastenpakete anzeigen
//	quickdocscan quit       laufenden Dienst beenden
//	quickdocscan install    installieren: Startmenü, Autostart, „Installierte Apps“
//	quickdocscan uninstall  wieder entfernen
//
// Heißt die Programmdatei …Setup.exe, installiert ein Doppelklick sie.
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
	"time"

	"quickdocscan/internal/app"
	"quickdocscan/internal/esci2"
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
	fs.StringVar(&o.data, "data", "", "Ordner für Einstellungen und Spool (Standard: Benutzerprofil)")
	fs.BoolVar(&o.sim, "sim", false, "nachgebauten Scanner statt des echten Geräts benutzen")
	fs.BoolVar(&o.trace, "trace", false, "jede Protokollnachricht ins Protokoll schreiben")
	fs.BoolVar(&o.noWindow, "no-window", false, "bei einem Scan kein Fenster öffnen")
	fs.BoolVar(&o.hidden, "hidden", false, "Fenster laden, aber noch nicht zeigen")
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

// passthrough sind die Schalter, die ein gestarteter Unterprozess erbt.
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
	case "version":
		fmt.Println("quickdocscan", version)
	default:
		err = fmt.Errorf("unbekannter Befehl %q (run, ui, quit, probe, install, uninstall, version)", cmd)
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

	// Der Port ist zugleich die Sperre gegen einen zweiten Dienst.
	// Nach einem Neustart gibt Windows den Port manchmal erst nach einem
	// Augenblick frei, deshalb ein paar Versuche.
	ln, err := net.Listen("tcp", cfg.Listen)
	for try := 0; err != nil && try < 30; try++ {
		time.Sleep(500 * time.Millisecond)
		ln, err = net.Listen("tcp", cfg.Listen)
	}
	if err != nil {
		return fmt.Errorf("%s ist belegt, vermutlich läuft der Dienst schon: %w", cfg.Listen, err)
	}

	rotate(dirs.LogFile())
	logFile, err := os.OpenFile(dirs.LogFile(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer logFile.Close()
	logger := log.New(io.MultiWriter(logFile, os.Stderr), "", log.LstdFlags|log.Lmicroseconds)
	logger.Printf("quickdocscan %s startet, Oberfläche auf http://%s, Zielordner %s", version, cfg.Listen, cfg.TargetDir)

	open := app.Opener(openDevice)
	var simulator *sim.Device
	if o.sim {
		simulator = sim.New()
		simulator.SheetDelay = 1200 * time.Millisecond
		simulator.Blank = sim.BlankPage(cfg.Scan.DPI)
		open = func(app.DeviceConfig) (esci2.Transport, error) { return simulator, nil }
		logger.Printf("Simulator aktiv, kein echtes Gerät")
	}

	a, err := app.New(dirs, cfg, logger, open, simulator)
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
			// Das vorgeladene Fenster einblenden kostet keinen
			// Programmstart.
			if window.Show(cfg.Listen) {
				return
			}
			if err := spawn(append([]string{"ui"}, o.passthrough()...)...); err != nil {
				logger.Printf("Fenster nicht geöffnet: %v", err)
			}
		}
	}

	token, err := app.LoadToken(dirs)
	if err != nil {
		return fmt.Errorf("Zugriffstoken: %w", err)
	}
	srv := &http.Server{Handler: a.Handler(web.Files, openPath, token), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Printf("HTTP-Server: %v", err)
		}
	}()
	// Das Fenster unsichtbar vorladen. Beim ersten Scan oder Klick ist
	// es dann sofort da.
	if !o.noWindow && cfg.KeepWindowLoaded {
		if err := spawn(append([]string{"ui", "-hidden"}, o.passthrough()...)...); err != nil {
			logger.Printf("Fenster nicht vorgeladen: %v", err)
		}
	}

	if !o.noWindow && cfg.TrayIcon {
		go func() {
			err := tray.Run(ctx, tray.Options{
				Tip:     "Quick Document Scan",
				OnClick: a.ShowWindow,
				Items: []tray.Item{
					{Label: "Öffnen", Default: true, Do: a.ShowWindow},
					{Label: "Scannen", Do: func() {
						if err := a.RequestScan(); err != nil {
							logger.Printf("Scan über das Symbol: %v", err)
						}
					}},
					{Label: "Scan-Ordner öffnen", Do: func() {
						if err := openPath(a.Config().TargetDir, false); err != nil {
							logger.Printf("Scan-Ordner: %v", err)
						}
					}},
					{Separator: true},
					{Label: "Beenden", Do: stop},
				},
			})
			if err != nil {
				logger.Printf("Symbol im Infobereich: %v", err)
			}
		}()
	}
	a.Run(ctx)
	// Mit dem Dienst endet auch das Fenster, auch das vorgeladene.
	window.Quit(cfg.Listen)
	shutdown, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	srv.Shutdown(shutdown)
	logger.Printf("quickdocscan beendet")
	return nil
}

// quitService beendet den laufenden Dienst über seine Schnittstelle.
// Läuft keiner, ist das kein Fehler.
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
	// Das Token geht nur an den eigenen Dienst.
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
		return fmt.Errorf("Dienst antwortet mit %s", res.Status)
	}
	return nil
}

// rotate hebt ein großes Protokoll als .1 auf.
func rotate(path string) {
	if st, err := os.Stat(path); err == nil && st.Size() > 5<<20 {
		os.Rename(path, path+".1")
	}
}

// check fragt den Port ab. answered heißt: Dort lauscht etwas. genuine
// heißt: Es ist der eigene Dienst, denn nur er kennt das Token und kann
// die Zufallszahl damit unterschreiben.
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
	return true, res.StatusCode == http.StatusOK && hmac.Equal(body, []byte(want))
}

// windowBackground ist die Farbe des Fensters, bevor die Seite gezeichnet
// ist. Sie muss zur Kopfzeile in web/style.css passen.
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
		return fmt.Errorf("Zugriffstoken: %w", err)
	}
	foreign := fmt.Errorf("auf %s antwortet ein fremdes Programm, nicht der eigene Dienst. "+
		"Anderen Port in %s eintragen (listen) oder das Programm beenden", cfg.Listen, dirs.ConfigFile())
	answered, genuine := check(cfg.Listen, token)
	if answered && !genuine {
		return foreign
	}
	if !answered {
		if err := spawn(append([]string{"run"}, o.passthrough()...)...); err != nil {
			return fmt.Errorf("Dienst startet nicht: %w", err)
		}
		deadline := time.Now().Add(8 * time.Second)
		for !genuine {
			if time.Now().After(deadline) {
				if answered {
					return foreign
				}
				return fmt.Errorf("Dienst antwortet nicht auf %s, siehe %s", cfg.Listen, dirs.LogFile())
			}
			time.Sleep(100 * time.Millisecond)
			answered, genuine = check(cfg.Listen, token)
		}
	}
	// Erst nach bestandener Prüfung geht das Token an den Port. Das
	// Fenster übergibt es einmal und bekommt dafür ein Cookie.
	url := "http://" + cfg.Listen + "/?t=" + token
	err = window.Open(url, filepath.Join(dirs.Data, "webview"), window.Options{
		Instance:   cfg.Listen,
		Hidden:     o.hidden,
		KeepLoaded: cfg.KeepWindowLoaded,
		Background: windowBackground,
		Alive:      func() (bool, bool) { return check(cfg.Listen, token) },
	})
	if err != nil && !o.hidden {
		// Ohne WebView2 tut es der Standardbrowser.
		return openURL(url)
	}
	return err
}
