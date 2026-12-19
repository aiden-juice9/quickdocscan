package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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
		t.Errorf("ohne Token: %d", c)
	}
	if c := do("GET", "/", nil).Code; c != http.StatusUnauthorized {
		t.Errorf("Oberfläche ohne Token: %d", c)
	}
	if c := do("GET", "/api/docs/x/pages/p0001/image", nil).Code; c != http.StatusUnauthorized {
		t.Errorf("Seitenbild ohne Token: %d", c)
	}
	if c := do("GET", "/?t=falsch", nil).Code; c != http.StatusUnauthorized {
		t.Errorf("falsches Token: %d", c)
	}
	// Das Lebenszeichen beweist die Echtheit, verrät aber das Token nicht.
	const nonce = "00112233445566778899aabbccddeeff"
	w0 := do("GET", "/api/ping?n="+nonce, nil)
	if w0.Code != http.StatusOK || w0.Body.String() != PingProof(token, nonce) {
		t.Errorf("Lebenszeichen: %d %q", w0.Code, w0.Body.String())
	}
	if strings.Contains(w0.Body.String(), token) || PingProof("anderes-token", nonce) == w0.Body.String() {
		t.Errorf("Lebenszeichen taugt nicht als Nachweis")
	}
	if c := do("GET", "/api/ping", nil).Code; c != http.StatusBadRequest {
		t.Errorf("Lebenszeichen ohne Zufallszahl: %d", c)
	}

	w := do("GET", "/?t="+token, nil)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/" {
		t.Fatalf("Anmeldung: %d, Ziel %q", w.Code, w.Header().Get("Location"))
	}
	set := w.Header().Get("Set-Cookie")
	for _, want := range []string{cookieName + "=" + token, "HttpOnly", "SameSite=Strict"} {
		if !strings.Contains(set, want) {
			t.Errorf("Cookie ohne %q: %s", want, set)
		}
	}

	st := do("GET", "/api/state", cookie)
	if st.Code != http.StatusOK {
		t.Errorf("mit Cookie: %d", st.Code)
	}
	// Ohne Dokumente muss eine leere Liste kommen, kein null.
	if !strings.Contains(st.Body.String(), `"docs":[]`) {
		t.Errorf("Leerzustand ohne leere Dokumentenliste: %.200s", st.Body.String())
	}
	if c := do("GET", "/api/state", func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) }).Code; c != http.StatusOK {
		t.Errorf("mit Authorization-Kopf: %d", c)
	}
	if c := do("POST", "/api/scan/stop", cookie).Code; c != http.StatusForbidden {
		t.Errorf("POST ohne X-Quickdocscan: %d", c)
	}
	if c := do("POST", "/api/scan/stop", func(r *http.Request) { cookie(r); r.Header.Set("X-Quickdocscan", "1") }).Code; c != http.StatusOK {
		t.Errorf("POST mit Cookie und Kopf: %d", c)
	}
	if c := do("GET", "/api/state", func(r *http.Request) { cookie(r); r.Host = "evil.example" }).Code; c != http.StatusForbidden {
		t.Errorf("fremder Host: %d", c)
	}
	// Kennungen mit Pfadzeichen führen nicht aus dem Spool heraus.
	if c := do("GET", "/api/docs/..%2F..%2Fx/pages/p0001/image", cookie).Code; c == http.StatusOK {
		t.Errorf("Pfad aus dem Spool heraus wurde beantwortet")
	}
}

func TestCheckTargetDir(t *testing.T) {
	dir := t.TempDir()
	if err := CheckTargetDir(dir); err != nil {
		t.Errorf("lokaler Ordner abgelehnt: %v", err)
	}
	for _, bad := range []string{"", `\\server\freigabe\scans`, "//server/freigabe", "http://example.com/x", "scans", `..\scans`} {
		if CheckTargetDir(bad) == nil {
			t.Errorf("%q wurde angenommen", bad)
		}
	}
}
