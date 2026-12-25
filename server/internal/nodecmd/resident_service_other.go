//go:build !linux && !darwin

package nodecmd

import (
	"context"
	"errors"
)

const residentServiceSupported = false

func runResidentService(context.Context, Build) error {
	return errors.New("resident service supervision is unavailable on this platform")
}

func legacyService(string, func(string) string, int, int) bool { return false }
