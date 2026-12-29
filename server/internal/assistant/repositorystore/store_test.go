package repositorystore

import (
	"context"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

func openExisting(t testing.TB, url string) *Store {
	t.Helper()
	database, err := db.Open(context.Background(), url, db.AllSets)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(database.Close)
	return New(managerstore.New(database))
}

func open(t testing.TB) *Store {
	t.Helper()
	return openExisting(t, dbtest.Path(t))
}
