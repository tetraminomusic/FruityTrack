//go:build darwin && !cgo

package main

func browseInDesktop(string, bool) (string, bool) { return "", false }
