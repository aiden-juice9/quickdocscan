package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"quickdocscan/internal/i18n"
	"quickdocscan/web"
)

func TestGuard(t *testing.T) {
	e := start(t, false)
	const token = "0123456789abcdef0123456789abcdef"
	h := e.a.Handler(web.Files, func(string, bool) error { return nil }, token)

	do := func(method, target string, edit func(r *http.Request)) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://127.0.0.1:47410"+target, strings.NewReader("{}"))
		if edit != nil {
			edit(r)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	cookie := func(r *http.Request) { r.AddCookie(&http.Cookie{Name: cookieName, Value: token}) }

	if c := do("GET", "/api/state", nil).Code; c != http.StatusUnauthorized {
		t.Errorf("without token: %d", c)
	}
	if c := do("GET", "/", nil).Code; c != http.StatusUnauthorized {
		t.Errorf("interface without token: %d", c)
	}
	if c := do("GET", "/api/docs/x/pages/p0001/image", nil).Code; c != http.StatusUnauthorized {
		t.Errorf("page image without token: %d", c)
	}
	if c := do("GET", "/?t=wrong", nil).Code; c != http.StatusUnauthorized {
		t.Errorf("wrong token: %d", c)
	}
	// The ping proves the identity and does not reveal the token.
	const nonce = "00112233445566778899aabbccddeeff"
	w0 := do("GET", "/api/ping?n="+nonce, nil)
	if w0.Code != http.StatusOK || w0.Body.String() != PingProof(token, nonce) {
		t.Errorf("ping: %d %q", w0.Code, w0.Body.String())
	}
	if strings.Contains(w0.Body.String(), token) || PingProof("other-token", nonce) == w0.Body.String() {
		t.Errorf("the ping answer is no proof")
	}
	if c := do("GET", "/api/ping", nil).Code; c != http.StatusBadRequest {
		t.Errorf("ping without nonce: %d", c)
	}

	w := do("GET", "/?t="+token, nil)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/" {
		t.Fatalf("login: %d, location %q", w.Code, w.Header().Get("Location"))
	}
	set := w.Header().Get("Set-Cookie")
	for _, want := range []string{cookieName + "=" + token, "HttpOnly", "SameSite=Strict"} {
		if !strings.Contains(set, want) {
			t.Errorf("cookie without %q: %s", want, set)
		}
	}

	st := do("GET", "/api/state", cookie)
	if st.Code != http.StatusOK {
		t.Errorf("with cookie: %d", st.Code)
	}
	// Without documents the answer holds an empty list, not null.
	if !strings.Contains(st.Body.String(), `"docs":[]`) {
		t.Errorf("empty state without an empty document list: %.200s", st.Body.String())
	}
	if c := do("GET", "/api/state", func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) }).Code; c != http.StatusOK {
		t.Errorf("with Authorization header: %d", c)
	}
	if c := do("POST", "/api/scan/stop", cookie).Code; c != http.StatusForbidden {
		t.Errorf("POST without X-Quickdocscan: %d", c)
	}
	if c := do("POST", "/api/scan/stop", func(r *http.Request) { cookie(r); r.Header.Set("X-Quickdocscan", "1") }).Code; c != http.StatusOK {
		t.Errorf("POST with cookie and header: %d", c)
	}
	if c := do("GET", "/api/state", func(r *http.Request) { cookie(r); r.Host = "evil.example" }).Code; c != http.StatusForbidden {
		t.Errorf("foreign host: %d", c)
	}
	// Ids with path characters do not lead out of the spool.
	if c := do("GET", "/api/docs/..%2F..%2Fx/pages/p0001/image", cookie).Code; c == http.StatusOK {
		t.Errorf("a path out of the spool was answered")
	}
}

