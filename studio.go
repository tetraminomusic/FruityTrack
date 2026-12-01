package main

import (
	"bufio"
	"context"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

type studioWindow struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Document string `json:"-"`
	PID      uint32 `json:"-"`
}

type projectHistory struct {
	Recent    []string `json:"recent"`
	Folders   []string `json:"folders"`
	DataRoots []string `json:"data_roots"`
}

type studioProject struct {
	ID      string   `json:"id"`
	Title   string   `json:"title"`
	Project string   `json:"project,omitempty"`
	Choices []string `json:"choices,omitempty"`
}

func discoverStudioProjects(ctx context.Context) []studioProject {
	windows := studioWindows()
	result := make([]studioProject, 0, len(windows))
	if len(windows) == 0 {
		return result
	}
	history := readProjectHistory(ctx)
	for _, window := range windows {
		result = append(result, resolveStudioProject(ctx, window, history))
	}
	return result
}

func readProjectHistory(ctx context.Context) projectHistory {
	history := platformProjectHistory(ctx)
	if home, err := os.UserHomeDir(); err == nil {
		history.DataRoots = append(history.DataRoots, filepath.Join(home, "Documents", "Image-Line", "FL Studio"))
	}
	for i, root := range history.DataRoots {
		if !filepath.IsAbs(root) {
			continue
		}
		if filepath.Base(root) != "FL Studio" && filepath.Base(root) != "FL Studio 12" {
			if _, err := os.Stat(filepath.Join(root, "Settings")); err != nil {
				root = filepath.Join(root, "FL Studio")
			}
		}
		history.DataRoots[i] = root
		history.Recent = append(history.Recent, readRecentProjectFile(filepath.Join(root, "Settings", "Browser", "Recent files.scr"))...)
	}
	return history
}

func readRecentProjectFile(path string) []string {
	file, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer file.Close()
	var paths []string
	scan := bufio.NewScanner(io.LimitReader(file, 512<<10))
	for scan.Scan() {
		value := strings.Trim(strings.TrimSpace(strings.TrimPrefix(scan.Text(), "\ufeff")), `"`)
		if filepath.IsAbs(value) && strings.EqualFold(filepath.Ext(value), ".flp") {
			paths = append(paths, value)
		}
	}
	return paths
}

func studioDocumentPath(value string) string {
	if strings.HasPrefix(value, "file:") {
		if parsed, err := url.Parse(value); err == nil && (parsed.Host == "" || parsed.Host == "localhost") {
			return parsed.Path
		}
	}
	return value
}

func titleProjectName(title string) string {
	title = strings.TrimSpace(title)
	lower := strings.ToLower(title)
	withAppSuffix := false
	for _, delim := range []string{" - fl studio", " – fl studio", " — fl studio"} {
		if i := strings.LastIndex(lower, delim); i > 0 {
			title = title[:i]
			withAppSuffix = true
			break
		}
	}
	if strings.HasPrefix(strings.ToLower(title), "fl studio ") {
		if _, suffix, found := strings.Cut(title, " - "); found {
			title, withAppSuffix = suffix, true
		}
	}
	title = strings.TrimSpace(strings.Trim(strings.TrimSpace(title), "*"))
	if strings.HasPrefix(title, "[") && strings.HasSuffix(title, "]") {
		title = title[1 : len(title)-1]
	}
	if strings.EqualFold(filepath.Ext(title), ".flp") {
		return title
	}
	if withAppSuffix && title != "" &&
		!strings.EqualFold(title, "untitled") && !strings.EqualFold(title, "new project") {
		return title + ".flp"
	}
	return ""
}

func isSavedProject(path string) bool {
	if !filepath.IsAbs(path) || !strings.EqualFold(filepath.Ext(path), ".flp") {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func sameProjectFilename(path, name string) bool {
	if strings.EqualFold(filepath.Base(path), filepath.Base(name)) {
		return true
	}
	// The filesystem can identify equivalent Unicode names on macOS.
	a, err := os.Stat(path)
	if err != nil {
		return false
	}
	b, err := os.Stat(filepath.Join(filepath.Dir(path), filepath.Base(name)))
	return err == nil && os.SameFile(a, b)
}

func resolveStudioProject(ctx context.Context, w studioWindow, history projectHistory) studioProject {
	answer := studioProject{ID: w.ID, Title: w.Title}
	if path := studioDocumentPath(w.Document); isSavedProject(path) {
		answer.Project = filepath.Clean(path)
		return answer
	}
	name := titleProjectName(w.Title)
	if isSavedProject(name) {
		answer.Project = filepath.Clean(name)
		return answer
	}

	add := func(path string) {
		if !isSavedProject(path) || (name != "" && !sameProjectFilename(path, name)) {
			return
		}
		path = filepath.Clean(path)
		for _, other := range answer.Choices {
			if path == other {
				return
			}
			left, e1 := os.Stat(path)
			right, e2 := os.Stat(other)
			if e1 == nil && e2 == nil && os.SameFile(left, right) {
				return
			}
		}
		if len(answer.Choices) < 8 {
			answer.Choices = append(answer.Choices, path)
		}
	}
	for _, path := range history.Recent {
		add(path)
	}
	if name == "" {
		return answer
	}
	for _, dir := range history.Folders {
		if isSavedProject(dir) {
			add(dir)
		} else if filepath.IsAbs(dir) {
			add(filepath.Join(dir, filepath.Base(name)))
		}
	}
	for _, root := range history.DataRoots {
		candidatesInProjects(ctx, filepath.Join(root, "Projects"), name, add)
	}
	if len(answer.Choices) == 1 {
		answer.Project, answer.Choices = answer.Choices[0], nil
	}
	return answer
}

func candidatesInProjects(ctx context.Context, root, name string, add func(string)) {
	if !filepath.IsAbs(root) {
		return
	}
	visited := 0
	filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		visited++
		if ctx.Err() != nil || visited > 2500 {
			return fs.SkipAll
		}
		if err != nil {
			return nil
		}
		if entry.IsDir() {
			rel, _ := filepath.Rel(root, path)
			dir := strings.ToLower(entry.Name())
			if dir == "backup" || dir == "backups" || strings.HasPrefix(dir, ".") ||
				strings.Count(rel, string(filepath.Separator)) >= 3 {
				return fs.SkipDir
			}
			add(filepath.Join(path, filepath.Base(name)))
		}
		return nil
	})
}

func windowMatchesProject(w studioWindow, path string) bool {
	if document := studioDocumentPath(w.Document); isSavedProject(document) {
		a, e1 := os.Stat(path)
		b, e2 := os.Stat(document)
		return e1 == nil && e2 == nil && os.SameFile(a, b)
	}
	name := titleProjectName(w.Title)
	return name == "" || sameProjectFilename(path, name)
}
