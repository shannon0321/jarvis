package manager

import (
	"context"

	"github.com/shannon0321/jarvis/server/internal/assistant"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

func initializeDatabase(ctx context.Context, dir string, c *assistant.ManagerConfig) (string, error) {
	path, err := c.LocalDatabasePath(dir)
	if err != nil {
		return "", ConfigError{err}
	}
	store, err := managerstore.Open(ctx, path)
	if err != nil {
		return "", err
	}
	store.Close()
	return path, nil
}

func databaseLine(dir string, c *assistant.ManagerConfig) string {
	path, err := c.LocalDatabasePath(dir)
	if err != nil {
		return err.Error()
	}
	return path
}
