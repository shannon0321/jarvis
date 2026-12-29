package managerstore

import (
	"github.com/shannon0321/jarvis/server/internal/db"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

func TestA2AUpgradePreservesLegacyRowsAndFencesOrphans(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "manager.sqlite")
	store, err := func() (*Store, error) { r, e := db.OpenRaw(ctx, path, db.ManagerSet); return New(r), e }()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	older := fstest.MapFS{}
	names, err := fs.Glob(db.Migrations(), "migrations/manager/*.sql")
	if err != nil {
		t.Fatal(err)
	}

	for _, name := range names {
		if strings.HasSuffix(name, "_a2a_connection_control.sql") {
			break
		}
		data, err := fs.ReadFile(db.Migrations(), name)
		if err != nil {
			t.Fatal(err)
		}
		older[name] = &fstest.MapFile{Data: data}
	}
	if err := store.MigrateFrom(ctx, older); err != nil {
		t.Fatal(err)
	}
	const legacyInsert = `INSERT INTO a2a_peers(id,name,endpoint_url,binding) VALUES ($1,'Runner','','reverse-pull-lease')`
	if _, err := store.Exec(ctx, legacyInsert, "lab"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Exec(ctx, `INSERT INTO external_a2a_tasks(id,idempotency_key,peer_id,intent,state,binding)
 VALUES ('xa2a_existing','key','lab','custom','pending','reverse-pull-lease'),
 ('xa2a_past','old','retired','custom','completed','persona-push-v1')`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Exec(ctx, `INSERT INTO a2a_peer_credentials(peer_id,scheme_id,kind,interface_origin)
 VALUES ('orphan','key','api_key','https://agent.example.com')`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := store.MigrateFrom(ctx, db.Migrations()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.Exec(ctx, legacyInsert, "older-writer"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"lab", "older-writer"} {
		p, found, err := store.A2APeer(ctx, id)
		if err != nil || !found || p.ConfigVersion != 1 || p.IdentityGeneration != 1 || p.Name != "Runner" {
			t.Fatalf("%s: %+v %v", id, p, err)
		}
	}
	if err := store.PeerA2ATransaction(ctx, func(tx *PeerA2ATx) error {
		for _, id := range []string{"retired", "orphan"} {
			a, err := tx.Identity(id, 1)
			if err != nil {
				return err
			}
			if a.RevokedAt == nil {
				t.Errorf("orphaned %s was made available for reuse", id)
			}
		}
		task, ok, err := tx.Task("xa2a_existing")
		if err != nil {
			return err
		}
		if !ok || task.IdentityGeneration != 1 || task.State != "pending" {
			t.Error("existing work was lost")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
