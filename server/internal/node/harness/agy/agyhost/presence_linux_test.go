package agyhost

import (
	"testing"

	"golang.org/x/sys/unix"
)

func TestPresencePIDMatchesOnlyTheHeldFile(t *testing.T) {
	t.Parallel()
	const locks = "1: FLOCK ADVISORY WRITE 12 fe:22:14 0 EOF\n" +
		"2: -> FLOCK ADVISORY WRITE 42 fe:22:15 0 EOF\n" +
		"3: FLOCK ADVISORY WRITE 29 fe:21:15 0 EOF\n" +
		"4: FLOCK ADVISORY WRITE 75 fe:22:15 0 EOF\n"
	if got := linuxLockPID(locks, unix.Mkdev(0xfe, 0x22), 15); got != 75 {
		t.Fatalf("lock owner = %d", got)
	}
}
