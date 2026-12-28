//go:build unix

package testhome

import (
	"testing"

	"golang.org/x/sys/unix"
)

// CopyOpenFile keeps a second descriptor of the file that this process has open at path, until the test ends. A child
// process that is being started has such a copy of every open file until it execs, and this one stands for it: a file
// lock belongs to the open file, so it outlives a release that only closes the first descriptor.
func CopyOpenFile(t testing.TB, path string) {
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
		t.Cleanup(func() { _ = unix.Close(child) })
		return
	}
	t.Fatalf("%s is not open", path)
}
