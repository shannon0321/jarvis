package digestfmt

import (
	"strings"
	"sync"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

// A check_due notice the main conversation already read for a to-do, with the same note and the same recorded facts
// and nothing else in between, comes back as one line with a repeat count; a new note, a moved fact, another signal of
// the task, a failed send or a compaction ends the run and the next notice is whole again.
func TestRepeatedCheckDueCollapsesUntilSomethingChanges(t *testing.T) {
	t.Parallel()
	var m RuleMemory
	due := func(note, state string) prompts.SuperviseEntry {
		return prompts.SuperviseEntry{ID: "task", Title: "Ship it", Kind: "check_due", Detail: note,
			Facts: Facts(1, []managerstore.TodoCriterion{{Criterion: "build", State: state}}, nil)}
	}
	deliver := func(confirm bool, entries ...prompts.SuperviseEntry) []prompts.SuperviseEntry {
		t.Helper()
		d := m.Prepare("main", entries)
		if confirm {
			m.Confirm(d)
		}
		return entries
	}
	repeats := func(confirm bool, entries ...prompts.SuperviseEntry) int {
		t.Helper()
		return deliver(confirm, entries...)[0].Repeats
	}
	if got := repeats(true, due("rerun the probe", "pending")); got != 0 {
		t.Fatalf("first notice: Repeats %d", got)
	}
	if got := repeats(true, due("rerun the probe", "pending")); got != 1 {
		t.Fatalf("second identical notice: Repeats %d, want 1", got)
	}
	// A notice whose send failed (never confirmed) leaves the run where it was.
	if got := repeats(false, due("rerun the probe", "pending")); got != 2 {
		t.Fatalf("third identical notice: Repeats %d, want 2", got)
	}
	if got := repeats(true, due("rerun the probe", "pending")); got != 2 {
		t.Fatalf("resend after a failed delivery: Repeats %d, want 2", got)
	}
	if got := repeats(true, due("rerun the probe", "met")); got != 0 {
		t.Fatalf("a moved fact still collapsed: Repeats %d", got)
	}
	if got := repeats(true, due("check the deploy log", "met")); got != 0 {
		t.Fatalf("a new note still collapsed: Repeats %d", got)
	}
	if got := repeats(true, due("check the deploy log", "met")); got != 1 {
		t.Fatalf("a new run did not start: Repeats %d", got)
	}
	// Another signal of the task in the same batch keeps the notice whole, and its delivery ends the run.
	stop := prompts.SuperviseEntry{ID: "task", Kind: "worker_stopped", Session: "s1", Last: "done"}
	if got := deliver(true, due("check the deploy log", "met"), stop)[0].Repeats; got != 0 {
		t.Fatalf("collapsed beside another signal of the task: Repeats %d", got)
	}
	if got := repeats(true, due("check the deploy log", "met")); got != 0 {
		t.Fatalf("the run survived another signal: Repeats %d", got)
	}
	// Another to-do's run and another reader's are their own.
	other := due("check the deploy log", "met")
	other.ID = "other"
	if got := repeats(true, other); got != 0 {
		t.Fatalf("another to-do inherited the run: Repeats %d", got)
	}
	if d := m.Prepare("leader", []prompts.SuperviseEntry{due("check the deploy log", "met")}); d == nil {
		t.Fatal("no delivery")
	}
	if got := repeats(true, due("check the deploy log", "met")); got != 1 {
		t.Fatalf("a run of another reader leaked: Repeats %d, want 1", got)
	}
	m.Reset("main")
	if got := repeats(true, due("check the deploy log", "met")); got != 0 {
		t.Fatalf("compaction kept the run: Repeats %d", got)
	}
}

// Main reads a collapsed notice as one line, without its note or the unchanged facts; a supervisor Agent's message
// keeps both, since its own template knows nothing of the run.
func TestACollapsedCheckDueIsOneLineOnlyForMain(t *testing.T) {
	t.Parallel()
	var m RuleMemory
	entry := func() []prompts.SuperviseEntry {
		return []prompts.SuperviseEntry{{ID: "task", Title: "Ship it", Kind: "check_due", Detail: "NOTE_TEXT rerun the probe",
			Facts: Facts(1, []managerstore.TodoCriterion{{Criterion: "build", State: "pending"}}, nil)}}
	}
	for range 3 {
		m.Confirm(m.Prepare("main", entry()))
	}
	es := entry()
	m.Prepare("main", es)
	if es[0].Repeats != 3 {
		t.Fatalf("Repeats %d, want 3", es[0].Repeats)
	}
	main := prompts.RenderSupervise(prompts.Supervise{Entries: es})
	if !strings.Contains(main, "the check you set is due again, unchanged since the last 3 notices") ||
		strings.Contains(main, "NOTE_TEXT") || strings.Contains(main, "spec_rev=") {
		t.Fatalf("main's collapsed notice:\n%s", main)
	}
	full := prompts.RenderSupervise(prompts.Supervise{Entries: entry()})
	if len(main) >= len(full) || !strings.Contains(full, "NOTE_TEXT") {
		t.Fatalf("collapsed %d bytes, whole %d bytes:\n%s", len(main), len(full), full)
	}
	if leader := prompts.RenderWorkerSupervise(es); !strings.Contains(leader, "NOTE_TEXT") || strings.Contains(leader, "due again") {
		t.Fatalf("a supervisor Agent's notice lost its note:\n%s", leader)
	}
}

// Deliveries for many conversations prepared and confirmed at once keep each run consistent under the race detector.
func TestCheckStreaksAreSafeAcrossConcurrentDeliveries(t *testing.T) {
	t.Parallel()
	var m RuleMemory
	var wg sync.WaitGroup
	for _, session := range []string{"a", "b", "c", "d"} {
		wg.Go(func() {
			for range 50 {
				es := []prompts.SuperviseEntry{{ID: "task", Kind: "check_due", Detail: "same"}}
				m.Confirm(m.Prepare(session, es))
			}
		})
	}
	wg.Wait()
	for _, session := range []string{"a", "b", "c", "d"} {
		es := []prompts.SuperviseEntry{{ID: "task", Kind: "check_due", Detail: "same"}}
		m.Prepare(session, es)
		if es[0].Repeats != 50 {
			t.Fatalf("%s: Repeats %d, want 50", session, es[0].Repeats)
		}
	}
}