func TestCheckTargetDir(t *testing.T) {
	dir := t.TempDir()
	if err := CheckTargetDir(dir); err != nil {
		t.Errorf("local folder rejected: %v", err)
	}
	for _, bad := range []string{"", `\\server\share\scans`, "//server/share", "http://example.com/x", "scans", `..\scans`} {
		if CheckTargetDir(bad) == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

// ReadLanguage reads the setting and creates no file.
func TestReadLanguage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if got := ReadLanguage(path); got != i18n.Auto {
		t.Errorf("missing file: %q", got)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("ReadLanguage created the settings file")
	}
	for content, want := range map[string]string{
		"language = \"de\"\n[scan]\ndpi = 300\n": "de",
		"target_dir = 'C:\\Scans'\n":             i18n.Auto,
		"language = \"\"\n":                      i18n.Auto,
		"language = \n":                          i18n.Auto,
	} {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := ReadLanguage(path); got != want {
			t.Errorf("%q: %q, want %q", content, got, want)
		}
	}
}

func TestLanguage(t *testing.T) {
	e := start(t, false) // language "de"
	const token = "0123456789abcdef0123456789abcdef"
	h := e.a.Handler(web.Files, func(string, bool) error { return nil }, token)
	do := func(method, target, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://127.0.0.1:47410"+target, strings.NewReader(body))
		r.AddCookie(&http.Cookie{Name: cookieName, Value: token})
		r.Header.Set("X-Quickdocscan", "1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	state := func() (s struct {
		Lang      string
		Languages []struct{ Code, Name string }
		Config    struct{ Language string }
		Notice    struct{ Text string }
	}) {
		t.Helper()
		if err := json.Unmarshal(do("GET", "/api/state", "").Body.Bytes(), &s); err != nil {
			t.Fatal(err)
		}
		return s
	}

	// A notice and an API error, both in German.
	e.dev.Press("start")
	e.until("notice", func() bool { return e.a.Notice().Seq > 0 })
	s := state()
	if s.Lang != "de" || s.Config.Language != "de" || s.Notice.Text != "Kein Papier im Einzug." {
		t.Errorf("German state: lang %q, setting %q, notice %q", s.Lang, s.Config.Language, s.Notice.Text)
	}
	if len(s.Languages) < 2 {
		t.Errorf("languages: %v", s.Languages)
	}
	for _, l := range s.Languages {
		if l.Code == "" || l.Name == "" || l.Name == l.Code {
			t.Errorf("language without a name: %+v", l)
		}
	}
	if w := do("POST", "/api/docs/nope/delete", "{}"); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "Dokument nope gibt es nicht") {
		t.Errorf("German error: %d %s", w.Code, w.Body.String())
	}

	// An unknown language is refused and changes nothing.
	if w := do("POST", "/api/config", `{"language":"xx"}`); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "xx") {
		t.Errorf("unknown language: %d %s", w.Code, w.Body.String())
	}
	if got := state().Lang; got != "de" {
		t.Errorf("language after a refused change: %q", got)
	}

	// The switch applies to the next answer: state, stored notice, errors.
	if w := do("POST", "/api/config", `{"language":"en"}`); w.Code != http.StatusOK {
		t.Fatalf("switch to English: %d %s", w.Code, w.Body.String())
	}
	s = state()
	if s.Lang != "en" || s.Config.Language != "en" || s.Notice.Text != "No paper in the feeder." {
		t.Errorf("English state: lang %q, setting %q, notice %q", s.Lang, s.Config.Language, s.Notice.Text)
	}
	if w := do("POST", "/api/docs/nope/delete", "{}"); !strings.Contains(w.Body.String(), "Document nope does not exist") {
		t.Errorf("English error: %s", w.Body.String())
	}
	if saved, err := LoadConfig(e.a.dirs.ConfigFile()); err != nil || saved.Language != "en" {
		t.Errorf("saved setting: %q, %v", saved.Language, err)
	}

	// "auto" is accepted and yields an available language.
	if w := do("POST", "/api/config", `{"language":"auto"}`); w.Code != http.StatusOK {
		t.Errorf("switch to auto: %d %s", w.Code, w.Body.String())
	}
	if s = state(); s.Config.Language != "auto" || !e.a.texts.Has(s.Lang) {
		t.Errorf("auto: setting %q, lang %q", s.Config.Language, s.Lang)
	}
	do("POST", "/api/config", `{"language":"de"}`)

	// The texts of a language, gaps filled with English.
	var texts map[string]string
	if err := json.Unmarshal(do("GET", "/api/lang/de", "").Body.Bytes(), &texts); err != nil || texts["scan.start"] != "Scannen" {
		t.Errorf("/api/lang/de: %v, scan.start = %q", err, texts["scan.start"])
	}
	if c := do("GET", "/api/lang/xx", "").Code; c != http.StatusNotFound {
		t.Errorf("/api/lang/xx: %d", c)
	}

	// The ping answer names the effective language for the window process.
	if got := do("GET", "/api/ping?n=00112233445566778899aabbccddeeff", "").Header().Get("Content-Language"); got != "de" {
		t.Errorf("Content-Language of the ping answer: %q", got)
	}
}

