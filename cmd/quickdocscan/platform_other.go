//go:build !windows

package main

import (
	"errors"
	"os"
	"os/exec"

	"quickdocscan/internal/app"
	"quickdocscan/internal/esci2"
)

var errLinux = errors.New("unter Linux noch nicht eingebaut")

func openDevice(cfg app.DeviceConfig) (esci2.Transport, error) { return nil, errLinux }

func openPath(path string, reveal bool) error {
	return exec.Command("xdg-open", path).Start()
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

func install() error   { return errLinux }
func uninstall() error { return errLinux }

func probe(args []string) error { return errLinux }
