// Package pdf schreibt gescannte Seiten als PDF. Die JPEG-Daten des
// Scanners wandern unverändert hinein (kein erneutes Komprimieren), der
// erkannte Text liegt unsichtbar über dem Bild und macht die Datei
// durchsuchbar.
package pdf

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"fmt"
	"io"
	"time"

	"golang.org/x/text/encoding/charmap"

	"quickdocscan/internal/esci2"
)

// Word ist ein erkanntes Wort. Die Koordinaten sind Pixel im gedrehten
// Bild, also so, wie die Seite angezeigt wird. Ursprung ist oben links.
type Word struct {
	Text       string
	X, Y, W, H float64
}

type Page struct {
	JPEG   []byte
	DPI    int
	Rotate int // Drehung im Uhrzeigersinn für die Anzeige: 0, 90, 180, 270
	Words  []Word
}

type Meta struct {
	Title   string
	Created time.Time
}

type writer struct {
	w       *bufio.Writer
	pos     int64
	offsets []int64 // Position jedes Objekts, Index = Objektnummer
	err     error
}

func (w *writer) write(b []byte) {
	if w.err != nil {
		return
	}
	n, err := w.w.Write(b)
	w.pos += int64(n)
	w.err = err
}

func (w *writer) printf(format string, a ...any) { w.write([]byte(fmt.Sprintf(format, a...))) }

func (w *writer) begin(id int) {
	for len(w.offsets) <= id {
		w.offsets = append(w.offsets, 0)
	}
	w.offsets[id] = w.pos
	w.printf("%d 0 obj\n", id)
}

func (w *writer) stream(id int, dict string, data []byte) {
	w.begin(id)
	w.printf("<< %s /Length %d >>\nstream\n", dict, len(data))
	w.write(data)
	w.write([]byte("\nendstream\nendobj\n"))
}

func num(f float64) string {
	s := fmt.Sprintf("%.2f", f)
	return s
}

// Write schreibt die Seiten als ein PDF.
func Write(out io.Writer, pages []Page, meta Meta) error {
	if len(pages) == 0 {
		return fmt.Errorf("pdf: keine Seiten")
	}
	w := &writer{w: bufio.NewWriterSize(out, 1<<20)}
	w.write([]byte("%PDF-1.4\n%\xe2\xe3\xcf\xd3\n"))

	const (
		idCatalog = 1
		idPages   = 2
		idFont    = 3
		idInfo    = 4
		first     = 5
	)
	pageID := func(i int) int { return first + i*3 }

	w.begin(idCatalog)
	w.printf("<< /Type /Catalog /Pages %d 0 R >>\nendobj\n", idPages)

	w.begin(idPages)
	w.printf("<< /Type /Pages /Count %d /Kids [", len(pages))
	for i := range pages {
		w.printf("%d 0 R ", pageID(i))
	}
	w.write([]byte("] >>\nendobj\n"))

	w.begin(idFont)
	w.write([]byte("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>\nendobj\n"))

	created := meta.Created
	if created.IsZero() {
		created = time.Now()
	}
	w.begin(idInfo)
	w.printf("<< /Producer (quickdocscan) /Creator (quickdocscan) /Title %s /CreationDate (%s) >>\nendobj\n",
		literal(meta.Title), pdfDate(created))

	for i, p := range pages {
		iw, ih, ch := esci2.JPEGSize(p.JPEG)
		if iw == 0 || ih == 0 {
			return fmt.Errorf("pdf: Seite %d ist kein lesbares JPEG", i+1)
		}
		dpi := p.DPI
		if dpi <= 0 {
			dpi = 300
		}
		s := 72.0 / float64(dpi)
		pw, ph := float64(iw)*s, float64(ih)*s

		// Seitenmaß und Bildmatrix je nach Drehung.
		var boxW, boxH float64
		var cm string
		switch ((p.Rotate % 360) + 360) % 360 {
		case 90:
			boxW, boxH = ph, pw
			cm = fmt.Sprintf("0 %s %s 0 0 %s", num(-pw), num(ph), num(pw))
		case 180:
			boxW, boxH = pw, ph
			cm = fmt.Sprintf("%s 0 0 %s %s %s", num(-pw), num(-ph), num(pw), num(ph))
		case 270:
			boxW, boxH = ph, pw
			cm = fmt.Sprintf("0 %s %s 0 %s 0", num(pw), num(-ph), num(ph))
		default:
			boxW, boxH = pw, ph
			cm = fmt.Sprintf("%s 0 0 %s 0 0", num(pw), num(ph))
		}

		var c bytes.Buffer
		fmt.Fprintf(&c, "q %s cm /Im0 Do Q\n", cm)
		if len(p.Words) > 0 {
			c.WriteString("BT 3 Tr\n")
			for _, wd := range p.Words {
				txt := encode(wd.Text)
				if len(txt) == 0 || wd.W <= 0 || wd.H <= 0 {
					continue
				}
				size := wd.H * s
				if size < 1 {
					size = 1
				}
				natural := textWidth(txt) / 1000 * size
				tz := 100.0
				if natural > 0 {
					tz = wd.W * s / natural * 100
				}
				x := wd.X * s
				// Grundlinie: Unterkante des Wortkastens plus Unterlänge.
				y := boxH - (wd.Y+wd.H)*s + 0.2*size
				fmt.Fprintf(&c, "/F1 %s Tf %s Tz 1 0 0 1 %s %s Tm ", num(size), num(tz), num(x), num(y))
				c.WriteByte('(')
				c.Write(escape(txt))
				c.WriteString(" ) Tj\n")
			}
			c.WriteString("ET\n")
		}
		var z bytes.Buffer
		zw := zlib.NewWriter(&z)
		zw.Write(c.Bytes())
		zw.Close()

		id := pageID(i)
		w.begin(id)
		w.printf("<< /Type /Page /Parent %d 0 R /MediaBox [0 0 %s %s] /Contents %d 0 R "+
			"/Resources << /XObject << /Im0 %d 0 R >> /Font << /F1 %d 0 R >> >> >>\nendobj\n",
			idPages, num(boxW), num(boxH), id+1, id+2, idFont)
		w.stream(id+1, "/Filter /FlateDecode", z.Bytes())

		cs := "/DeviceRGB"
		switch ch {
		case 1:
			cs = "/DeviceGray"
		case 4:
			cs = "/DeviceCMYK"
		}
		w.stream(id+2, fmt.Sprintf("/Type /XObject /Subtype /Image /Width %d /Height %d "+
			"/ColorSpace %s /BitsPerComponent 8 /Filter /DCTDecode", iw, ih, cs), p.JPEG)
	}

	xref := w.pos
	w.printf("xref\n0 %d\n0000000000 65535 f \n", len(w.offsets))
	for _, off := range w.offsets[1:] {
		w.printf("%010d 00000 n \n", off)
	}
	w.printf("trailer\n<< /Size %d /Root %d 0 R /Info %d 0 R >>\nstartxref\n%d\n%%%%EOF\n",
		len(w.offsets), idCatalog, idInfo, xref)
	if w.err != nil {
		return w.err
	}
	return w.w.Flush()
}

