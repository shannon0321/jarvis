package backup

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	defaultRetention = 7
	maxRetention     = 50
	backupPrefix     = "sqlite-"
	backupSuffix     = ".tar"
	backupStamp      = "20060102T150405.000000000Z"
)

func rotateSQLiteBackups(directory string, retain int) error {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return err
	}
	var managed []string
	for _, entry := range entries {
		name := entry.Name()
		if !entry.Type().IsRegular() || !strings.HasPrefix(name, backupPrefix) || !strings.HasSuffix(name, backupSuffix) {
			continue
		}
		if _, err := time.Parse(backupStamp, strings.TrimSuffix(strings.TrimPrefix(name, backupPrefix), backupSuffix)); err != nil {
			continue
		}
		path := filepath.Join(directory, name)
		if manifest, _, err := readBundleManifest(path); err == nil && manifest.Format == formatVersion {
			managed = append(managed, path)
		}
	}
	var failures error
	for i := 0; i < len(managed)-retain; i++ {
		failures = errors.Join(failures, os.Remove(managed[i]))
	}
	return failures
}
