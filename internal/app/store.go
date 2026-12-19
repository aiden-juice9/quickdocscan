package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"quickdocscan/internal/i18n"
	"quickdocscan/internal/pdf"
)

// Page ist eine gescannte Seite im Spool.
type Page struct {
	ID     string `json:"id"`
	Sheet  int    `json:"sheet"` // Blattnummer im Stapel, ab 1
	Back   bool   `json:"back"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Rotate int    `json:"rotate"`
	// Oriented is set once the rotation is settled: by the text on the
	// page, by the other pages of the scan or by the user.
	Oriented bool `json:"oriented"`

	Ready bool    `json:"ready"` // Vorschau, Tintenmessung und OCR fertig
	Ink   float64 `json:"ink"`
	Words int     `json:"words"`
	Blank bool    `json:"blank"` // als leer erkannt
	// Removed heißt: Die Seite fehlt im PDF. Leere Seiten setzt der Dienst
	// selbst auf Removed, der Nutzer kann jede Seite zurückholen.
	Removed bool `json:"removed"`
	// Version zählt Änderungen an der Vorschau, damit der Browser neu lädt.
	Version int `json:"version"`
}

// Doc ist ein Dokument: eine Folge von Seiten und das daraus geschriebene PDF.
type Doc struct {
	ID      string    `json:"id"`
	Created time.Time `json:"created"`
	Name    string    `json:"name"`  // Dateiname ohne Endung
	Path    string    `json:"path"`  // geschriebenes PDF, leer solange keins da ist
	State   string    `json:"state"` // scanning, processing, saved, empty, error
	Error   string    `json:"error,omitempty"`
	ErrMsg  *i18n.Msg `json:"errorMsg,omitempty"` // Error as a translatable text, nil for errors without one
	DPI     int       `json:"dpi"`
	Pages   []*Page   `json:"pages"`
	Bytes   int64     `json:"bytes"`
}

const (
	StateScanning   = "scanning"
	StateProcessing = "processing"
	StateSaved      = "saved"
	StateEmpty      = "empty"
	StateError      = "error"
)

// Store hält die Dokumente im Speicher und im Spool-Ordner.
type Store struct {
	mu   sync.Mutex
	dir  string
	docs []*Doc // älteste zuerst
	seq  int

	onChange func()
}

func OpenStore(dir string, onChange func()) (*Store, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	s := &Store{dir: dir, onChange: onChange}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name(), "meta.json"))
		if err != nil {
			continue
		}
		var d Doc
		if json.Unmarshal(b, &d) != nil || d.ID != e.Name() {
			continue
		}
		// Ein Dokument, das beim letzten Lauf nicht fertig wurde.
		if d.State == StateScanning || d.State == StateProcessing {
			d.State = StateError
			interrupted := i18n.E("error.doc.interrupted")
			d.Error, d.ErrMsg = interrupted.Error(), i18n.Default().Stored(interrupted)
		}
		s.docs = append(s.docs, &d)
	}
	sort.Slice(s.docs, func(i, j int) bool { return s.docs[i].Created.Before(s.docs[j].Created) })
	return s, nil
}

func (s *Store) changed() {
	if s.onChange != nil {
		s.onChange()
	}
}

func (s *Store) docDir(id string) string { return filepath.Join(s.dir, id) }

// PageFile liefert den Pfad des Seitenbilds.
func (s *Store) PageFile(docID, pageID string) string {
	return filepath.Join(s.docDir(docID), pageID+".jpg")
}

// ThumbFile liefert den Pfad der Vorschau.
func (s *Store) ThumbFile(docID, pageID string) string {
	return filepath.Join(s.docDir(docID), pageID+".thumb.jpg")
}

func (s *Store) wordsFile(docID, pageID string) string {
	return filepath.Join(s.docDir(docID), pageID+".words.json")
}

// save schreibt die Metadaten. Der Aufrufer hält s.mu.
func (s *Store) save(d *Doc) {
	b, _ := json.MarshalIndent(d, "", " ")
	tmp := filepath.Join(s.docDir(d.ID), "meta.json.tmp")
	if os.WriteFile(tmp, b, 0o644) == nil {
		os.Rename(tmp, filepath.Join(s.docDir(d.ID), "meta.json"))
	}
}

// NewDoc legt ein leeres Dokument an.
func (s *Store) NewDoc(dpi int, state string) (*Doc, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	now := time.Now()
	id := fmt.Sprintf("%s-%03d", now.Format("20060102-150405"), s.seq%1000)
	if err := os.MkdirAll(s.docDir(id), 0o755); err != nil {
		return nil, err
	}
	d := &Doc{ID: id, Created: now, State: state, DPI: dpi, Pages: []*Page{}}
	s.docs = append(s.docs, d)
	s.save(d)
	s.changed()
	return d, nil
}

// AddPage legt das Seitenbild im Spool ab und hängt die Seite an.
func (s *Store) AddPage(docID string, p Page, jpeg []byte) (*Page, error) {
	s.mu.Lock()
	d := s.find(docID)
	if d == nil {
		s.mu.Unlock()
		return nil, i18n.E("error.doc.missing", "doc", docID)
	}
	p.ID = fmt.Sprintf("p%04d", len(d.Pages)+1)
	s.mu.Unlock()

	if err := os.WriteFile(s.PageFile(docID, p.ID), jpeg, 0o644); err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	pg := &p
	d.Pages = append(d.Pages, pg)
	s.save(d)
	s.changed()
	return pg, nil
}

func (s *Store) find(id string) *Doc {
	for _, d := range s.docs {
		if d.ID == id {
			return d
		}
	}
	return nil
}

func (d *Doc) page(id string) *Page {
	for _, p := range d.Pages {
		if p.ID == id {
			return p
		}
	}
	return nil
}

// Update ändert ein Dokument unter der Sperre und speichert es.
func (s *Store) Update(docID string, fn func(d *Doc) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.find(docID)
	if d == nil {
		return i18n.E("error.doc.missing", "doc", docID)
	}
	if err := fn(d); err != nil {
		return err
	}
	if d.Error == "" {
		d.ErrMsg = nil
	}
	s.save(d)
	s.changed()
	return nil
}

// Snapshot liefert Kopien der jüngsten Dokumente, neueste zuerst.
func (s *Store) Snapshot(limit int) []Doc {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Doc{} // nie nil: Die Oberfläche erwartet eine Liste
	for i := len(s.docs) - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, s.docs[i].clone())
	}
	return out
}

// Get liefert eine Kopie des Dokuments.
func (s *Store) Get(id string) (Doc, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.find(id)
	if d == nil {
		return Doc{}, false
	}
	return d.clone(), true
}

func (d *Doc) clone() Doc {
	c := *d
	c.Pages = make([]*Page, len(d.Pages))
	for i, p := range d.Pages {
		cp := *p
		c.Pages[i] = &cp
	}
	return c
}

// SaveWords legt den erkannten Text einer Seite ab.
func (s *Store) SaveWords(docID, pageID string, words []pdf.Word) {
	b, _ := json.Marshal(words)
	os.WriteFile(s.wordsFile(docID, pageID), b, 0o644)
}

func (s *Store) LoadWords(docID, pageID string) []pdf.Word {
	b, err := os.ReadFile(s.wordsFile(docID, pageID))
	if err != nil {
		return nil
	}
	var w []pdf.Word
	json.Unmarshal(b, &w)
	return w
}

// MovePages verschiebt die Seiten ab Index from in ein neues Dokument,
// das direkt hinter dem alten einsortiert wird.
func (s *Store) MovePages(docID string, from int) (*Doc, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.find(docID)
	if d == nil {
		return nil, i18n.E("error.doc.missing", "doc", docID)
	}
	if from <= 0 || from >= len(d.Pages) {
		return nil, i18n.E("error.split")
	}
	s.seq++
	// Die Zeit des neuen Dokuments liegt knapp hinter der des alten,
	// damit die Reihenfolge nach einem Neustart stimmt.
	nd := &Doc{
		ID:      fmt.Sprintf("%s-%03d", d.Created.Format("20060102-150405"), s.seq%1000),
		Created: d.Created.Add(time.Duration(s.seq) * time.Millisecond),
		State:   StateProcessing, DPI: d.DPI, Pages: []*Page{},
	}
	if s.find(nd.ID) != nil {
		nd.ID = fmt.Sprintf("%s-%03d", time.Now().Format("20060102-150405"), s.seq%1000)
	}
	if err := os.MkdirAll(s.docDir(nd.ID), 0o755); err != nil {
		return nil, err
	}
	for i, p := range d.Pages[from:] {
		np := *p
		np.ID = fmt.Sprintf("p%04d", i+1)
		for _, suffix := range []string{".jpg", ".thumb.jpg", ".words.json"} {
			src := filepath.Join(s.docDir(d.ID), p.ID+suffix)
			dst := filepath.Join(s.docDir(nd.ID), np.ID+suffix)
			if err := os.Rename(src, dst); err != nil && suffix == ".jpg" {
				return nil, err
			}
		}
		nd.Pages = append(nd.Pages, &np)
	}
	d.Pages = d.Pages[:from]

	// Hinter dem alten Dokument einsortieren.
	idx := len(s.docs)
	for i, x := range s.docs {
		if x == d {
			idx = i + 1
		}
	}
	s.docs = append(s.docs, nil)
	copy(s.docs[idx+1:], s.docs[idx:])
	s.docs[idx] = nd

	s.save(d)
	s.save(nd)
	s.changed()
	return nd, nil
}

// Remove löscht ein Dokument aus dem Spool. Das PDF fasst es nicht an.
func (s *Store) Remove(docID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, d := range s.docs {
		if d.ID == docID {
			s.docs = append(s.docs[:i], s.docs[i+1:]...)
			err := os.RemoveAll(s.docDir(docID))
			s.changed()
			return err
		}
	}
	return i18n.E("error.doc.missing", "doc", docID)
}

// Expire löscht Spool-Einträge, die älter als keepDays Tage sind. Die
// PDFs im Zielordner bleiben.
func (s *Store) Expire(keepDays int) int {
	if keepDays <= 0 {
		return 0
	}
	limit := time.Now().AddDate(0, 0, -keepDays)
	s.mu.Lock()
	var old []string
	for _, d := range s.docs {
		if d.Created.Before(limit) && d.State != StateScanning && d.State != StateProcessing {
			old = append(old, d.ID)
		}
	}
	s.mu.Unlock()
	for _, id := range old {
		s.Remove(id)
	}
	return len(old)
}

var badName = regexp.MustCompile(`[<>:"/\\|?*\x00-\x1f]`)

// CleanName macht aus einer Eingabe einen erlaubten Dateinamen ohne Endung.
func CleanName(name string) string {
	name = strings.TrimSpace(name)
	if strings.HasSuffix(strings.ToLower(name), ".pdf") {
		name = name[:len(name)-4]
	}
	name = badName.ReplaceAllString(name, "")
	name = strings.TrimRight(strings.TrimSpace(name), ". ")
	if len(name) > 150 {
		name = name[:150]
	}
	return name
}

// NextName bildet aus dem Muster den nächsten freien Dateinamen im
// Zielordner. taken sind Namen, die gerade vergeben, aber noch nicht
// geschrieben sind.
func NextName(pattern, dir string, now time.Time, taken map[string]bool) string {
	base := pattern
	for k, v := range map[string]string{
		"{DD}": now.Format("02"), "{MM}": now.Format("01"), "{YYYY}": now.Format("2006"),
		"{YY}": now.Format("06"), "{hh}": now.Format("15"), "{mm}": now.Format("04"), "{ss}": now.Format("05"),
	} {
		base = strings.ReplaceAll(base, k, v)
	}
	if !strings.Contains(base, "{NNNN}") {
		base += "_{NNNN}"
	}
	for n := 1; n < 100000; n++ {
		name := strings.ReplaceAll(base, "{NNNN}", fmt.Sprintf("%04d", n))
		if taken[strings.ToLower(name)] {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, name+".pdf")); os.IsNotExist(err) {
			return name
		}
	}
	return base
}
