//go:build windows

package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func automateStudioExport(ctx context.Context, job *exportJob, progress func(string)) error {
	script, err := assets.ReadFile("automation/fl-export.ps1")
	if err != nil {
		return err
	}
	systemRoot := os.Getenv("SystemRoot")
	if !filepath.IsAbs(systemRoot) {
		return errors.New("не найден системный каталог Windows PowerShell")
	}
	powershell := filepath.Join(systemRoot, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	if _, err := os.Stat(powershell); err != nil {
		return fmt.Errorf("не удалось найти Windows PowerShell: %w", err)
	}
	logFile, err := os.Create(filepath.Join(job.Root, "auto-export.log"))
	if err != nil {
		return err
	}
	defer logFile.Close()
	if err := job.verifySource(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := startStudioRender(job.Window); err != nil {
		return err
	}
	progress("Ищу диалог экспорта WAV…")
	stepCtx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	timeout := time.AfterFunc(28*time.Second, func() { stop(errors.New("FL Studio не ответила на текущем шаге")) })
	defer timeout.Stop()
	const loadScript = "& ([ScriptBlock]::Create([Text.Encoding]::UTF8.GetString([Convert]::FromBase64String([Console]::In.ReadToEnd()))))"
	cmd := exec.CommandContext(stepCtx, powershell, "-NoProfile", "-NonInteractive", "-Sta", "-Command", loadScript)
	cmd.Env = append(os.Environ(),
		"FRUITYTRACK_AUTO_WINDOW="+job.Window.ID,
		"FRUITYTRACK_AUTO_PID="+strconv.FormatUint(uint64(job.Window.PID), 10),
		"FRUITYTRACK_AUTO_TITLE="+job.Window.Title,
		"FRUITYTRACK_AUTO_WAV="+job.RawPath,
		"FRUITYTRACK_AUTO_BONES="+job.BonesPath,
	)
	cmd.Stdin = strings.NewReader(base64.StdEncoding.EncodeToString(script))
	cmd.Stderr = logFile
	hideConsole(cmd)
	output, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("запуск автоматизации Windows: %w", err)
	}
	steps := map[string]string{
		"dialog":       "Открываю вывод WAV…",
		"settings":     "Проверяю выделение и параметры стемов…",
		"render":       "FL Studio рендерит стемы…",
		"bones-menu":   "Открываю экспорт Project Bones…",
		"bones-folder": "Передаю папку для Project Bones…",
		"bones-write":  "Жду файлы Project Bones…",
	}
	phase, detail, complete := "dialog", "", false
	lines := bufio.NewScanner(output)
	for lines.Scan() {
		line := lines.Text()
		fmt.Fprintln(logFile, line)
		if next, ok := strings.CutPrefix(line, "stage:"); ok && steps[next] != "" {
			phase = next
			wait := 28 * time.Second
			if phase == "render" {
				wait = 30*time.Minute + 5*time.Second
			}
			timeout.Reset(wait)
			progress(steps[phase])
		} else if message, ok := strings.CutPrefix(line, "error:"); ok {
			detail = message
		} else if line == "complete" {
			complete = true
		}
	}
	if lines.Err() != nil {
		stop(lines.Err())
	}
	waitErr := cmd.Wait()
	if waitErr == nil && complete {
		return nil
	}
	if cause := context.Cause(stepCtx); cause != nil {
		detail = cause.Error()
	}
	if detail == "" {
		detail = "Windows UI Automation не подтвердила завершение"
	}
	return fmt.Errorf("%s %s Откройте рабочую папку и посмотрите auto-export.log", steps[phase], detail)
}
