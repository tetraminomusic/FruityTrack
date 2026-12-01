//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"

	webview "github.com/jchv/go-webview2"
	"github.com/jchv/go-webview2/webviewloader"
)

var (
	messageBoxW       = user32.NewProc("MessageBoxW")
	destroyWindow     = user32.NewProc("DestroyWindow")
	commonControls    = syscall.NewLazyDLL("comctl32.dll")
	setWindowSubclass = commonControls.NewProc("SetWindowSubclass")
	defSubclassProc   = commonControls.NewProc("DefSubclassProc")
)

func runDesktop(ctx context.Context, address string, canClose func() bool) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	installed, err := webviewloader.GetInstalledVersion()
	if err != nil {
		return fmt.Errorf("не удалось проверить Microsoft Edge WebView2 Runtime: %w", err)
	}
	if installed == "" {
		if desktopMessage(0, "Для запуска нужен Microsoft Edge WebView2 Runtime. Открыть страницу загрузки Microsoft?", 0x31) == 1 {
			return openTarget("https://developer.microsoft.com/microsoft-edge/webview2/#download")
		}
		return nil
	}
	dataPath := filepath.Join(appConfigDir(), "WebView2")
	if local := os.Getenv("LOCALAPPDATA"); filepath.IsAbs(local) {
		dataPath = filepath.Join(local, "FruityTrack", "WebView2")
	}
	if !filepath.IsAbs(dataPath) {
		return errors.New("не удалось определить папку для WebView2")
	}
	if err := os.MkdirAll(dataPath, 0700); err != nil {
		return fmt.Errorf("папка WebView2: %w", err)
	}
	view := webview.NewWithOptions(webview.WebViewOptions{
		AutoFocus: true,
		DataPath:  dataPath,
		WindowOptions: webview.WindowOptions{
			Title: "FruityTrack", Width: 970, Height: 670, IconId: 1,
		},
	})
	if view == nil {
		return errors.New("не удалось открыть окно FruityTrack через WebView2")
	}
	hwnd := uintptr(view.Window())
	defer destroyWindow.Call(hwnd)
	tray := newDesktopTray(hwnd)
	callback := syscall.NewCallback(func(window, message, wParam, lParam, _, _ uintptr) uintptr {
		const wmClose = 0x0010
		switch {
		case message == wmClose:
			if tray.visible {
				showDesktopWindow.Call(window, 0) // SW_HIDE
				return 0
			}
			if !canClose() {
				desktopMessage(window, "Дождитесь завершения текущего действия.", 0x40)
				return 0
			}
		case message == trayMessage:
			switch tray.command(wParam, lParam) {
			case trayOpen:
				tray.showWindow()
			case trayQuit:
				if canClose() {
					view.Terminate()
				} else {
					tray.showWindow()
					desktopMessage(window, "Дождитесь завершения текущего действия.", 0x40)
				}
			}
			return 0
		case tray.restart != 0 && message == tray.restart:
			onScreen, _, _ := isWindowVisible.Call(window)
			if !tray.setIcon(notifyAdd) && onScreen == 0 {
				tray.showWindow()
			}
			return 0
		}
		result, _, _ := defSubclassProc.Call(window, message, wParam, lParam)
		return result
	})
	if ok, _, _ := setWindowSubclass.Call(hwnd, callback, 1, 0); ok == 0 {
		return errors.New("не удалось настроить закрытие окна FruityTrack")
	}
	tray.setIcon(notifyAdd)
	defer tray.setIcon(notifyDelete)
	view.SetSize(760, 580, webview.HintMin)
	view.Navigate(address)
	closed := make(chan struct{})
	defer close(closed)
	go func() {
		select {
		case <-ctx.Done():
			view.Dispatch(view.Terminate)
		case <-closed:
		}
	}()
	view.Run()
	return nil
}

func showDesktopError(err error) { desktopMessage(0, err.Error(), 0x10) }

func desktopMessage(owner uintptr, message string, style uintptr) uintptr {
	body, _ := syscall.UTF16PtrFromString(message)
	title, _ := syscall.UTF16PtrFromString("FruityTrack")
	result, _, _ := messageBoxW.Call(owner, uintptr(unsafe.Pointer(body)), uintptr(unsafe.Pointer(title)), style)
	return result
}
