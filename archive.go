package main

import (
	"archive/zip"
	"compress/flate"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

func (job *exportJob) writeArchive(ctx context.Context, stage string) (string, error) {
	name := strings.TrimPrefix(filepath.Base(job.Root), ".flm-work-") + ".zip"
	target := filepath.Join(job.Options.Destination, name)
	if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("архив %q уже существует или недоступен", name)
	}
	output, err := os.CreateTemp(job.Options.Destination, ".flm-zip-")
	if err != nil {
		return "", err
	}
	defer os.Remove(output.Name())
	z := zip.NewWriter(output)
	z.RegisterCompressor(zip.Deflate, func(out io.Writer) (io.WriteCloser, error) {
		return flate.NewWriter(out, flate.BestSpeed)
	})
	seen := make(map[string]bool)
	writeErr := appendZipTree(ctx, z, seen, stage, "")
	if writeErr == nil {
		writeErr = appendZipTree(ctx, z, seen, filepath.Join(job.Root, projectDir), projectDir)
	}
	if err := errors.Join(writeErr, z.Close(), output.Sync(), output.Close()); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := os.Rename(output.Name(), target); err != nil {
		return "", err
	}
	return target, nil
}

func appendZipTree(ctx context.Context, z *zip.Writer, seen map[string]bool, root, prefix string) error {
	return filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		name := filepath.ToSlash(filepath.Join(prefix, rel))
		if name == "." {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if entry.IsDir() {
			name += "/"
			if seen[name] {
				return nil
			}
		} else if !info.Mode().IsRegular() {
			return fmt.Errorf("не удалось включить %q в ZIP: ожидается обычный файл", name)
		}
		if seen[name] {
			return fmt.Errorf("повторяющийся файл в ZIP: %q", name)
		}
		seen[name] = true
		header, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		header.Name = name
		if !entry.IsDir() && !strings.EqualFold(filepath.Ext(name), ".wav") &&
			!strings.EqualFold(filepath.Ext(name), ".mp3") {
			header.Method = zip.Deflate
		}
		dest, err := z.CreateHeader(header)
		if err != nil || entry.IsDir() {
			return err
		}
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		_, err = io.Copy(dest, file)
		return errors.Join(err, file.Close())
	})
}
