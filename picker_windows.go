//go:build windows

package main

import (
	"fmt"
	"os/exec"
	"runtime"
	"syscall"
	"unsafe"
)

var (
	ole32            = syscall.NewLazyDLL("ole32.dll")
	coInitializeEx   = ole32.NewProc("CoInitializeEx")
	coUninitialize   = ole32.NewProc("CoUninitialize")
	coCreateInstance = ole32.NewProc("CoCreateInstance")
	coTaskMemFree    = ole32.NewProc("CoTaskMemFree")
	shCreateItem     = shell32.NewProc("SHCreateItemFromParsingName")
)

var fileOpenDialog = syscall.GUID{Data1: 0xdc1c5a9c, Data2: 0xe88a, Data3: 0x4dde, Data4: [8]byte{0xa5, 0xa1, 0x60, 0xf8, 0x2a, 0x20, 0xae, 0xf7}}
var iFileOpenDialog = syscall.GUID{Data1: 0xd57c7288, Data2: 0xd4ad, Data3: 0x4768, Data4: [8]byte{0xbe, 0x02, 0x9d, 0x96, 0x95, 0x32, 0xd9, 0x60}}
var iShellItem = syscall.GUID{Data1: 0x43826d1e, Data2: 0xe718, Data3: 0x42ee, Data4: [8]byte{0xbc, 0x55, 0xa1, 0xe2, 0x61, 0xc3, 0x7b, 0xfe}}

type shellObject struct{ methods *[30]uintptr }

//go:uintptrescapes
func (o *shellObject) call(index int, args ...uintptr) uint32 {
	ptr := uintptr(unsafe.Pointer(o))
	result, _, _ := syscall.SyscallN(o.methods[index], append([]uintptr{ptr}, args...)...)
	return uint32(result)
}

func browseDestination(initial string) (string, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if result, _, _ := coInitializeEx.Call(0, 2); int32(result) < 0 {
		return "", fmt.Errorf("Windows COM: 0x%08x", uint32(result))
	}
	defer coUninitialize.Call()
	var dialog *shellObject
	result, _, _ := coCreateInstance.Call(uintptr(unsafe.Pointer(&fileOpenDialog)), 0, 1,
		uintptr(unsafe.Pointer(&iFileOpenDialog)), uintptr(unsafe.Pointer(&dialog)))
	if int32(result) < 0 {
		return "", fmt.Errorf("системный выбор папки: 0x%08x", uint32(result))
	}
	defer dialog.call(2)
	// IFileDialog::SetOptions: FOS_PICKFOLDERS | FORCEFILESYSTEM | PATHMUSTEXIST | NOCHANGEDIR.
	if code := dialog.call(9, 0x20|0x40|0x800|0x8); int32(code) < 0 {
		return "", fmt.Errorf("системный выбор папки: 0x%08x", code)
	}
	title, _ := syscall.UTF16PtrFromString("Куда сохранить ZIP-архив FruityTrack?")
	dialog.call(17, uintptr(unsafe.Pointer(title)))
	if path, err := syscall.UTF16PtrFromString(initial); err == nil && initial != "" {
		var start *shellObject
		created, _, _ := shCreateItem.Call(uintptr(unsafe.Pointer(path)), 0,
			uintptr(unsafe.Pointer(&iShellItem)), uintptr(unsafe.Pointer(&start)))
		if int32(created) >= 0 {
			dialog.call(12, uintptr(unsafe.Pointer(start)))
			start.call(2)
		}
	}
	owner, _, _ := getForegroundWindow.Call()
	code := dialog.call(3, owner)
	if code == 0x800704c7 {
		return "", nil
	}
	if int32(code) < 0 {
		return "", fmt.Errorf("системный выбор папки: 0x%08x", code)
	}
	var selected *shellObject
	if code := dialog.call(20, uintptr(unsafe.Pointer(&selected))); int32(code) < 0 {
		return "", fmt.Errorf("путь выбранной папки: 0x%08x", code)
	}
	defer selected.call(2)
	var name *uint16
	if code := selected.call(5, 0x80058000, uintptr(unsafe.Pointer(&name))); int32(code) < 0 {
		return "", fmt.Errorf("путь выбранной папки: 0x%08x", code)
	}
	defer coTaskMemFree.Call(uintptr(unsafe.Pointer(name)))
	var n int
	for n < 32768 && *(*uint16)(unsafe.Add(unsafe.Pointer(name), n*2)) != 0 {
		n++
	}
	return syscall.UTF16ToString(unsafe.Slice(name, n)), nil
}

func revealArchive(path string) error {
	cmd := exec.Command("explorer.exe", "/select,", path)
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}
