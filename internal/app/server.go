package app

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"quickdocscan/internal/i18n"
)

type stateJSON struct {
	Device DeviceState `json:"device"`
	Notice Notice      `json:"notice"`
	Config Config      `json:"config"`
	Docs   []Doc       `json:"docs"`
	OCR    bool        `json:"ocr"`
	// Lang is the effective language, Languages lists the available ones.
	// The setting itself, which may be "auto", is Config.Language.
	Lang      string          `json:"lang"`
	Languages []i18n.Language `json:"languages"`
}

// Handler liefert die Oberfläche und die Schnittstelle. opener öffnet
// eine Datei oder einen Ordner mit dem Standardprogramm.
// token ist das Geheimnis, ohne das keine Anfrage beantwortet wird.
func (a *App) Handler(web fs.FS, opener func(path string, reveal bool) error, token string) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /", http.FileServerFS(web))

	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) {
		lang := a.Lang()
		writeJSON(w, stateJSON{
			Device: a.Device(), Notice: a.Notice(), Config: a.Config(),
			Docs: a.localize(a.store.Snapshot(40), lang), OCR: a.ocr != nil,
			Lang: lang, Languages: a.Languages(),
		})
	})

	// All texts of one language as a flat JSON object. Missing keys carry
	// the English text.
	mux.HandleFunc("GET /api/lang/{code}", func(w http.ResponseWriter, r *http.Request) {
		code := r.PathValue("code")
		if !a.texts.Has(code) {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, a.texts.Messages(code))
	})

	mux.HandleFunc("GET /api/events", func(w http.ResponseWriter, r *http.Request) {
		fl, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "kein Streaming", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-store")
		c := a.hub.Subscribe()
		defer a.hub.Unsubscribe(c)
		fmt.Fprint(w, "event: changed\ndata: 1\n\n")
		fl.Flush()
		keep := time.NewTicker(20 * time.Second)
		defer keep.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case <-c:
				// Kurz sammeln, damit viele Änderungen ein Neuladen ergeben.
				time.Sleep(40 * time.Millisecond)
				select {
				case <-c:
				default:
				}
				fmt.Fprint(w, "event: changed\ndata: 1\n\n")
			case <-keep.C:
				fmt.Fprint(w, ": ping\n\n")
			}
			fl.Flush()
		}
	})

	serveFile := func(w http.ResponseWriter, r *http.Request, path string) {
		w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
		http.ServeFile(w, r, path)
	}
	mux.HandleFunc("GET /api/docs/{doc}/pages/{page}/thumb", func(w http.ResponseWriter, r *http.Request) {
		serveFile(w, r, a.store.ThumbFile(safe(r.PathValue("doc")), safe(r.PathValue("page"))))
	})
	mux.HandleFunc("GET /api/docs/{doc}/pages/{page}/image", func(w http.ResponseWriter, r *http.Request) {
		serveFile(w, r, a.store.PageFile(safe(r.PathValue("doc")), safe(r.PathValue("page"))))
	})

	post := func(pattern string, fn func(r *http.Request, body map[string]any) error) {
		mux.HandleFunc("POST "+pattern, func(w http.ResponseWriter, r *http.Request) {
			body := map[string]any{}
			if r.ContentLength != 0 {
				if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
					http.Error(w, "Anfrage nicht lesbar", http.StatusBadRequest)
					return
				}
			}
			if err := fn(r, body); err != nil {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusConflict)
				json.NewEncoder(w).Encode(map[string]string{"error": a.texts.ErrorText(a.Lang(), err)})
				return
			}
			writeJSON(w, map[string]bool{"ok": true})
		})
	}

	post("/api/scan/start", func(r *http.Request, _ map[string]any) error { return a.RequestScan() })
	post("/api/scan/stop", func(r *http.Request, _ map[string]any) error { a.StopScan(); return nil })
	post("/api/append/finish", func(r *http.Request, _ map[string]any) error { a.FinishAppend(); return nil })
	post("/api/quit", func(r *http.Request, _ map[string]any) error {
		if a.Quit == nil {
			return fmt.Errorf("Beenden ist hier nicht möglich")
		}
		// Erst antworten, dann beenden.
		time.AfterFunc(100*time.Millisecond, a.Quit)
		return nil
	})

	post("/api/docs/{doc}/pages/{page}/remove", func(r *http.Request, b map[string]any) error {
		removed, _ := b["removed"].(bool)
		return a.SetRemoved(safe(r.PathValue("doc")), safe(r.PathValue("page")), removed)
	})
	post("/api/docs/{doc}/pages/{page}/rotate", func(r *http.Request, b map[string]any) error {
		ccw, _ := b["counterclockwise"].(bool)
		return a.Rotate(safe(r.PathValue("doc")), safe(r.PathValue("page")), !ccw)
	})
	post("/api/docs/{doc}/pages/{page}/split", func(r *http.Request, _ map[string]any) error {
		return a.Split(safe(r.PathValue("doc")), safe(r.PathValue("page")))
	})
	post("/api/docs/{doc}/rename", func(r *http.Request, b map[string]any) error {
		name, _ := b["name"].(string)
		return a.Rename(safe(r.PathValue("doc")), name)
	})
	post("/api/docs/{doc}/save", func(r *http.Request, _ map[string]any) error {
		return a.SaveAgain(safe(r.PathValue("doc")))
	})
	post("/api/docs/{doc}/delete", func(r *http.Request, _ map[string]any) error {
		return a.Delete(safe(r.PathValue("doc")))
	})
	post("/api/docs/{doc}/open", func(r *http.Request, b map[string]any) error {
		d, ok := a.store.Get(safe(r.PathValue("doc")))
		if !ok || d.Path == "" {
			return i18n.E("error.doc.noPdf")
		}
		reveal, _ := b["reveal"].(bool)
		return opener(d.Path, reveal)
	})
	post("/api/open-target", func(r *http.Request, _ map[string]any) error {
		dir := a.Config().TargetDir
		if err := CheckTargetDir(dir); err != nil {
			return err
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		return opener(dir, false)
	})
	post("/api/config", func(r *http.Request, b map[string]any) error {
		cfg := a.Config()
		raw, _ := json.Marshal(b)
		// Nur die Felder, die die Oberfläche anbietet.
		var in struct {
			TargetDir        *string `json:"targetDir"`
			Language         *string `json:"language"`
			ShowWindowOnScan *bool   `json:"showWindowOnScan"`
			Scan             *struct {
				DPI    *int    `json:"dpi"`
				Color  *string `json:"color"`
				Duplex *bool   `json:"duplex"`
			} `json:"scan"`
			Pages *struct {
				DropBlank      *bool `json:"dropBlank"`
				SeparatorSheet *bool `json:"separatorSheet"`
				AutoRotate     *bool `json:"autoRotate"`
				AppendSeconds  *int  `json:"appendSeconds"`
			} `json:"pages"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			return err
		}
		if in.TargetDir != nil {
			cfg.TargetDir = strings.TrimSpace(*in.TargetDir)
		}
		if in.Language != nil {
			if err := CheckLanguage(*in.Language); err != nil {
				return err
			}
			cfg.Language = *in.Language
		}
		if in.ShowWindowOnScan != nil {
			cfg.ShowWindowOnScan = *in.ShowWindowOnScan
		}
		if in.Scan != nil {
			if in.Scan.DPI != nil {
				cfg.Scan.DPI = *in.Scan.DPI
			}
			if in.Scan.Color != nil {
				cfg.Scan.Color = *in.Scan.Color
			}
			if in.Scan.Duplex != nil {
				cfg.Scan.Duplex = *in.Scan.Duplex
			}
		}
		if in.Pages != nil {
			if in.Pages.DropBlank != nil {
				cfg.Pages.DropBlank = *in.Pages.DropBlank
			}
			if in.Pages.SeparatorSheet != nil {
				cfg.Pages.SeparatorSheet = *in.Pages.SeparatorSheet
			}
			if in.Pages.AutoRotate != nil {
				cfg.Pages.AutoRotate = *in.Pages.AutoRotate
			}
			if in.Pages.AppendSeconds != nil {
				cfg.Pages.AppendSeconds = *in.Pages.AppendSeconds
			}
		}
		return a.SetConfig(cfg)
	})

	post("/api/sim/load", func(r *http.Request, _ map[string]any) error { return a.SimLoad() })
	post("/api/sim/press", func(r *http.Request, b map[string]any) error {
		button, _ := b["button"].(string)
		return a.SimPress(button)
	})

	return a.guard(mux, token)
}

// safe lässt nur Zeichen zu, die in den eigenen Kennungen vorkommen.
// Damit kann kein Pfad aus dem Spool-Ordner herausführen.
func safe(id string) string {
	for _, c := range id {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c == '-') {
			return "_"
		}
	}
	return id
}

const cookieName = "quickdocscan"

// guard schützt die Schnittstelle dreifach:
//   - Der Host muss die eigene Adresse sein (kein DNS-Rebinding).
//   - Jede Anfrage braucht das Token. Es liegt in einer Datei im
//     Benutzerprofil, andere Benutzer des Rechners kommen nicht heran.
//     Das Fenster übergibt es einmal in der Adresse und bekommt dafür
//     ein Cookie.
//   - Ändernde Anfragen brauchen zusätzlich einen Kopf, den ein Browser
//     fremden Webseiten nicht erlaubt.
func (a *App) guard(next http.Handler, token string) http.Handler {
	ok := func(given string) bool {
		return token != "" && subtle.ConstantTimeCompare([]byte(given), []byte(token)) == 1
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		if host != "127.0.0.1" && host != "localhost" {
			http.Error(w, "fremder Host", http.StatusForbidden)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")

		// Lebenszeichen mit Echtheitsnachweis. Das Fenster schickt eine
		// Zufallszahl, der Dienst antwortet mit deren HMAC unter dem
		// Token. So gibt das Fenster das Token nie an ein fremdes
		// Programm, das sich auf den Port gesetzt hat.
		if r.Method == http.MethodGet && r.URL.Path == "/api/ping" {
			nonce := r.URL.Query().Get("n")
			if len(nonce) != 32 {
				http.Error(w, "Zufallszahl fehlt", http.StatusBadRequest)
				return
			}
			// The window process reads the effective language from this
			// header.
			w.Header().Set("Content-Language", a.Lang())
			w.Write([]byte(PingProof(token, nonce)))
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/" && ok(r.URL.Query().Get("t")) {
			http.SetCookie(w, &http.Cookie{
				Name: cookieName, Value: token, Path: "/",
				HttpOnly: true, SameSite: http.SameSiteStrictMode,
			})
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		authed := false
		if c, err := r.Cookie(cookieName); err == nil {
			authed = ok(c.Value)
		}
		if !authed {
			authed = ok(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		}
		if !authed {
			w.Header().Set("Content-Language", a.Lang())
			http.Error(w, a.T("error.access"), http.StatusUnauthorized)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Header.Get("X-Quickdocscan") != "1" {
			http.Error(w, "Kopf X-Quickdocscan fehlt", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// PingProof ist die Antwort des Dienstes auf ein Lebenszeichen.
func PingProof(token, nonce string) string {
	m := hmac.New(sha256.New, []byte(token))
	m.Write([]byte("quickdocscan-ping:" + nonce))
	return hex.EncodeToString(m.Sum(nil))
}

// LoadToken liest das Zugriffstoken oder legt beim ersten Start eins an.
func LoadToken(dirs Dirs) (string, error) {
	path := filepath.Join(dirs.Data, "token")
	if b, err := os.ReadFile(path); err == nil {
		if t := strings.TrimSpace(string(b)); len(t) >= 32 {
			return t, nil
		}
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	t := hex.EncodeToString(raw)
	if err := os.MkdirAll(dirs.Data, 0o700); err != nil {
		return "", err
	}
	return t, os.WriteFile(path, []byte(t), 0o600)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v)
}
