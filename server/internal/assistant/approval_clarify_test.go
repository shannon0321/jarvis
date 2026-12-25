package assistant

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	approvalops "github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type preparedTestResult struct {
	out approvalops.Outcome
	err error
}

func preparedTestConversation(ft *fleetTest) {
	sess := proto.Session{MachineID: "mac", SessionID: "s1", Assistant: true,
		Agent: "claude", Status: proto.StatusIdle, State: proto.StateIdle}
	ft.f.setSessions("mac", sess)
	ft.d.setSessions("mac", []proto.Session{sess})
	ft.f.mu.Lock()
	if ft.f.known == nil {
		ft.f.known = map[string]bool{}
	}
	ft.f.known["s1"] = true // the listed conversation also accepts resume_only delivery
	ft.f.mu.Unlock()
}

func startPreparedTest(t *testing.T, ft *fleetTest, id, replacement string, apply func(context.Context, proto.Resolution) (string, error)) <-chan preparedTestResult {
	t.Helper()
	if apply == nil {
		apply = func(context.Context, proto.Resolution) (string, error) { return "applied", nil }
	}
	ix := proto.Interaction{ID: id, MachineID: "mac", SessionID: "s1", Kind: proto.IxPermission,
		ToolName: "persona_settings", Summary: "Change the example setting", ExpiresAt: time.Now().Add(time.Hour)}
	done := make(chan preparedTestResult, 1)
	go func() {
		out, err := ft.s.waitPreparedCard(context.Background(), ix, approvalops.Operation{Replacement: replacement, Apply: apply})
		done <- preparedTestResult{out: out, err: err}
	}()
	ft.waitPending(1)
	t.Cleanup(func() {
		ft.s.fleet.mu.Lock()
		p := ft.s.fleet.interactions[id]
		ft.s.fleet.mu.Unlock()
		if p != nil {
			ft.s.endPrepared(p, "cancelled", "test cleanup")
		}
	})
	return done
}

func awaitPreparedTest(t *testing.T, done <-chan preparedTestResult) preparedTestResult {
	t.Helper()
	select {
	case got := <-done:
		return got
	case <-time.After(5 * time.Second):
		t.Fatal("the original prepared tool call did not return")
		return preparedTestResult{}
	}
}

func ownerQuestionSends(ft *fleetTest) []map[string]any {
	ft.f.mu.Lock()
	defer ft.f.mu.Unlock()
	out := make([]map[string]any, len(ft.f.sentOnce))
	copy(out, ft.f.sentOnce)
	return out
}

// enterWaitingWindow moves a pending prepared approval into its detached waiting window (journal-backed delivery).
func enterWaitingWindow(t *testing.T, ft *fleetTest, id string) {
	t.Helper()
	ft.s.fleet.mu.Lock()
	p := ft.s.fleet.interactions[id]
	ft.s.fleet.mu.Unlock()
	if p == nil || !ft.s.keepWaiting(p) {
		t.Fatalf("prepared approval %s did not enter waiting window", id)
	}
}

func waitApprovalResult(t *testing.T, ft *fleetTest, id string) string {
	t.Helper()
	return waitFakeApprovalResult(t, ft.f, id)
}

func waitFakeApprovalResult(t *testing.T, f *fakeHub, id string) string {
	t.Helper()
	var result string
	waitFor(t, "approval "+id+" terminal result", func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		var found []string
		for _, p := range f.sends {
			text, _ := p["text"].(string)
			if strings.Contains(text, "Approval "+id+" ") {
				found = append(found, text)
			}
		}
		if len(found) > 1 {
			t.Fatalf("approval %s delivered %d terminal results: %q", id, len(found), found)
		}
		if len(found) == 1 {
			result = found[0]
			return true
		}
		return false
	})
	return result
}

