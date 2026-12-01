package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Set at build time when there is a known shared server. It is never contacted
// until the user saves an address and asks for a check.
var suggestedUpdateServer string

type updatePackage struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type updateManifest struct {
	Product string                   `json:"product"`
	Version string                   `json:"version"`
	Notes   string                   `json:"notes"`
	Files   map[string]updatePackage `json:"files"`
}

func updateFeed(input string) (string, error) {
	input = strings.TrimSpace(input)
	if input == "" {
		return "", nil
	}
	if !strings.Contains(input, "://") {
		input = "https://" + input
	}
	base, err := url.Parse(input)
	if err != nil || base.Hostname() == "" || base.User != nil || base.Fragment != "" ||
		base.RawQuery != "" || base.ForceQuery || base.Opaque != "" {
		return "", errors.New("укажите адрес сервера обновлений, например https://updates.example.com")
	}
	ip := net.ParseIP(base.Hostname())
	loopback := (ip != nil && ip.IsLoopback()) || strings.EqualFold(base.Hostname(), "localhost")
	if base.Scheme != "https" && !(base.Scheme == "http" && loopback) {
		return "", errors.New("сервер обновлений должен использовать HTTPS")
	}
	if base.Path == "" || base.Path == "/" {
		base.Path = "/fruitytrack/updates"
	}
	return strings.TrimRight(base.String(), "/"), nil
}

func releaseVersion(value string) ([3]uint64, error) {
	var result [3]uint64
	parts := strings.Split(value, ".")
	if len(parts) != len(result) {
		return result, errors.New("некорректная версия релиза")
	}
	for i, part := range parts {
		n, err := strconv.ParseUint(part, 10, 32)
		if err != nil || strconv.FormatUint(n, 10) != part {
			return result, errors.New("некорректная версия релиза")
		}
		result[i] = n
	}
	return result, nil
}

func newerVersion(value, current string) (bool, error) {
	remote, err := releaseVersion(value)
	if err != nil {
		return false, err
	}
	local, err := releaseVersion(current)
	if err != nil {
		return false, err
	}
	for i := range remote {
		if remote[i] != local[i] {
			return remote[i] > local[i], nil
		}
	}
	return false, nil
}

func (m updateManifest) packageFor(platform string) (updatePackage, error) {
	var suffix string
	switch platform {
	case "windows-amd64":
		suffix = "Windows-x64"
	case "darwin-arm64":
		suffix = "macOS-AppleSilicon"
	default:
		return updatePackage{}, errors.New("для этой платформы нет сборки FruityTrack")
	}
	pkg := m.Files[platform]
	digest, err := hex.DecodeString(pkg.SHA256)
	if pkg.Name != "FruityTrack-"+m.Version+"-"+suffix+".zip" ||
		pkg.Size <= 0 || pkg.Size > 512<<20 || err != nil || len(digest) != sha256.Size {
		return updatePackage{}, errors.New("манифест не содержит корректный ZIP для этой платформы")
	}
	return pkg, nil
}

func requestReleaseFile(ctx context.Context, address string, timeout time.Duration) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("сервер обновлений ответил HTTP %d", resp.StatusCode)
	}
	return resp.Body, nil
}

func fetchUpdateManifest(ctx context.Context, feed string) (updateManifest, error) {
	var latest updateManifest
	if feed == "" {
		return latest, errors.New("сначала укажите сервер обновлений")
	}
	head, err := requestReleaseFile(ctx, feed+"/latest.json", 12*time.Second)
	if err != nil {
		return latest, err
	}
	defer head.Close()
	const maxManifest = 64 << 10
	data, err := io.ReadAll(io.LimitReader(head, maxManifest+1))
	if err != nil {
		return latest, err
	}
	if len(data) > maxManifest || json.Unmarshal(data, &latest) != nil || latest.Product != "FruityTrack" {
		return latest, errors.New("сервер вернул некорректный манифест FruityTrack")
	}
	return latest, nil
}

func fetchUpdatePackage(ctx context.Context, feed, dir string, pkg updatePackage) (string, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	file, err := os.CreateTemp(dir, ".fruitytrack-update-")
	if err != nil {
		return "", err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	body, err := requestReleaseFile(ctx, feed+"/"+pkg.Name, 3*time.Minute)
	if err != nil {
		return "", err
	}
	defer body.Close()
	digest := sha256.New()
	n, err := io.Copy(io.MultiWriter(file, digest), io.LimitReader(body, pkg.Size+1))
	if err != nil {
		return "", err
	}
	if n != pkg.Size || !strings.EqualFold(hex.EncodeToString(digest.Sum(nil)), pkg.SHA256) {
		return "", errors.New("размер или контрольная сумма ZIP не совпали")
	}
	if err := errors.Join(file.Sync(), file.Close()); err != nil {
		return "", err
	}
	path := filepath.Join(dir, pkg.Name)
	if err := os.Rename(file.Name(), path); err != nil {
		return "", err
	}
	return path, nil
}

func (a *app) setUpdateServer(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Server string `json:"server"`
	}
	if !readRequest(w, r, &body) {
		return
	}
	feed, err := updateFeed(body.Server)
	if err != nil {
		fail(w, err)
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	prefs := a.prefs
	prefs.UpdateServer = feed
	if err := savePreferences(a.configDir, prefs); err != nil {
		fail(w, err)
		return
	}
	a.prefs = prefs
	writeReply(w, map[string]string{"server": feed})
}

func (a *app) checkUpdate(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	feed := a.prefs.UpdateServer
	a.mu.Unlock()
	manifest, err := fetchUpdateManifest(r.Context(), feed)
	if err != nil {
		fail(w, err)
		return
	}
	available, err := newerVersion(manifest.Version, version)
	if err == nil && available {
		_, err = manifest.packageFor(runtime.GOOS + "-" + runtime.GOARCH)
	}
	if err != nil {
		fail(w, err)
		return
	}
	writeReply(w, map[string]any{"available": available, "version": manifest.Version, "notes": manifest.Notes})
}

func (a *app) downloadUpdate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Version string `json:"version"`
	}
	if !readRequest(w, r, &body) {
		return
	}
	a.mu.Lock()
	feed, config := a.prefs.UpdateServer, a.configDir
	a.mu.Unlock()
	if config == "" {
		fail(w, errors.New("недоступна папка настроек для скачивания ZIP"))
		return
	}
	manifest, err := fetchUpdateManifest(r.Context(), feed)
	if err != nil {
		fail(w, err)
		return
	}
	available, err := newerVersion(manifest.Version, version)
	if err != nil || !available || body.Version != manifest.Version {
		fail(w, errors.New("версия изменилась, проверьте обновления ещё раз"))
		return
	}
	pkg, err := manifest.packageFor(runtime.GOOS + "-" + runtime.GOARCH)
	if err != nil {
		fail(w, err)
		return
	}
	path, err := fetchUpdatePackage(r.Context(), feed, filepath.Join(config, "updates"), pkg)
	if err != nil {
		fail(w, err)
		return
	}
	var warning string
	if err := revealArchive(path); err != nil {
		warning = "Откройте скачанный ZIP по указанному пути."
	}
	writeReply(w, map[string]string{"path": path, "warning": warning})
}
