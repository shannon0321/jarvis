package supervision

import (
	"context"
	"encoding/json"
	"testing"
)

func TestOwnSpecWriteIsNoNewsOnlyOnTopOfWhatTheSupervisorKnew(t *testing.T) {
	var c Control
	seen := 0
	c.OwnSpecWrite(seen, 1) // the supervisor's own first revision
	if c.SpecNews(1, seen) {
		t.Fatal("its own revision is news to the supervisor")
	}
	c.OwnSpecWrite(seen, 2) // and its next one
	if c.SpecNews(2, seen) || c.OwnSpecRev != 2 {
		t.Fatalf("its own revisions on top of its own: own %d", c.OwnSpecRev)
	}
	if !c.SpecNews(3, seen) { // someone else writes revision 3
		t.Fatal("another writer's revision is no news")
	}
	c.OwnSpecWrite(seen, 4) // the supervisor writes on top of the unread revision 3
	if !c.SpecNews(4, seen) || c.OwnSpecRev != 2 {
		t.Fatalf("an own revision swallowed an unread one: own %d", c.OwnSpecRev)
	}
	seen = 4 // it reads the specification
	if c.SpecNews(4, seen) {
		t.Fatal("a read revision is news")
	}
	c.OwnSpecWrite(seen, 5)
	if c.SpecNews(5, seen) || c.OwnSpecRev != 5 {
		t.Fatalf("its own revision after a read: own %d", c.OwnSpecRev)
	}
	raw, _ := json.Marshal(c)
	var back Control
	if err := json.Unmarshal(raw, &back); err != nil || back.OwnSpecRev != 5 {
		t.Fatalf("own revision not kept in the stored control: %s, %v", raw, err)
	}
	if raw, _ := json.Marshal(Control{}); string(raw) != "{}" {
		t.Fatalf("an empty control changed its stored shape: %s", raw)
	}
}

func TestNoteSpecWriteCountsOnlyTheSupervisorsOwnEdit(t *testing.T) {
	ctx := WithSpecEditor(context.Background(), "conv1")
	if SpecEditor(context.Background()) != "" || SpecEditor(WithSpecEditor(context.Background(), "")) != "" || SpecEditor(ctx) != "conv1" {
		t.Fatal("the spec editor is not carried as given")
	}
	var c Control
	if c.NoteSpecWrite(context.Background(), "conv1", 0, 1) || c.NoteSpecWrite(ctx, "box/lead", 0, 1) {
		t.Fatalf("an edit by nobody or by another writer counted as the supervisor's own: own %d", c.OwnSpecRev)
	}
	if !c.NoteSpecWrite(ctx, "conv1", 0, 1) || c.SpecNews(1, 0) {
		t.Fatalf("the supervisor's own edit is news: own %d", c.OwnSpecRev)
	}
	seen := 0
	if !ReadSpec(&seen, 3) || seen != 3 || ReadSpec(&seen, 2) || seen != 3 {
		t.Fatalf("read revision: %d", seen)
	}
	if got := SpecReader("box/lead", "box/lead", "lead"); got != "box/lead" {
		t.Fatalf("a supervisor Agent reads as %q", got)
	}
	if got := SpecReader("conv1", "box/conv1", "conv1"); got != "conv1" {
		t.Fatalf("a conversation reads as %q", got)
	}
}
