package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func syntheticFLP() []byte {
	events := []byte{199, 9, '2', '6', '.', '1', '.', '3', '.', '1', 0,
		17, 4, 18, 4, 217, 8, 0, 0, 0, 0, 128, 1, 0, 0, 172, 0}
	file := make([]byte, 22)
	copy(file, "FLhd")
	little.PutUint32(file[4:], 6)
	little.PutUint16(file[12:], 96)
	copy(file[14:], "FLdt")
	little.PutUint32(file[18:], uint32(len(events)))
	return append(file, events...)
}

func makeWave(code, channels, bits uint16, frames uint32, last uint32) []byte {
	n := int(channels) * int(bits/8)
	data := make([]byte, 44+int(frames)*n+(int(frames)*n)%2)
	copy(data, "RIFF")
	little.PutUint32(data[4:], uint32(len(data)-8))
	copy(data[8:], "WAVEfmt ")
	little.PutUint32(data[16:], 16)
	little.PutUint16(data[20:], code)
	little.PutUint16(data[22:], channels)
	little.PutUint32(data[24:], 44100)
	little.PutUint32(data[28:], uint32(44100*n))
	little.PutUint16(data[32:], uint16(n))
	little.PutUint16(data[34:], bits)
	copy(data[36:], "data")
	little.PutUint32(data[40:], uint32(int(frames)*n))
	if bits == 8 {
		for i := 44; i < 44+int(frames)*n; i++ {
			data[i] = 128
		}
	}
	var sample [4]byte
	little.PutUint32(sample[:], last)
	end := 44 + int(frames)*n
	if frames > 0 {
		copy(data[end-int(bits/8):end], sample[:bits/8])
	}
	return data
}

func TestScanWaveFormats(t *testing.T) {
	for _, test := range []struct {
		name string
		code uint16
		bits uint16
		last uint32
		want float64
	}{
		{"pcm8", 1, 8, 128, 0}, {"pcm16", 1, 16, 0x8000, 1},
		{"pcm24", 1, 24, 0x800000, 1}, {"pcm32", 1, 32, 0x80000000, 1},
		{"float", 3, 32, math.Float32bits(-1.25), 1.25},
	} {
		t.Run(test.name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "late-right.wav")
			const frames = 100001
			mustWrite(t, file, makeWave(test.code, 2, test.bits, frames, test.last))
			got, err := scanWave(file)
			if err != nil {
				t.Fatal(err)
			}
			if got.Peak != test.want || got.Frames != frames || got.Channels != 2 || got.Rate != 44100 {
				t.Fatalf("unexpected stats %+v", got)
			}
		})
	}
}

func TestResolveOpenStudioProject(t *testing.T) {
	name := "Мой микс v.2.flp"
	first := filepath.Join(t.TempDir(), name)
	second := filepath.Join(t.TempDir(), name)
	mustWrite(t, first, syntheticFLP())
	mustWrite(t, second, syntheticFLP())
	window := studioWindow{ID: "42", Title: "Мой микс v.2* - FL Studio 26"}
	got := resolveStudioProject(t.Context(), window, projectHistory{Folders: []string{first}})
	if got.Project != first || len(got.Choices) != 0 {
		t.Fatalf("expected a unique match: %+v", got)
	}
	history := projectHistory{Recent: []string{first, first, second}}
	got = resolveStudioProject(t.Context(), window, history)
	if got.Project != "" || len(got.Choices) != 2 {
		t.Fatalf("expected to keep both ambiguous choices: %+v", got)
	}
	window.Document = second
	got = resolveStudioProject(t.Context(), window, history)
	if got.Project != second || len(got.Choices) != 0 {
		t.Fatalf("expected to prefer the document path: %+v", got)
	}
}

