// Package ocr erkennt Text auf gescannten Seiten.
package ocr

import "quickdocscan/internal/pdf"

// Engine erkennt den Text einer Seite. Die Wortkoordinaten gelten für
// das um rotate Grad im Uhrzeigersinn gedrehte Bild.
type Engine interface {
	Recognize(path string, rotate int) ([]pdf.Word, error)
	Close()
}
