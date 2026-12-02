package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const automaticExportLimit = 32 * time.Minute

func (a *app) cancelAutomaticExport(w http.ResponseWriter, _ *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.autoCancel == nil {
		fail(w, errors.New("автоэкспорт уже завершён"))
		return
	}
	a.autoCancel()
	a.progress = "Останавливаю автоэкспорт…"
	writeReply(w, map[string]bool{"ok": true})
}

func (a *app) exportAutomatically(job *exportJob) {
	ctx, cancel := context.WithTimeout(a.ctx, automaticExportLimit)
	defer cancel()
	a.mu.Lock()
	a.job, a.phase, a.progress, a.autoCancel = job, "automating", "Проверяю красное выделение через MIDI…", cancel
	a.mu.Unlock()

	capture := *job
	var report *manifest
	selection, err := saveSelection(ctx, &capture)
	if err == nil {
		capture.LiveSelection = selection
		err = automateStudioExport(ctx, &capture, a.setProgress)
	}
	if err == nil {
		a.setProgress("Собираю ZIP и проверяю рендер…")
		err = hasRenderedStems(capture.RawPath)
	}
	if err == nil {
		capture.Automatic = true
		report, err = capture.finish(ctx, a.setProgress)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.progress, a.autoCancel = "", nil
	if err != nil {
		capture.Automatic = false
		if ctx.Err() == context.Canceled {
			err = errors.New("Автоэкспорт остановлен. Уже запущенный рендер в FL Studio продолжится")
		}
		a.lastError, a.phase, a.job = err.Error(), "capture", &capture
		return
	}
	a.completeArchive(&capture, report)
}

func hasRenderedStems(rawPath string) error {
	entries, err := os.ReadDir(filepath.Dir(rawPath))
	if err != nil {
		return err
	}
	base := strings.TrimSuffix(filepath.Base(rawPath), filepath.Ext(rawPath))
	for _, entry := range entries {
		name := entry.Name()
		if entry.Type().IsRegular() && strings.EqualFold(filepath.Ext(name), ".wav") && strings.HasPrefix(name, base+" - ") {
			return nil
		}
	}
	return errors.New("FL Studio не создала WAV с именем дорожки микшера. Проверьте Split Mixer Tracks")
}
