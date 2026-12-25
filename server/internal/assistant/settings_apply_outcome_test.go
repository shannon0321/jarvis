package assistant

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	approvalops "github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestSettingRebuildValidationFailureIsDefinitelyNotApplied(t *testing.T) {
	ft := newFleetTest(t)
	preparedTestConversation(ft)
	var builds, applies atomic.Int32
	done := make(chan struct {
		text string
		err  error
	}, 1)
	go func() {
		builds.Add(1)
		ix := proto.Interaction{ID: "ix_validate_fail", MachineID: "mac", SessionID: "s1", Kind: proto.IxPermission,
			ToolName: "persona_settings", Summary: "Notes: before → after", ExpiresAt: time.Now().Add(time.Hour)}
		out, err := ft.s.waitPreparedCard(context.Background(), ix, approvalops.Operation{
			Apply: func(context.Context, proto.Resolution) (string, error) {
				if builds.Add(1) == 2 {
					return "", fmt.Errorf("%w: the current value no longer validates", approvalops.ErrNotApplied)
				}
				applies.Add(1)
				return "unexpected", nil
			},
		})
		done <- struct {
			text string
			err  error
		}{out.Text, err}
	}()
	cards := ft.waitPending(1)
	allow := true
	if err := ft.s.resolve(cards[0].ID, proto.Resolution{Allow: &allow}); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-done:
		if got.err != nil || !strings.Contains(got.text, "Nothing was applied") || strings.Contains(got.text, "uncertain") {
			t.Fatalf("pre-apply validation outcome = %q, %v", got.text, got.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the validated setting approval did not finish")
	}
	if builds.Load() != 2 || applies.Load() != 0 {
		t.Fatalf("builds=%d applies=%d, want a rebuilt validation and no execution", builds.Load(), applies.Load())
	}
}

func TestPreparedApplyFailureRemainsUncertain(t *testing.T) {
	ft := newFleetTest(t)
	preparedTestConversation(ft)
	ft.f.mu.Lock()
	ft.f.known["s1"] = true
	ft.f.mu.Unlock()
	done := startPreparedTest(t, ft, "ix_apply_uncertain", "", func(context.Context, proto.Resolution) (string, error) {
		return "", errors.New("the write may have reached the disk")
	})
	enterWaitingWindow(t, ft, "ix_apply_uncertain")
	awaitPreparedTest(t, done)
	allow := true
	if err := ft.s.resolve("ix_apply_uncertain", proto.Resolution{Allow: &allow}); err != nil {
		t.Fatal(err)
	}
	result := waitApprovalResult(t, ft, "ix_apply_uncertain")
	if !strings.Contains(result, "uncertain") || !strings.Contains(result, "do not assume it applied or that nothing changed") {
		t.Fatalf("genuine apply failure was misreported: %q", result)
	}
}
