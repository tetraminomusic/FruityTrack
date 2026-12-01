//go:build windows

package main

import (
	"syscall"
	"unsafe"
)

const (
	trayMessage  = 0x8030 // WM_APP + a private notification ID, distinct from WebView2 dispatch.
	trayID       = 1
	notifyAdd    = 0
	notifyDelete = 2
	trayOpen     = 1
	trayQuit     = 2
)

var (
	shellNotifyIcon    = shell32.NewProc("Shell_NotifyIconW")
	registerWindowMsg  = user32.NewProc("RegisterWindowMessageW")
	showDesktopWindow  = user32.NewProc("ShowWindow")
	postDesktopMessage = user32.NewProc("PostMessageW")
	loadIcon           = user32.NewProc("LoadIconW")
	moduleHandle       = kernel32.NewProc("GetModuleHandleW")
	createPopupMenu    = user32.NewProc("CreatePopupMenu")
	appendPopupMenu    = user32.NewProc("AppendMenuW")
	trackPopupMenu     = user32.NewProc("TrackPopupMenu")
	destroyPopupMenu   = user32.NewProc("DestroyMenu")
	cursorPosition     = user32.NewProc("GetCursorPos")
)

// Matches NOTIFYICONDATAW. The full structure size is required on supported Windows versions.
type notifyIconData struct {
	size                uint32
	window              uintptr
	id, flags, callback uint32
	icon                uintptr
	tip                 [128]uint16
	state, stateMask    uint32
	info                [256]uint16
	version             uint32
	infoTitle           [64]uint16
	infoFlags           uint32
	guid                syscall.GUID
	balloonIcon         uintptr
}

type desktopTray struct {
	window   uintptr
	icon     uintptr
	restart  uintptr
	visible  bool
	version4 bool
}

func newDesktopTray(window uintptr) *desktopTray {
	name, _ := syscall.UTF16PtrFromString("TaskbarCreated")
	restart, _, _ := registerWindowMsg.Call(uintptr(unsafe.Pointer(name)))
	module, _, _ := moduleHandle.Call(0)
	icon, _, _ := loadIcon.Call(module, trayID)
	if icon == 0 {
		icon, _, _ = loadIcon.Call(0, 32512) // IDI_APPLICATION
	}
	return &desktopTray{window: window, icon: icon, restart: restart}
}

func (t *desktopTray) setIcon(operation uintptr) bool {
	n := notifyIconData{window: t.window, id: trayID, flags: 7, callback: trayMessage, icon: t.icon}
	n.size = uint32(unsafe.Sizeof(n))
	tip, _ := syscall.UTF16FromString("FruityTrack")
	copy(n.tip[:], tip)
	result, _, _ := shellNotifyIcon.Call(operation, uintptr(unsafe.Pointer(&n)))
	if operation == notifyAdd {
		t.visible = result != 0
		t.version4 = false
		if t.visible {
			n.version = 4 // NOTIFYICON_VERSION_4, with keyboard selection and context menu events.
			versionSet, _, _ := shellNotifyIcon.Call(4, uintptr(unsafe.Pointer(&n)))
			t.version4 = versionSet != 0
		}
	}
	return result != 0
}

func (t *desktopTray) showWindow() {
	showDesktopWindow.Call(t.window, 9) // SW_RESTORE
	setForegroundWindow.Call(t.window)
}

func (t *desktopTray) command(wParam, lParam uintptr) uintptr {
	var x, y int32
	if t.version4 {
		if lParam>>16 != trayID {
			return 0
		}
		x, y = int32(int16(wParam)), int32(int16(wParam>>16))
	} else {
		if wParam != trayID {
			return 0
		}
		var point struct{ x, y int32 }
		cursorPosition.Call(uintptr(unsafe.Pointer(&point)))
		x, y = point.x, point.y
	}
	switch lParam & 0xffff {
	case 0x0202, 0x0400, 0x0401: // Mouse release, NIN_SELECT, NIN_KEYSELECT.
		return trayOpen
	case 0x007b, 0x0205: // WM_CONTEXTMENU, legacy right button release.
		return t.menu(x, y)
	}
	return 0
}

func (t *desktopTray) menu(x, y int32) uintptr {
	menu, _, _ := createPopupMenu.Call()
	if menu == 0 {
		return 0
	}
	defer destroyPopupMenu.Call(menu)
	open, _ := syscall.UTF16PtrFromString("Открыть FruityTrack")
	quit, _ := syscall.UTF16PtrFromString("Выйти из FruityTrack")
	appendPopupMenu.Call(menu, 0, trayOpen, uintptr(unsafe.Pointer(open)))
	appendPopupMenu.Call(menu, 0x800, 0, 0) // MF_SEPARATOR
	appendPopupMenu.Call(menu, 0, trayQuit, uintptr(unsafe.Pointer(quit)))
	setForegroundWindow.Call(t.window)
	const menuFlags = 0x100 | 0x80 | 0x02 // TPM_RETURNCMD | TPM_NONOTIFY | TPM_RIGHTBUTTON
	command, _, _ := trackPopupMenu.Call(menu, menuFlags, uintptr(x), uintptr(y), 0, t.window, 0)
	postDesktopMessage.Call(t.window, 0, 0, 0) // Let Windows dismiss a later tray menu correctly.
	return command
}
