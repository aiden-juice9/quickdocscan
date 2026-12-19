package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"quickdocscan/internal/sim"
)

// Hub meldet Änderungen an alle offenen Fenster.
type Hub struct {
	mu   sync.Mutex
	subs map[chan struct{}]bool
}

func NewHub() *Hub { return &Hub{subs: map[chan struct{}]bool{}} }

func (h *Hub) Subscribe() chan struct{} {
	c := make(chan struct{}, 1)
	h.mu.Lock()
	h.subs[c] = true
	h.mu.Unlock()
	return c
}

func (h *Hub) Unsubscribe(c chan struct{}) {
	h.mu.Lock()
	delete(h.subs, c)
	h.mu.Unlock()
}

// Notify weckt alle Fenster. Mehrere Meldungen kurz hintereinander
// fallen zu einer zusammen.
func (h *Hub) Notify() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.subs {
		select {
		case c <- struct{}{}:
		default:
		}
	}
}

func (h *Hub) Clients() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subs)
}

func (a *App) Hub() *Hub     { return a.hub }
func (a *App) Store() *Store { return a.store }

func busy(d *Doc) error {
	if d.State == StateScanning || d.State == StateProcessing {
		return errors.New("Das Dokument wird gerade noch verarbeitet")
	}
	return nil
}

// SetRemoved nimmt eine Seite aus dem PDF oder holt sie zurück.
func (a *App) SetRemoved(docID, pageID string, removed bool) error {
	err := a.store.Update(docID, func(d *Doc) error {
		if err := busy(d); err != nil {
			return err
		}
		p := d.page(pageID)
		if p == nil {
			return fmt.Errorf("Seite %s gibt es nicht", pageID)
		}
		p.Removed = removed
		return nil
	})
	if err == nil {
		a.scheduleWrite(docID)
	}
	return err
}

// Rotate dreht eine Seite um 90 Grad im Uhrzeigersinn (oder dagegen) und
// erkennt den Text neu.
func (a *App) Rotate(docID, pageID string, clockwise bool) error {
	err := a.store.Update(docID, func(d *Doc) error {
		if err := busy(d); err != nil {
			return err
		}
		p := d.page(pageID)
		if p == nil {
			return fmt.Errorf("Seite %s gibt es nicht", pageID)
		}
		if clockwise {
			p.Rotate = (p.Rotate + 90) % 360
		} else {
			p.Rotate = (p.Rotate + 270) % 360
		}
		p.Ready = false
		return nil
	})
	if err == nil {
		a.enqueue(docID, pageID)
		a.scheduleWrite(docID)
	}
	return err
}

// Split trennt das Dokument vor der genannten Seite.
func (a *App) Split(docID, pageID string) error {
	d, ok := a.store.Get(docID)
	if !ok {
		return fmt.Errorf("Dokument %s gibt es nicht", docID)
	}
	if err := busy(&d); err != nil {
		return err
	}
	at := -1
	for i, p := range d.Pages {
		if p.ID == pageID {
			at = i
		}
	}
	nd, err := a.store.MovePages(docID, at)
	if err != nil {
		return err
	}
	go func() {
		a.writeDoc(docID)
		a.writeDoc(nd.ID)
	}()
	return nil
}

// SaveAgain schreibt das PDF erneut, etwa nachdem es beim ersten Versuch
// in einem anderen Programm geöffnet war.
func (a *App) SaveAgain(docID string) error {
	d, ok := a.store.Get(docID)
	if !ok {
		return fmt.Errorf("Dokument %s gibt es nicht", docID)
	}
	if err := busy(&d); err != nil {
		return err
	}
	a.scheduleWrite(docID)
	return nil
}

// Rename benennt das PDF um.
func (a *App) Rename(docID, name string) error {
	name = CleanName(name)
	if name == "" {
		return errors.New("Der Name ist leer oder enthält nur unerlaubte Zeichen")
	}
	a.writeMu.Lock()
	defer a.writeMu.Unlock()
	return a.store.Update(docID, func(d *Doc) error {
		if err := busy(d); err != nil {
			return err
		}
		if d.Path == "" {
			d.Name = name
			return nil
		}
		target := filepath.Join(filepath.Dir(d.Path), name+".pdf")
		if strings.EqualFold(target, d.Path) {
			return nil
		}
		if _, err := os.Stat(target); err == nil {
			return fmt.Errorf("Eine Datei %s.pdf gibt es schon", name)
		}
		if err := os.Rename(d.Path, target); err != nil {
			return err
		}
		d.Name, d.Path = name, target
		return nil
	})
}

// Delete entfernt das Dokument samt PDF.
func (a *App) Delete(docID string) error {
	a.writeMu.Lock()
	defer a.writeMu.Unlock()
	d, ok := a.store.Get(docID)
	if !ok {
		return fmt.Errorf("Dokument %s gibt es nicht", docID)
	}
	if err := busy(&d); err != nil {
		return err
	}
	// Ein gelöschtes Dokument nimmt keine weiteren Seiten an.
	if a.Device().AppendDoc == docID {
		a.FinishAppend()
	}
	if d.Path != "" {
		if err := os.Remove(d.Path); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return a.store.Remove(docID)
}

// ---------- Simulator ----------

// SimLoad legt den Demo-Stapel in den Einzug des Simulators.
func (a *App) SimLoad() error {
	if a.sim == nil {
		return errors.New("Kein Simulator aktiv")
	}
	a.sim.Load(sim.DemoStack(a.Config().Scan.DPI)...)
	a.hub.Notify()
	return nil
}

// SimPress drückt eine Taste am Simulator.
func (a *App) SimPress(button string) error {
	if a.sim == nil {
		return errors.New("Kein Simulator aktiv")
	}
	a.sim.Press(button)
	return nil
}
