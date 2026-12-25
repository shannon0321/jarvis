//go:build !windows

package agyhost

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

func createLink(name, target string) error {
	dir := filepath.Dir(name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	err := os.Symlink(target, name)
	if err == nil {
		return nil
	}
	if !errors.Is(err, fs.ErrExist) {
		return err
	}
	info, err := os.Lstat(name)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return replaceSymlink(name, target)
		}
		return err
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		if current, err := os.Readlink(name); err == nil && current == target {
			return nil
		}
		return replaceSymlink(name, target)
	}
	if info.IsDir() {
		return fmt.Errorf("Antigravity private data has its own %s", filepath.Base(name))
	}
	return replaceSymlink(name, target)
}

func replaceSymlink(name, target string) error {
	dir := filepath.Dir(name)
	base := filepath.Base(name)
	for range 8 {
		var suffix [8]byte
		if _, err := rand.Read(suffix[:]); err != nil {
			return err
		}
		tmp := filepath.Join(dir, "."+base+".link-"+hex.EncodeToString(suffix[:]))
		if err := os.Symlink(target, tmp); err != nil {
			if errors.Is(err, fs.ErrExist) {
				continue
			}
			return err
		}
		if err := os.Rename(tmp, name); err != nil {
			_ = os.Remove(tmp)
			return err
		}
		return nil
	}
	return fmt.Errorf("replace Antigravity profile link %s: temporary path collision", name)
}
