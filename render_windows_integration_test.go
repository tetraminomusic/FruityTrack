//go:build windows

package main

import (
	"os"
	"testing"
)

func TestStartStudioRenderIntegration(t *testing.T) {
	if os.Getenv("FLM_RENDER_TEST") == "" {
		t.Skip("set FLM_RENDER_TEST=1 with FL Studio running")
	}
	windows := studioWindows()
	if len(windows) != 1 {
		t.Fatalf("expected one FL Studio window, got %d", len(windows))
	}
	if err := startStudioRender(windows[0]); err != nil {
		t.Fatal(err)
	}
}
