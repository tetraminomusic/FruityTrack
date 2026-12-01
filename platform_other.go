//go:build !windows && !darwin

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
)

func studioWindows() []studioWindow { return nil }

func startStudioRender(studioWindow) error {
	return errors.New("управление окном FL Studio доступно на Windows")
}

func browseProject() (string, error) {
	return "", errors.New("выбор файла через системное окно доступен на Windows")
}

func platformExeSuffix() string { return "" }

func hideConsole(*exec.Cmd) {}

func openTarget(path string) error {
	cmd := exec.Command("xdg-open", path)
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}

func receiveLive(context.Context) (*midiReply, error) {
	return nil, errors.New("MIDI-мост доступен на Windows")
}

func openWave(path string) (*os.File, error) { return os.Open(path) }
