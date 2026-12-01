//go:build windows

package main

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"unsafe"
)

func TestWindowsNativeLayouts(t *testing.T) {
	if unsafe.Sizeof(keyboardInput{}) != 40 || unsafe.Sizeof(openFileName{}) != 152 ||
		unsafe.Sizeof(midiHeader{}) != 120 {
		t.Fatalf("unexpected 64-bit Win32 ABI layout: INPUT=%d OPENFILENAME=%d MIDIHDR=%d",
			unsafe.Sizeof(keyboardInput{}), unsafe.Sizeof(openFileName{}), unsafe.Sizeof(midiHeader{}))
	}
	// Window discovery must operate even when no FL Studio instance is present.
	studioWindows()
}

func TestWindowsWAVWithOpenWriter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "in-progress.wav")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	reader, err := openWave(path)
	if err == nil {
		reader.Close()
		t.Fatal("an active Windows WAV writer was accepted")
	}
	if err != syscall.Errno(32) {
		t.Fatalf("wanted sharing violation, got %v", err)
	}
}
