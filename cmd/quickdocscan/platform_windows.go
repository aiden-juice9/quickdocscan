//go:build windows

package main

import (
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"

	"quickdocscan/internal/app"
	"quickdocscan/internal/esci2"
	"quickdocscan/internal/i18n"
	"quickdocscan/internal/usbscan"
)

func openDevice(cfg app.DeviceConfig) (esci2.Transport, error) {
	return usbscan.Open(cfg.VendorID, cfg.ProductID)
}

// openPath opens a folder in Explorer or a PDF with its default program.
// reveal shows the file in Explorer instead. It rejects every other
// path. ShellExecute starts programs, shortcuts and URLs as well.
func openPath(path string, reveal bool) error {
	if !filepath.IsAbs(path) || strings.HasPrefix(path, `\\`) {
		return i18n.E("error.path.local", "path", path)
	}
	st, err := os.Stat(path)
	if err != nil {
		return err
	}
	if st.IsDir() {
		return exec.Command("explorer.exe", path).Start()
	}
	if !strings.EqualFold(filepath.Ext(path), ".pdf") {
		return i18n.E("error.path.pdf", "path", path)
	}
	if reveal {
		return exec.Command("explorer.exe", "/select,"+path).Start()
	}
	verb, _ := windows.UTF16PtrFromString("open")
	file, _ := windows.UTF16PtrFromString(path)
	return windows.ShellExecute(0, verb, file, nil, nil, windows.SW_SHOWNORMAL)
}

// openURL opens the own interface in the default browser.
func openURL(url string) error {
	if !strings.HasPrefix(url, "http://127.0.0.1:") {
		return fmt.Errorf("fremde Adresse %s", url)
	}
	verb, _ := windows.UTF16PtrFromString("open")
	file, _ := windows.UTF16PtrFromString(url)
	return windows.ShellExecute(0, verb, file, nil, nil, windows.SW_SHOWNORMAL)
}

// spawn starts the own program detached from the current process.
func spawn(args ...string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, args...)
	// No console and independent of the parent. HideWindow is not set:
	// with it the first ShowWindow call of the child hides the window.
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP,
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// probe queries the device and shows what it reports on a button press.
func probe(args []string) error {
	fs := flag.NewFlagSet("probe", flag.ExitOnError)
	seconds := fs.Int("seconds", 30, "so lange auf Tastenpakete warten")
	vendor := fs.Uint("vendor", 0x04B8, "USB-Herstellernummer")
	product := fs.Uint("product", 0, "USB-Produktnummer, 0 nimmt jedes Gerät des Herstellers")
	fs.Parse(args)

	ids := usbscan.List()
	fmt.Printf("Geräte an usbscan.sys: %d\n", len(ids))
	for _, id := range ids {
		fmt.Printf("  %s  %04X:%04X\n", id.Path, id.VendorID, id.ProductID)
	}
	dev, err := usbscan.Open(uint16(*vendor), uint16(*product))
	if errors.Is(err, usbscan.ErrNotFound) {
		return errors.New("kein passender Scanner gefunden. Ist er angeschlossen und eingeschaltet?")
	}
	if err != nil {
		return err
	}
	defer dev.Close()
	fmt.Printf("\nGeöffnet: %s  %04X:%04X\n", dev.ID.Path, dev.ID.VendorID, dev.ID.ProductID)
	for _, p := range dev.Pipes {
		fmt.Printf("  Endpunkt 0x%02X  %-10s  max. %d Byte\n", p.Address, p.Type, p.MaxPacket)
	}

	sc := esci2.New(dev)
	sc.IOTimeout = 10 * time.Second
	began := time.Now()
	if err := sc.Lock(); err != nil {
		return fmt.Errorf("ESC/I-2-Modus: %w", err)
	}
	fmt.Printf("\nESC/I-2-Modus nach %d ms\n", time.Since(began).Milliseconds())
	show := func(name string, tokens []esci2.Token, err error) {
		fmt.Printf("\n%s", name)
		if err != nil {
			fmt.Printf("  FEHLER: %v", err)
		}
		fmt.Println()
		for _, t := range tokens {
			fmt.Printf("  #%s %q\n", t.Name, t.Value)
		}
	}
	info, err := sc.Info()
	show("INFO", info.Raw, err)
	caps, err := sc.Capabilities()
	show("CAPA", caps.Raw, err)
	st, err := sc.Status()
	show("STAT", st.Raw, err)

	// Checks whether the device accepts the parameters the service scans
	// with. Without TRDT nothing moves.
	cfg := app.DefaultConfig()
	for _, duplex := range []bool{true, false} {
		p := cfg.Scan.Params()
		p.Duplex = duplex
		err := sc.SetParams(p, info, caps)
		side := map[bool]string{true: "beidseitig", false: "einseitig"}[duplex]
		if err != nil {
			fmt.Printf("\nPARA %d dpi %s: FEHLER %v\n", p.DPI, side, err)
		} else {
			fmt.Printf("\nPARA %d dpi %s: angenommen\n", p.DPI, side)
		}
	}
	if err := sc.Unlock(); err != nil {
		fmt.Println("FIN FEHLER:", err)
	}

	fmt.Printf("\nJetzt %d Sekunden lang die Tasten am Scanner drücken (erst grün, dann rot):\n", *seconds)
	buf := make([]byte, 64)
	end := time.Now().Add(time.Duration(*seconds) * time.Second)
	for time.Now().Before(end) {
		n, err := dev.ReadInterrupt(buf, time.Second)
		if errors.Is(err, esci2.ErrTimeout) {
			continue
		}
		if err != nil {
			fmt.Println("  FEHLER beim Warten auf Tastenpakete:", err)
			time.Sleep(time.Second)
			continue
		}
		fmt.Printf("  %s  %d Byte  %s\n", time.Now().Format("15:04:05.000"), n, hex.EncodeToString(buf[:n]))
	}
	return nil
}
