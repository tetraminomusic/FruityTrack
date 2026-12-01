//go:build darwin && cgo

package main

/*
#cgo LDFLAGS: -framework AppKit -framework CoreGraphics -framework ApplicationServices
#include <stdlib.h>
char *ftStudioWindows(void);
*/
import "C"

import (
	"encoding/json"
	"unsafe"
)

func studioWindows() []studioWindow {
	p := C.ftStudioWindows()
	if p == nil {
		return nil
	}
	defer C.free(unsafe.Pointer(p))
	var native []struct {
		ID       string
		Title    string
		Document string
		PID      uint32
	}
	if err := json.Unmarshal([]byte(C.GoString(p)), &native); err != nil {
		return nil
	}
	windows := make([]studioWindow, 0, len(native))
	for _, v := range native {
		windows = append(windows, studioWindow{ID: v.ID, Title: v.Title, Document: v.Document, PID: v.PID})
	}
	return windows
}
