package main

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestUpdateFeedAndReleaseMetadata(t *testing.T) {
	for input, want := range map[string]string{
		"": "", "updates.example.com": "https://updates.example.com/fruitytrack/updates",
		"https://updates.example.com/releases/": "https://updates.example.com/releases",
	} {
		if got, err := updateFeed(input); err != nil || got != want {
			t.Fatalf("%q: got %q with error %v", input, got, err)
		}
	}
	for _, input := range []string{"http://updates.example.com", "file:///tmp/latest.json", "https://user@example.com", "https://example.com?token=key"} {
		if _, err := updateFeed(input); err == nil {
			t.Fatalf("accepted %q", input)
		}
	}
	if newer, err := newerVersion("0.10.0", "0.9.9"); err != nil || !newer {
		t.Fatalf("version ordering returned %v, %v", newer, err)
	}
	if newer, err := newerVersion("0.10.0", "0.10.0"); err != nil || newer {
		t.Fatalf("same version returned %v, %v", newer, err)
	}
	pkg := updatePackage{"FruityTrack-0.10.0-Windows-x64.zip", 3, fmt.Sprintf("%x", sha256.Sum256([]byte("zip")))}
	m := updateManifest{Version: "0.10.0", Files: map[string]updatePackage{"windows-amd64": pkg}}
	if got, err := m.packageFor("windows-amd64"); err != nil || got != pkg {
		t.Fatalf("unexpected package %+v, %v", got, err)
	}
	pkg.Name = "../" + pkg.Name
	m.Files["windows-amd64"] = pkg
	if _, err := m.packageFor("windows-amd64"); err == nil || !strings.Contains(err.Error(), "ZIP") {
		t.Fatalf("accepted invalid package name: %v", err)
	}
}

func TestUpdateDownloadVerifiesBeforePublishing(t *testing.T) {
	if os.Getenv("FRUITYTRACK_LOOPBACK_SMOKE") != "1" {
		t.Skip("set FRUITYTRACK_LOOPBACK_SMOKE=1 to test loopback downloads")
	}
	const body = "zip fixture"
	pkg := updatePackage{"FruityTrack-0.4.1-macOS-AppleSilicon.zip", int64(len(body)), fmt.Sprintf("%x", sha256.Sum256([]byte(body)))}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/"+pkg.Name {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, body)
	}))
	defer server.Close()
	root := t.TempDir()
	wrong := pkg
	wrong.SHA256 = strings.Repeat("0", 64)
	if _, err := fetchUpdatePackage(t.Context(), server.URL, root, wrong); err == nil {
		t.Fatal("accepted an incorrect digest")
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Fatalf("unverified package left on disk: %v, %v", entries, err)
	}
	path, err := fetchUpdatePackage(t.Context(), server.URL, root, pkg)
	if err != nil {
		t.Fatal(err)
	}
	if result, err := os.ReadFile(path); err != nil || string(result) != body {
		t.Fatalf("saved package: %q, %v", result, err)
	}
}
