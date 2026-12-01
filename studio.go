package main

import (
	"path/filepath"
	"strings"
)

type studioWindow struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	PID   uint32 `json:"-"`
}

// Only enforce an identity match when the title has a recognizable filename.
func windowMatchesProject(title, path string) bool {
	title = strings.ToLower(title)
	var name string
	if part, _, ok := strings.Cut(title, " - fl studio"); ok {
		name = part
	} else if strings.HasPrefix(title, "fl studio ") {
		_, name, _ = strings.Cut(title, " - ")
	}
	name = strings.Trim(strings.TrimSpace(name), "[]*")
	return !strings.HasSuffix(name, ".flp") || name == strings.ToLower(filepath.Base(path))
}
