//go:build !windows

package ocr

import "errors"

// New returns an error on platforms without text recognition.
func New(dir, language string) (Engine, error) {
	return nil, errors.New("ocr: auf diesem System noch nicht eingebaut")
}
