//go:build windows

package ocr

import (
	"bufio"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"quickdocscan/internal/pdf"
)

//go:embed winocr.ps1
var script []byte

// winOCR nutzt die in Windows eingebaute Texterkennung über einen
// PowerShell-Hilfsprozess. Der Prozess startet beim ersten Auftrag und
// endet, wenn zwei Minuten lang nichts zu tun war.
type winOCR struct {
	scriptPath string
	language   string

	mu    sync.Mutex
	cmd   *exec.Cmd
	in    io.WriteCloser
	out   *bufio.Reader
	next  int
	timer *time.Timer
}

const idleTimeout = 2 * time.Minute

// New legt das Hilfsskript in dir ab und liefert die Texterkennung.
func New(dir, language string) (Engine, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "winocr.ps1")
	if err := os.WriteFile(path, script, 0o644); err != nil {
		return nil, err
	}
	return &winOCR{scriptPath: path, language: language}, nil
}

func (w *winOCR) start() error {
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
		"-File", w.scriptPath, "-Language", w.language)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("ocr: PowerShell startet nicht: %w", err)
	}
	r := bufio.NewReaderSize(out, 1<<20)
	line, err := r.ReadBytes('\n')
	var hello struct {
		Ready bool   `json:"ready"`
		Error string `json:"error"`
	}
	if err == nil {
		err = json.Unmarshal(line, &hello)
	}
	if err != nil || !hello.Ready {
		cmd.Process.Kill()
		cmd.Wait()
		if hello.Error != "" {
			return errors.New("ocr: " + hello.Error)
		}
		return fmt.Errorf("ocr: Hilfsprozess meldet sich nicht: %v", err)
	}
	w.cmd, w.in, w.out = cmd, in, r
	return nil
}

func (w *winOCR) stop() {
	if w.cmd == nil {
		return
	}
	w.in.Close()
	done := make(chan struct{})
	cmd := w.cmd
	go func() { cmd.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		cmd.Process.Kill()
		<-done
	}
	w.cmd, w.in, w.out = nil, nil, nil
}

func (w *winOCR) Recognize(path string, rotate int) ([]pdf.Word, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.timer != nil {
		w.timer.Stop()
	}
	defer func() {
		w.timer = time.AfterFunc(idleTimeout, func() {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.stop()
		})
	}()

	if w.cmd == nil {
		if err := w.start(); err != nil {
			return nil, err
		}
	}
	w.next++
	req, _ := json.Marshal(map[string]any{"id": w.next, "path": path, "rotate": ((rotate % 360) + 360) % 360})
	if _, err := w.in.Write(append(req, '\n')); err != nil {
		w.stop()
		return nil, fmt.Errorf("ocr: Hilfsprozess nimmt nichts an: %w", err)
	}
	line, err := w.out.ReadBytes('\n')
	if err != nil {
		w.stop()
		return nil, fmt.Errorf("ocr: Hilfsprozess antwortet nicht: %w", err)
	}
	var resp struct {
		ID    int                 `json:"id"`
		Error string              `json:"error"`
		Words [][]json.RawMessage `json:"words"`
	}
	if err := json.Unmarshal(line, &resp); err != nil {
		return nil, fmt.Errorf("ocr: Antwort nicht lesbar: %w", err)
	}
	if resp.Error != "" {
		return nil, errors.New("ocr: " + resp.Error)
	}
	words := make([]pdf.Word, 0, len(resp.Words))
	for _, raw := range resp.Words {
		if len(raw) != 5 {
			continue
		}
		var wd pdf.Word
		if json.Unmarshal(raw[0], &wd.Text) != nil {
			continue
		}
		json.Unmarshal(raw[1], &wd.X)
		json.Unmarshal(raw[2], &wd.Y)
		json.Unmarshal(raw[3], &wd.W)
		json.Unmarshal(raw[4], &wd.H)
		words = append(words, wd)
	}
	return words, nil
}

func (w *winOCR) Close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.timer != nil {
		w.timer.Stop()
	}
	w.stop()
}
