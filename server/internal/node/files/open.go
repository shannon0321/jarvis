package files

import (
	"fmt"
	"os"

	"github.com/shannon0321/jarvis/server/internal/filemeta"
)

// OpenCheckedRegular opens a regular file and rechecks its identity after opening.
func OpenCheckedRegular(path string, explain func(error) error, recheck func() (string, error)) (*os.File, os.FileInfo, error) {
	before, err := os.Stat(path)
	if err != nil {
		return nil, nil, explain(err)
	}
	if before.IsDir() {
		return nil, nil, fmt.Errorf("path is a directory, not a regular file")
	}
	if !before.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("only regular files can be read")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, explain(err)
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	if !st.Mode().IsRegular() {
		f.Close()
		return nil, nil, fmt.Errorf("only regular files can be read")
	}
	if !filemeta.SameFile(before, st) {
		f.Close()
		return nil, nil, filemeta.ErrChanged
	}
	rechecked, err := recheck()
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	after, err := os.Stat(rechecked)
	if err != nil || !filemeta.SameFile(st, after) {
		f.Close()
		return nil, nil, filemeta.ErrChanged
	}
	return f, st, nil
}