func TestPackageKeepsWAVAfterRetry(t *testing.T) {
	job := newTestJob(t, "wav", encoder{})
	input := filepath.Dir(job.RawPath)
	quiet := filepath.Join(input, "Stems - (Silent).wav")
	sound := filepath.Join(input, "Stems - (音).wav")
	audio := makeWave(1, 2, 24, 200000, 512)
	mustWrite(t, quiet, makeWave(3, 2, 32, 441, 0))
	mustWrite(t, sound, audio[:len(audio)-8])
	if _, err := job.finish(t.Context(), func(string) {}); err == nil {
		t.Fatal("package was produced without Project Bones")
	}
	mustWrite(t, filepath.Join(job.BonesPath, "channel.fst"), []byte{1, 2, 3})
	if _, err := job.finish(t.Context(), func(string) {}); err == nil || !strings.Contains(err.Error(), "WAV") {
		t.Fatalf("truncated export was not rejected: %v", err)
	}
	for _, path := range []string{quiet, sound} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("source WAV removed after failure: %v", err)
		}
	}
	mustWrite(t, sound, audio)
	got, err := job.finish(t.Context(), func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	if got.Kept != 1 || got.Excluded != 1 || got.Plugins == nil || got.Selection == nil || got.Selection.End != 384 {
		t.Fatalf("unexpected export: %+v", got)
	}
	contents := readTestArchive(t, got.Archive)
	if !bytes.Equal(contents["render/"+filepath.Base(sound)], audio) {
		t.Fatal("kept WAV was not copied byte for byte")
	}
	if _, exists := contents["render/"+filepath.Base(quiet)]; exists {
		t.Fatal("silent file leaked into render")
	}
	if !bytes.Equal(contents[projectDir+"/"+job.ProjectName], syntheticFLP()) {
		t.Fatal("FLP copy differs")
	}
	if !bytes.Equal(contents[projectDir+"/"+bonesDir+"/channel.fst"], []byte{1, 2, 3}) ||
		!json.Valid(contents["manifest.json"]) {
		t.Fatal("missing Project Bones or manifest")
	}
	if _, err := os.Stat(job.Root); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("staging folder was not removed")
	}
}

