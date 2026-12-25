package supervision

import (
	"sync"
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

func TestGateLeadersHoldsOnlyRoutineNewsAndSendsUrgentMidTurnAtOnce(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	ref := LeaderTarget{Machine: "box", Session: "sup-1"}
	const recheck = 15 * time.Second

	var q Queue[testQueuedSignal]
	var mu sync.Mutex
	q.Init()

	busy := true
	spaced := true
	waits := func(_ LeaderTarget, since time.Time) bool {
		if now.Sub(since) >= 10*time.Minute {
			return false
		}
		return busy || spaced
	}

	// 1. While supervisor is working, routine worker_stopped is held (no mid-turn barge).
	stop := testQueuedSignal{Todo: "todo_1", Kind: "worker_stopped", Key: "k1", Session: "w1", At: now.Add(-time.Minute)}
	lists := map[LeaderTarget][]testQueuedSignal{ref: {stop}}
	if out := q.GateLeaders([]LeaderTarget{ref}, lists, now, &mu, recheck, waits); len(out) != 0 {
		t.Fatalf("working supervisor was barged by routine worker_stopped: %v", out)
	}
	if len(q.Pending) != 1 || q.Pending[stop.QueueID()].BatchTo != "box/sup-1" {
		t.Fatalf("expected worker_stopped held in Pending, got %+v", q.Pending)
	}

	// 2. While supervisor is STILL working, a second routine check_due sees the earliest held since and also waits.
	check := testQueuedSignal{Todo: "todo_2", Kind: "check_due", Key: "k2", At: now.Add(-10 * time.Second)}
	var seenSince time.Time
	lists = map[LeaderTarget][]testQueuedSignal{ref: {check}}
	if out := q.GateLeaders([]LeaderTarget{ref}, lists, now, &mu, recheck, func(to LeaderTarget, since time.Time) bool {
		seenSince = since
		return waits(to, since)
	}); len(out) != 0 {
		t.Fatalf("working supervisor was barged by routine check_due: %v", out)
	}
	if !seenSince.Equal(stop.At) {
		t.Fatalf("expected since=%v from earliest held signal, got %v", stop.At, seenSince)
	}

	// 3. While supervisor is STILL working, urgent worker_fault goes AT ONCE (never waits) and takes held signals along.
	fault := testQueuedSignal{Todo: "todo_3", Kind: "worker_fault", Key: "k3", At: now}
	lists = map[LeaderTarget][]testQueuedSignal{ref: {fault}}
	out := q.GateLeaders([]LeaderTarget{ref}, lists, now, &mu, recheck, func(LeaderTarget, time.Time) bool {
		t.Fatal("urgent worker_fault must not consult waits")
		return true
	})
	if len(out) != 1 || len(lists[ref]) != 3 {
		t.Fatalf("expected mid-turn worker_fault to deliver immediately with both held routine signals: out=%v list=%+v", out, lists[ref])
	}
	if len(q.Pending) != 0 {
		t.Fatalf("expected Pending cleared after release, got %+v", q.Pending)
	}

	// 4. Supervisor is idle and inside 3m spacing with ONLY routine worker_stopped: stays held for batching.
	busy = false
	stop2 := testQueuedSignal{Todo: "todo_4", Kind: "worker_stopped", Key: "k4", Session: "w4", At: now}
	lists = map[LeaderTarget][]testQueuedSignal{ref: {stop2}}
	if out := q.GateLeaders([]LeaderTarget{ref}, lists, now.Add(time.Minute), &mu, recheck, waits); len(out) != 0 {
		t.Fatalf("routine worker_stopped skipped 3m spacing while idle: %v", out)
	}

	// 5. Urgent worker_input while idle within 3m spacing skips spacing and takes held worker_stopped along.
	input := testQueuedSignal{Todo: "todo_5", Kind: "worker_input", Report: "question", Key: "k5", At: now.Add(time.Minute)}
	lists = map[LeaderTarget][]testQueuedSignal{ref: {input}}
	out = q.GateLeaders([]LeaderTarget{ref}, lists, now.Add(time.Minute), &mu, recheck, waits)
	if len(out) != 1 || len(lists[ref]) != 2 {
		t.Fatalf("expected urgent worker_input to skip 3m spacing and carry held stop: out=%v list=%+v", out, lists[ref])
	}
}
