package agyhost

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// legacyFiles are the endpoint records of the language-server hosts that
// earlier nodes ran as detached services.
var legacyFiles = []string{"agy-ls.json", "csrf", "input", "process.json"}

// RetireLanguageServers stops the language-server hosts earlier nodes left
// running and removes their endpoint records. Conversations stay on disk and
// resume through the Agent Client Protocol.
func (m *Manager) RetireLanguageServers(ctx context.Context) error {
	return retireLanguageServers(ctx, m.config.Root, stopLegacyHost)
}

func retireLanguageServers(ctx context.Context, root string, stop func(ctx context.Context, root, id, dir string) error) error {
	entries, err := os.ReadDir(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var failures []error
	for _, entry := range entries {
		id := entry.Name()
		dir := filepath.Join(root, id)
		if !entry.IsDir() || !hostID.MatchString(id) || !hasLegacyRecord(dir) {
			continue
		}
		if err := stop(ctx, root, id, dir); err != nil {
			failures = append(failures, err)
			continue
		}
		for _, name := range legacyFiles {
			if err := os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				failures = append(failures, err)
			}
		}
	}
	return errors.Join(failures...)
}

func hasLegacyRecord(dir string) bool {
	for _, name := range []string{"agy-ls.json", "process.json"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			return true
		}
	}
	return false
}
