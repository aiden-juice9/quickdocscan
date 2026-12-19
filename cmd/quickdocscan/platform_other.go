//go:build !windows

package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"quickdocscan/internal/app"
	"quickdocscan/internal/esci2"
	"quickdocscan/internal/i18n"
)

var errLinux = errors.New("unter Linux noch nicht eingebaut")

func openDevice(cfg app.DeviceConfig) (esci2.Transport, error) { return nil, errLinux }

func openPath(path string, reveal bool) error {
	if !filepath.IsAbs(path) {
		return i18n.E("error.path.local", "path", path)
	}
	st, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !st.IsDir() && !strings.EqualFold(filepath.Ext(path), ".pdf") {
		return i18n.E("error.path.pdf", "path", path)
	}
	return exec.Command("xdg-open", path).Start()
}

func openURL(url string) error {
	if !strings.HasPrefix(url, "http://127.0.0.1:") {
		return errors.New("fremde Adresse " + url)
	}
	return exec.Command("xdg-open", url).Start()
}

func spawn(args ...string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, args...)
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func install(args []string) error   { return errLinux }
func uninstall(args []string) error { return errLinux }

// Eine Installationsdatei gibt es nur für Windows.
func isSetup() bool { return false }
func setup() error  { return errLinux }

func probe(args []string) error { return errLinux }
