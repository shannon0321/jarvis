package instructionfiles

import (
	"os"

	"golang.org/x/sys/unix"
)

const readFlags = unix.O_NOFOLLOW | unix.O_NONBLOCK

func exchange(root *os.Root, from, to string) error {
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	return unix.Renameat2(int(dir.Fd()), from, int(dir.Fd()), to, unix.RENAME_EXCHANGE)
}
