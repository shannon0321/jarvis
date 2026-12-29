package hub

import (
	"context"

	"github.com/shannon0321/jarvis/server/internal/db/hubstore"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// database initializes the hub's SQLite database on a fresh installation.
func (e *setupEnv) database(ctx context.Context, cfg *setupConfig) error {
	path, err := cfg.databasePath()
	if err == nil {
		err = e.initDB(ctx, path)
	}
	if err != nil {
		return e.fail("database", i18n.T(e.l, "hub-setup.db_connect_failed", i18n.Args{"error": err.Error()}), "")
	}
	e.report("database", true, i18n.T(e.l, "hub-setup.db_ready"), "")
	return nil
}

func initHubDB(ctx context.Context, path string) error {
	store, err := hubstore.Open(ctx, path)
	if err != nil {
		return err
	}
	store.Close()
	return nil
}
