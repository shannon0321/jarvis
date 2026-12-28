// Package dbpath resolves the two database files without loading service credentials.
package dbpath

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const (
	DirEnv  = "PERSONA_DATABASE_DIR"
	Hub     = "hub.sqlite"
	Manager = "manager.sqlite"
)

func Path(home, dir, name string) string {
	if dir == "" {
		dir = filepath.Join(home, "db")
	}
	return filepath.Join(dir, name)
}

// ErrMigrationRequired: starting would open an empty file and lose sight of what the old database held.
var ErrMigrationRequired = errors.New("the configuration names an old PostgreSQL database, which this version cannot import: restore the SQLite file from a backup")

// Resolve returns the database to open. A configuration that names an old
// PostgreSQL database (legacy) needs its SQLite file to be there already.
func Resolve(home, dir, name, legacy string) (string, error) {
	if dir != "" && !filepath.IsAbs(dir) {
		return "", errors.New("database directory must be absolute")
	}
	path := Path(home, dir, name)
	if legacy == "" {
		return path, nil
	}
	return RequireMigrated(path)
}

func RequireMigrated(path string) (string, error) {
	info, err := os.Stat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return "", fmt.Errorf("%s is missing: %w", path, ErrMigrationRequired)
	case err != nil:
		return "", err
	case !info.Mode().IsRegular() || info.Size() == 0:
		return "", fmt.Errorf("%s is not a populated SQLite file: %w", path, ErrMigrationRequired)
	default:
		return path, nil
	}
}
