package prompts

import (
	"strings"
	"testing"
	"time"
)

// A recovered task line says what the task waits for, when its check is due with the note left for it, and how many of
// its criteria are met, so the conversation knows its next step without a todo_get per task.
func TestARecoveryTodoCarriesLiveSupervisionState(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 14, 9, 30, 0, 0, time.FixedZone("x", 8*3600))
	got := renderTestTodo(RecoveryTodo{ID: "todo_live", Title: "Stream the export", Stage: "working", State: "pending_review",
		DoneWhen: []string{"build passes", "probe answers", "docs updated"}, CriterionStates: []string{"met", "not_met", "pending"},
		OwnerWait: true, Escalated: true, NextCheck: &at, CheckNote: "  re-run the probe\nafter the deploy  "})
	for _, want := range []string{
		"stage=working · state=pending_review · waiting=owner · todo_get id=todo_live",
		"next_check: 2026-12-14T01:30:00Z · re-run the probe after the deploy",
		"done_when (3, 1 met, 1 not_met): build passes",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
	plain := renderTestTodo(RecoveryTodo{ID: "todo_plain", Stage: "working", DoneWhen: []string{"build passes"}, Escalated: true})
	if !strings.Contains(plain, "waiting=escalation") || strings.Contains(plain, "next_check") || strings.Contains(plain, " met") {
		t.Errorf("plain entry:\n%s", plain)
	}
	// The atomic line (state, waiting, check time) survives the smallest share; the note is clipped first.
	tight := RecoveryTodoEntry(RecoveryTodo{ID: "todo_live", Stage: "working", NextCheck: &at, OwnerWait: true,
		CheckNote: strings.Repeat("note ", 80)}).todo.fit(140)
	if !strings.Contains(tight, "waiting=owner") || !strings.Contains(tight, "next_check: 2026-12-14T01:30:00Z") || len(tight) > 140 {
		t.Errorf("tight entry (%d bytes):\n%s", len(tight), tight)
	}
}

// Pictures of recent turns are indexed after everything else fits: the index never crowds out a task, a decision or a
// quote, says once that the pictures are not carried, and stays within the budget.
func TestRecoveryIndexesPicturesOnlyWithLeftoverRoom(t *testing.T) {
	t.Parallel()
	data := CompactRecovery{ID: "checkpoint",
		Pins:   []RecoveryEntry{{Source: "session/box/main/item/q1 seq=9", Text: "QUOTE keep going"}},
		Images: []RecoveryEntry{{Source: "session/box/main/item/i1 seq=8", Text: "image/png 30x20 512 bytes"}, {Source: "session/box/main/item/i2 seq=4", Text: "image/jpeg"}}}
	got := RenderBoundedCompactRecovery(data, 6144)
	for _, want := range []string{"[owner image | session/box/main/item/i1 seq=8] image/png 30x20 512 bytes", "[owner image | session/box/main/item/i2 seq=4]",
		"Pictures from recent owner turns are not carried over", "QUOTE keep going"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
	if strings.Count(got, "not carried over") != 1 {
		t.Errorf("the note about pictures is repeated:\n%s", got)
	}
	none := RenderBoundedCompactRecovery(CompactRecovery{ID: "checkpoint", Pins: data.Pins}, 6144)
	if strings.Contains(none, "Pictures") {
		t.Errorf("a recovery without pictures mentions them:\n%s", none)
	}
	tight := RenderBoundedCompactRecovery(data, len(none))
	if len(tight) > len(none) || !strings.Contains(tight, "QUOTE keep going") || strings.Contains(tight, "owner image") {
		t.Errorf("the picture index crowded out a quote or the budget (%d of %d bytes):\n%s", len(tight), len(none), tight)
	}
}
