//go:build unix

package knowledge

import (
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

// A child process being started has a copy of every open file until it execs; the copy here stands for that child's.
func TestAReleasedLockIsFreeWhileAChildBeingStartedStillHasTheFile(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "test.lock")
	release, held, err := tryLock(path, true)
	if err != nil || !held {
		t.Fatalf("first lock: held=%v err=%v", held, err)
	}
	child := copyOfOpenFile(t, path)
	defer unix.Close(child)
	release()

	release, held, err = tryLock(path, false)
	if err != nil || !held {
		t.Fatalf("after the release: held=%v err=%v", held, err)
	}
	release()
}

// copyOfOpenFile duplicates this process's descriptor of the file at path.
func copyOfOpenFile(t *testing.T, path string) int {
	t.Helper()
	var want, got unix.Stat_t
	if err := unix.Stat(path, &want); err != nil {
		t.Fatal(err)
	}
	for fd := range 4096 {
		if unix.Fstat(fd, &got) != nil || got.Dev != want.Dev || got.Ino != want.Ino {
			continue
		}
		child, err := unix.Dup(fd)
		if err != nil {
			t.Fatal(err)
		}
		return child
	}
	t.Fatal("the file is not open")
	return -1
}
