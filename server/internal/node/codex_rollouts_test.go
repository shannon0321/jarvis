package node

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCodexPhysicalHomeSharesRolloutsAndInvalidation(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home, alias := filepath.Join(root, ".codex"), filepath.Join(root, "alias")
	const current = "11111111-1111-4111-8111-111111111111"
	const older = "22222222-2222-4222-8222-222222222222"
	now := time.Now()
	writeRollout(t, root, current, "/work", now, now)
	if err := os.Symlink(home, alias); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { codexPagedDBs.Forget(home) })
	pass := newListPass()
	if rolloutPathIn(alias, current, pass) == "" || rolloutPathIn(alias, older, pass) != "" {
		t.Fatal("unexpected paths before invalidation")
	}
	pass.paginatedThreadOf(codexSource{home: alias, thread: current})
	pass.paginatedThreadOf(codexSource{home: home, thread: current})
	if _, ok := pass.paginated[home]; !ok || len(pass.paginated) != 1 {
		t.Fatal("duplicate per-pass paginated inventory")
	}
	codexPaginatedThreads(alias)
	if !codexPagedDBs.Has(home) || codexPagedDBs.Has(alias) {
		t.Fatal("pagination used an alias")
	}
	writeRollout(t, root, older, "/older", now.AddDate(0, 0, -40), now)
	invalidateCodexPaginated(alias)
	if codexPagedDBs.Has(home) || codexPagedDBs.Has(alias) {
		t.Fatal("pagination survived invalidation")
	}
	if len(codexRolloutIndex.List(home)) != 2 || rolloutPathIn(alias, older, pass) == "" {
		t.Fatal("relist lost the historical rollout")
	}
}