func TestMP3WithFFmpeg(t *testing.T) {
	path := os.Getenv("FLM_TEST_FFMPEG")
	if path == "" {
		t.Skip("set FLM_TEST_FFMPEG to run the encoder integration test")
	}
	job := newTestJob(t, "both", encoder{path: path})
	mustWrite(t, filepath.Join(job.BonesPath, "channel.fst"), []byte{1, 2, 3})
	mustWrite(t, job.RawPath, makeWave(3, 2, 32, 44100, math.Float32bits(0.5)))
	mustWrite(t, filepath.Join(filepath.Dir(job.RawPath), "Silence.wav"), makeWave(1, 2, 16, 44100, 0))
	report, err := job.finish(t.Context(), func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	if report.Kept != 1 || report.Excluded != 1 || len(report.Stems[1].Audio) != 2 {
		t.Fatalf("both-format export is incomplete: %+v", report)
	}
	data := readTestArchive(t, report.Archive)["render/Stems.mp3"]
	if len(data) < 40000 || string(data[:3]) != "ID3" {
		t.Fatalf("invalid MP3 (%d bytes)", len(data))
	}
	output := filepath.Join(t.TempDir(), "Stems.mp3")
	mustWrite(t, output, data)
	if err := decodeMP3WithFFmpeg(t.Context(), path, output); err != nil {
		t.Fatal(err)
	}
}

func readTestArchive(t *testing.T, path string) map[string][]byte {
	t.Helper()
	archive, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	contents := make(map[string][]byte)
	for _, entry := range archive.File {
		if entry.FileInfo().IsDir() {
			continue
		}
		reader, err := entry.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(reader)
		if err := errors.Join(err, reader.Close()); err != nil {
			t.Fatal(err)
		}
		contents[entry.Name] = data
	}
	return contents
}

func newTestJob(t *testing.T, format string, codec encoder) *exportJob {
	t.Helper()
	if findPluginPython() == "" {
		t.Skip("Python is required for the plugin report")
	}
	root := t.TempDir()
	path := filepath.Join(root, "Синтетика.flp")
	mustWrite(t, path, syntheticFLP())
	job, err := prepareExport(exportOptions{
		Project: path, Destination: root, Format: format, Threshold: "zero",
	}, studioWindow{}, codec)
	if err != nil {
		t.Fatal(err)
	}
	return job
}

func mustWrite(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestMIDIReassembly(t *testing.T) {
	nonce := "0123456789ab"
	reply := &midiReply{nonce: nonce, pending: make(map[uint64][]byte)}
	add := func(n int, value string) error {
		return reply.frame([]byte(fmt.Sprintf("%s%s%06x%s\xf7", answerMIDI, nonce, n, value)))
	}
	if err := add(1, `,"ppq":96,"start_tick":0,"end_tick_exclusive":192}`+"\n"+`{"type":"complete"}`+"\n"); err != nil {
		t.Fatal(err)
	}
	if reply.done {
		t.Fatal("accepted out-of-order completion")
	}
	if err := add(0, `{"type":"session","schema_version":1,"song_mode":true`); err != nil {
		t.Fatal(err)
	}
	if reply.session == nil || reply.session.End != 192 || !reply.done {
		t.Fatalf("incomplete reply %+v", reply)
	}
	if err := add(0, "duplicate"); err == nil {
		t.Fatal("accepted duplicate session")
	}
}

func TestLocalInterface(t *testing.T) {
	a := &app{origin: "http://127.0.0.1:12345", token: hex.EncodeToString(make([]byte, 32)), phase: "setup"}
	handler := a.routes()
	for _, path := range []string{"/", "/app.css", "/app.js", "/bridge.py", "/api/status"} {
		req := httptest.NewRequest(http.MethodGet, a.origin+"/"+a.token+path, nil)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != 200 || w.Body.Len() == 0 || !strings.Contains(w.Header().Get("Content-Security-Policy"), "frame-ancestors") {
			t.Fatalf("%s returned %d or missing content/security headers", path, w.Code)
		}
		if path == "/api/status" && !json.Valid(w.Body.Bytes()) {
			t.Fatal("invalid status JSON")
		}
	}
	req := httptest.NewRequest(http.MethodPost, a.origin+"/"+a.token+"/api/reset", strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://elsewhere.test")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatal("cross-origin POST was accepted")
	}
	req = httptest.NewRequest(http.MethodGet, a.origin+"/wrong/api/status", nil)
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatal("status without the session path was accessible")
	}
}

func decodeMP3WithFFmpeg(ctx context.Context, ffmpeg, path string) error {
	return exec.CommandContext(ctx, ffmpeg, "-v", "error", "-i", path, "-f", "null", "-").Run()
}

func TestInspectPluginsFromLocalInterface(t *testing.T) {
	if findPluginPython() == "" {
		t.Skip("Python is required for the plugin report")
	}
	source := t.TempDir()
	path := filepath.Join(source, "Проверка.flp")
	data := syntheticFLP()
	// One effect in insert 0, slot 1, using the native Stereo Enhancer layout.
	name := "Fruity Stereo Enhancer"
	label := make([]byte, len(name)*2+2)
	for i, ch := range []byte(name) {
		label[i*2] = ch
	}
	data = append(data, 236, 12, 0, 0, 0, 0, 12, 0, 0, 0, 0, 0, 0, 0)
	data = append(data, 201, byte(len(label)))
	data = append(data, label...)
	data = append(data, 213, 24)
	data = append(data, make([]byte, 24)...)
	data = append(data, 98, 0, 0)
	little.PutUint32(data[18:], uint32(len(data)-22))
	mustWrite(t, path, data)

	a := &app{origin: "http://127.0.0.1:12345", token: hex.EncodeToString(make([]byte, 32)), phase: "setup", ctx: t.Context(), configDir: t.TempDir()}
	handler := a.routes()
	payload, err := json.Marshal(exportOptions{Project: path, Destination: source, Mode: "plugins"})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, a.origin+"/"+a.token+"/api/prepare", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", a.origin)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("plugins-only request failed: %s", w.Body.String())
	}
	var job *exportJob
	var report *manifest
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
		a.mu.Lock()
		phase, detail := a.phase, a.lastError
		job, report = a.job, a.report
		a.mu.Unlock()
		if phase == "done" {
			break
		}
		if detail != "" {
			t.Fatal(detail)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if report == nil || job == nil || report.Plugins == nil || report.Plugins.Instances != 1 ||
		report.Plugins.Structured != 1 || report.RenderMode != "saved_flp_plugin_report" {
		t.Fatalf("unexpected report: %+v", report)
	}
	rawDir := projectDir + "/" + pluginReportDir + "/raw/"
	var states int
	for name := range readTestArchive(t, report.Archive) {
		if strings.HasPrefix(name, rawDir) {
			states++
		}
		if strings.HasPrefix(name, "render/") {
			t.Fatal("plugins-only report archived audio")
		}
	}
	if states != 1 {
		t.Fatalf("want one original state, got %d", states)
	}
	if prefs := loadPreferences(a.configDir); prefs.destination() != source || prefs.Archive != report.Archive {
		t.Fatalf("archive history was not saved: %+v", prefs)
	}
}
