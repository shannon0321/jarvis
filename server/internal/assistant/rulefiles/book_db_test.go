package rulefiles

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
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

// A book stored by a build that kept the texts: the migration leaves the one the files are written from, and each
// conversation is told of a change, or not, as it would have been.
func TestStoredTextsBecomeDigests(t *testing.T) {
	path, ctx := dbtest.Path(t), t.Context()
	database, err := db.Open(ctx, path, db.ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	digest := map[string]any{"notes_sha": assistantwire.InstructionSHA(before.Notes), "language": before.Language, "fixed": before.Fixed}
	if err := database.PutSetting(ctx, settingKey, []any{map[string]any{"machine": machine, "dir": dir, "kept": before, "sessions": map[string]any{
		"loaded":          map[string]any{"loaded": before},
		"digest":          map[string]any{"loaded_digests": digest},
		"told":            map[string]any{"loaded": before, "told": after},
		"digest and told": map[string]any{"loaded_digests": digest, "told": after},
		"only told":       map[string]any{"told": after},
		"loaded the new":  map[string]any{"loaded": after},
		"compacted":       map[string]any{"compacted": true},
		"new":             map[string]any{},
	}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(ctx, `DELETE FROM schema_migrations WHERE name LIKE '%_rule_book_digests.sql'`); err != nil {
		t.Fatal(err)
	}
	database.Close()
	if database, err = db.Open(ctx, path, db.ManagerSet); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(database.Close)
	var raw json.RawMessage
	if _, err := database.Setting(ctx, settingKey, &raw); err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(raw), before.Notes) != 1 || strings.Contains(string(raw), after.Notes) {
		t.Fatalf("texts left in the stored book: %s", raw)
	}
	l := &logs{}
	b := New(Dependencies{Store: func() Store { return database }, Logf: l.logf})
	for session, want := range map[string]bool{
		"loaded": true, "digest": true, "told": false, "digest and told": false, "only told": false, "loaded the new": false,
		"compacted": true, "new": true,
	} {
		if _, _, owed := b.Notice(ctx, machine, dir, session, after, false); owed != want {
			t.Errorf("%s: owed the change %v, want %v", session, owed, want)
		}
		if _, _, owed := b.Notice(ctx, machine, dir, session, before, false); owed != !want {
			t.Errorf("%s: owed the text before it %v, want %v", session, owed, !want)
		}
	}
	b.ContextLost(ctx, "told")
	if _, _, owed := b.Notice(ctx, machine, dir, "told", after, false); !owed {
		t.Error("a conversation that lost what it was told is not told again")
	}
	if len(l.rows) != 0 {
		t.Fatalf("the book reported: %v", l.rows)
	}
}
