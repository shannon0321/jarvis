//go:build !darwin && !linux

package files

// renameExclusive renames from to to unless to exists (os.ErrExist then); here with a check just before.
func renameExclusive(from, to string) error { return renameIfFree(from, to, nil) }

// RenameNoReplace is renameExclusive without its fallback: there is no rename that refuses to replace here.
func RenameNoReplace(from, to string) error { return ErrNoReplaceRename }
