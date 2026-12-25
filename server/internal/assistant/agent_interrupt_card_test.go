package assistant

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// An interrupt of an Agent stuck on a permission card denies the card, stops the turn and delivers the new
// instruction. The node holds the card until the answer reaches it, so the first stop is still refused.
func TestAgentInterruptDeniesThePermissionCardInItsWayAndDelivers(t *testing.T) {
	old := interruptSettleEvery
	interruptSettleEvery = time.Millisecond
	t.Cleanup(func() { interruptSettleEvery = old })
	s, f := newQuietService(t)
	f.setSessions("box", proto.Session{SessionID: "s1abcdef", MachineID: "box", Agent: "claude", Status: proto.StatusBlocked, PendingInteractions: 1})
	answered := make(chan proto.Resolution, 1)
	s.fleet.mu.Lock()
	s.ixMapLocked()["ix_perm"] = &pending{done: answered, ix: proto.Interaction{ID: "ix_perm", Kind: proto.IxPermission, MachineID: "box",
		SessionID: "s1abcdef", Agent: "claude", ToolName: "Bash", CreatedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)}}
	s.fleet.mu.Unlock()
	stops := 0
	f.answerNode("session.interrupt", func(string, json.RawMessage) (any, error) {
		if stops++; stops == 1 {
			return nil, &rpc.Error{Code: proto.CodeInteractionPending, Data: json.RawMessage(`{"delivered":"none"}`)}
		}
		return map[string]any{"settled": true}, nil
	})

	res, err := runJSON(t, s, "conv1", "agent_send", map[string]any{"session_id": "s1abcdef", "interrupt": true, "text": "Run the unit tests instead."})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-answered:
		if r.Allow == nil || *r.Allow || r.Always || r.AnsweredBy != proto.AnsweredByAssistant {
			t.Fatalf("the card was answered %+v, want a denial", r)
		}
	default:
		t.Fatal("the card was left up")
	}
	if _, ok := s.pendingIx("ix_perm"); ok || stops != 2 {
		t.Fatalf("card still pending %v after %d stops", ok, stops)
	}
	if sent := sentToAgent(f); len(sent) != 1 || sent[0] != "Run the unit tests instead." {
		t.Fatalf("sent %q", sent)
	}
	for _, want := range []string{"Stopped", "Pending requests denied: 1."} {
		if !strings.Contains(res, want) {
			t.Errorf("result lacks %q: %s", want, res)
		}
	}
	if strings.Contains(res, "until the owner answers") {
		t.Fatalf("still queued behind the card: %s", res)
	}
}