func TestPreparedApprovalDisablesClarifyAndAllowsOnce(t *testing.T) {
	ft := newFleetTestNoStore(t)
	preparedTestConversation(ft)
	var applies atomic.Int32
	done := startPreparedTest(t, ft, "ix_allow_once", "", func(_ context.Context, r proto.Resolution) (string, error) {
		if !r.UserAllowed() {
			t.Errorf("apply received a non-owner resolution: %+v", r)
		}
		applies.Add(1)
		return "setting applied", nil
	})
	cards := ft.waitPending(1)
	if len(cards) != 1 {
		t.Fatalf("prepared cards = %+v", cards)
	}
	allow := true
	if err := ft.s.resolve("ix_allow_once", proto.Resolution{Allow: &allow}); err != nil {
		t.Fatalf("allow: %v", err)
	}
	if err := ft.s.resolve("ix_allow_once", proto.Resolution{Allow: &allow}); err == nil {
		t.Fatal("a second Allow was accepted")
	}
	got := awaitPreparedTest(t, done)
	if got.err != nil || got.out.Clarifying || got.out.Text != "setting applied" {
		t.Fatalf("tool result = %+v, %v", got.out, got.err)
	}
	if applies.Load() != 1 {
		t.Fatalf("apply count = %d, want exactly one", applies.Load())
	}
	ft.waitPending(0)
}

