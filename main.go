package main

import (
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"html/template"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"flmultitack/flp"
)

//go:embed ui/* bridge/device_FL_Multitack.py automation/fl-export.ps1
var assets embed.FS

type app struct {
	mu         sync.Mutex
	token      string
	origin     string
	phase      string
	progress   string
	lastError  string
	job        *exportJob
	report     *manifest
	codec      encoder
	configDir  string
	prefs      preferences
	shutdown   chan struct{}
	ctx        context.Context
	autoCancel context.CancelFunc
}

func main() {
	inspect := flag.String("inspect", "", "прочитать FLP и вывести метаданные JSON")
	listenOnly := flag.Bool("no-open", false, "вывести локальный адрес без открытия окна")
	flag.Parse()
	if *inspect != "" {
		if err := inspectFile(*inspect, os.Stdout); err != nil {
			log.Fatal(err)
		}
		return
	}
	if err := run(*listenOnly); err != nil {
		if !*listenOnly {
			showDesktopError(err)
		}
		log.Fatal(err)
	}
}

func inspectFile(path string, out io.Writer) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	file, err := flp.Parse(data)
	if err != nil {
		return err
	}
	project, err := file.Decode()
	if err != nil {
		return err
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(struct {
		Schema      int      `json:"schema_version"`
		NoteColumns []string `json:"note_columns"`
		*flp.Project
	}{1, flp.NoteColumns, project})
}

func run(listenOnly bool) error {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer listener.Close()
	var key [32]byte
	if _, err := rand.Read(key[:]); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	config := appConfigDir()
	a := &app{
		token: hex.EncodeToString(key[:]), origin: "http://" + listener.Addr().String(), phase: "setup",
		codec: findEncoder(), configDir: config, prefs: loadPreferences(config), shutdown: make(chan struct{}, 1), ctx: ctx,
	}
	server := &http.Server{Handler: a.routes(), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second}
	serveResult := make(chan error, 1)
	go func() {
		err := server.Serve(listener)
		if !errors.Is(err, http.ErrServerClosed) {
			cancel()
		}
		serveResult <- err
	}()
	go func() {
		select {
		case <-a.shutdown:
		case <-ctx.Done():
			return
		}
		window, done := context.WithTimeout(context.Background(), 3*time.Second)
		defer done()
		if server.Shutdown(window) != nil {
			server.Close()
		}
		cancel()
	}()
	url := a.origin + "/" + a.token + "/"
	var desktopErr error
	if listenOnly {
		fmt.Println(url)
		<-ctx.Done()
	} else {
		desktopErr = runDesktop(ctx, url, a.canClose)
	}
	cancel()
	server.Close()
	err = <-serveResult
	if errors.Is(err, http.ErrServerClosed) {
		err = nil
	}
	return errors.Join(desktopErr, err)
}

func (a *app) routes() http.Handler {
	page := template.Must(template.ParseFS(assets, "ui/index.html"))
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		page.Execute(w, struct{ Version string }{version})
	})
	for path, content := range map[string]string{
		"app.css":        "text/css; charset=utf-8",
		"app.js":         "text/javascript; charset=utf-8",
		"logo.svg":       "image/svg+xml",
		"wallpaper.webp": "image/webp",
	} {
		mux.HandleFunc("GET /"+path, func(w http.ResponseWriter, _ *http.Request) {
			data, _ := assets.ReadFile("ui/" + path)
			w.Header().Set("Content-Type", content)
			w.Write(data)
		})
	}
	mux.HandleFunc("GET /bridge.py", func(w http.ResponseWriter, _ *http.Request) {
		data, _ := assets.ReadFile("bridge/device_FL_Multitack.py")
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", `attachment; filename="device_FL_Multitack.py"`)
		w.Write(data)
	})
	mux.HandleFunc("GET /api/status", a.status)
	mux.HandleFunc("GET /api/windows", func(w http.ResponseWriter, r *http.Request) {
		writeReply(w, discoverStudioProjects(r.Context()))
	})
	mux.HandleFunc("POST /api/browse", a.browse)
	mux.HandleFunc("POST /api/browse-destination", a.browseDestination)
	mux.HandleFunc("POST /api/install-ffmpeg", a.installFFmpeg)
	mux.HandleFunc("POST /api/reveal-last", a.revealLast)
	mux.HandleFunc("POST /api/update/settings", a.setUpdateServer)
	mux.HandleFunc("POST /api/update/check", a.checkUpdate)
	mux.HandleFunc("POST /api/update/download", a.downloadUpdate)
	mux.HandleFunc("POST /api/prepare", a.prepare)
	mux.HandleFunc("POST /api/auto/cancel", a.cancelAutomaticExport)
	mux.HandleFunc("POST /api/render", a.render)
	mux.HandleFunc("POST /api/live", a.live)
	mux.HandleFunc("POST /api/finish", a.finish)
	mux.HandleFunc("POST /api/reveal", a.reveal)
	mux.HandleFunc("POST /api/reset", a.reset)
	mux.HandleFunc("POST /api/exit", a.exit)
	prefix := "/" + a.token
	stripped := http.StripPrefix(prefix, mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != strings.TrimPrefix(a.origin, "http://") || !strings.HasPrefix(r.URL.Path, prefix+"/") {
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodPost && (r.Header.Get("Origin") != a.origin || r.Header.Get("Content-Type") != "application/json") {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Security-Policy", "default-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		stripped.ServeHTTP(w, r)
	})
}

