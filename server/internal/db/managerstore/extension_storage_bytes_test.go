package managerstore

import (
	"encoding/json"
	"github.com/shannon0321/jarvis/server/internal/db"
	"strings"
	"testing"
)

// storageBytesRows is how many of key's spaces there are, failing when one's stored state_bytes is not the encoded
// size of its state (what the budget summed before 0452).
func storageBytesRows(t *testing.T, d *Store, key string) int {
	t.Helper()
	var rows, wrong int
	if err := d.QueryRow(t.Context(), `SELECT count(*), count(*) FILTER (WHERE state_bytes IS DISTINCT FROM length(CAST(state AS BLOB)))
		FROM extension_storage_spaces WHERE extension_key=$1`, key).Scan(&rows, &wrong); err != nil {
		t.Fatal(err)
	}
	if wrong != 0 {
		t.Fatalf("%d of %d spaces of %s have a state_bytes that is not their encoded size", wrong, rows, key)
	}
	return rows
}

// Every way a space is written (created, updated, retained on uninstall, inserted raw, restored) leaves state_bytes at
// the encoded size, so the budget and the retained list read the same numbers as before.
func TestStorageBytesColumnTracksEveryWrite(t *testing.T) {
	d := open(t)
	row, scope := storageFixture(t, d, "fixture-storage-bytes")
	cleanupStorageFixture(t, d, row.ID)
	ctx := t.Context()
	if _, err := d.ExtensionStorage(ctx, scope, fixtureInitial(), fixtureStorageUpdate("created")); err != nil {
		t.Fatal(err)
	}
	if n := storageBytesRows(t, d, row.ID); n != 1 {
		t.Fatalf("%d spaces after the first write, want 1", n)
	}
	// Multi-byte text: the bound is on encoded bytes, not characters.
	longer := strings.Repeat("caf\u00e9 ", 2000)
	scope.Start = false
	if _, err := d.ExtensionStorage(ctx, scope, fixtureInitial(), fixtureStorageUpdate(longer)); err != nil {
		t.Fatal(err)
	}
	var stored int64
	if err := d.QueryRow(ctx, `SELECT state_bytes FROM extension_storage_spaces WHERE plugin=$1`, row.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if want, _ := json.Marshal(map[string]string{"value": longer}); stored < int64(len(want)) {
		t.Fatalf("state_bytes %d after an update, want at least %d", stored, len(want))
	}
	storageBytesRows(t, d, row.ID)
	if _, err := d.Exec(ctx, `UPDATE extension_storage_spaces SET state_bytes=1 WHERE plugin=$1`, row.ID); err == nil {
		t.Fatal("state_bytes was written directly")
	}

	if err := d.DeleteExtensionRecordRetainingData(ctx, row, true); err != nil {
		t.Fatal(err)
	}
	var retired string
	if err := d.QueryRow(ctx, `SELECT id FROM extension_storage_spaces WHERE retained AND extension_key=$1`, row.ID).Scan(&retired); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(ctx, `INSERT INTO extension_storage_spaces(id,extension_key,retained,retired_at,state) VALUES('fixture-storage-bytes-raw-retained',$1,true,persona_now(),'{"value":"caf\u00e9"}')`, row.ID); err != nil {
		t.Fatal(err)
	}
	if n := storageBytesRows(t, d, row.ID); n != 2 {
		t.Fatalf("%d spaces after retaining, want 2", n)
	}

	_, fresh := storageFixture(t, d, row.ID)
	fresh.Owner = true
	retained, err := d.RetainedExtensionStorage(ctx, fresh)
	if err != nil || len(retained) != 2 {
		t.Fatal(retained, err)
	}
	for _, r := range retained {
		var want int
		if err := d.QueryRow(ctx, `SELECT length(CAST(state AS BLOB)) FROM extension_storage_spaces WHERE id=$1`, r.ID).Scan(&want); err != nil {
			t.Fatal(err)
		}
		if r.Bytes != want {
			t.Fatalf("retained %s lists %d bytes, want %d", r.ID, r.Bytes, want)
		}
	}
	if err := d.RestoreExtensionStorage(ctx, fresh, retired, "fixture-bytes-request", "fixture-bytes-fingerprint", fixtureInitial(), fixtureStorageUpdate("restored")); err != nil {
		t.Fatal(err)
	}
	if n := storageBytesRows(t, d, row.ID); n != 2 {
		t.Fatalf("%d spaces after restoring, want 2", n)
	}

	// The budget sums the same number the old query did, over every space there is.
	var summed, encoded int64
	if err := d.QueryRow(ctx, `SELECT coalesce(sum(state_bytes),0), coalesce(sum(length(CAST(state AS BLOB))),0) FROM extension_storage_spaces`).Scan(&summed, &encoded); err != nil {
		t.Fatal(err)
	}
	if summed != encoded {
		t.Fatalf("budget sums %d bytes, the documents encode to %d", summed, encoded)
	}
}

// The 12 MiB document bound holds on state_bytes, for writes that do not go through ExtensionStorage too, and the
// constraint that converted each written document a second time is gone.
func TestStorageDocumentBoundChecksStateBytes(t *testing.T) {
	d := open(t)
	row, _ := storageFixture(t, d, "fixture-storage-bound")
	document := `{"value":"` + strings.Repeat("x", 67108865) + `"}`
	_, err := d.Exec(t.Context(), `INSERT INTO extension_storage_spaces(id,extension_key,retained,state) VALUES('too-large',$1,true,$2)`, row.ID, document)
	if !db.IsConstraintViolation(err) {
		t.Fatalf("oversized document: %v", err)
	}
}

// The budget query sums state_bytes and converts no document to text. The scan may still hand the aggregate whole rows
// (a physical target list), which passes each stored document's pointer along without reading it.
func TestStorageBudgetReadsNoDocument(t *testing.T) {
	if !strings.Contains(storageBudgetSQL, "sum(state_bytes)") || strings.Contains(storageBudgetSQL, "length(") {
		t.Fatalf("storage budget SQL reads document: %s", storageBudgetSQL)
	}
}

// 0452 fills state_bytes for the spaces a database already has.
