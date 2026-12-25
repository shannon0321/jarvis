package profile

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/shannon0321/jarvis/server/internal/filemeta"
)

// CopyConversation copies transcript <from>/<id>.jsonl and its directory <from>/<id> (subagents, tool results), when
// there, into project directory to. The transcript is written last and replaced whole (a temporary file renamed), so a
// copy that fails half way leaves no newer transcript there to resume.
func CopyConversation(from, to, id string) error {
	if id == "" || filepath.Base(id) != id || id == "." || id == ".." {
		return fs.ErrInvalid
	}
	if err := os.MkdirAll(to, 0o700); err != nil {
		return err
	}
	dir := filepath.Join(from, id)
	if info, err := os.Stat(dir); err == nil && info.IsDir() {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(from, path)
			if err != nil {
				return err
			}
			target := filepath.Join(to, rel)
			switch {
			case d.IsDir():
				return os.MkdirAll(target, 0o700)
			case d.Type().IsRegular():
				return filemeta.CopyPrivate(path, target)
			}
			return nil // a link or special file: not Claude Code's
		})
		if err != nil {
			return err
		}
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	src, err := os.Open(filepath.Join(from, id+".jsonl"))
	if err != nil {
		return err
	}
	defer src.Close()
	tmp, err := os.CreateTemp(to, "."+id+".jsonl.*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // nothing once renamed
	if _, err := io.Copy(tmp, src); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(to, id+".jsonl"))
}