func (a *app) status(w http.ResponseWriter, _ *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	writeReply(w, map[string]any{
		"phase": a.phase, "progress": a.progress, "error": a.lastError, "job": a.job,
		"report": a.report, "mp3": a.codec.path != "", "platform": runtime.GOOS,
		"destination": a.prefs.destination(), "last_archive": a.prefs.Archive, "ffmpeg_available": ffmpegSource().URL != "",
		"update_server": a.prefs.UpdateServer, "suggested_update_server": suggestedUpdateServer,
	})
}

func (a *app) browse(w http.ResponseWriter, _ *http.Request) {
	path, err := browseProject()
	if err != nil {
		fail(w, err)
		return
	}
	writeReply(w, map[string]string{"path": path})
}

func (a *app) browseDestination(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Initial string `json:"initial"`
	}
	if !readRequest(w, r, &body) {
		return
	}
	initial := body.Initial
	if !filepath.IsAbs(initial) {
		a.mu.Lock()
		initial = a.prefs.destination()
		a.mu.Unlock()
	}
	destination, err := browseDestination(initial)
	if err != nil {
		fail(w, err)
		return
	}
	writeReply(w, map[string]string{"path": destination})
}

func (a *app) installFFmpeg(w http.ResponseWriter, _ *http.Request) {
	a.mu.Lock()
	if a.phase != "setup" || a.codec.path != "" || ffmpegSource().URL == "" {
		a.mu.Unlock()
		fail(w, errors.New("установка FFmpeg сейчас недоступна"))
		return
	}
	a.phase, a.progress, a.lastError = "installing", "Подготавливаю загрузку…", ""
	a.mu.Unlock()
	go func() {
		codec, err := installFFmpeg(a.ctx, a.configDir, a.setProgress)
		a.mu.Lock()
		defer a.mu.Unlock()
		a.phase, a.progress = "setup", ""
		if err != nil {
			a.lastError = err.Error()
		} else {
			a.codec = codec
		}
	}()
	writeReply(w, map[string]bool{"ok": true})
}

func (a *app) prepare(w http.ResponseWriter, r *http.Request) {
	var options exportOptions
	if !readRequest(w, r, &options) {
		return
	}
	options.Project = strings.Trim(strings.TrimSpace(options.Project), `"`)
	options.Destination = strings.Trim(strings.TrimSpace(options.Destination), `"`)
	pluginsOnly := options.Mode == "plugins"
	automatic := options.Mode == "automatic"
	if automatic && runtime.GOOS != "windows" {
		fail(w, errors.New("пробный автоэкспорт доступен на Windows"))
		return
	}
	if !pluginsOnly && !automatic && options.Mode != "" && options.Mode != "multitrack" {
		fail(w, errors.New("неизвестный режим экспорта"))
		return
	}
	var target studioWindow
	if pluginsOnly {
		options.Format, options.Threshold = "wav", "zero"
	} else {
		for _, window := range studioWindows() {
			if window.ID == options.Window {
				target = window
				break
			}
		}
		if target.ID == "" {
			fail(w, errors.New("обновите список и выберите открытое окно FL Studio"))
			return
		}
		if options.Project == "" || automatic {
			resolved := resolveStudioProject(r.Context(), target, readProjectHistory(r.Context())).Project
			if options.Project == "" {
				options.Project = resolved
			}
			if automatic {
				selected, selectedErr := os.Stat(options.Project)
				known, knownErr := os.Stat(resolved)
				if selectedErr != nil || knownErr != nil || !os.SameFile(selected, known) {
					fail(w, errors.New("для автоэкспорта FruityTrack должна однозначно определить путь открытого FLP"))
					return
				}
			}
		}
		if !windowMatchesProject(target, options.Project) {
			fail(w, errors.New("имя выбранного FLP отличается от проекта в заголовке окна FL Studio"))
			return
		}
	}
	a.mu.Lock()
	if a.phase != "setup" {
		a.mu.Unlock()
		fail(w, errors.New("сначала завершите текущую работу или начните новый экспорт"))
		return
	}
	a.phase, a.lastError = "preparing", ""
	a.mu.Unlock()
	go func() {
		job, err := prepareExport(options, target, a.codec)
		if err == nil && automatic {
			a.exportAutomatically(job)
			return
		}
		var report *manifest
		if err == nil && pluginsOnly {
			a.mu.Lock()
			a.job, a.phase = job, "processing"
			a.mu.Unlock()
			report, err = job.finishPlugins(a.ctx, a.setProgress)
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		a.progress = ""
		if err != nil {
			a.phase, a.lastError = "setup", err.Error()
		} else if pluginsOnly {
			a.completeArchive(job, report)
		} else {
			a.job, a.phase = job, "capture"
		}
	}()
	writeReply(w, map[string]bool{"ok": true})
}

func (a *app) render(w http.ResponseWriter, _ *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.phase != "capture" {
		fail(w, errors.New("сначала подготовьте папку экспорта"))
		return
	}
	if err := a.job.verifySource(); err != nil {
		fail(w, err)
		return
	}
	if err := startStudioRender(a.job.Window); err != nil {
		fail(w, err)
		return
	}
	writeReply(w, map[string]bool{"ok": true})
}

func (a *app) live(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	if a.phase != "capture" || a.job.LiveSelection != nil {
		a.mu.Unlock()
		fail(w, errors.New("снимок доступен один раз на этапе рендера"))
		return
	}
	job := a.job
	a.phase, a.lastError = "reading", ""
	a.mu.Unlock()
	go func() {
		selection, err := saveLive(a.ctx, job)
		a.mu.Lock()
		defer a.mu.Unlock()
		a.phase = "capture"
		if err != nil {
			a.lastError = err.Error()
		} else {
			job.LiveSelection = selection
		}
	}()

	writeReply(w, map[string]bool{"ok": true})
}

func (a *app) finish(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Confirmed bool `json:"confirmed"`
	}
	if !readRequest(w, r, &body) {
		return
	}
	if !body.Confirmed {
		fail(w, errors.New("подтвердите завершение рендера выбранного диапазона в FL Studio"))
		return
	}
	a.mu.Lock()
	if a.phase != "capture" {
		a.mu.Unlock()
		fail(w, errors.New("сборка доступна после создания папки экспорта"))
		return
	}
	job := a.job
	a.phase, a.progress, a.lastError = "processing", "Проверяю папки…", ""
	a.mu.Unlock()
	go func() {
		report, err := job.finish(a.ctx, a.setProgress)
		a.mu.Lock()
		defer a.mu.Unlock()
		a.progress = ""
		if err != nil {
			a.phase, a.lastError = "capture", err.Error()
		} else {
			a.completeArchive(job, report)
		}
	}()
	writeReply(w, map[string]bool{"ok": true})
}

