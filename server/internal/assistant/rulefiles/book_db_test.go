package rulefiles

import (
	"context"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
)

// The store validates JSON input, including NUL characters inside strings.
func TestRestartKeepsHeldNotesAndLanguageThroughTheRealStore(t *testing.T) {
	url := dbtest.Path(t)
	ctx := context.Background()
	database, err := db.Open(ctx, url, db.ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(database.Close)
	l, gone := &logs{}, &ended{}
	fresh := func() *Book {
		return New(Dependencies{Store: func() Store { return database }, Alive: gone.alive, Logf: l.logf})
	}
	b := fresh()
	write(b, before)
	b.Notice(ctx, machine, dir, "c1", before, false)
	restarted := fresh()
	current := Values{Notes: after.Notes, Language: "Simplified Chinese", Fixed: true}
	if got := write(restarted, current); got != before {
		t.Fatalf("a restart must retain the running conversation's notes and language on disk: %+v", got)
	}
	if notice, _, owed := restarted.Notice(ctx, machine, dir, "c1", current, false); !owed ||
		!strings.Contains(notice, current.Notes) || !strings.Contains(notice, "Answer in Simplified Chinese.") {
		t.Fatalf("cached rules did not receive both settings: %v %q", owed, notice)
	}
	if len(l.rows) != 0 {
		t.Fatalf("the book reported: %v", l.rows)
	}
}
