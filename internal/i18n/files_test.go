package i18n

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"quickdocscan/web"
)

// These tests check the language files in web/lang and the use of their
// keys in the code. docs/TRANSLATING.md describes the rules they enforce.

// pluralSuffixes are the last segments of plural keys.
var pluralSuffixes = map[string]bool{"zero": true, "one": true, "two": true, "few": true, "many": true, "other": true}

// keyPattern matches a key: segments of letters and digits joined by dots.
var keyPattern = regexp.MustCompile(`^[a-z][a-zA-Z0-9]*(\.[a-zA-Z0-9]+)+$`)

// readFlat decodes a language file. It accepts one JSON object whose
// values are strings and reports duplicate keys.
func readFlat(raw []byte) (map[string]string, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if tok != json.Delim('{') {
		return nil, fmt.Errorf("the file must contain one JSON object")
	}
	out := map[string]string{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key := tok.(string)
		if _, dup := out[key]; dup {
			return nil, fmt.Errorf("key %q occurs twice", key)
		}
		var value any
		if err := dec.Decode(&value); err != nil {
			return nil, err
		}
		text, ok := value.(string)
		if !ok {
			return nil, fmt.Errorf("the value of %q must be a string", key)
		}
		out[key] = text
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("text after the closing brace")
	}
	return out, nil
}

// splitPlural splits a plural key of the source language into base and
// form. ok is false for all other keys.
func splitPlural(source map[string]string, key string) (base, form string, ok bool) {
	i := strings.LastIndex(key, ".")
	if i < 0 || !pluralSuffixes[key[i+1:]] {
		return "", "", false
	}
	if _, plural := source[key[:i]+".other"]; !plural {
		return "", "", false
	}
	return key[:i], key[i+1:], true
}

// pluralForms returns the plural forms a language uses for whole numbers.
func pluralForms(b *Bundle, lang string) map[string]bool {
	forms := map[string]bool{"other": true}
	for n := 0; n <= 1000; n++ {
		forms[b.PluralForm(lang, n)] = true
	}
	return forms
}

func placeholders(text string) map[string]bool {
	set := map[string]bool{}
	for _, m := range placeholder.FindAllStringSubmatch(text, -1) {
		set[m[1]] = true
	}
	return set
}

func names(set map[string]bool) string {
	var list []string
	for name := range set {
		list = append(list, "{"+name+"}")
	}
	sort.Strings(list)
	if len(list) == 0 {
		return "none"
	}
	return strings.Join(list, " ")
}

// TestLanguageFiles checks every web/lang/<code>.json against en.json:
// valid JSON, the same keys, the same placeholders per key.
func TestLanguageFiles(t *testing.T) {
	b := Default()
	source := b.texts[Source]
	entries, err := fs.ReadDir(web.Files, "lang")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		file := e.Name()
		code, isJSON := strings.CutSuffix(file, ".json")
		if !isJSON {
			t.Errorf("web/lang/%s: only <code>.json files belong in this folder", file)
			continue
		}
		t.Run(code, func(t *testing.T) {
			if !codePattern.MatchString(code) {
				t.Fatalf("%s: the file name must be a language code such as de or pt-BR", file)
			}
			raw, err := fs.ReadFile(web.Files, "lang/"+file)
			if err != nil {
				t.Fatal(err)
			}
			texts, err := readFlat(raw)
			if err != nil {
				t.Fatalf("%s: %v", file, err)
			}
			if texts[nameKey] == "" {
				t.Errorf("%s: %q must hold the name of the language in that language", file, nameKey)
			}
			forms := pluralForms(b, code)

			// Every key of en.json is present. For plural keys the
			// language needs exactly the forms its plural rules use.
			want := map[string]bool{}
			for key := range source {
				base, _, plural := splitPlural(source, key)
				if !plural {
					want[key] = true
					continue
				}
				for form := range forms {
					want[base+"."+form] = true
				}
			}
			var missing, extra []string
			for key := range want {
				if _, ok := texts[key]; !ok {
					missing = append(missing, key)
				}
			}
			for key := range texts {
				if !want[key] {
					extra = append(extra, key)
				}
			}
			sort.Strings(missing)
			sort.Strings(extra)
			for _, key := range missing {
				t.Errorf("%s: key %q is missing", file, key)
			}
			for _, key := range extra {
				t.Errorf("%s: key %q does not exist in %s.json or is a plural form this language does not use", file, key, Source)
			}

			// Same placeholders as the English text. A plural form may
			// leave out {n}.
			for key, text := range texts {
				ref, ok := source[key]
				base, _, plural := splitPlural(source, key)
				if plural {
					ref, ok = source[base+".other"], true
				}
				if !ok {
					continue
				}
				if text == "" && ref != "" {
					t.Errorf("%s: %q is empty", file, key)
					continue
				}
				got, need := placeholders(text), placeholders(ref)
				if plural && !got["n"] {
					delete(need, "n")
				}
				if names(got) != names(need) {
					t.Errorf("%s: %q has the placeholders %s, the English text has %s", file, key, names(got), names(need))
				}
			}
		})
	}
}

// usage is the set of keys the code refers to.
type usage struct {
	plain  map[string][]string // key → places
	plural map[string][]string // base key of a plural → places
}

