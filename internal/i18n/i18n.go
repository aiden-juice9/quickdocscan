// Package i18n translates every text a person reads.
//
// The texts are in web/lang/<code>.json, one file per language, with flat
// keys ("scan.start") and placeholders in braces ("{name}"). The set of
// languages is the set of files. English is the source and the fallback:
// a key missing in a language yields the English text, a key missing
// there too yields the key itself.
//
// In Go code a key is always a string literal passed directly to T, N, M
// or E. The test in this package finds used keys by these calls.
package i18n

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"sort"
	"strings"
	"sync"

	"golang.org/x/text/feature/plural"
	"golang.org/x/text/language"

	"quickdocscan/web"
)

const (
	// Source is the language the texts are written in and the fallback
	// for keys a translation lacks.
	Source = "en"
	// LogLang is the language of the log and of command line output. It
	// does not follow the user's setting.
	LogLang = "en"
	// Auto is the value of the language setting that selects the display
	// language of the operating system.
	Auto = "auto"

	// nameKey holds the name of a language in that language.
	nameKey = "language.name"
)

// codePattern matches the file names accepted as language codes: de,
// pt-BR, zh-Hant, sr-Latn-RS.
var codePattern = regexp.MustCompile(`^[a-z]{2,3}(-[A-Z][a-z]{3})?(-[A-Z]{2})?$`)

// placeholder matches {name} in a text.
var placeholder = regexp.MustCompile(`\{([A-Za-z0-9_]+)\}`)

// Language is an available language.
type Language struct {
	Code string `json:"code"` // file name without extension, a BCP 47 tag
	Name string `json:"name"` // name in the language itself
}

// Bundle holds the texts of all languages.
type Bundle struct {
	texts   map[string]map[string]string // language → key → text
	langs   []Language                   // sorted by name
	codes   []string                     // Source first, same order as the tags of matcher
	tags    map[string]language.Tag
	matcher language.Matcher
}

// Load reads every <code>.json in dir.
func Load(fsys fs.FS, dir string) (*Bundle, error) {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, fmt.Errorf("i18n: %w", err)
	}
	b := &Bundle{texts: map[string]map[string]string{}, tags: map[string]language.Tag{}}
	for _, e := range entries {
		code, ok := strings.CutSuffix(e.Name(), ".json")
		if e.IsDir() || !ok {
			continue
		}
		if !codePattern.MatchString(code) {
			return nil, fmt.Errorf("i18n: %s is not named after a language code such as de or pt-BR", e.Name())
		}
		tag, err := language.Parse(code)
		if err != nil {
			return nil, fmt.Errorf("i18n: %s: %w", e.Name(), err)
		}
		raw, err := fs.ReadFile(fsys, path.Join(dir, e.Name()))
		if err != nil {
			return nil, fmt.Errorf("i18n: %w", err)
		}
		texts := map[string]string{}
		if err := json.Unmarshal(raw, &texts); err != nil {
			return nil, fmt.Errorf("i18n: %s: %w", e.Name(), err)
		}
		b.texts[code], b.tags[code] = texts, tag
		name := texts[nameKey]
		if name == "" {
			name = code
		}
		b.langs = append(b.langs, Language{Code: code, Name: name})
	}
	if b.texts[Source] == nil {
		return nil, fmt.Errorf("i18n: %s.json is missing in %s", Source, dir)
	}
	sort.Slice(b.langs, func(i, j int) bool {
		return strings.ToLower(b.langs[i].Name) < strings.ToLower(b.langs[j].Name)
	})
	// The matcher returns its first tag when no language matches.
	b.codes = []string{Source}
	for _, l := range b.langs {
		if l.Code != Source {
			b.codes = append(b.codes, l.Code)
		}
	}
	sort.Strings(b.codes[1:])
	tags := make([]language.Tag, len(b.codes))
	for i, c := range b.codes {
		tags[i] = b.tags[c]
	}
	b.matcher = language.NewMatcher(tags)
	return b, nil
}

var def = sync.OnceValue(func() *Bundle {
	b, err := Load(web.Files, "lang")
	if err != nil {
		panic(err)
	}
	return b
})

// Default returns the languages embedded in the program. It panics if an
// embedded file is invalid.
func Default() *Bundle { return def() }

// Languages lists the available languages, sorted by their names.
func (b *Bundle) Languages() []Language { return append([]Language(nil), b.langs...) }

// Has reports whether the language exists.
func (b *Bundle) Has(code string) bool { return b.texts[code] != nil }

// Messages returns all texts of a language. Keys the language lacks carry
// the text of the source language.
func (b *Bundle) Messages(lang string) map[string]string {
	out := make(map[string]string, len(b.texts[Source]))
	for k, v := range b.texts[Source] {
		out[k] = v
	}
	for k, v := range b.texts[lang] {
		out[k] = v
	}
	return out
}

// Resolve turns the language setting into the effective language. A
// setting that names an available language yields that language. Any
// other value (auto, empty, unknown) yields the best match for the
// display languages of the operating system.
func (b *Bundle) Resolve(setting string) string {
	if b.Has(setting) {
		return setting
	}
	return b.Match(SystemLanguages())
}

