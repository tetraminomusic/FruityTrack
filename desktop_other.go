//go:build !windows && (!darwin || !cgo)

package main

import (
	"context"
	"errors"
)

func runDesktop(context.Context, string, func() bool) error {
	return errors.New("оконная сборка доступна на Windows и macOS с CGO")
}

func showDesktopError(error) {}
