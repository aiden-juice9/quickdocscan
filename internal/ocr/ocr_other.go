//go:build !windows

package ocr

import "errors"

// New liefert unter Linux noch keine Texterkennung.
func New(dir, language string) (Engine, error) {
	return nil, errors.New("ocr: auf diesem System noch nicht eingebaut")
}
