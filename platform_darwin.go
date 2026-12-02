//go:build darwin

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
)

const runningStudioScript = `
ObjC.import('AppKit')
function run(argv) {
    const apps = $.NSWorkspace.sharedWorkspace.runningApplications
    let matches = []
    for (let i = 0; i < apps.count; i++) {
        const app = apps.objectAtIndex(i)
        if (!app.bundleIdentifier || ObjC.unwrap(app.bundleIdentifier) !== 'com.image-line.flstudio') continue
        const pid = Number(app.processIdentifier)
        if (argv.length) {
            if (String(pid) === argv[0]) return app.activateWithOptions(2) ? 'activated' : 'blocked'
        } else {
            matches.push({id: String(pid), title: ObjC.unwrap(app.localizedName) || 'FL Studio'})
        }
    }
    return JSON.stringify(matches)
}`

func startStudioRender(window studioWindow) error {
	result, err := exec.Command("/usr/bin/osascript", "-l", "JavaScript", "-e", runningStudioScript, window.ID).Output()
	if err != nil || strings.TrimSpace(string(result)) != "activated" {
		return errors.New("переключитесь в открытый FL Studio вручную и нажмите ⌘R")
	}
	return nil
}

func browseProject() (string, error) {
	if path, handled := browseInDesktop("", false); handled {
		return path, nil
	}
	const prompt = `POSIX path of (choose file with prompt "Выберите сохранённый проект FL Studio (.flp)")`
	result, err := exec.Command("/usr/bin/osascript", "-e", prompt).CombinedOutput()
	if err != nil {
		if strings.Contains(string(result), "(-128)") {
			return "", nil
		}
		return "", errors.New("системный диалог не открылся. Вставьте полный путь к FLP")
	}
	path := strings.TrimSuffix(string(result), "\n")
	if !strings.HasSuffix(strings.ToLower(path), ".flp") {
		return "", errors.New("выберите файл с расширением .flp")
	}
	return path, nil
}

func browseDestination(initial string) (string, error) {
	if st, err := os.Stat(initial); err != nil || !st.IsDir() {
		initial = ""
	}
	if path, handled := browseInDesktop(initial, true); handled {
		return path, nil
	}
	const prompt = `
on run argv
    set caption to "Куда сохранить ZIP-архив FruityTrack?"
    if (count of argv) is 1 then
        set initialFolder to (POSIX file (item 1 of argv)) as alias
        return POSIX path of (choose folder with prompt caption default location initialFolder)
    end if
    return POSIX path of (choose folder with prompt caption)
end run`
	args := []string{"-e", prompt}
	if initial != "" {
		args = append(args, initial)
	}
	output, err := exec.Command("/usr/bin/osascript", args...).CombinedOutput()
	if err != nil {
		if strings.Contains(string(output), "(-128)") {
			return "", nil
		}
		return "", errors.New("не удалось открыть системный выбор папки")
	}
	return strings.TrimSuffix(string(output), "\n"), nil
}

func revealArchive(path string) error {
	return exec.Command("/usr/bin/open", "-R", path).Run()
}

func platformExeSuffix() string { return "" }

func hideConsole(*exec.Cmd) {}

func openTarget(path string) error {
	cmd := exec.Command("/usr/bin/open", path)
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}

func receiveLive(context.Context) (*midiReply, error) {
	return nil, errors.New("MIDI-мост для открытого проекта доступен в версии для Windows")
}

func receiveSelection(ctx context.Context) (*midiReply, error) { return receiveLive(ctx) }

func openWave(path string) (*os.File, error) { return os.Open(path) }