// Caller holds the app mutex.
func (a *app) completeArchive(job *exportJob, report *manifest) {
	a.prefs.Destination, a.prefs.Archive = job.Options.Destination, report.Archive
	if err := savePreferences(a.configDir, a.prefs); err != nil {
		report.Warnings = append(report.Warnings, "Не удалось запомнить папку сохранения.")
	}
	a.report, a.phase = report, "done"
}

func (a *app) setProgress(progress string) {
	a.mu.Lock()
	a.progress = progress
	a.mu.Unlock()
}

func (a *app) reveal(w http.ResponseWriter, _ *http.Request) {
	a.mu.Lock()
	job, report := a.job, a.report
	a.mu.Unlock()
	if report != nil && report.Archive != "" {
		showArchive(w, report.Archive)
		return
	}
	if job == nil {
		fail(w, errors.New("папка ещё не создана"))
		return
	}
	if err := openTarget(job.Root); err != nil {
		fail(w, err)
		return
	}
	writeReply(w, map[string]bool{"ok": true})
}

func (a *app) revealLast(w http.ResponseWriter, _ *http.Request) {
	a.mu.Lock()
	archive := a.prefs.Archive
	a.mu.Unlock()
	showArchive(w, archive)
}

func showArchive(w http.ResponseWriter, path string) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		fail(w, errors.New("последний ZIP перемещён или удалён"))
		return
	}
	if err := revealArchive(path); err != nil {
		fail(w, err)
		return
	}
	writeReply(w, map[string]bool{"ok": true})
}

func (a *app) reset(w http.ResponseWriter, _ *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.busy() {
		fail(w, errors.New("дождитесь завершения текущего действия"))
		return
	}
	a.job, a.report, a.phase, a.lastError = nil, nil, "setup", ""
	writeReply(w, map[string]bool{"ok": true})
}

func (a *app) exit(w http.ResponseWriter, _ *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.busy() {
		fail(w, errors.New("дождитесь завершения текущего действия"))
		return
	}
	writeReply(w, map[string]bool{"ok": true})
	select {
	case a.shutdown <- struct{}{}:
	default:
	}
}

func (a *app) canClose() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return !a.busy()
}

// Caller holds the app mutex.
func (a *app) busy() bool {
	switch a.phase {
	case "processing", "preparing", "reading", "installing", "automating":
		return true
	default:
		return false
	}
}

func readRequest(w http.ResponseWriter, r *http.Request, dest any) bool {
	reader := http.MaxBytesReader(w, r.Body, 16<<20)
	dec := json.NewDecoder(reader)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dest); err != nil {
		fail(w, fmt.Errorf("неверный запрос: %w", err))
		return false
	}
	if err := dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		fail(w, errors.New("ожидался один JSON-объект"))
		return false
	}
	return true
}

func fail(w http.ResponseWriter, err error) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusBadRequest)
	json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}

func writeReply(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(value)
}