func TestDocumentErrorFollowsLanguage(t *testing.T) {
	e := start(t, false)
	d, err := e.a.store.NewDoc(150, StateSaved)
	if err != nil {
		t.Fatal(err)
	}
	failed := i18n.E("error.pdf.locked", "file", "a.pdf")
	e.a.store.Update(d.ID, func(d *Doc) error {
		d.State, d.Error, d.ErrMsg = StateError, failed.Error(), e.a.texts.Stored(failed)
		return nil
	})
	shown := func(lang string) string { return e.a.localize(e.a.store.Snapshot(1), lang)[0].Error }
	if got := shown("de"); !strings.HasPrefix(got, "a.pdf ist in einem anderen Programm geöffnet") {
		t.Errorf("German: %q", got)
	}
	if got := shown("en"); !strings.HasPrefix(got, "a.pdf is open in another program") {
		t.Errorf("English: %q", got)
	}
	// Clearing the error clears its translatable form.
	e.a.store.Update(d.ID, func(d *Doc) error { d.State, d.Error = StateSaved, ""; return nil })
	if got, _ := e.a.store.Get(d.ID); got.ErrMsg != nil {
		t.Errorf("ErrMsg stays after the error is cleared")
	}
}

func TestSharedButton(t *testing.T) {
	e := start(t, false) // language "de"
	const token = "0123456789abcdef0123456789abcdef"
	h := e.a.Handler(web.Files, func(string, bool) error { return nil }, token)
	post := func(target string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "http://127.0.0.1:47410"+target, strings.NewReader("{}"))
		r.AddCookie(&http.Cookie{Name: cookieName, Value: token})
		r.Header.Set("X-Quickdocscan", "1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	// Without the hooks the state stays clear and taking over fails.
	if w := post("/api/button/check"); w.Code != http.StatusOK || e.a.Device().Shared {
		t.Fatalf("check without a hook: status %d, shared %v", w.Code, e.a.Device().Shared)
	}
	if w := post("/api/button/take"); w.Code != http.StatusConflict {
		t.Fatalf("take without a hook: status %d", w.Code)
	}

	shared, fail := true, false
	e.a.ButtonShared = func() bool { return shared }
	e.a.TakeButton = func() error {
		if fail {
			return os.ErrPermission
		}
		shared = false
		return nil
	}
	post("/api/button/check")
	if !e.a.Device().Shared {
		t.Fatal("the state does not report the shared button")
	}

	// A failed attempt answers in the language of the interface and
	// leaves the state as it is.
	fail = true
	w := post("/api/button/take")
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "nicht übernommen") {
		t.Fatalf("failed take: status %d, body %s", w.Code, w.Body)
	}
	if !e.a.Device().Shared {
		t.Fatal("the state is clear after a failed attempt")
	}

	fail = false
	if w := post("/api/button/take"); w.Code != http.StatusOK {
		t.Fatalf("take: status %d, body %s", w.Code, w.Body)
	}
	if e.a.Device().Shared {
		t.Fatal("the state still reports the shared button")
	}
}
