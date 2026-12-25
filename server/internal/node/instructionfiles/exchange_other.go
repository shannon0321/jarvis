//go:build !linux && !darwin

package instructionfiles

import (
	"errors"
	"os"
)

const readFlags = 0

func exchange(_ *os.Root, _, _ string) error { return errors.ErrUnsupported }
