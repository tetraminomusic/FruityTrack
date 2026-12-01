//go:build darwin && cgo

package main

/*
#cgo LDFLAGS: -framework AppKit -framework WebKit -framework UniformTypeIdentifiers
#include <stdlib.h>
int ftRunDesktop(const char *url);
void ftStopDesktop(void);
void ftShowDesktopError(const char *message);
char *ftDesktopBrowse(const char *initial, int folder);
*/
import "C"

import (
	"context"
	"errors"
	"runtime"
	"sync/atomic"
	"unsafe"
)

var nativeDesktop atomic.Bool
var checkDesktopClose func() bool

func init() { runtime.LockOSThread() }

func runDesktop(ctx context.Context, url string, canClose func() bool) error {
	checkDesktopClose = canClose
	nativeDesktop.Store(true)
	defer nativeDesktop.Store(false)
	stopped := make(chan struct{})
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		select {
		case <-ctx.Done():
			C.ftStopDesktop()
		case <-stopped:
		}
	}()
	address := C.CString(url)
	defer C.free(unsafe.Pointer(address))
	ok := C.ftRunDesktop(address)
	close(stopped)
	<-watchDone
	if ok == 0 {
		return errors.New("не удалось открыть окно FruityTrack")
	}
	return nil
}

//export ftDesktopCanClose
func ftDesktopCanClose() C.int {
	if checkDesktopClose() {
		return 1
	}
	return 0
}

func showDesktopError(err error) {
	message := C.CString(err.Error())
	defer C.free(unsafe.Pointer(message))
	C.ftShowDesktopError(message)
}

func browseInDesktop(initial string, folder bool) (string, bool) {
	if !nativeDesktop.Load() {
		return "", false
	}
	path := C.CString(initial)
	defer C.free(unsafe.Pointer(path))
	var chooseFolder C.int
	if folder {
		chooseFolder = 1
	}
	result := C.ftDesktopBrowse(path, chooseFolder)
	if result == nil {
		return "", true
	}
	defer C.free(unsafe.Pointer(result))
	return C.GoString(result), true
}
