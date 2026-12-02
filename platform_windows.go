//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	shell32  = syscall.NewLazyDLL("shell32.dll")
	comdlg32 = syscall.NewLazyDLL("comdlg32.dll")

	enumWindows               = user32.NewProc("EnumWindows")
	enumChildWindows          = user32.NewProc("EnumChildWindows")
	getWindow                 = user32.NewProc("GetWindow")
	getAncestor               = user32.NewProc("GetAncestor")
	getWindowText             = user32.NewProc("GetWindowTextW")
	getClassName              = user32.NewProc("GetClassNameW")
	isWindowVisible           = user32.NewProc("IsWindowVisible")
	isIconic                  = user32.NewProc("IsIconic")
	showWindowAsync           = user32.NewProc("ShowWindowAsync")
	getWindowThreadProcessID  = user32.NewProc("GetWindowThreadProcessId")
	getForegroundWindow       = user32.NewProc("GetForegroundWindow")
	setForegroundWindow       = user32.NewProc("SetForegroundWindow")
	attachThreadInput         = user32.NewProc("AttachThreadInput")
	setFocus                 = user32.NewProc("SetFocus")
	getFocus                 = user32.NewProc("GetFocus")
	getCurrentThreadID       = kernel32.NewProc("GetCurrentThreadId")
	getAsyncKeyState          = user32.NewProc("GetAsyncKeyState")
	sendInput                 = user32.NewProc("SendInput")
	openProcess               = kernel32.NewProc("OpenProcess")
	closeHandle               = kernel32.NewProc("CloseHandle")
	queryFullProcessImageName = kernel32.NewProc("QueryFullProcessImageNameW")
	shellExecute              = shell32.NewProc("ShellExecuteW")
	getOpenFileName           = comdlg32.NewProc("GetOpenFileNameW")
	commDlgExtendedError      = comdlg32.NewProc("CommDlgExtendedError")
)

func processExecutable(pid uint32) string {
	handle, _, _ := openProcess.Call(0x1000, 0, uintptr(pid))
	if handle == 0 {
		return ""
	}
	defer closeHandle.Call(handle)
	var buffer [32768]uint16
	size := uint32(len(buffer))
	ok, _, _ := queryFullProcessImageName.Call(handle, 0, uintptr(unsafe.Pointer(&buffer[0])), uintptr(unsafe.Pointer(&size)))
	if ok == 0 {
		return ""
	}
	return strings.ToLower(filepath.Base(syscall.UTF16ToString(buffer[:size])))
}

var studioScan struct {
	sync.Mutex
	result []studioWindow
}

var playlistScan struct {
	sync.Mutex
	hwnd uintptr
}

var enumPlaylistCallback = syscall.NewCallback(func(hwnd, _ uintptr) uintptr {
	var titleRaw [128]uint16
	if n, _, _ := getWindowText.Call(hwnd, uintptr(unsafe.Pointer(&titleRaw[0])), uintptr(len(titleRaw))); n == 0 {
		return 1
	}
	if strings.HasPrefix(syscall.UTF16ToString(titleRaw[:]), "Playlist -") {
		playlistScan.hwnd = hwnd
		return 0
	}
	return 1
})

func playlistWindow(main uintptr) uintptr {
	playlistScan.Lock()
	defer playlistScan.Unlock()
	playlistScan.hwnd = 0
	enumChildWindows.Call(main, enumPlaylistCallback, 0)
	return playlistScan.hwnd
}

var enumStudioCallback = syscall.NewCallback(func(hwnd, _ uintptr) uintptr {
	visible, _, _ := isWindowVisible.Call(hwnd)
	if visible == 0 {
		return 1
	}
	owner, _, _ := getWindow.Call(hwnd, 4)
	if owner != 0 {
		return 1
	}
	var titleRaw [1024]uint16
	if n, _, _ := getWindowText.Call(hwnd, uintptr(unsafe.Pointer(&titleRaw[0])), uintptr(len(titleRaw))); n == 0 {
		return 1
	}
	var classRaw [128]uint16
	getClassName.Call(hwnd, uintptr(unsafe.Pointer(&classRaw[0])), uintptr(len(classRaw)))
	title := syscall.UTF16ToString(titleRaw[:])
	class := strings.ToLower(syscall.UTF16ToString(classRaw[:]))
	if !strings.HasPrefix(class, "tfruityloopsmainform") && !strings.Contains(strings.ToLower(title), "fl studio") {
		return 1
	}
	var pid uint32
	getWindowThreadProcessID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	switch processExecutable(pid) {
	case "fl.exe", "fl64.exe", "fl (scaled).exe", "fl64 (scaled).exe", "flarm64.exe":
		studioScan.result = append(studioScan.result, studioWindow{ID: strconv.FormatUint(uint64(hwnd), 16), Title: title, PID: pid})
	}
	return 1
})

func studioWindows() []studioWindow {
	studioScan.Lock()
	defer studioScan.Unlock()
	enumWindows.Call(enumStudioCallback, 0)
	result := studioScan.result
	studioScan.result = nil
	return result
}

type keyboardInput struct {
	Type  uint32
	_     uint32
	Key   uint16
	Scan  uint16
	Flags uint32
	Time  uint32
	_     uint32
	Extra uintptr
	_     [8]byte
}

