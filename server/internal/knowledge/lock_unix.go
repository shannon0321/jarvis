//go:build unix

package knowledge

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// tryLock takes the file lock without waiting; held is false while someone else has it.
func tryLock(path string, exclusive bool) (release func(), held bool, err error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, false, errors.New("could not open the knowledge lock")
	}
	mode := unix.LOCK_SH | unix.LOCK_NB
	if exclusive {
		mode = unix.LOCK_EX | unix.LOCK_NB
	}
	if err := unix.Flock(int(file.Fd()), mode); err != nil {
		file.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, false, nil
		}
		return nil, false, errors.New("could not take the knowledge lock")
	}
	return func() {
		// Closing is not enough: a child process being started has a copy of the file until it execs, and the lock
		// would last as long as that copy.
		_ = unix.Flock(int(file.Fd()), unix.LOCK_UN)
		_ = file.Close()
	}, true, nil
}
