package assistant

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	approvalops "github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestConnectionNeedsNativeDecisionBeforeClaim(t *testing.T) {
	ft := newFleetTest(t)
	preparedTestConversation(ft)
	s := ft.s
	ctx := t.Context()
	ix := proto.Interaction{ID: "ix_native", SessionID: "s1", MachineID: "mac", Kind: proto.IxPermission, ToolName: proto.ConnectionTool, ExpiresAt: time.Now().Add(time.Minute),
		Connection: &proto.ConnectionApproval{Digest: strings.Repeat("a", 64), Manager: "assistant", Issuer: "local"}}
	var applied atomic.Int32
	op := approvalops.Operation{Apply: func(context.Context, proto.Resolution) (string, error) { applied.Add(1); return "", nil }}
	if _, ok := s.mainAutoAllow(ctx, ix); ok {
		t.Fatal("auto allow")
	}
	if _, err := s.waitPreparedCard(ctx, ix, op); err == nil {
		t.Fatal("ordinary prepared")
	}
	if _, err := s.askHub(ctx, ix); err == nil {
		t.Fatal("ordinary ask")
	}
	if err := s.presentConnection(ctx, ix, op); err != nil {
		t.Fatal(err)
	}
	yes := true
	r := proto.Resolution{Allow: &yes, Action: ix.Connection.Digest}
	if _, err := s.channelResolve(ctx, "remote", ix.ID, r, "press"); err == nil {
		t.Fatal("channel")
	}
	owner := devicewire.WithOwnerAnswer(ctx)
	proof := assistantwire.DeviceDecision{DeviceID: "owner", InteractionID: ix.ID, ManagerID: "assistant", Issuer: "local"}
	valid := assistantwire.WithDeviceDecision(owner, proof)
	for _, key := range []*string{&proof.DeviceID, &proof.InteractionID, &proof.ManagerID, &proof.Issuer} {
		saved := *key
		*key = ""
		if s.resolveApproved(assistantwire.WithDeviceDecision(owner, proof), ix.ID, r, nil) == nil {
			t.Fatal("incomplete admission")
		}
		*key = saved
	}
	if s.resolveApproved(owner, ix.ID, r, nil) == nil || s.resolve(ix.ID, r) == nil {
		t.Fatal("generic answer")
	}
	for _, bad := range []proto.Resolution{{Allow: &yes}, {Allow: &yes, Action: "changed"}, {Allow: &yes, Action: r.Action, Always: true}, {Allow: &yes, Action: r.Action, Remembered: true}, {Allow: &yes, Action: r.Action, AnsweredBy: "assistant"}} {
		if s.resolveApproved(valid, ix.ID, bad, nil) == nil {
			t.Fatal("mixed answer")
		}
	}
	if applied.Load() != 0 {
		t.Fatal("premature claim")
	}
	done := make(chan error, 2)
	for range 2 {
		go func() { done <- s.resolveApproved(valid, ix.ID, r, nil) }()
	}
	if a, b := <-done, <-done; (a == nil) == (b == nil) || applied.Load() != 1 {
		t.Fatalf("claims %v %v applications %d", a, b, applied.Load())
	}
}

// Only Main's persona_settings declares connections, and Main loads it up front (its floor, sessioncap); any other
// conversation's stays behind persona_call.
func TestConnectionDeclarationIsMainOnlyAndLoadsUpFrontForMain(t *testing.T) {
	s, _ := newQuietServiceOn(t, todoTestDB(t))
	for _, session := range []string{"conv1", "ordinary"} {
		found := false
		for _, tool := range s.sessionMCPTools(t.Context(), "server", session, true, false) {
			if tool.Name == "persona_settings" {
				found = true
				main := session == "conv1"
				if strings.Contains(tool.Description, "connections.a2a") != main || tool.DeferLoading == main || (tool.CoreRank != 0) != main {
					t.Fatalf("wrong settings profile for %s", session)
				}
			}
		}
		if !found {
			t.Fatal("settings missing")
		}
	}
}
