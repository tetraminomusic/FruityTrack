package main

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

type ffmpegDownload struct {
	URL  string
	SHA  string
	Size int64
}

// Pinned platform wheels and SHA-256 digests published by imageio on PyPI.
func ffmpegSource() ffmpegDownload {
	const host = "https://files.pythonhosted.org/packages/"
	switch runtime.GOOS + "/" + runtime.GOARCH {
	case "windows/amd64":
		return ffmpegDownload{host + "d9/07/73b19acba7237928a8199c5526d9370b842bf51db457c4cbe835d7d2b9cd/imageio_ffmpeg-0.8.2-py3-none-win_amd64.whl",
			"c5d528e1daa9c17c71d7a600c31e1a0983ca739a20dd014159b2b7431b0b1ea7", 38893844}
	case "darwin/arm64":
		return ffmpegDownload{host + "dc/4d/6dd3d55215c69761ffcdd5042ac761cc8b70f2777f363e0e7850336523d0/imageio_ffmpeg-0.8.2-py3-none-macosx_12_0_arm64.whl",
			"113f7c0b6ea4bbc67005ddb0d8b63ed27a35b01c13c79ea9c459442f627aa4f3", 22625837}
	case "darwin/amd64":
		return ffmpegDownload{host + "9a/ba/3fec33193ac1ac28eb1a096d753955fa1db6cb09affc9eb935f3f6abbb2f/imageio_ffmpeg-0.8.2-py3-none-macosx_10_13_x86_64.whl",
			"f9cbd6416cf0238f0e94167d91b3326b22d4588eeae1fd788c2e7cac9fc0c7c5", 26974745}
	default:
		return ffmpegDownload{}
	}
}

func managedFFmpeg(dir string) string {
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "ffmpeg", "ffmpeg"+platformExeSuffix())
}

func installFFmpeg(ctx context.Context, config string, progress func(string)) (encoder, error) {
	src := ffmpegSource()
	target := managedFFmpeg(config)
	if src.URL == "" || target == "" {
		return encoder{}, errors.New("в этой сборке установка FFmpeg недоступна")
	}
	if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		return encoder{}, err
	}
	file, err := os.CreateTemp(filepath.Dir(target), ".download-")
	if err != nil {
		return encoder{}, err
	}
	defer os.Remove(file.Name())
	progress(fmt.Sprintf("Скачиваю FFmpeg · %.0f МБ", float64(src.Size)/1e6))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src.URL, nil)
	if err != nil {
		file.Close()
		return encoder{}, err
	}
	client := &http.Client{Timeout: 5 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	res, err := client.Do(req)
	if err != nil {
		file.Close()
		return encoder{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		file.Close()
		return encoder{}, fmt.Errorf("загрузка FFmpeg: HTTP %d", res.StatusCode)
	}
	h := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(file, h), io.LimitReader(res.Body, src.Size+1))
	if err := errors.Join(copyErr, file.Close()); err != nil {
		return encoder{}, err
	}
	if n != src.Size || hex.EncodeToString(h.Sum(nil)) != src.SHA {
		return encoder{}, errors.New("контрольная сумма скачанного FFmpeg не совпала")
	}
	progress("Проверяю кодировщик MP3…")
	if err := extractFFmpeg(ctx, file.Name(), target); err != nil {
		return encoder{}, err
	}
	return encoder{path: target}, nil
}

func extractFFmpeg(ctx context.Context, packageFile, target string) error {
	z, err := zip.OpenReader(packageFile)
	if err != nil {
		return err
	}
	defer z.Close()
	var binary *zip.File
	for _, entry := range z.File {
		if !strings.HasPrefix(entry.Name, "imageio_ffmpeg/binaries/ffmpeg-") ||
			strings.Contains(strings.TrimPrefix(entry.Name, "imageio_ffmpeg/binaries/"), "/") ||
			!entry.Mode().IsRegular() {
			continue
		}
		if binary != nil || entry.UncompressedSize64 > 256<<20 {
			return errors.New("неожиданное содержимое архива FFmpeg")
		}
		binary = entry
	}
	if binary == nil {
		return errors.New("в архиве нет исполняемого файла FFmpeg")
	}
	reader, err := binary.Open()
	if err != nil {
		return err
	}
	defer reader.Close()
	temp, err := os.CreateTemp(filepath.Dir(target), ".ffmpeg-*"+platformExeSuffix())
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	_, err = io.Copy(temp, reader)
	if err := errors.Join(err, temp.Chmod(0700), temp.Close()); err != nil {
		return err
	}
	probe, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(probe, temp.Name(), "-hide_banner", "-encoders")
	hideConsole(cmd)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("не удалось запустить FFmpeg: %w", err)
	}
	if !strings.Contains(string(output), "libmp3lame") {
		return errors.New("сборка FFmpeg не содержит кодировщик libmp3lame")
	}
	return os.Rename(temp.Name(), target)
}
