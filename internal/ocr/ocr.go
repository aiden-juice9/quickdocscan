// Package ocr recognizes text on scanned pages.
package ocr

import "quickdocscan/internal/pdf"

// Engine recognizes the text of one page. The word coordinates refer to
// the image rotated clockwise by rotate degrees.
type Engine interface {
	Recognize(path string, rotate int) ([]pdf.Word, error)
	Close()
}
