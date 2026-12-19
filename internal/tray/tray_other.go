//go:build !windows

// Package tray shows the program in the notification area of the taskbar.
package tray

import "context"

// Item is an entry in the menu of the icon.
type Item struct {
	Label     string
	Default   bool
	Separator bool
	Do        func()
}

// Options describes the icon.
type Options struct {
	Tip     string
	OnClick func()
	Items   func() []Item
}

// Run shows an icon only on Windows. Here it waits until ctx ends.
func Run(ctx context.Context, o Options) error {
	<-ctx.Done()
	return nil
}
