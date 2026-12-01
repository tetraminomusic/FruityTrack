package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const pluginReportDir = "plugin-settings"
const decoderSourceDir = "tools/plugin-state-export"

//go:embed tools/plugin-state-export/*.py
var decoderAssets embed.FS

type pluginReport struct {
	Index      string `json:"index"`
	Settings   string `json:"settings"`
	Mixer      string `json:"mixer"`
	Automation string `json:"automation"`
	Instances  int    `json:"instances"`
	Structured int    `json:"structured"`
	Partial    int    `json:"partial"`
	Raw        int    `json:"raw"`
	Missing    int    `json:"missing"`
}

func findPluginPython() string {
	if executable, err := os.Executable(); err == nil && runtime.GOOS == "windows" {
		packaged := filepath.Join(filepath.Dir(executable), "runtime", "python.exe")
		if info, err := os.Stat(packaged); err == nil && info.Mode().IsRegular() {
			return packaged
		}
	}
	for _, name := range []string{"python3", "python"} {
		if candidate := findLocalExecutable(name); candidate != "" &&
			!strings.Contains(strings.ToLower(candidate), "windowsapps") {
			return candidate
		}
	}
	return ""
}

func findLocalExecutable(name string) string {
	if runtime.GOOS == "darwin" {
		// Finder launches apps without shell-installed PATH entries.
		for _, bin := range []string{"/opt/homebrew/bin", "/usr/local/bin"} {
			path := filepath.Join(bin, name)
			if candidate, err := exec.LookPath(path); err == nil {
				return candidate
			}
		}
	}
	if candidate, err := exec.LookPath(name); err == nil && filepath.IsAbs(candidate) {
		return candidate
	}
	return ""
}

func (job *exportJob) decodePluginReport(ctx context.Context, stage string) (*pluginReport, error) {
	out := filepath.Join(stage, projectDir, pluginReportDir)
	if err := os.Mkdir(filepath.Dir(out), 0700); err != nil {
		return nil, err
	}
	work, err := os.MkdirTemp(stage, ".decoder-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(work)
	scripts, err := fs.ReadDir(decoderAssets, decoderSourceDir)
	if err != nil {
		return nil, err
	}
	for _, script := range scripts {
		data, err := decoderAssets.ReadFile(decoderSourceDir + "/" + script.Name())
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(filepath.Join(work, script.Name()), data, 0600); err != nil {
			return nil, err
		}
	}
	source := filepath.Join(job.Root, projectDir)
	// -I works both with the Windows embeddable distribution and with a source
	// build. The only extra import directory contains the embedded scripts.
	const entry = `import runpy, sys; sys.path.insert(0, sys.argv.pop(1)); runpy.run_module("export", run_name="__main__", alter_sys=True)`
	cmd := exec.CommandContext(ctx, job.PluginPython, "-I", "-B", "-X", "utf8", "-c", entry, work,
		filepath.Join(source, job.ProjectName), job.BonesPath, out, "--reference-bones",
		"--inventory", filepath.Join(source, "metadata.json"))
	cmd.Dir = work
	hideConsole(cmd)
	if result, err := cmd.CombinedOutput(); err != nil {
		note := strings.TrimSpace(string(result))
		if len(note) > 2048 {
			note = note[len(note)-2048:]
		}
		return nil, fmt.Errorf("разбор плагинов: %w %s", err, note)
	}
	file, err := os.Open(filepath.Join(out, "index.json"))
	if err != nil {
		return nil, err
	}
	defer file.Close()
	var report struct {
		Schema int `json:"schema_version"`
		Source struct {
			SHA string `json:"sha256"`
		} `json:"source"`
		Counts struct {
			Instances int            `json:"instances"`
			Status    map[string]int `json:"decode_status"`
		} `json:"counts"`
	}
	if err := json.NewDecoder(file).Decode(&report); err != nil {
		return nil, err
	}
	status := report.Counts.Status
	if report.Schema != 1 || report.Source.SHA != job.ProjectHash ||
		report.Counts.Instances != status["structured"]+status["partial"]+status["raw"]+status["missing"] {
		return nil, errors.New("отчёт плагинов не соответствует сохранённой копии FLP")
	}
	prefix := projectDir + "/" + pluginReportDir + "/"
	return &pluginReport{
		Index: prefix + "index.json", Settings: prefix + "plugins.json",
		Mixer: prefix + "mixer.json", Automation: prefix + "automation.json",
		Instances: report.Counts.Instances, Structured: status["structured"],
		Partial: status["partial"], Raw: status["raw"], Missing: status["missing"],
	}, nil
}