func (u *usage) add(plural bool, key, place string) {
	if plural {
		u.plural[key] = append(u.plural[key], place)
	} else {
		u.plain[key] = append(u.plain[key], place)
	}
}

// goKeys collects the keys passed to T, N, M and E in the Go sources
// below root. It reports calls whose key is not a string literal and
// calls with an odd number of placeholder arguments.
func goKeys(t *testing.T, root string, u *usage) {
	fset := token.NewFileSet()
	for _, dir := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			// The package itself passes keys on as variables.
			if filepath.Base(filepath.Dir(path)) == "i18n" {
				return nil
			}
			file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			ast.Inspect(file, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				name := ""
				switch fn := call.Fun.(type) {
				case *ast.Ident:
					name = fn.Name
				case *ast.SelectorExpr:
					name = fn.Sel.Name
				}
				if name != "T" && name != "N" && name != "M" && name != "E" {
					return true
				}
				place := fset.Position(call.Pos()).String()
				at := -1
				for i, arg := range call.Args {
					lit, ok := arg.(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						continue
					}
					if s, _ := strconv.Unquote(lit.Value); keyPattern.MatchString(s) {
						u.add(name == "N", s, place)
						at = i
						break
					}
				}
				if at < 0 && call.Ellipsis != token.NoPos {
					return true // a wrapper that passes its own arguments on
				}
				if at < 0 {
					t.Errorf("%s: the key passed to %s must be a string literal", place, name)
					return true
				}
				rest := call.Args[at+1:]
				if name == "N" && len(rest) > 0 {
					rest = rest[1:] // the count
				}
				if call.Ellipsis == token.NoPos && len(rest)%2 != 0 {
					t.Errorf("%s: placeholders are passed as pairs of name and value", place)
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

var (
	jsCall   = regexp.MustCompile(`(function\s+)?\b(tn?)\(\s*(?:"([^"]*)")?`)
	htmlAttr = regexp.MustCompile(`\sdata-i18n(-[a-z-]+)?="([^"]*)"`)
)

// jsKeys collects the keys passed to t() and tn() in a script.
func jsKeys(t *testing.T, name string, src []byte, u *usage) {
	for i, line := range strings.Split(string(src), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "//") {
			continue
		}
		for _, m := range jsCall.FindAllStringSubmatch(line, -1) {
			if m[1] != "" {
				continue // the definition of t or tn
			}
			place := fmt.Sprintf("%s:%d", name, i+1)
			if !keyPattern.MatchString(m[3]) {
				t.Errorf("%s: the key passed to %s() must be a string literal in double quotes", place, m[2])
				continue
			}
			u.add(m[2] == "tn", m[3], place)
		}
	}
}

// htmlKeys collects the keys in the data-i18n attributes of a page.
func htmlKeys(t *testing.T, name string, src []byte, u *usage) {
	for i, line := range strings.Split(string(src), "\n") {
		for _, m := range htmlAttr.FindAllStringSubmatch(line, -1) {
			place := fmt.Sprintf("%s:%d", name, i+1)
			switch m[1] {
			case "-slot":
				continue // names a placeholder, not a key
			case "", "-title", "-aria-label", "-placeholder", "-alt":
			default:
				t.Errorf("%s: app.js does not handle the attribute data-i18n%s", place, m[1])
				continue
			}
			if !keyPattern.MatchString(m[2]) {
				t.Errorf("%s: %q is not a key", place, m[2])
				continue
			}
			u.add(false, m[2], place)
		}
	}
}

// TestKeysInCode checks that every key used in the Go sources, in app.js
// and in index.html exists in en.json, and that en.json holds no key
// that nothing uses.
func TestKeysInCode(t *testing.T) {
	root := filepath.Join("..", "..")
	source := Default().texts[Source]
	u := &usage{plain: map[string][]string{}, plural: map[string][]string{}}

	goKeys(t, root, u)
	for _, name := range []string{"app.js", "window.js"} {
		src, err := os.ReadFile(filepath.Join(root, "web", name))
		if err != nil {
			t.Fatal(err)
		}
		jsKeys(t, "web/"+name, src, u)
	}
	page, err := os.ReadFile(filepath.Join(root, "web", "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	htmlKeys(t, "web/index.html", page, u)
	if len(u.plain) < 20 {
		t.Fatalf("only %d keys found in the code, the search is broken", len(u.plain))
	}

	for key, places := range u.plain {
		if _, ok := source[key]; !ok {
			t.Errorf("%s: key %q is not in %s.json", places[0], key, Source)
		}
	}
	for base, places := range u.plural {
		for _, form := range []string{"one", "other"} {
			if _, ok := source[base+"."+form]; !ok {
				t.Errorf("%s: plural key %q is not in %s.json", places[0], base+"."+form, Source)
			}
		}
	}
	for key := range source {
		if key == nameKey {
			continue
		}
		if base, _, plural := splitPlural(source, key); plural {
			if u.plural[base] == nil {
				t.Errorf("%s.json: plural key %q is not used in the code", Source, key)
			}
			continue
		}
		if u.plain[key] == nil {
			t.Errorf("%s.json: key %q is not used in the code", Source, key)
		}
	}
}
