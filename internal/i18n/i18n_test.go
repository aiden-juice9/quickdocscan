package i18n

import (
	"encoding/json"
	"errors"
	"io/fs"
	"testing"
	"testing/fstest"
)

func testBundle(t *testing.T) *Bundle {
	t.Helper()
	fsys := fstest.MapFS{
		"lang/en.json": {Data: []byte(`{
			"language.name": "English",
			"only.english": "English only",
			"hello": "Hello {name}",
			"pages.one": "{n} page",
			"pages.other": "{n} pages",
			"failed": "Failed: {error}",
			"inner": "inner {x}"
		}`)},
		"lang/de.json": {Data: []byte(`{
			"language.name": "Deutsch",
			"hello": "Hallo {name}",
			"pages.one": "{n} Seite",
			"pages.other": "{n} Seiten",
			"failed": "Fehlgeschlagen: {error}",
			"inner": "innen {x}"
		}`)},
		"lang/pl.json": {Data: []byte(`{
			"language.name": "Polski",
			"pages.one": "{n} strona",
			"pages.few": "{n} strony",
			"pages.many": "{n} stron",
			"pages.other": "{n} strony"
		}`)},
		"lang/pt-BR.json": {Data: []byte(`{"language.name": "Português (Brasil)"}`)},
		"lang/notes.txt":  {Data: []byte("ignored")},
	}
	b, err := Load(fsys, "lang")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestLoad(t *testing.T) {
	b := testBundle(t)
	var got []string
	for _, l := range b.Languages() {
		got = append(got, l.Code+"="+l.Name)
	}
	want := []string{"de=Deutsch", "en=English", "pl=Polski", "pt-BR=Português (Brasil)"}
	if len(got) != len(want) {
		t.Fatalf("languages: %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("language %d: %q, want %q", i, got[i], want[i])
		}
	}
	if !b.Has("pt-BR") || b.Has("fr") || b.Has("auto") {
		t.Errorf("Has is wrong")
	}

	for name, fsys := range map[string]fs.FS{
		"no English":   fstest.MapFS{"lang/de.json": {Data: []byte(`{}`)}},
		"bad name":     fstest.MapFS{"lang/en.json": {Data: []byte(`{}`)}, "lang/German.json": {Data: []byte(`{}`)}},
		"bad JSON":     fstest.MapFS{"lang/en.json": {Data: []byte(`{"a": "b",}`)}},
		"nested value": fstest.MapFS{"lang/en.json": {Data: []byte(`{"a": {"b": "c"}}`)}},
	} {
		if _, err := Load(fsys, "lang"); err == nil {
			t.Errorf("%s: Load accepted the files", name)
		}
	}
}

func TestText(t *testing.T) {
	b := testBundle(t)
	for _, c := range []struct{ lang, got, want string }{
		{"de", b.T("de", "hello", "name", "Welt"), "Hallo Welt"},
		{"en", b.T("en", "hello", "name", "world"), "Hello world"},
		{"fallback to English", b.T("de", "only.english"), "English only"},
		{"fallback to the key", b.T("de", "no.such.key"), "no.such.key"},
		{"unknown language", b.T("xx", "hello", "name", 7), "Hello 7"},
		{"placeholder without value", b.T("de", "hello"), "Hallo {name}"},
		{"nested text", b.T("de", "failed", "error", M("inner", "x", 1)), "Fehlgeschlagen: innen 1"},
		{"nested error", b.T("de", "failed", "error", E("inner", "x", 2)), "Fehlgeschlagen: innen 2"},
		{"plain error", b.T("en", "failed", "error", errors.New("disk full")), "Failed: disk full"},
	} {
		if c.got != c.want {
			t.Errorf("%s: %q, want %q", c.lang, c.got, c.want)
		}
	}
	msgs := b.Messages("de")
	if msgs["hello"] != "Hallo {name}" || msgs["only.english"] != "English only" {
		t.Errorf("Messages does not fill gaps with English: %v", msgs)
	}
}

func TestPlural(t *testing.T) {
	b := testBundle(t)
	for _, c := range []struct {
		lang string
		n    int
		want string
	}{
		{"en", 0, "0 pages"}, {"en", 1, "1 page"}, {"en", 2, "2 pages"},
		{"de", 1, "1 Seite"}, {"de", 12, "12 Seiten"},
		{"pl", 1, "1 strona"}, {"pl", 3, "3 strony"}, {"pl", 5, "5 stron"}, {"pl", 22, "22 strony"},
		{"pt-BR", 1, "1 page"}, {"pt-BR", 4, "4 pages"}, // no texts of its own
	} {
		if got := b.N(c.lang, "pages", c.n); got != c.want {
			t.Errorf("%s, %d: %q, want %q", c.lang, c.n, got, c.want)
		}
	}
	if got := b.N("de", "no.such", 3); got != "no.such" {
		t.Errorf("unknown plural key: %q", got)
	}
}

func TestMatch(t *testing.T) {
	b := testBundle(t)
	for _, c := range []struct {
		preferred []string
		want      string
	}{
		{[]string{"de-DE", "de", "en-US"}, "de"},
		{[]string{"de-AT"}, "de"},
		{[]string{"en-GB"}, "en"},
		{[]string{"pt-BR"}, "pt-BR"},
		{[]string{"fr-FR", "pl-PL"}, "pl"},
		{[]string{"fr-FR"}, "en"},
		{[]string{"not a tag"}, "en"},
		{nil, "en"},
	} {
		if got := b.Match(c.preferred); got != c.want {
			t.Errorf("Match(%v) = %q, want %q", c.preferred, got, c.want)
		}
	}
	// A setting that names a language wins over the system.
	if got := b.Resolve("pl"); got != "pl" {
		t.Errorf("Resolve(pl) = %q", got)
	}
	if got := b.Resolve(Auto); !b.Has(got) {
		t.Errorf("Resolve(auto) = %q, not an available language", got)
	}
	if got := b.Resolve("xx"); got != b.Resolve(Auto) {
		t.Errorf("Resolve(xx) = %q, want the same as auto", got)
	}
}

func TestLocaleTag(t *testing.T) {
	for in, want := range map[string]string{
		"de_DE.UTF-8": "de-DE", "de_DE.UTF-8@euro": "de-DE", "en_US": "en-US", "pl": "pl",
		"C": "", "POSIX": "", "C.UTF-8": "", "": "",
	} {
		if got := localeTag(in); got != want {
			t.Errorf("localeTag(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestError(t *testing.T) {
	b := testBundle(t)
	cause := errors.New("disk full")
	err := E("failed", "error", cause)
	if !errors.Is(err, cause) {
		t.Errorf("the cause is not reachable through errors.Is")
	}
	if got := b.ErrorText("de", err); got != "Fehlgeschlagen: disk full" {
		t.Errorf("ErrorText: %q", got)
	}
	if got := b.ErrorText("de", cause); got != "disk full" {
		t.Errorf("ErrorText of a plain error: %q", got)
	}

	// A stored text survives JSON and can be shown in any language.
	if b.Stored(cause) != nil {
		t.Errorf("Stored of a plain error is not nil")
	}
	raw, _ := json.Marshal(b.Stored(E("hello", "name", 42)))
	var back Msg
	if jerr := json.Unmarshal(raw, &back); jerr != nil {
		t.Fatal(jerr)
	}
	if got := b.Text("en", back); got != "Hello 42" {
		t.Errorf("stored text in English: %q (%s)", got, raw)
	}
	if got := b.Text("de", back); got != "Hallo 42" {
		t.Errorf("stored text in German: %q", got)
	}
}

// The embedded files load, and the program has at least English and the
// language of the log.
func TestDefault(t *testing.T) {
	b := Default()
	if !b.Has(Source) || !b.Has(LogLang) {
		t.Fatalf("embedded languages: %v", b.Languages())
	}
	if got := E("notice.paper.empty").Error(); got != b.T(LogLang, "notice.paper.empty") || got == "notice.paper.empty" {
		t.Errorf("Error() = %q", got)
	}
}
