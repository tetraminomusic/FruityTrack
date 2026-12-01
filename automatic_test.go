package main

import (
	"path/filepath"
	"testing"
)

func TestAutomaticExportRequiresNamedStems(t *testing.T) {
	dir := t.TempDir()
	output := filepath.Join(dir, "Stems.wav")
	mustWrite(t, output, []byte("master"))
	mustWrite(t, filepath.Join(dir, "Другой микс.wav"), []byte("other file"))
	if err := hasRenderedStems(output); err == nil {
		t.Fatal("accepted a master-only render as split mixer tracks")
	}
	mustWrite(t, filepath.Join(dir, "Stems - (Insert 1).wav"), []byte("stem"))
	if err := hasRenderedStems(output); err != nil {
		t.Fatal(err)
	}
}
