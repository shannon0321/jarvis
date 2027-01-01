package tasks

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestTaskStartClaimsSerializeTakeoverAndRetry(t *testing.T) {
	t.Parallel()
	synctest.Test(t, testTaskStartClaimsSerializeTakeoverAndRetry)
}

func testTaskStartClaimsSerializeTakeoverAndRetry(t *testing.T) {
	domain := New(Dependencies{})
	retry, ok := domain.ClaimStart("task")
	if !ok {
		t.Fatal("the first start did not acquire the task")
	}
	if claimed, busy := domain.ClaimBinding("task"); claimed != nil || busy {
		t.Fatal("a takeover must wait for its retry")
	}
	domain.FinishStart("task", retry, proto.Session{SessionID: "agent"}, false)
	if session, uncertain, done := retry.Wait(time.Second); !done || uncertain || session.SessionID != "agent" {
		t.Fatalf("the retry published %+v, uncertain=%v, done=%v", session, uncertain, done)
	}

	binding, busy := domain.ClaimBinding("task")
	if binding == nil || busy {
		t.Fatal("the takeover could not acquire the released task")
	}
	if claimed, busy := domain.ClaimBinding("task"); claimed != nil || !busy {
		t.Fatal("the takeover did not exclude a second plan")
	}
	waiter, claimed := domain.ClaimStart("task")
	if claimed {
		t.Fatal("the takeover did not exclude a retry")
	}
	domain.FinishStart("task", binding, proto.Session{}, false)
	if session, uncertain, done := waiter.Wait(time.Second); !done || uncertain || session.SessionID != "" {
		t.Fatalf("the takeover released %+v, uncertain=%v, done=%v", session, uncertain, done)
	}
}

func TestTaskStartWaitPreservesUncertainOutcome(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		domain := New(Dependencies{})
		start, _ := domain.ClaimStart("task")
		waiter, claimed := domain.ClaimStart("task")
		if claimed || waiter != start {
			t.Fatal("the second caller did not join the first start")
		}
		if session, uncertain, done := waiter.Wait(time.Second); done || uncertain || session.SessionID != "" {
			t.Fatalf("the in-flight start returned %+v, uncertain=%v, done=%v", session, uncertain, done)
		}
		domain.FinishStart("task", start, proto.Session{}, true)
		domain.FinishStart("task", start, proto.Session{SessionID: "other"}, false)
		if session, uncertain, done := waiter.Wait(time.Second); !done || !uncertain || session.SessionID != "" {
			t.Fatalf("the uncertain start became %+v, uncertain=%v, done=%v", session, uncertain, done)
		}
	})
}

func TestStartAdmissionJoinsEffectsAndKeepsIndependentHolds(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var a StartAdmission
		if !a.BeginPass() {
			t.Fatal("initial pass was fenced")
		}
		a.Prepare()
		a.Prepare()
		a.Release()
		if a.BeginPass() || a.Seal() || !a.BeginEffect() {
			t.Fatal("a pending pass must be able to reserve its settlement")
		}
		a.Finish()
		if a.Seal() {
			t.Fatal("a linked effect is still running")
		}
		a.Release()
		if a.Paused() {
			t.Fatal("a withdrawn candidate left a hold")
		}
		done := make(chan struct{})
		go func() { a.Join(); close(done) }()
		synctest.Wait()
		if a.BeginPass() || a.BeginEffect() {
			t.Fatal("work entered during shutdown")
		}
		select {
		case <-done:
			t.Fatal("shutdown overtook settlement")
		default:
		}
		a.Finish()
		<-done
		if a.Load() != 0 {
			t.Fatal("settlement did not drain")
		}
	})
}
