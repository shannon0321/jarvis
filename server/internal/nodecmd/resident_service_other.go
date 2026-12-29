//go:build !linux && !darwin

package nodecmd

import (
	"context"
	"errors"
	"os"
)

const residentServiceSupported = false

func runResidentService(context.Context, Build, <-chan os.Signal) error {
	return errors.New("resident service supervision is unavailable on this platform")
}

func legacyService(string, func(string) string, int, int) bool { return false }
