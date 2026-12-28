//go:build unix

package dbpath

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

func lockWriter(file *os.File) error {
	err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return ErrWriterBusy
	}
	return err
}

func unlockWriter(file *os.File) error { return unix.Flock(int(file.Fd()), unix.LOCK_UN) }
