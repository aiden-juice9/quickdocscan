//go:build !windows

// Package button controls who receives the button events of a scanner.
// Outside Windows there is nothing to control.
package button

import "errors"

// Instance is one installed instance of the scanner.
type Instance struct {
	Driver       string
	Name         string
	Capabilities uint32
}

// Events reports whether the operating system listens for the buttons.
func (i Instance) Events() bool { return false }

// ErrDeclined is the result of RunElevated when the user refuses the
// administrator prompt.
var ErrDeclined = errors.New("administrator rights were refused")

var errWindows = errors.New("button: only available on Windows")

// Instances returns no instances.
func Instances(vid, pid uint16) ([]Instance, error) { return nil, nil }

// Saved returns no records.
func Saved() []string { return nil }

// Take returns an error.
func Take(vid, pid uint16) (int, error) { return 0, errWindows }

// Give returns an error.
func Give(vid, pid uint16, all bool) (int, error) { return 0, errWindows }

// Elevated returns false.
func Elevated() bool { return false }

// RunElevated returns an error.
func RunElevated(args ...string) (int, error) { return 0, errWindows }
