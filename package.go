package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"flmultitack/flp"
)

const version = "0.2.0"
const workingDir = "work"
const rawDir = "wav"
const projectDir = "project"
const bonesDir = "project-bones"

type exportOptions struct {
	Project     string   `json:"project"`
	Destination string   `json:"destination"`
	Format      string   `json:"format"`
	Threshold   string   `json:"threshold"`
	ThresholdDB *float64 `json:"-"`
	Window      string   `json:"window"`
	Mode        string   `json:"mode"`
}

type exportJob struct {
	Root           string         `json:"root"`
	RawPath        string         `json:"raw_path"`
	BonesPath      string         `json:"bones_path"`
	ProjectName    string         `json:"project_name"`
	ProjectHash    string         `json:"project_sha256"`
	ProjectVersion string         `json:"fl_version"`
	PPQ            uint16         `json:"ppq"`
	Selection      *flp.Selection `json:"saved_selection"`
	LiveSelection  *flp.Selection `json:"live_selection,omitempty"`
	Warnings       []string       `json:"warnings,omitempty"`
	Options        exportOptions  `json:"-"`
	SourceStat     fs.FileInfo    `json:"-"`
	Window         studioWindow   `json:"-"`
	Encoder        encoder        `json:"-"`
	PluginPython   string         `json:"-"`
}

type stem struct {
	Source string   `json:"fl_render_filename"`
	Audio  []string `json:"audio,omitempty"`
	Reason string   `json:"excluded_reason,omitempty"`
	waveStats
}

type manifest struct {
	Schema        int            `json:"schema_version"`
	Exporter      string         `json:"exporter_version"`
	Created       string         `json:"created_at"`
	Project       string         `json:"project"`
	SHA256        string         `json:"project_sha256"`
	Metadata      string         `json:"metadata"`
	Events        string         `json:"flp_events"`
	Bones         string         `json:"project_bones,omitempty"`
	RenderMode    string         `json:"render_mode"`
	Selection     *flp.Selection `json:"selection_from_saved_flp,omitempty"`
	LiveSelection *flp.Selection `json:"selection_from_live_fl,omitempty"`
	LiveSnapshot  string         `json:"live_snapshot,omitempty"`
	Plugins       *pluginReport  `json:"plugins,omitempty"`
	Threshold     *float64       `json:"silence_peak_threshold_dbfs"`
	Format        string         `json:"audio_format"`
	Stems         []stem         `json:"stems"`
	Kept          int            `json:"kept"`
	Excluded      int            `json:"excluded"`
	Warnings      []string       `json:"warnings,omitempty"`
}

type encoder struct {
	path string
}

func findEncoder() encoder {
	executable, _ := os.Executable()
	name := "ffmpeg" + platformExeSuffix()
	nextToApp := filepath.Join(filepath.Dir(executable), name)
	if info, err := os.Stat(nextToApp); err == nil && info.Mode().IsRegular() {
		return encoder{path: nextToApp}
	}
	return encoder{path: findLocalExecutable(name)}
}

func (e encoder) encode(ctx context.Context, input, output string) error {
	args := []string{"-hide_banner", "-loglevel", "error", "-nostdin", "-n", "-threads", "1",
		"-i", input, "-map", "0:a:0", "-ac", "2", "-ar", "44100", "-c:a", "libmp3lame", "-threads", "1", "-b:a", "320k", output}
	cmd := exec.CommandContext(ctx, e.path, args...)
	hideConsole(cmd)
	if result, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("MP3: %w %s", err, strings.TrimSpace(string(result)))
	}
	info, err := os.Stat(output)
	if err != nil || info.Size() == 0 {
		return errors.New("кодировщик не создал MP3")
	}
	return nil
}

