package app

import (
	"os"
	"path/filepath"
	"strings"
	"sync"

	"quickdocscan/internal/i18n"
	"quickdocscan/internal/sim"
)

// Hub reports changes to all open windows.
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

// Notify wakes all windows. Several calls in quick succession collapse
// into one signal.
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
		return i18n.E("error.doc.busy")
	}
	return nil
}

// SetRemoved drops a page from the PDF or restores it.
func (a *App) SetRemoved(docID, pageID string, removed bool) error {
	err := a.store.Update(docID, func(d *Doc) error {
		if err := busy(d); err != nil {
			return err
		}
		p := d.page(pageID)
		if p == nil {
			return i18n.E("error.page.missing", "page", pageID)
		}
		p.Removed = removed
		return nil
	})
	if err == nil {
		a.scheduleWrite(docID)
	}
	return err
}

// Rotate turns a page by 90 degrees clockwise (or counterclockwise) and
// recognises the text again.
func (a *App) Rotate(docID, pageID string, clockwise bool) error {
	err := a.store.Update(docID, func(d *Doc) error {
		if err := busy(d); err != nil {
			return err
		}
		p := d.page(pageID)
		if p == nil {
			return i18n.E("error.page.missing", "page", pageID)
		}
		if clockwise {
			p.Rotate = (p.Rotate + 90) % 360
		} else {
			p.Rotate = (p.Rotate + 270) % 360
		}
		p.Oriented = true
		p.Ready = false
		return nil
	})
	if err == nil {
		a.enqueue(docID, pageID)
		a.scheduleWrite(docID)
	}
	return err
}

// Split splits the document before the given page.
func (a *App) Split(docID, pageID string) error {
	d, ok := a.store.Get(docID)
	if !ok {
		return i18n.E("error.doc.missing", "doc", docID)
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

// SaveAgain writes the PDF again, for example after another program had
// it open during the first attempt.
func (a *App) SaveAgain(docID string) error {
	d, ok := a.store.Get(docID)
	if !ok {
		return i18n.E("error.doc.missing", "doc", docID)
	}
	if err := busy(&d); err != nil {
		return err
	}
	a.scheduleWrite(docID)
	return nil
}

// Rename renames the PDF.
func (a *App) Rename(docID, name string) error {
	name = CleanName(name)
	if name == "" {
		return i18n.E("error.name.empty")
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
			return i18n.E("error.name.exists", "name", name)
		}
		if err := os.Rename(d.Path, target); err != nil {
			return err
		}
		d.Name, d.Path = name, target
		return nil
	})
}

// Delete removes the document and its PDF.
func (a *App) Delete(docID string) error {
	a.writeMu.Lock()
	defer a.writeMu.Unlock()
	d, ok := a.store.Get(docID)
	if !ok {
		return i18n.E("error.doc.missing", "doc", docID)
	}
	if err := busy(&d); err != nil {
		return err
	}
	// A deleted document takes no more pages.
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

// SimLoad puts the demo stack into the feeder of the simulator.
func (a *App) SimLoad() error {
	if a.sim == nil {
		return i18n.E("error.sim.off")
	}
	a.sim.Load(sim.DemoStack(a.Config().Scan.DPI)...)
	a.hub.Notify()
	return nil
}

// SimPress presses a button on the simulator.
func (a *App) SimPress(button string) error {
	if a.sim == nil {
		return i18n.E("error.sim.off")
	}
	a.sim.Press(button)
	return nil
}
