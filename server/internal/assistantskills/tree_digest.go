package assistantskills

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

func importTree(ctx context.Context, dir string) (string, error) {
	h := sha256.New()
	count, total := 0, int64(0)
	err := filepath.WalkDir(dir, func(at string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		count++
		if count > MaxImportEntries*MaxImportDepth+1 {
			return importErr("skill_undo_changed")
		}
		rel, _ := filepath.Rel(dir, at)
		info, err := d.Info()
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "%s\x00%d\x00", filepath.ToSlash(rel), info.Mode())
		if d.IsDir() {
			return nil
		}
		if !info.Mode().IsRegular() || info.Size() > MaxImportFile {
			return importErr("skill_undo_changed")
		}
		f, err := os.Open(at)
		if err != nil {
			return err
		}
		n, readErr := io.Copy(h, io.LimitReader(&importContextReader{ctx, f}, MaxImportFile+1))
		closeErr := f.Close()
		total += n
		if readErr != nil || closeErr != nil || n > MaxImportFile || total > MaxImportExpanded {
			return importErr("skill_undo_changed")
		}
		return nil
	})
	return hex.EncodeToString(h.Sum(nil)), err
}
