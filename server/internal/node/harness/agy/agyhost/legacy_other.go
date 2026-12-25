//go:build !linux

package agyhost

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"

	"github.com/shannon0321/jarvis/server/internal/osproc"
)

func stopLegacyHost(_ context.Context, _, _, dir string) error {
	var rec record
	if err := readJSON(filepath.Join(dir, "process.json"), &rec); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	if rec.PID <= 0 || !(osproc.ProcIdentity{Start: rec.Fingerprint}).StillIs(rec.PID) {
		return nil
	}
	return osproc.StopGroup(rec.PID, true)
}