func prepareExport(opts exportOptions, window studioWindow, codec encoder) (_ *exportJob, err error) {
	if !filepath.IsAbs(opts.Project) || !strings.EqualFold(filepath.Ext(opts.Project), ".flp") {
		return nil, errors.New("укажите полный путь к сохранённому .flp")
	}
	if !filepath.IsAbs(opts.Destination) {
		return nil, errors.New("укажите полный путь к папке для пакетов")
	}
	if opts.Format != "wav" && opts.Format != "mp3" && opts.Format != "both" {
		return nil, errors.New("неизвестный формат экспорта")
	}
	if opts.Format != "wav" && codec.path == "" {
		return nil, errors.New("для MP3 положите FFmpeg рядом с программой либо добавьте его в PATH")
	}
	switch opts.Threshold {
	case "zero":
	case "-100":
		value := -100.0
		opts.ThresholdDB = &value
	case "-80":
		value := -80.0
		opts.ThresholdDB = &value
	default:
		return nil, errors.New("неизвестный порог тишины")
	}
	pluginPython := findPluginPython()
	if pluginPython == "" {
		if runtime.GOOS == "windows" {
			return nil, errors.New("распакуйте весь архив FL Multitack, включая папку runtime рядом с EXE")
		}
		return nil, errors.New("для разбора плагинов нужен Python 3.9+ в PATH или в Homebrew")
	}
	source, err := os.Open(opts.Project)
	if err != nil {
		return nil, err
	}
	defer source.Close()
	before, err := source.Stat()
	if err != nil {
		return nil, err
	}
	const maxProject = 256 << 20
	if !before.Mode().IsRegular() || before.Size() > maxProject {
		return nil, errors.New("ожидался обычный FLP размером до 256 МиБ")
	}
	data, err := io.ReadAll(io.LimitReader(source, maxProject+1))
	if err != nil {
		return nil, err
	}
	after, err := os.Stat(opts.Project)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) != before.Size() || !os.SameFile(before, after) ||
		after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
		return nil, errors.New("FLP изменился при чтении. Дождитесь окончания сохранения и повторите")
	}
	file, err := flp.Parse(data)
	if err != nil {
		return nil, err
	}
	meta, err := file.Decode()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(opts.Destination, 0755); err != nil {
		return nil, err
	}
	projectName := filepath.Base(opts.Project)
	prefix := []rune(strings.TrimSuffix(projectName, filepath.Ext(projectName)))
	if len(prefix) > 48 {
		prefix = prefix[:48]
	}
	root, err := os.MkdirTemp(opts.Destination, string(prefix)+"-"+time.Now().Format("20060102-150405")+"-")
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			os.RemoveAll(root)
		}
	}()

	bones := filepath.Join(root, projectDir, bonesDir)
	raw := filepath.Join(root, workingDir, rawDir)
	dirs := []string{bones}
	if opts.Mode != "plugins" {
		dirs = append(dirs, raw)
	}
	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return nil, err
		}
	}
	if err := os.WriteFile(filepath.Join(root, projectDir, projectName), data, 0600); err != nil {
		return nil, err
	}
	index, err := os.Create(filepath.Join(root, projectDir, "flp-events.jsonl"))
	if err != nil {
		return nil, err
	}
	writeErr := file.WriteEventIndex(json.NewEncoder(index))
	if err := errors.Join(writeErr, index.Close()); err != nil {
		return nil, err
	}
	if err := writeJSON(filepath.Join(root, projectDir, "metadata.json"), struct {
		Schema      int      `json:"schema_version"`
		NoteColumns []string `json:"note_columns"`
		*flp.Project
	}{1, flp.NoteColumns, meta}); err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	return &exportJob{
		Root: root, RawPath: filepath.Join(raw, "Stems.wav"), BonesPath: bones, ProjectName: projectName,
		ProjectHash: hex.EncodeToString(sum[:]), ProjectVersion: meta.Version, PPQ: meta.PPQ,
		Selection: meta.Selection, Options: opts, Window: window, Encoder: codec, PluginPython: pluginPython, Warnings: meta.Warnings, SourceStat: before,
	}, nil
}

