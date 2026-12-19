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
	// factor is how many times more plain characters the best rotation
	// needs than every other rotation tried.
	factor = 2
)

// Orient recognizes the text of a page and finds the rotation at which
// it reads upright. All rotations are clockwise and multiples of 90
// degrees. base is the rotation the page has now, first is the rotation
// tried first.
//
// The result is the rotation to use, the words at that rotation and
// whether the text was sufficient to decide. Without a decision the
// rotation is base.
//
// Orient tries first, then the opposite rotation, and the two remaining
// rotations only if neither of the first two is readable.
func Orient(e Engine, path string, base, first int) (rotate int, words []pdf.Word, sure bool, err error) {
	norm := func(r int) int { return ((r % 360) + 360) % 360 }
	base, first = norm(base), norm(first)
	found := map[int][]pdf.Word{}
	score := map[int]int{}
	try := func(r int) error {
		if _, done := found[r]; done {
			return nil
		}
		w, err := e.Recognize(path, r)
		if err != nil {
			return err
		}
		if w == nil {
			w = []pdf.Word{}
		}
		found[r] = w
		score[r], _ = Score(w)
		return nil
	}
	fail := func(err error) (int, []pdf.Word, bool, error) { return base, found[base], false, err }

	if err := try(first); err != nil {
		return fail(err)
	}
	if _, total := Score(found[first]); score[first] >= minPlain && float64(score[first]) >= uprightShare*float64(total) {
		return first, found[first], true, nil
	}
	if err := try(norm(first + 180)); err != nil {
		return fail(err)
	}
	if score[first] < minPlain && score[norm(first+180)] < minPlain {
		for _, r := range []int{norm(first + 90), norm(first + 270)} {
			if err := try(r); err != nil {
				return fail(err)
			}
		}
	}
	if err := try(base); err != nil {
		return fail(err)
	}

	best, second := base, 0
	for _, r := range []int{0, 90, 180, 270} {
		if s, tried := score[r]; tried && s > score[best] {
			best = r
		}
	}
	for r, s := range score {
		if r != best && s > second {
			second = s
		}
	}
	if score[best] < minPlain || score[best] < factor*second {
		return base, found[base], false, nil
	}
	return best, found[best], true, nil
}
