//go:build !linux && !darwin

package interactivetty

import (
	"context"
	"errors"
)

const runnerSupported = false

func Runner(context.Context, []string) error {
	return errors.New("interactive terminal runner is unavailable on this operating system")
}
