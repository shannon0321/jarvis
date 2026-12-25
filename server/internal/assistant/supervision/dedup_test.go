package supervision

import (
	"maps"
	"slices"
	"testing"
	"time"
)

func TestPruningKeepsOpenAndRecentlyClosedToDos(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	recently, long := now.Add(-time.Hour), now.Add(-DedupRetention)
	todos := map[string]*time.Time{"todo-open": nil, "todo-recent": &recently, "todo-old": &long}
	lookup := func(loaded bool) func(string) (*time.Time, bool, bool) {
		return func(id string) (*time.Time, bool, bool) {
			closed, ok := todos[id]
			return closed, ok, loaded
		}
	}
	history := func() map[string]Fingerprint {
		return map[string]Fingerprint{
			"open":       {Todo: "todo-open", At: now.Add(-48 * time.Hour)},
			"recent":     {Todo: "todo-recent", At: now.Add(-48 * time.Hour)},
			"old":        {Todo: "todo-old", At: now.Add(-48 * time.Hour)},
			"gone":       {Todo: "todo-gone", At: now.Add(-DedupRetention)},
			"gone-now":   {Todo: "todo-missing", At: now.Add(-time.Minute)},
			"permanent":  {Todo: "todo-gone", Permanent: true},
			"input-new":  {At: now.Add(-time.Minute)},
			"input-late": {At: now.Add(-30 * time.Minute)},
		}
	}
	h := history()
	PruneFingerprints(h, now, 30*time.Minute, DedupRetention, lookup(true))
	if got := slices.Sorted(maps.Keys(h)); !slices.Equal(got, []string{"gone-now", "input-new", "open", "permanent", "recent"}) {
		t.Fatalf("kept %v", got)
	}
	h = history()
	PruneFingerprints(h, now, 30*time.Minute, DedupRetention, lookup(false))
	if got := slices.Sorted(maps.Keys(h)); !slices.Equal(got, []string{"gone", "gone-now", "input-new", "old", "open", "permanent", "recent"}) {
		t.Fatalf("with the to-dos unread, kept %v", got)
	}
}

func TestTheFingerprintKeyIsTheSignalsSubject(t *testing.T) {
	t.Parallel()
	g := Signal{Todo: "todo-alpha", Kind: "worker_stopped", Machine: "box", Session: "w1", Key: "turn-a"}
	key, hash := FingerprintKey(g)
	if key != `["todo-alpha","worker_stopped","box","w1",""]` || hash != "turn-a" {
		t.Fatalf("key %s hash %s", key, hash)
	}
	g.SupervisorUp, g.To = true, "conv-main"
	if up, _ := FingerprintKey(g); up == key {
		t.Fatal("a report up shares the supervisor's fingerprint")
	}
	if ready, _ := FingerprintKey(Signal{Todo: "todo-alpha", Kind: "todo_ready", Session: "w1"}); ready != `["todo-alpha","todo_ready"]` {
		t.Fatalf("todo_ready key %s", ready)
	}
}
