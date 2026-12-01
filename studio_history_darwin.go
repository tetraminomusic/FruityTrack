//go:build darwin

package main

import (
	"context"
	"encoding/xml"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var flRegistryVersion = regexp.MustCompile(`^FL Studio [0-9]+`)

func platformProjectHistory(context.Context) projectHistory {
	home, err := os.UserHomeDir()
	if err != nil {
		return projectHistory{}
	}
	file, err := os.Open(filepath.Join(home, "Library", "Preferences", "Image-Line", "reg.xml"))
	if err != nil {
		return projectHistory{}
	}
	defer file.Close()
	return parseMacFLHistory(io.LimitReader(file, 4<<20))
}

func parseMacFLHistory(input io.Reader) projectHistory {
	var history projectHistory
	var keys []string
	decoder := xml.NewDecoder(input)
	for {
		token, err := decoder.Token()
		if err != nil {
			break
		}
		switch element := token.(type) {
		case xml.StartElement:
			name := ""
			for _, attr := range element.Attr {
				if attr.Name.Local == "Name" {
					name = attr.Value
					break
				}
			}
			if element.Name.Local == "Key" {
				keys = append(keys, name)
			}
			if element.Name.Local != "Value" || len(keys) < 3 {
				continue
			}
			i := len(keys) - 1
			var target *[]string
			switch {
			case keys[i] == "MRU" && flRegistryVersion.MatchString(keys[i-1]) && keys[i-2] == "Image-Line":
				target = &history.Recent
			case name == "Shared data" && keys[i] == "Paths" && keys[i-1] == "Shared" && keys[i-2] == "Image-Line":
				target = &history.DataRoots
			case name == "LastProjectPath" && keys[i] == "FruityLoopsMainForm" && keys[i-1] == "General" && flRegistryVersion.MatchString(keys[i-2]):
				target = &history.Folders
			}
			if target != nil {
				var value string
				if decoder.DecodeElement(&value, &element) == nil {
					value = strings.TrimSpace(value)
					if filepath.IsAbs(value) {
						*target = append(*target, value)
					}
				}
			}
		case xml.EndElement:
			if element.Name.Local == "Key" && len(keys) > 0 {
				keys = keys[:len(keys)-1]
			}
		}
	}
	return history
}