func TestPreparedApprovalConcurrentAllowClaimsOnce(t *testing.T) {
	ft := newFleetTestNoStore(t)
	preparedTestConversation(ft)
	var applies atomic.Int32
	started := make(chan struct{})
	blocked := make(chan struct{})
	var unblock sync.Once
	release := func() { unblock.Do(func() { close(blocked) }) }
	defer release()
	done := startPreparedTest(t, ft, "ix_concurrent_allow", "", func(context.Context, proto.Resolution) (string, error) {
		if applies.Add(1) == 1 {
			close(started)
			<-blocked
		}
		return "setting applied", nil
	})
	ft.s.fleet.mu.Lock()
	p := ft.s.fleet.interactions["ix_concurrent_allow"]
	ft.s.fleet.mu.Unlock()
	allow := true
	first := make(chan error, 1)
	go func() {
		first <- ft.s.resolvePreparedAnswer(context.Background(), p, proto.Resolution{Allow: &allow}, false, nil)
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the first Allow did not start its apply")
	}
	second := make(chan error, 1)
	go func() {
		second <- ft.s.resolvePreparedAnswer(context.Background(), p, proto.Resolution{Allow: &allow}, false, nil)
	}()
	select {
	case err := <-second:
		if err == nil {
			t.Fatal("a concurrent second Allow was accepted")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a concurrent second Allow entered apply instead of losing the final claim")
	}
	if got := applies.Load(); got != 1 {
		t.Fatalf("apply count while the first Allow is in flight = %d, want one", got)
	}
	release()
	if err := <-first; err != nil {
		t.Fatalf("first Allow: %v", err)
	}
	awaitPreparedTest(t, done)
	if got := applies.Load(); got != 1 {
		t.Fatalf("final apply count = %d, want exactly one", got)
	}
}

func TestPreparedApprovalDenyDoesNothing(t *testing.T) {
	ft := newFleetTestNoStore(t)
	preparedTestConversation(ft)
	var applies atomic.Int32
	done := startPreparedTest(t, ft, "ix_deny", "", func(context.Context, proto.Resolution) (string, error) {
		applies.Add(1)
		return "unexpected", nil
	})
	deny := false
	if err := ft.s.resolve("ix_deny", proto.Resolution{Allow: &deny}); err != nil {
		t.Fatal(err)
	}
	got := awaitPreparedTest(t, done)
	if got.err != nil || applies.Load() != 0 || !strings.Contains(got.out.Text, "declined") {
		t.Fatalf("deny result = %+v, %v, applies=%d", got.out, got.err, applies.Load())
	}
}

func TestEquivalentApprovalReplacesPendingCard(t *testing.T) {
	ft := newFleetTestNoStore(t)
	preparedTestConversation(ft)
	var oldApplies, newApplies atomic.Int32
	oldDone := startPreparedTest(t, ft, "ix_old", "same-setting", func(context.Context, proto.Resolution) (string, error) {
		oldApplies.Add(1)
		return "old applied", nil
	})
	enterWaitingWindow(t, ft, "ix_old")
	awaitPreparedTest(t, oldDone)
	newDone := make(chan preparedTestResult, 1)
	go func() {
		out, err := ft.s.waitPreparedCard(context.Background(), proto.Interaction{ID: "ix_new", MachineID: "mac", SessionID: "s1",
			Kind: proto.IxPermission, ExpiresAt: time.Now().Add(time.Hour)}, approvalops.Operation{Replacement: "same-setting",
			Apply: func(context.Context, proto.Resolution) (string, error) { newApplies.Add(1); return "new applied", nil }})
		newDone <- preparedTestResult{out: out, err: err}
	}()
	waitFor(t, "ix_new replaces ix_old", func() bool {
		cards := ft.s.pendingInteractions()
		return len(cards) == 1 && cards[0].ID == "ix_new"
	})
	allow := true
	if err := ft.s.resolve("ix_old", proto.Resolution{Allow: &allow}); err == nil {
		t.Fatal("the replaced card still accepted Allow")
	}
	if err := ft.s.resolve("ix_new", proto.Resolution{Allow: &allow}); err != nil {
		t.Fatalf("the fresh card did not accept Allow: %v", err)
	}
	if got := awaitPreparedTest(t, newDone); got.err != nil || got.out.Text != "new applied" {
		t.Fatalf("fresh tool result = %+v, %v", got.out, got.err)
	}
	if got := waitApprovalResult(t, ft, "ix_old"); !strings.Contains(got, "replaced") || !strings.Contains(got, "ix_new") {
		t.Fatalf("replacement result = %q", got)
	}
	if oldApplies.Load() != 0 || newApplies.Load() != 1 {
		t.Fatalf("apply counts: old=%d new=%d", oldApplies.Load(), newApplies.Load())
	}
}

func TestPreparedApprovalRejectsAttributedAndRememberedAllow(t *testing.T) {
	for _, tc := range []struct {
		name string
		r    proto.Resolution
	}{
		{name: "assistant", r: proto.Resolution{AnsweredBy: proto.AnsweredByAssistant}},
		{name: "remembered", r: proto.Resolution{Remembered: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ft := newFleetTestNoStore(t)
			preparedTestConversation(ft)
			var applies atomic.Int32
			done := startPreparedTest(t, ft, "ix_attributed_"+tc.name, "", func(context.Context, proto.Resolution) (string, error) {
				applies.Add(1)
				return "unexpected", nil
			})
			allow := true
			tc.r.Allow = &allow
			ft.s.fleet.mu.Lock()
			p := ft.s.fleet.interactions["ix_attributed_"+tc.name]
			ft.s.fleet.mu.Unlock()
			err := ft.s.resolvePreparedAnswer(context.Background(), p, tc.r, false, nil)
			if tc.name == "remembered" {
				if err == nil || applies.Load() != 0 {
					t.Fatalf("remembered Allow: err=%v applies=%d", err, applies.Load())
				}
				deny := false
				if err := ft.s.resolve(p.ix.ID, proto.Resolution{Allow: &deny}); err != nil {
					t.Fatal(err)
				}
			} else {
				if err != nil || applies.Load() != 0 {
					t.Fatalf("attributed Allow: err=%v applies=%d", err, applies.Load())
				}
			}
			awaitPreparedTest(t, done)
			ft.waitPending(0)
		})
	}
}

func TestPreparedApprovalRestartReportsInterruptedApplyAsUncertain(t *testing.T) {
	ft := newFleetTest(t)
	preparedTestConversation(ft)
	if err := ft.s.approvalJournalStarted(context.Background(), proto.Interaction{ID: "ix_interrupted", MachineID: "mac", SessionID: "s1"}); err != nil {
		t.Fatal(err)
	}
	if err := ft.s.approvalJournalApplying(context.Background(), proto.Interaction{ID: "ix_interrupted", MachineID: "mac", SessionID: "s1"}); err != nil {
		t.Fatal(err)
	}
	ft.s.recoverApprovalJournals(context.Background())
	result := waitApprovalResult(t, ft, "ix_interrupted")
	if !strings.Contains(result, "uncertain") || strings.Contains(result, "cancelled without executing") {
		t.Fatalf("interrupted apply result = %q", result)
	}
}
