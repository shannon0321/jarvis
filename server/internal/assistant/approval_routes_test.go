package assistant

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	approvalops "github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func startPreparedInteraction(t *testing.T, ft *fleetTest, ix proto.Interaction, op approvalops.Operation) <-chan preparedTestResult {
	t.Helper()
	if ix.ExpiresAt.IsZero() {
		ix.ExpiresAt = time.Now().Add(time.Hour)
	}
	if op.Apply == nil {
		op.Apply = func(context.Context, proto.Resolution) (string, error) { return "applied", nil }
	}
	done := make(chan preparedTestResult, 1)
	go func() {
		out, err := ft.s.waitPreparedCard(context.Background(), ix, op)
		done <- preparedTestResult{out: out, err: err}
	}()
	ft.waitPending(1)
	t.Cleanup(func() {
		ft.s.fleet.mu.Lock()
		p := ft.s.fleet.interactions[ix.ID]
		ft.s.fleet.mu.Unlock()
		if p != nil {
			ft.s.endPrepared(p, "cancelled", "test cleanup")
		}
	})
	return done
}

func TestChannelFieldCardStillCannotAllowInChannel(t *testing.T) {
	ft := newFleetTestNoStore(t)
	preparedTestConversation(ft)
	var applies atomic.Int32
	done := startPreparedInteraction(t, ft, proto.Interaction{ID: "ix_field_question", MachineID: "mac", SessionID: "s1",
		Kind: proto.IxPermission, Fields: []proto.Field{{Key: "password", Label: "Password"}}}, approvalops.Operation{Apply: func(context.Context, proto.Resolution) (string, error) {
		applies.Add(1)
		return "unexpected", nil
	}})
	ft.f.answerApp(AppInteractions, assistantwire.InteractionsOwnerAction, func(json.RawMessage) (any, error) {
		return map[string]any{}, nil
	})
	allow := true
	if _, err := ft.s.channelResolve(context.Background(), "examplechat", "ix_field_question", proto.Resolution{Allow: &allow,
		Values: map[string]string{"password": "channel-secret"}}, "oa_field_allow"); err == nil {
		t.Fatal("a field-bearing card accepted Allow in a channel")
	}
	if applies.Load() != 0 {
		t.Fatal("channel Allow executed a field-bearing operation")
	}
	deny := false
	if _, err := ft.s.channelResolve(context.Background(), "examplechat", "ix_field_question", proto.Resolution{Allow: &deny,
		Values: map[string]string{"password": "channel-secret"}}, "oa_field_deny"); err != nil {
		t.Fatal(err)
	}
	if applies.Load() != 0 {
		t.Fatal("channel Deny executed the field operation")
	}
	awaitPreparedTest(t, done)
}