func (job *exportJob) verifySource() error {
	current, err := os.Stat(job.Options.Project)
	if err != nil {
		return err
	}
	before := job.SourceStat
	if !os.SameFile(before, current) || !current.ModTime().Equal(before.ModTime()) || current.Size() != before.Size() {
		return errors.New("сохранённый проект изменился. Подготовьте новый пакет, чтобы FLP соответствовал рендеру")
	}
	return nil
}

func (job *exportJob) finish(ctx context.Context, progress func(string)) (*manifest, error) {
	if err := job.verifySource(); err != nil {
		return nil, err
	}
	raw := filepath.Dir(job.RawPath)
	entries, err := os.ReadDir(raw)
	if err != nil {
		return nil, err
	}
	var inputs []string
	for _, e := range entries {
		if !e.Type().IsRegular() || !strings.EqualFold(filepath.Ext(e.Name()), ".wav") {
			continue
		}
		inputs = append(inputs, e.Name())
	}
	if len(inputs) == 0 {
		return nil, errors.New("в папке рендера пока нет WAV из FL Studio")
	}
	bones, err := hasProjectBones(job.BonesPath)
	if err != nil {
		return nil, err
	}
	if !bones {
		return nil, errors.New("экспортируйте Project bones в указанную папку, затем повторите сборку")
	}
	stage, err := os.MkdirTemp(job.Root, ".assembly-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(stage)
	render := filepath.Join(stage, "render")
	if err := os.Mkdir(render, 0755); err != nil {
		return nil, err
	}
	report := job.newManifest()
	report.Bones = "project/project-bones/"
	report.RenderMode = "playlist_time_selection_split_mixer_tracks_user_confirmed"
	report.Threshold, report.Format = job.Options.ThresholdDB, job.Options.Format
	report.Stems = make([]stem, 0, len(inputs))
	if _, err := os.Stat(filepath.Join(job.Root, projectDir, "live-plugins.json")); err == nil {
		report.LiveSnapshot = "project/live-plugins.json"
	}
	threshold := 0.0
	if report.Threshold != nil {
		threshold = math.Pow(10, *report.Threshold/20)
	}
	for i, name := range inputs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		progress(fmt.Sprintf("%d / %d · %s", i+1, len(inputs), name))
		input := filepath.Join(raw, name)
		stats, err := scanWave(input)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		s := stem{Source: name, waveStats: stats}
		if stats.Peak <= threshold {
			s.Reason = "silence_by_sample_peak"
			report.Excluded++
			report.Stems = append(report.Stems, s)
			continue
		}
		out := strings.TrimSuffix(name, filepath.Ext(name))
		if job.Options.Format != "mp3" {
			s.Audio = append(s.Audio, "render/"+out+".wav")
			if err := copyFile(input, filepath.Join(render, out+".wav")); err != nil {
				return nil, err
			}
		}
		if job.Options.Format != "wav" {
			if err := job.Encoder.encode(ctx, input, filepath.Join(render, out+".mp3")); err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			s.Audio = append(s.Audio, "render/"+out+".mp3")
		}
		report.Kept++
		report.Stems = append(report.Stems, s)
	}
	if err := job.publish(ctx, stage, report, true, progress); err != nil {
		return nil, err
	}

	// Remove only the WAV files analyzed from the app's unique staging folder.
	for _, name := range inputs {
		if err := os.Remove(filepath.Join(raw, name)); err != nil {
			report.Warnings = append(report.Warnings, "Временные WAV частично остались в work/wav.")
			break
		}
	}
	os.Remove(raw)
	os.Remove(filepath.Dir(raw))
	return report, nil
}

func (job *exportJob) newManifest() *manifest {
	return &manifest{
		Schema: 1, Exporter: version, Created: time.Now().Format(time.RFC3339),
		Project: projectDir + "/" + job.ProjectName, SHA256: job.ProjectHash,
		Metadata: "project/metadata.json", Events: "project/flp-events.jsonl",
		Selection: job.Selection, LiveSelection: job.LiveSelection,
		Warnings: append([]string(nil), job.Warnings...),
	}
}

