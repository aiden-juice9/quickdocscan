package app

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

type stateJSON struct {
	Device DeviceState `json:"device"`
	Notice Notice      `json:"notice"`
	Config Config      `json:"config"`
	Docs   []Doc       `json:"docs"`
	OCR    bool        `json:"ocr"`
}

// Handler liefert die Oberfläche und die Schnittstelle. opener öffnet
// eine Datei oder einen Ordner mit dem Standardprogramm.
func (a *App) Handler(web fs.FS, opener func(path string, reveal bool) error) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /", http.FileServerFS(web))

	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, stateJSON{
			Device: a.Device(), Notice: a.Notice(), Config: a.Config(),
			Docs: a.store.Snapshot(40), OCR: a.ocr != nil,
		})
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
				json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
				return
			}
			writeJSON(w, map[string]bool{"ok": true})
		})
	}

	post("/api/scan/start", func(r *http.Request, _ map[string]any) error { return a.RequestScan() })
	post("/api/scan/stop", func(r *http.Request, _ map[string]any) error { a.StopScan(); return nil })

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
	post("/api/docs/{doc}/delete", func(r *http.Request, _ map[string]any) error {
		return a.Delete(safe(r.PathValue("doc")))
	})
	post("/api/docs/{doc}/open", func(r *http.Request, b map[string]any) error {
		d, ok := a.store.Get(safe(r.PathValue("doc")))
		if !ok || d.Path == "" {
			return fmt.Errorf("Zu diesem Dokument gibt es kein PDF")
		}
		reveal, _ := b["reveal"].(bool)
		return opener(d.Path, reveal)
	})
	post("/api/open-target", func(r *http.Request, _ map[string]any) error {
		dir := a.Config().TargetDir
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
			ShowWindowOnScan *bool   `json:"showWindowOnScan"`
			Scan             *struct {
				DPI    *int    `json:"dpi"`
				Color  *string `json:"color"`
				Duplex *bool   `json:"duplex"`
			} `json:"scan"`
			Pages *struct {
				DropBlank      *bool `json:"dropBlank"`
				SeparatorSheet *bool `json:"separatorSheet"`
			} `json:"pages"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			return err
		}
		if in.TargetDir != nil {
			cfg.TargetDir = strings.TrimSpace(*in.TargetDir)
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
		}
		return a.SetConfig(cfg)
	})

	post("/api/sim/load", func(r *http.Request, _ map[string]any) error { return a.SimLoad() })
	post("/api/sim/press", func(r *http.Request, b map[string]any) error {
		button, _ := b["button"].(string)
		return a.SimPress(button)
	})

	return guard(mux)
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

// guard schützt die Schnittstelle vor fremden Webseiten: Der Host muss
// die eigene Adresse sein (kein DNS-Rebinding), und ändernde Anfragen
// brauchen einen Kopf, den ein Browser nur mit Erlaubnis der Seite
// mitschickt.
func guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		if host != "127.0.0.1" && host != "localhost" {
			http.Error(w, "fremder Host", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Header.Get("X-Quickdocscan") != "1" {
			http.Error(w, "Kopf X-Quickdocscan fehlt", http.StatusForbidden)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v)
}
