package supervision

import (
	"testing"
	"time"
)

func TestMergeSignalSliceDeduplicatesStaleCheckDuePerTodo(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	id := func(g Signal) string {
		if g.Session != "" {
			return g.Todo + "|" + g.Kind + "|" + g.Session
		}
		return g.Todo + "|" + g.Kind
	}
	idFn := func(g Signal) Signal { return g }
	ok := func(g Signal) bool { return ActiveSignal(g.Kind) }

	oldCheck := Signal{Todo: "todo_1", Kind: "check_due", Key: "k1", Epoch: 1, At: t0, Session: "s1", Detail: "old check"}
	newCheck := Signal{Todo: "todo_1", Kind: "check_due", Key: "k2", Epoch: 1, At: t0.Add(5 * time.Minute), Detail: "fresh check"}
	staleLowerEpoch := Signal{Todo: "todo_1", Kind: "check_due", Key: "k0", Epoch: 0, At: t0.Add(10 * time.Minute), Detail: "stale epoch"}
	otherTodo := Signal{Todo: "todo_2", Kind: "check_due", Key: "k3", Epoch: 1, At: t0.Add(time.Minute), Detail: "other task"}

	got := MergeSignalSlice([]Signal{oldCheck, otherTodo}, []Signal{newCheck, staleLowerEpoch}, idFn, idFn, ok, id)
	if len(got) != 2 {
		t.Fatalf("merged = %+v, want 2 deduplicated check_due signals", got)
	}
	if got[0].Todo != "todo_1" || got[0].Key != "k2" || got[0].Detail != "fresh check" {
		t.Fatalf("todo_1 check_due = %+v, want fresh k2", got[0])
	}
	if got[1].Todo != "todo_2" || got[1].Key != "k3" {
		t.Fatalf("todo_2 check_due = %+v, want k3", got[1])
	}

	// Merging an older held check_due after a fresher current check_due keeps the fresher one.
	reversed := MergeSignalSlice([]Signal{newCheck}, []Signal{oldCheck}, idFn, idFn, ok, id)
	if len(reversed) != 1 || reversed[0].Key != "k2" {
		t.Fatalf("older check_due overwrote fresher one: %+v", reversed)
	}
}

func TestARecipientKeepsItsLatestToldTime(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	told := KeepLatest(nil, "conv-main", at)
	told = KeepLatest(told, "conv-main", at.Add(-time.Minute))
	told = KeepLatest(told, "lead-a", at.Add(time.Minute))
	if !told["conv-main"].Equal(at) || !told["lead-a"].Equal(at.Add(time.Minute)) {
		t.Fatalf("told = %v", told)
	}
}
