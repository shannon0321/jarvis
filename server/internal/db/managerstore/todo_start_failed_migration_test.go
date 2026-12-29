package managerstore

import (
	"context"
	"github.com/shannon0321/jarvis/server/internal/db"
	"testing"
	"time"
)

// A failed start an older build stored done opens again with the moment it failed; the owner's own close stays one.
func TestMigrationOpensTheFailedStartsStoredAsDone(t *testing.T) {
	d, ctx := open(t), context.Background()
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	for _, id := range []string{"failed", "done"} {
		if err := d.CreateTodo(ctx, TodoRow{ID: id, Title: "Deploy the panel", CreatedAt: at, UpdatedAt: at, DoneAt: &at}); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{
		`UPDATE todos SET start_error = 'machine offline' WHERE id = 'failed'`,
		`ALTER TABLE todos DROP COLUMN start_failed_at`,
		`DELETE FROM schema_migrations WHERE version = 20261224052855`,
	} {
		if _, err := d.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.MigrateFrom(ctx, db.Migrations()); err != nil {
		t.Fatal(err)
	}
	failed, err := d.GetTodo(ctx, "failed")
	if err != nil || failed.DoneAt != nil || failed.StartFailedAt == nil || !failed.StartFailedAt.Equal(at) || failed.StartError != "machine offline" {
		t.Fatalf("failed start = %+v, %v", failed, err)
	}
	done, err := d.GetTodo(ctx, "done")
	if err != nil || done.DoneAt == nil || !done.DoneAt.Equal(at) || done.StartFailedAt != nil {
		t.Fatalf("closed to-do = %+v, %v", done, err)
	}
}
