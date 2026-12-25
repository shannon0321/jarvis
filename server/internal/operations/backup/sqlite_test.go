package backup

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/dbpath"
	"github.com/shannon0321/jarvis/server/internal/secretkey"
)

func TestSQLiteOnlineBackupVerifiesRestoresAndRotates(t *testing.T) {
	home := t.TempDir()
	ctx := t.Context()
	writeFixtureFile(t, filepath.Join(home, "hub.json"), []byte(`{"token":"fixture"}`))
	writeFixtureFile(t, filepath.Join(home, "managers", "assistant", "manager.json"), []byte(`{"id":"assistant"}`))
	writeFixtureFile(t, filepath.Join(home, "managers", "assistant", "secret.key"), bytes.Repeat([]byte{7}, secretkey.Size))
	legacy := filepath.Join(home, "backups", "postgres.backup")
	writeFixtureFile(t, legacy, []byte("legacy snapshot"))
	legacyManagedName := filepath.Join(home, "backups", "sqlite", "sqlite-20200102T030405.000000000Z.tar")
	writeFixtureFile(t, legacyManagedName, []byte("legacy snapshot"))

	type fixtureDB struct {
		file string
		sets db.Sets
	}
	databases := []fixtureDB{{dbpath.Hub, db.HubSet}, {dbpath.Manager, db.ManagerSet}}
	for _, item := range databases {
		path := dbpath.Path(home, "", item.file)
		store, err := db.Open(ctx, path, item.sets)
		if err != nil {
			fatal(t, err)
		}
		t.Cleanup(store.Close)
		if err := store.PutSetting(ctx, "backup-fixture", map[string]string{"file": item.file}); err != nil {
			fatal(t, err)
		}
		release, err := dbpath.LockWriter(path)
		if err != nil {
			fatal(t, err)
		}
		t.Cleanup(release)
	}

	operator := NewOperator()
	stamp := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	operator.now = func() time.Time { return stamp }
	first, err := operator.Create(ctx, Options{Home: home, Retain: 1})
	if err != nil || !first.Verified {
		fatalf(t, "snapshot during active writer leases: %+v %v", first, err)
	}
	stamp = stamp.Add(time.Nanosecond)
	second, err := operator.Create(ctx, Options{Home: home, Retain: 1})
	if err != nil || !second.Verified {
		fatalf(t, "second snapshot: %+v %v", second, err)
	}
	if _, err := os.Stat(first.Bundle); !os.IsNotExist(err) {
		fatalf(t, "retention did not remove expired SQLite bundle: %v", err)
	}
	for _, path := range []string{legacy, legacyManagedName} {
		if b, err := os.ReadFile(path); err != nil || string(b) != "legacy snapshot" {
			fatalf(t, "legacy snapshot was modified: %v", err)
		}
	}
	if checked, err := operator.Verify(ctx, Options{Bundle: second.Bundle, Home: t.TempDir()}); err != nil || !checked.Verified {
		fatalf(t, "offline verification: %+v %v", checked, err)
	}
	if _, err := operator.Restore(ctx, Options{Bundle: second.Bundle, Home: home, WritesQuiesced: true}); err == nil {
		fatal(t, "restore accepted active runtime writers")
	}

	target := t.TempDir()
	restored, err := operator.Restore(ctx, Options{Bundle: second.Bundle, Home: target, WritesQuiesced: true})
	if err != nil || !restored.Verified || !restored.Restored {
		fatalf(t, "restore: %+v %v", restored, err)
	}
	for _, item := range databases {
		store, err := db.AttachReadOnly(ctx, dbpath.Path(target, "", item.file), item.sets)
		if err != nil {
			fatal(t, err)
		}
		t.Cleanup(store.Close)
		var value map[string]string
		if ok, err := store.Setting(ctx, "backup-fixture", &value); err != nil || !ok || value["file"] != item.file {
			fatalf(t, "restored %s setting: %v %v", item.file, value, err)
		}
	}
}
