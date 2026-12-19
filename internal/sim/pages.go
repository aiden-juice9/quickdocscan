package sim

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"math/rand"
	"strings"
	"sync"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

var (
	fontOnce       sync.Once
	regular, bold_ *opentype.Font
)

func fonts() (*opentype.Font, *opentype.Font) {
	fontOnce.Do(func() {
		regular, _ = opentype.Parse(goregular.TTF)
		bold_, _ = opentype.Parse(gobold.TTF)
	})
	return regular, bold_
}

// paper liefert ein leeres A4-Blatt mit leichtem Rauschen, wie es ein
// echter Scan von weißem Papier hat.
func paper(dpi int, seed int64) *image.RGBA {
	w := int(210/25.4*float64(dpi)+0.5) &^ 7
	h := int(297/25.4*float64(dpi) + 0.5)
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	rng := rand.New(rand.NewSource(seed))
	for i := 0; i < len(img.Pix); i += 4 {
		v := uint8(246 + rng.Intn(6))
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = v, v, v-2, 255
	}
	return img
}

func encodeJPEG(img image.Image) []byte {
	var b bytes.Buffer
	jpeg.Encode(&b, img, &jpeg.Options{Quality: 85})
	return b.Bytes()
}

// BlankPage ist eine leere Seite.
func BlankPage(dpi int) []byte { return encodeJPEG(paper(dpi, 7)) }

// TextPage setzt eine Überschrift und Fließtext auf ein A4-Blatt.
func TextPage(dpi int, title string, body []string) []byte {
	img := paper(dpi, int64(len(title)))
	reg, bld := fonts()
	ink := image.NewUniform(color.RGBA{25, 25, 30, 255})
	mm := func(v float64) int { return int(v / 25.4 * float64(dpi)) }

	head, _ := opentype.NewFace(bld, &opentype.FaceOptions{Size: 18, DPI: float64(dpi), Hinting: font.HintingFull})
	text, _ := opentype.NewFace(reg, &opentype.FaceOptions{Size: 11, DPI: float64(dpi), Hinting: font.HintingFull})

	d := &font.Drawer{Dst: img, Src: ink, Face: head}
	d.Dot = fixed.P(mm(25), mm(35))
	d.DrawString(title)

	// Trennlinie unter der Überschrift.
	draw.Draw(img, image.Rect(mm(25), mm(39), mm(185), mm(39)+max(2, dpi/150)), ink, image.Point{}, draw.Src)

	d.Face = text
	y := 50.0
	maxW := fixed.I(mm(160))
	for _, para := range body {
		line := ""
		for _, word := range strings.Fields(para) {
			try := strings.TrimSpace(line + " " + word)
			if d.MeasureString(try) > maxW && line != "" {
				d.Dot = fixed.P(mm(25), mm(y))
				d.DrawString(line)
				y += 5.6
				line = word
			} else {
				line = try
			}
		}
		if line != "" {
			d.Dot = fixed.P(mm(25), mm(y))
			d.DrawString(line)
		}
		y += 9.5
	}
	return encodeJPEG(img)
}

// DemoStack liefert einen Stapel aus zwei Dokumenten mit einem leeren
// Trennblatt dazwischen: eine zweiseitige Rechnung (Rückseiten leer) und
// einen beidseitig bedruckten Brief.
func DemoStack(dpi int) []Sheet {
	blank := BlankPage(dpi)
	return []Sheet{
		{Front: TextPage(dpi, "Rechnung Nr. 2026-1047", []string{
			"Stadtwerke Musterhausen GmbH, Hafenstraße 12, 26123 Oldenburg",
			"Sehr geehrter Herr Beispiel, für den Abrechnungszeitraum vom 1. Januar bis zum 30. November berechnen wir Ihnen folgende Leistungen. Der Verbrauch betrug 2.430 Kilowattstunden.",
			"Grundpreis 11 Monate: 132,00 Euro. Arbeitspreis: 801,90 Euro. Umsatzsteuer 19 Prozent: 177,44 Euro.",
			"Rechnungsbetrag: 1.111,34 Euro. Bitte überweisen Sie den Betrag bis zum 15. Januar auf das unten genannte Konto.",
		}), Back: blank},
		{Front: TextPage(dpi, "Rechnung Nr. 2026-1047, Seite 2", []string{
			"Zählernummer 48 220 917. Zählerstand alt: 18.204. Zählerstand neu: 20.634.",
			"Ihr neuer Abschlag beträgt ab Februar 98,00 Euro im Monat. Die Abbuchung erfolgt jeweils zum Monatsersten.",
			"Bei Fragen erreichen Sie unseren Kundendienst montags bis freitags von 8 bis 18 Uhr.",
		}), Back: blank},
		{Front: blank, Back: blank},
		{Front: TextPage(dpi, "Mietvertrag Garage", []string{
			"Zwischen der Vermieterin Frau Erika Mustermann und dem Mieter wird folgender Vertrag über den Stellplatz Nummer 7 geschlossen.",
			"Die Miete beträgt 65,00 Euro im Monat und ist im Voraus bis zum dritten Werktag fällig. Die Kündigungsfrist beträgt drei Monate zum Quartalsende.",
			"Der Mieter darf den Stellplatz nur für ein zugelassenes Kraftfahrzeug nutzen. Größere Reparaturen sind dort nicht erlaubt.",
		}), Back: TextPage(dpi, "Mietvertrag Garage, Rückseite", []string{
			"Schlüsselübergabe: Der Mieter erhält zwei Schlüssel und einen Handsender. Bei Verlust trägt er die Kosten für den Ersatz.",
			"Oldenburg, den 19. Dezember 2026. Unterschrift Vermieterin, Unterschrift Mieter.",
		})},
	}
}
