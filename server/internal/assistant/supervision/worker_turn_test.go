package supervision

import (
	"testing"
	"time"
)

func TestWorkerTurnKeySeparatesOpenStretchesAndMatchesClosedTurn(t *testing.T) {
	t.Parallel()
	created := time.Date(2026, 12, 3, 5, 10, 0, 0, time.UTC)
	t1 := time.Date(2026, 12, 3, 5, 20, 13, 0, time.UTC)
	t2 := time.Date(2026, 12, 3, 5, 27, 14, 0, time.UTC)

	k1 := WorkerTurnKey("t0", true, t1, created, true)
	k2 := WorkerTurnKey("t0", true, t2, created, true)
	if k1 == k2 || k1 == "t0" {
		t.Fatalf("open stretches collided: k1=%q k2=%q", k1, k2)
	}
	if closed := WorkerTurnKey("t0", false, t2, created, true); closed != "t0" {
		t.Fatalf("closed turn key = %q, want t0", closed)
	}
	if SameWorkerTurn(k1, k2) {
		t.Fatalf("distinct reactive stretches must not match: k1=%q k2=%q", k1, k2)
	}
	if SameWorkerTurn(EarlyReportKey(k1, t1.Add(time.Minute)), k2) {
		t.Fatalf("old early-report key from stretch 1 must not match stretch 2")
	}
	if !SameNativeTurn(k1, k2) || !SameNativeTurn(k1, "t0") || SameNativeTurn(k1, WorkerTurnKey("t1", true, t1, t1, true)) || SameNativeTurn("", "") {
		t.Fatal("a worker's own turn is the same in every stretch, and another turn in none")
	}
	if !SameWorkerTurn(k2, "t0") || !SameWorkerTurn(EarlyReportKey(k2, t2.Add(time.Minute)), k2) || !SameWorkerTurn("t0", "t0") {
		t.Fatalf("SameWorkerTurn failed for matching turn/legacy bare TurnID")
	}
	if EarlyReportKey(k2, t2.Add(time.Minute)) == k2 {
		t.Fatal("EarlyReportKey collided with settled key")
	}
	if !MatchWorkerTurn(k2, "t0", t2, t2.Add(time.Minute)) {
		t.Fatal("current open stretch did not match")
	}
	if MatchWorkerTurn(k1, "t0", t2, t1.Add(time.Minute)) {
		t.Fatal("stale open stretch matched newer stretch")
	}
	if !MatchWorkerTurn("t0", "t0", t2, t2) {
		t.Fatal("legacy bare TurnID signal did not remain readable")
	}
	reviewID := "review@" + t2.Format(time.RFC3339Nano)
	if !MatchWorkerTurn(reviewID, reviewID, t2, t2) {
		t.Fatalf("native TurnID containing @timestamp failed to match itself: %q", reviewID)
	}
	if _, _, ok := DoneReportWake(k2, k1, t1, false, false); ok {
		t.Fatal("stale stretch 1 report woke stretch 2")
	}
	if key, early, ok := DoneReportWake(k2, k2, t2, false, true); !ok || !early || key == k2 {
		t.Fatalf("working done-report wake = (%q, %v, %v)", key, early, ok)
	}
	if _, _, ok := DoneReportWake(k2, k2, t2, true, true); ok {
		t.Fatal("settled done-report woke while children were still running")
	}
	if key, early, ok := DoneReportWake(k2, k2, t2, true, false); !ok || early || key != k2 {
		t.Fatalf("settled done-report fallback = (%q, %v, %v)", key, early, ok)
	}
}

func TestCanCancelCheckPreservesNewerDeadlineAndConsumesExactDueCheck(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 12, 3, 5, 16, 52, 0, time.UTC)
	due := base.Add(8 * time.Minute)
	dueKey := CheckKey(due)

	if !CanCancelCheck("check_due", dueKey, &due, due.Add(5*time.Second), due.Add(time.Second)) {
		t.Fatal("exact check_due was not consumed after unrelated UpdatedAt bump")
	}
	newer := due.Add(5 * time.Minute)
	if CanCancelCheck("check_due", dueKey, &newer, due.Add(2*time.Second), due.Add(time.Second)) {
		t.Fatal("stale check_due cancelled a replaced deadline")
	}
	if !CanCancelCheck("worker_stopped", "t0", &due, base, base.Add(2*time.Minute)) {
		t.Fatal("older NextCheckAt was not consumed by delivered worker_stopped")
	}
	if CanCancelCheck("worker_stopped", "t0", &newer, base.Add(3*time.Minute), base.Add(2*time.Minute)) {
		t.Fatal("newer NextCheckAt reflected by ledger UpdatedAt was cancelled")
	}
}
