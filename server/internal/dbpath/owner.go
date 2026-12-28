package dbpath

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

var ErrWriterBusy = errors.New("SQLite writer is already active")

// LockWriter excludes another service writer or an offline restore until release.
// SQLite's own pager continues to coordinate individual queries and snapshots.
func LockWriter(path string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	if canonical, err := filepath.EvalSymlinks(path); err == nil {
		path = canonical
	}
	lock, err := os.OpenFile(path+".writer.lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := lockWriter(lock); err != nil {
		lock.Close()
		return nil, fmt.Errorf("take SQLite writer lock for %s: %w", path, err)
	}
	return func() {
		// Closing is not enough: a child process being started has a copy of the file until it execs, and the lock
		// would last as long as that copy.
		_ = unlockWriter(lock)
		lock.Close()
	}, nil
}
