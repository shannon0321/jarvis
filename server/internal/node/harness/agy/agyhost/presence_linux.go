package agyhost

import (
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

func presencePID(path string) int {
	var st unix.Stat_t
	if err := unix.Stat(path, &st); err != nil {
		return 0
	}
	raw, err := os.ReadFile("/proc/locks")
	if err != nil {
		return 0
	}
	return linuxLockPID(string(raw), uint64(st.Dev), st.Ino)
}

func linuxLockPID(locks string, device, inode uint64) int {
	for line := range strings.SplitSeq(locks, "\n") {
		f := strings.Fields(line)
		if len(f) < 8 || f[1] != "FLOCK" || f[3] != "WRITE" {
			continue
		}
		parts := strings.Split(f[5], ":")
		if len(parts) != 3 {
			continue
		}
		major, e1 := strconv.ParseUint(parts[0], 16, 32)
		minor, e2 := strconv.ParseUint(parts[1], 16, 32)
		file, e3 := strconv.ParseUint(parts[2], 10, 64)
		if e1 != nil || e2 != nil || e3 != nil || unix.Mkdev(uint32(major), uint32(minor)) != device || file != inode {
			continue
		}
		pid, _ := strconv.Atoi(f[4])
		return pid
	}
	return 0
}
