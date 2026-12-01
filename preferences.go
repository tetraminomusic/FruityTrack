package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

type preferences struct {
	Destination  string `json:"last_destination"`
	Archive      string `json:"last_archive"`
	UpdateServer string `json:"update_server,omitempty"`
}

func appConfigDir() string {
	root, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(root, "FruityTrack")
}

func loadPreferences(dir string) preferences {
	if dir == "" {
		return preferences{}
	}
	b, err := os.ReadFile(filepath.Join(dir, "settings.json"))
	var prefs preferences
	if err != nil || json.Unmarshal(b, &prefs) != nil {
		return preferences{}
	}
	return prefs
}

func (p preferences) destination() string {
	if filepath.IsAbs(p.Destination) {
		if info, err := os.Stat(p.Destination); err == nil && info.IsDir() {
			return p.Destination
		}
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Documents", "FruityTrack Exports")
}

func savePreferences(dir string, prefs preferences) error {
	if dir == "" {
		return nil
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".settings-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if err := errors.Join(json.NewEncoder(file).Encode(prefs), file.Sync(), file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), filepath.Join(dir, "settings.json"))
}
