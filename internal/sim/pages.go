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

// paper returns a blank A4 sheet with slight noise, like a real scan of
// white paper.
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

// BlankPage returns a blank page.
func BlankPage(dpi int) []byte { return encodeJPEG(paper(dpi, 7)) }

// TextPage renders a heading and body text onto an A4 sheet.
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

	// Rule below the heading.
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

// DemoStack returns a stack of two documents with a blank separator
// sheet between them: a two-page invoice (blank back sides) and a
// contract printed on both sides.
func DemoStack(dpi int) []Sheet {
	blank := BlankPage(dpi)
	return []Sheet{
		{Front: TextPage(dpi, "Invoice No. 2026-1047", []string{
			"Sampletown Utilities Ltd, 12 Harbour Street, 26123 Sampletown",
			"Dear Mr Sample, for the billing period from 1 January to 30 November we charge you for the following services. Your consumption in this period was 2,430 kilowatt hours.",
			"Base price for 11 months: 132.00 euros. Energy price: 801.90 euros. Value added tax at 19 percent: 177.44 euros.",
			"Invoice total: 1,111.34 euros. Please transfer the amount to the account stated below by 15 January at the latest.",
		}), Back: blank},
		{Front: TextPage(dpi, "Invoice No. 2026-1047, page 2", []string{
			"Meter number 48 220 917. Previous reading: 18,204. Current reading: 20,634.",
			"From February your new instalment is 98.00 euros per month. It is debited on the first day of each month.",
			"If you have questions, our customer service is available Monday to Friday from 8 am to 6 pm.",
		}), Back: blank},
		{Front: blank, Back: blank},
		{Front: TextPage(dpi, "Garage rental agreement", []string{
			"The landlord, Ms Jane Sample, and the tenant enter into the following agreement on the rental of parking space number 7.",
			"The rent is 65.00 euros per month and is due in advance by the third working day. The notice period is three months to the end of a calendar quarter.",
			"The tenant may use the parking space only for one registered motor vehicle. Major repairs are not permitted there.",
		}), Back: TextPage(dpi, "Garage rental agreement, back side", []string{
			"Handover of keys: The tenant receives two keys and one remote control. If they are lost, the tenant bears the cost of replacement.",
			"Sampletown, 19 December 2026. Signature of the landlord, signature of the tenant.",
		})},
	}
}
