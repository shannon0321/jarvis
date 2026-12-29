package hubstore

import (
	"context"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db"
)

// What managers handed the hub is recorded per manager, once, forgotten on request and after its time.
func TestHandOver(t *testing.T) {
	ctx := context.Background()
	d, err := Open(ctx, migratedDatabase(t, db.HubSet))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	first := func(manager, id string) bool {
		t.Helper()
		ok, err := d.HandOverFirst(ctx, manager, id, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !first("assistant", "ntf_1") || first("assistant", "ntf_1") {
		t.Fatal("ntf_1 twice")
	}
	if !first("desk", "ntf_1") {
		t.Fatal("another manager's ntf_1 taken for the assistant's")
	}
	if err := d.HandOverForget(ctx, "assistant", "ntf_1"); err != nil {
		t.Fatal(err)
	}
	if !first("assistant", "ntf_1") {
		t.Fatal("not forgotten")
	}
	if _, err := d.Exec(ctx, `UPDATE handed_over SET at = persona_shift(persona_now(),-7200)`); err != nil {
		t.Fatal(err)
	}
	if !first("desk", "ntf_1") {
		t.Fatal("not forgotten after its time")
	}
}
