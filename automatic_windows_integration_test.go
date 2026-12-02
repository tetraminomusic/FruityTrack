//go:build windows

package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAutomaticStudioExportIntegration(t *testing.T) {
	project := os.Getenv("FLM_AUTO_PROJECT")
	if project == "" {
		t.Skip("set FLM_AUTO_PROJECT to a saved FLP with a Song selection")
	}
	windows := studioWindows()
	if len(windows) != 1 {
		t.Fatalf("expected one FL Studio window, got %d", len(windows))
	}
	workspace, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	job, err := prepareExport(exportOptions{
		Project: project, Destination: filepath.Join(workspace, "output", "auto-integration"),
		Format: "wav", Threshold: "zero",
	}, windows[0], encoder{})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("working folder: %s", job.Root)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	selection, err := saveSelection(ctx, job)
	if err != nil {
		t.Fatal(err)
	}
	job.LiveSelection = selection
	t.Logf("selection: %d..%d", selection.Start, selection.End)
	if err := automateStudioExport(ctx, job, func(step string) { t.Log(step) }); err != nil {
		t.Fatal(err)
	}
	if err := hasRenderedStems(job.RawPath); err != nil {
		t.Fatal(err)
	}
}