func (job *exportJob) finishPlugins(ctx context.Context, progress func(string)) (*manifest, error) {
	report := job.newManifest()
	report.RenderMode = "saved_flp_plugin_report"
	stage, err := os.MkdirTemp(job.Root, ".assembly-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(stage)
	if err := job.publish(ctx, stage, report, false, progress); err != nil {
		return nil, err
	}
	return report, nil
}

func (job *exportJob) publish(ctx context.Context, stage string, report *manifest, render bool, progress func(string)) error {
	progress("Читаю сохранённые настройки плагинов…")
	var err error
	report.Plugins, err = job.decodePluginReport(ctx, stage)
	if err != nil {
		return err
	}
	if err := writeJSON(filepath.Join(stage, "manifest.json"), report); err != nil {
		return err
	}
	if err := writeMixGuide(stage, render); err != nil {
		return err
	}
	return publishPackage(job.Root, stage, render)
}

func publishPackage(root, stage string, render bool) error {
	// manifest.json is the commit marker and becomes visible last.
	names := []string{filepath.Join(projectDir, pluginReportDir), "FOR_MIX_REVIEW.md", "manifest.json"}
	if render {
		names = append([]string{"render"}, names...)
	}
	for _, name := range names {
		if _, err := os.Lstat(filepath.Join(root, name)); !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("результат %q уже существует или недоступен", name)
		}
	}
	for i, name := range names {
		if err := os.Rename(filepath.Join(stage, name), filepath.Join(root, name)); err != nil {
			for _, published := range names[:i] {
				os.Rename(filepath.Join(root, published), filepath.Join(stage, published))
			}
			return err
		}
	}
	return nil
}

func hasProjectBones(root string) (bool, error) {
	found := false
	err := filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		ext := strings.ToLower(filepath.Ext(d.Name()))
		if d.Type().IsRegular() && (ext == ".fst" || ext == ".fsc") {
			found = true
			return fs.SkipAll
		}
		return nil
	})
	return found, err
}

func copyFile(from, to string) error {
	src, err := os.Open(from)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = io.Copy(dst, src)
	return errors.Join(err, dst.Close())
}

func writeJSON(path string, value any) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	return errors.Join(enc.Encode(value), f.Close())
}

func writeMixGuide(root string, render bool) error {
	intro := "Начни с manifest.json. В нём указаны файлы метаданных сохранённого проекта."
	if render {
		intro = "Начни с manifest.json. В нём указаны стемы, результаты измерений и диапазон."
	}
	return os.WriteFile(filepath.Join(root, "FOR_MIX_REVIEW.md"), []byte("# Пакет для разбора сведения\n\n"+intro+"\n\n"+`В project/metadata.json есть каналы, эффекты, Playlist, паттерны, ноты и кривые
автоматизации. Связывай клипы с channels/patterns по kind и source_id.
В note_columns задан порядок значений в строках нот. Значения с суффиксом raw
хранятся в единицах FL Studio. Порядок Mixer в FLP может отличаться от индексов
интерфейса. Мастер, шины и отдельные стемы могут содержать общий сигнал.

В project/plugin-settings/index.json перечислены плагины и места, где они
используются. Для нужного экземпляра открой файл из поля details. В нём
сохранённые параметры и ссылки на исходное состояние. Для параметров с
неизвестной шкалой используй исходные значения без перевода в дБ или Гц.

Снимок live-plugins.json, если присутствует, содержит параметры, которые открытый
FL Studio предоставил в момент запроса. Для автоматизируемых параметров это
мгновенное значение. При разборе динамики используй кривые и аудио фрагмента.
Внутреннее состояние плагинов лежит в копии FLP и в Project Bones. Если значение
есть только в двоичном состоянии, явно укажи это в выводах. Связывай выводы о
сведении с конкретным стемом, моментом или измерением.
`), 0600)
}
