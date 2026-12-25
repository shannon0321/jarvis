package knowledge

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// tryLock takes the file lock without waiting; held is false while someone else has it.
func tryLock(path string, exclusive bool) (release func(), held bool, err error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, false, errors.New("could not open the knowledge lock")
	}
	var region windows.Overlapped
	mode := uint32(windows.LOCKFILE_FAIL_IMMEDIATELY)
	if exclusive {
		mode |= windows.LOCKFILE_EXCLUSIVE_LOCK
	}
	if err := windows.LockFileEx(windows.Handle(file.Fd()), mode, 0, 1, 0, &region); err != nil {
		file.Close()
		if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
			return nil, false, nil
		}
		return nil, false, errors.New("could not take the knowledge lock")
	}
	return func() {
		_ = windows.UnlockFileEx(windows.Handle(file.Fd()), 0, 1, 0, &region)
		_ = file.Close()
	}, true, nil
}
