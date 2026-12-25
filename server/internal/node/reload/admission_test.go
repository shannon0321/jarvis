package reload

import (
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestResidentDrainReportsNonTransferableWorkAndReopensAdmission(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var a Admission
		start := time.Now()
		err := a.Prepare(t.Context(), true, func() string { return "session claude-fixture" })
		if err == nil || !strings.Contains(err.Error(), `held_by="session claude-fixture"`) || time.Since(start) != DrainLimit {
			t.Fatalf("drain after %s: %v", time.Since(start), err)
		}
		if err := a.EnterHeadless(); err != nil {
			t.Fatalf("the surviving process stopped admitting work: %v", err)
		}
	})
}

func TestDeferredGateCanRetryOnTheNextIdleBoundary(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var a Admission
		blocker := "active-companion"
		read := func() string { return blocker }
		if err := a.Prepare(t.Context(), true, read); !errors.Is(err, ErrDeferred) {
			t.Fatalf("busy drain returned %v", err)
		}
		leave, err := a.Enter()
		if err != nil {
			t.Fatal(err)
		}
		if a.TryPause(read) {
			t.Fatal("blocked companion allowed replacement")
		}
		blocker = ""
		if a.TryPause(read) {
			t.Fatal("active RPC allowed replacement")
		}
		leave()
		if !a.TryPause(read) {
			t.Fatal("deferred replacement missed the next idle boundary")
		}
	})
}

func TestActivityBetweenSnapshotAndPauseInvalidatesIt(t *testing.T) {
	var a Admission
	raced := func() string {
		leave, err := a.Enter()
		if err != nil {
			t.Fatal(err)
		}
		leave()
		return ""
	}
	if a.TryPause(raced) {
		t.Fatal("activity during the idle snapshot did not fence the switch")
	}
}
