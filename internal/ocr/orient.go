package ocr

import (
	"regexp"
	"unicode"

	"quickdocscan/internal/pdf"
)

// plain matches a token that reads like a word or a number: letters with
// an optional leading capital, all capitals, or digits with separators,
// each with optional trailing punctuation.
var plain = regexp.MustCompile(`^\p{Lu}?\p{Ll}{2,}[.,;:!?]?$|^\p{Lu}{2,}[.,;:!?]?$|^\d+([.,:/-]\d+)*[.,;:%]?$`)

// Score counts the letters and digits of words. plainCount covers only
// the tokens that match plain, total covers all tokens.
func Score(words []pdf.Word) (plainCount, total int) {
	for _, w := range words {
		n := 0
		for _, r := range w.Text {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				n++
			}
		}
		total += n
		if plain.MatchString(w.Text) {
			plainCount += n
		}
	}
	return plainCount, total
}

const (
	// minPlain is the number of plain characters a rotation needs to
	// count as readable.
	minPlain = 20
	// uprightShare is the share of plain characters among all characters
	// from which a page counts as upright without comparing rotations.
	uprightShare = 0.7
	// factor is how many times more plain characters another rotation
	// needs than the base rotation to replace it.
	factor = 2
)

// Orient recognizes the text of a page and finds the rotation at which
// it reads upright. base is the clockwise rotation the page has now. The
// result is the rotation to use, the words at that rotation and whether
// the text was sufficient to decide. Without a decision the rotation is
// base.
//
// Orient tries base first, then base+180, and the two sideways rotations
// only if neither of the first two is readable.
func Orient(e Engine, path string, base int) (rotate int, words []pdf.Word, sure bool, err error) {
	words, err = e.Recognize(path, base)
	if err != nil {
		return base, nil, false, err
	}
	best, total := Score(words)
	if best >= minPlain && float64(best) >= uprightShare*float64(total) {
		return base, words, true, nil
	}
	rotate, baseScore, baseWords := base, best, words
	try := func(turn int) error {
		r := (base + turn) % 360
		w, err := e.Recognize(path, r)
		if err != nil {
			return err
		}
		if s, _ := Score(w); s > best {
			rotate, words, best = r, w, s
		}
		return nil
	}
	if err := try(180); err != nil {
		return base, words, false, err
	}
	if best < minPlain {
		for _, turn := range []int{90, 270} {
			if err := try(turn); err != nil {
				return base, words, false, err
			}
		}
	}
	if rotate != base && (best < minPlain || best < factor*baseScore) {
		return base, baseWords, false, nil
	}
	return rotate, words, best >= minPlain, nil
}