func pdfDate(t time.Time) string {
	_, off := t.Zone()
	sign := '+'
	if off < 0 {
		sign = '-'
		off = -off
	}
	return fmt.Sprintf("D:%s%c%02d'%02d'", t.Format("20060102150405"), sign, off/3600, off%3600/60)
}

// encode wandelt Text nach Windows-1252. Zeichen, die es dort nicht gibt,
// entfallen.
func encode(s string) []byte {
	var out []byte
	for _, r := range s {
		if r < 0x20 {
			continue
		}
		if b, ok := charmap.Windows1252.EncodeRune(r); ok {
			out = append(out, b)
		}
	}
	return out
}

func escape(b []byte) []byte {
	out := make([]byte, 0, len(b)+4)
	for _, c := range b {
		if c == '\\' || c == '(' || c == ')' {
			out = append(out, '\\')
		}
		out = append(out, c)
	}
	return out
}

func literal(s string) string {
	return "(" + string(escape(encode(s))) + ")"
}

// Zeichenbreiten von Helvetica für die Zeichen 32 bis 126, in 1/1000 der
// Schriftgröße (aus den Adobe-Standardmetriken).
var helvetica = [95]uint16{
	278, 278, 355, 556, 556, 889, 667, 191, 333, 333, 389, 584, 278, 333, 278, 278,
	556, 556, 556, 556, 556, 556, 556, 556, 556, 556, 278, 278, 584, 584, 584, 556,
	1015, 667, 667, 722, 722, 667, 611, 778, 722, 278, 500, 667, 556, 833, 722, 778,
	667, 778, 722, 667, 611, 722, 667, 944, 667, 667, 611, 278, 278, 278, 469, 556,
	333, 556, 556, 500, 556, 556, 278, 556, 556, 222, 222, 500, 222, 833, 556, 556,
	556, 556, 333, 500, 278, 556, 500, 722, 500, 500, 500, 334, 260, 334, 584,
}

func textWidth(b []byte) float64 {
	var sum float64
	for _, c := range b {
		switch {
		case c >= 32 && c <= 126:
			sum += float64(helvetica[c-32])
		case c == 0xC4, c == 0xC0, c == 0xC1, c == 0xC2: // Ä À Á Â
			sum += 667
		case c == 0xD6: // Ö
			sum += 778
		case c == 0xDC: // Ü
			sum += 722
		case c == 0xDF: // ß
			sum += 611
		default:
			sum += 556
		}
	}
	return sum
}
