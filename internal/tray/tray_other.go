//go:build !windows

// Package tray zeigt das Programm im Infobereich der Taskleiste.
package tray

import "context"

// Item ist ein Eintrag im Menü des Symbols.
type Item struct {
	Label     string
	Default   bool
	Separator bool
	Do        func()
}

// Options beschreibt das Symbol.
type Options struct {
	Tip     string
	OnClick func()
	Items   func() []Item
}

// Run gibt es nur unter Windows. Hier wartet es, bis ctx endet.
func Run(ctx context.Context, o Options) error {
	<-ctx.Done()
	return nil
}