func startStudioRender(window studioWindow) error {
	sameWindow := false
	for _, open := range studioWindows() {
		if open == window {
			sameWindow = true
			break
		}
	}
	if !sameWindow {
		return errors.New("окно или открытый проект изменились. Проверьте проект в FL Studio")
	}
	handle, err := strconv.ParseUint(window.ID, 16, 64)
	if err != nil {
		return err
	}
	hwnd := uintptr(handle)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	thread, _, _ := getWindowThreadProcessID.Call(hwnd, 0)
	current, _, _ := getCurrentThreadID.Call()
	if thread == 0 || current == 0 {
		return errors.New("не удалось определить поток окна FL Studio")
	}
	if thread != current {
		if linked, _, _ := attachThreadInput.Call(current, thread, 1); linked == 0 {
			return errors.New("Windows не разрешила передать фокус окну FL Studio")
		}
		defer attachThreadInput.Call(current, thread, 0)
	}
	if minimized, _, _ := isIconic.Call(hwnd); minimized != 0 {
		showWindowAsync.Call(hwnd, 9)
	}
	setForegroundWindow.Call(hwnd)
	for i := 0; i < 10; i++ {
		foreground, _, _ := getForegroundWindow.Call()
		if foreground == hwnd {
			// A floating Script output or plugin window can retain keyboard focus
			// even when FL's main window is foreground. Focus the Playlist.
			playlist := playlistWindow(hwnd)
			if playlist == 0 {
				return errors.New("не найдено окно Playlist для запуска экспорта")
			}
			setFocus.Call(playlist)
			focused, _, _ := getFocus.Call()
			if focused != playlist {
				return errors.New("Windows не передала клавиатурный фокус окну FL Studio")
			}
			for _, key := range []uintptr{0x10, 0x11, 0x12, 0x5b, 0x5c, 0x52} {
				if state, _, _ := getAsyncKeyState.Call(key); state&0x8000 != 0 {
					return errors.New("отпустите клавиши и повторите или нажмите Ctrl+R в FL Studio")
				}
			}
			input := [...]keyboardInput{
				{Type: 1, Key: 0x11}, {Type: 1, Key: 0x52},
				{Type: 1, Key: 0x52, Flags: 2}, {Type: 1, Key: 0x11, Flags: 2},
			}
			sent, _, _ := sendInput.Call(uintptr(len(input)), uintptr(unsafe.Pointer(&input[0])), unsafe.Sizeof(input[0]))
			if sent == uintptr(len(input)) {
				return waitStudioSaveDialog(hwnd, window.PID)
			}
			// A partial SendInput must not leave the Ctrl or R key pressed.
			sendInput.Call(2, uintptr(unsafe.Pointer(&input[2])), unsafe.Sizeof(input[0]))
			return errors.New("Windows заблокировала горячую клавишу. Нажмите Ctrl+R в FL Studio")
		}
		time.Sleep(35 * time.Millisecond)
	}
	return errors.New("Windows не передала фокус окну FL Studio. Переключитесь в него и нажмите Ctrl+R")
}

func waitStudioSaveDialog(main uintptr, pid uint32) error {
	until := time.Now().Add(8 * time.Second)
	for time.Now().Before(until) {
		hwnd, _, _ := getForegroundWindow.Call()
		var currentPID uint32
		getWindowThreadProcessID.Call(hwnd, uintptr(unsafe.Pointer(&currentPID)))
		owner, _, _ := getAncestor.Call(hwnd, 3) // GA_ROOTOWNER
		var classRaw [128]uint16
		getClassName.Call(hwnd, uintptr(unsafe.Pointer(&classRaw[0])), uintptr(len(classRaw)))
		if currentPID == pid && owner == main && syscall.UTF16ToString(classRaw[:]) == "#32770" {
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return errors.New("FL Studio не открыла системный диалог сохранения WAV после Ctrl+R")
}

type openFileName struct {
	Size             uint32
	Owner            uintptr
	Instance         uintptr
	Filter           *uint16
	CustomFilter     *uint16
	CustomFilterMax  uint32
	FilterIndex      uint32
	File             *uint16
	FileMax          uint32
	TitleFile        *uint16
	TitleFileMax     uint32
	InitialDir       *uint16
	Title            *uint16
	Flags            uint32
	Offset           uint16
	ExtensionOffset  uint16
	DefaultExtension *uint16
	Data             uintptr
	Hook             uintptr
	Template         *uint16
	Reserved         uintptr
	ReservedNumber   uint32
	FlagsEx          uint32
}

func browseProject() (string, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	filter := []uint16{'F', 'L', ' ', 'S', 't', 'u', 'd', 'i', 'o', ' ', '(', '*', '.', 'f', 'l', 'p', ')', 0, '*', '.', 'f', 'l', 'p', 0, 0}
	file := make([]uint16, 32768)
	options := openFileName{
		Filter: &filter[0], FilterIndex: 1, File: &file[0], FileMax: uint32(len(file)),
		Flags: 0x80000 | 0x1000 | 0x800 | 0x8,
	}
	options.Size = uint32(unsafe.Sizeof(options))
	result, _, _ := getOpenFileName.Call(uintptr(unsafe.Pointer(&options)))
	if result == 0 {
		if code, _, _ := commDlgExtendedError.Call(); code != 0 {
			return "", fmt.Errorf("диалог выбора файла Windows: 0x%x", code)
		}
		return "", nil
	}
	return syscall.UTF16ToString(file), nil
}

func platformExeSuffix() string { return ".exe" }

func hideConsole(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
}

func openTarget(path string) error {
	value, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	verb, _ := syscall.UTF16PtrFromString("open")
	result, _, _ := shellExecute.Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(value)), 0, 0, 1)
	if result <= 32 {
		return fmt.Errorf("Windows не открыла приложение или папку: код %d", result)
	}
	return nil
}

func openWave(path string) (*os.File, error) {
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	// Deny writers while reading the file, and reject an active render writer.
	handle, err := syscall.CreateFile(name, syscall.GENERIC_READ, syscall.FILE_SHARE_READ, nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(handle), path), nil
}
