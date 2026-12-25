package files

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// renameExclusive renames from to to unless to exists (os.ErrExist then): the check and the rename are one call, so a
// file that appears meanwhile is never replaced.
func renameExclusive(from, to string) error {
	err := RenameNoReplace(from, to)
	if errors.Is(err, ErrNoReplaceRename) {
		return renameIfFree(from, to, nil)
	}
	return err
}

// RenameNoReplace is renameExclusive without its fallback: ErrNoReplaceRename where the rename that refuses to replace is
// missing.
func RenameNoReplace(from, to string) error {
	err := unix.RenamexNp(from, to, unix.RENAME_EXCL)
	if errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.EINVAL) { // a file system without it
		return ErrNoReplaceRename
	}
	if err != nil {
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: err}
	}
	return nil
}
