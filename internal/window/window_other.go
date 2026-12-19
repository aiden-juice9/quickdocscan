//go:build !windows

// Package window zeigt die Oberfläche in einem eigenen Fenster.
package window

import "errors"

// Options steuert, wie das Fenster startet.
type Options struct {
	Instance   string
	Hidden     bool
	KeepLoaded bool
	Background uint32
	Alive      func() (answered, genuine bool)
	Texts      func() Texts
}

// Texts are the texts the window shows outside the page.
type Texts struct {
	Lang         string
	OfflineTitle string
	OfflineText  string
	OfflineClose string
	FolderTitle  string
	FolderOK     string
}

// Show findet unter Linux nie ein Fenster.
func Show(instance string) bool { return false }

// Quit hat unter Linux nichts zu beenden.
func Quit(instance string) {}

// Open gibt es nur unter Windows. Unter Linux läuft die Oberfläche im Browser.
func Open(url, dataDir string, o Options) error {
	return errors.New("kein eigenes Fenster auf diesem System: " + url + " im Browser öffnen")
}
