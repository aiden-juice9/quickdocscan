//go:build !windows

// Package window shows the interface in a window of its own.
package window

import "errors"

// Options controls how the window starts.
type Options struct {
	Instance   string
	Hidden     bool
	KeepLoaded bool
	Background uint32
	Alive      func() (answered, genuine bool)
	Texts      func() Texts
	TakeButton func() bool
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

// Show never finds a window on Linux.
func Show(instance string) bool { return false }

// Quit has nothing to end on Linux.
func Quit(instance string) {}

// Open exists only on Windows. On Linux the interface runs in the browser.
func Open(url, dataDir string, o Options) error {
	return errors.New("no window of its own on this system: open " + url + " in the browser")
}
