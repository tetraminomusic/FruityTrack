//go:build !windows

package main

import (
	"context"
	"errors"
)

func automateStudioExport(context.Context, *exportJob, func(string)) error {
	return errors.New("пробный автоэкспорт доступен на Windows")
}