// Match picks the available language that fits the preferred languages
// best. preferred lists BCP 47 tags such as de-DE, most wanted first.
// Without a match the result is Source.
func (b *Bundle) Match(preferred []string) string {
	var want []language.Tag
	for _, p := range preferred {
		if t, err := language.Parse(p); err == nil {
			want = append(want, t)
		}
	}
	if len(want) == 0 {
		return Source
	}
	_, i, confidence := b.matcher.Match(want...)
	if confidence == language.No {
		return Source
	}
	return b.codes[i]
}

var system = sync.OnceValue(systemLanguages)

// SystemLanguages lists the display languages the user has set in the
// operating system, most wanted first. The list is read once.
func SystemLanguages() []string { return system() }

// Msg is a text that is translated when it is shown: a key and the values
// for its placeholders.
type Msg struct {
	Key  string         `json:"key"`
	Vars map[string]any `json:"vars,omitempty"`
}

// M builds a Msg from a key and pairs of placeholder name and value:
// M("error.page.missing", "page", id). A value that is a Msg or an error
// is rendered in the language of the output.
func M(key string, kv ...any) Msg {
	m := Msg{Key: key}
	for i := 0; i+1 < len(kv); i += 2 {
		name, ok := kv[i].(string)
		if !ok {
			continue
		}
		if m.Vars == nil {
			m.Vars = map[string]any{}
		}
		m.Vars[name] = kv[i+1]
	}
	return m
}

// Text renders m in the language lang.
func (b *Bundle) Text(lang string, m Msg) string {
	text, ok := b.texts[lang][m.Key]
	if !ok {
		if text, ok = b.texts[Source][m.Key]; !ok {
			return m.Key
		}
	}
	return b.fill(lang, text, m.Vars)
}

// fill replaces the placeholders in text. A placeholder without a value
// stays as it is.
func (b *Bundle) fill(lang, text string, vars map[string]any) string {
	if len(vars) == 0 {
		return text
	}
	return placeholder.ReplaceAllStringFunc(text, func(p string) string {
		v, ok := vars[p[1:len(p)-1]]
		if !ok {
			return p
		}
		switch v := v.(type) {
		case string:
			return v
		case Msg:
			return b.Text(lang, v)
		case error:
			return b.ErrorText(lang, v)
		}
		return fmt.Sprint(v)
	})
}

// T translates a key into the language lang. kv are pairs as in M.
func (b *Bundle) T(lang, key string, kv ...any) string { return b.Text(lang, M(key, kv...)) }

// N translates a text that depends on a count. The keys are key.one and
// key.other, plus key.zero, key.two, key.few and key.many in languages
// that use these forms. The plural rules of the language select the key
// for n. The placeholder {n} carries the number.
func (b *Bundle) N(lang, key string, n int, kv ...any) string {
	m := M(key, kv...)
	if m.Vars == nil {
		m.Vars = map[string]any{}
	}
	m.Vars["n"] = n
	for _, l := range []string{lang, Source} {
		for _, form := range []string{b.PluralForm(l, n), "other"} {
			if text, ok := b.texts[l][key+"."+form]; ok {
				return b.fill(lang, text, m.Vars)
			}
		}
	}
	return key
}

// pluralNames maps the plural forms to the key suffixes. The names are
// those of Intl.PluralRules in the browser.
var pluralNames = map[plural.Form]string{
	plural.Zero: "zero", plural.One: "one", plural.Two: "two",
	plural.Few: "few", plural.Many: "many", plural.Other: "other",
}

// PluralForm returns the plural form of the language for the integer n:
// zero, one, two, few, many or other.
func (b *Bundle) PluralForm(lang string, n int) string {
	tag, ok := b.tags[lang]
	if !ok {
		tag = b.tags[Source]
	}
	if n < 0 {
		n = -n
	}
	return pluralNames[plural.Cardinal.MatchPlural(tag, n, 0, 0, 0, 0)]
}

// Error is an error with a translatable text. Error() renders it in
// LogLang, Bundle.ErrorText in a given language.
type Error struct {
	Msg   Msg
	cause error
}

// E builds a translatable error from a key and pairs as in M. The first
// value that is an error is returned by Unwrap.
func E(key string, kv ...any) error {
	e := &Error{Msg: M(key, kv...)}
	for i := 1; i < len(kv); i += 2 {
		if err, ok := kv[i].(error); ok {
			e.cause = err
			break
		}
	}
	return e
}

func (e *Error) Error() string { return Default().Text(LogLang, e.Msg) }
func (e *Error) Unwrap() error { return e.cause }

// ErrorText renders an error in the language lang. An error that does not
// wrap an *Error (one from the operating system, for example) yields its
// own text.
func (b *Bundle) ErrorText(lang string, err error) string {
	var e *Error
	if errors.As(err, &e) {
		return b.Text(lang, e.Msg)
	}
	return err.Error()
}

// Stored returns the Msg of a translatable error with every value turned
// into a string, the form that survives a round trip through JSON. Nested
// texts are rendered in LogLang. For other errors the result is nil.
func (b *Bundle) Stored(err error) *Msg {
	var e *Error
	if !errors.As(err, &e) {
		return nil
	}
	m := Msg{Key: e.Msg.Key}
	for name := range e.Msg.Vars {
		if m.Vars == nil {
			m.Vars = map[string]any{}
		}
		m.Vars[name] = b.fill(LogLang, "{"+name+"}", e.Msg.Vars)
	}
	return &m
}
