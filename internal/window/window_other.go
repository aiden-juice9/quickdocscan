//go:build !windows

// Package window zeigt die Oberfläche in einem eigenen Fenster.
package window

import "errors"

// Open gibt es nur unter Windows. Unter Linux läuft die Oberfläche im Browser.
func Open(url, dataDir string) error {
	return errors.New("kein eigenes Fenster auf diesem System: " + url + " im Browser öffnen")
}
