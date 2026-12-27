package assistant

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func conversationPair(f *fakeHub) {
	f.known["conv2"] = true
	f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Agent: "claude", Status: proto.StatusIdle},
		proto.Session{SessionID: "conv2", MachineID: "server", Assistant: true, Agent: "claude", Status: proto.StatusIdle})
}

// agent_send to an assistant conversation goes through the relay, wakes its receiver, tells it to answer with agent_send
// and carries the owner's message that started the sender's current turn.
func TestAgentSendToAConversationQuotesTheOwnersMessage(t *testing.T) {
	s, f := newQuietService(t)
	conversationPair(f)
	f.setItems(proto.Item{ID: "m1", ClientMsgID: "c1", Seq: 1, TS: time.Now().Add(-time.Minute), Role: "user", Kind: proto.KindText, Text: "please fix the login crash before Friday"})
	givenOwnerTurn(s, "conv2", "c1", "please fix the login crash before Friday", time.Now().Add(-time.Minute))
	out, err := s.sendConversation(context.Background(), "conv2", "conv1", "The owner wants the login crash fixed.")
	if err != nil || !strings.Contains(out, "Sent to") {
		t.Fatalf("%q, %v", out, err)
	}
	got := f.noticesTo("conv1")
	if len(got) != 1 {
		t.Fatalf("delivered %d messages: %q", len(got), got)
	}
	for _, want := range []string{"sent it with agent_send", "send it back to conv2 with agent_send", "please fix the login crash before Friday",
		"The owner wants the login crash fixed."} {
		if !strings.Contains(got[0], want) {
			t.Errorf("the relay lacks %q:\n%s", want, got[0])
		}
	}
	if strings.Contains(got[0], "conversation_send") {
		t.Errorf("the relay names conversation_send:\n%s", got[0])
	}
}

// With no owner message in the sender's turn there is nothing to quote: the message still goes.
func TestAgentSendToAConversationWithoutAnOwnerMessageSendsNoQuote(t *testing.T) {
	s, f := newQuietService(t)
	conversationPair(f)
	f.setItems(proto.Item{ID: "a1", Seq: 1, Role: "assistant", Kind: proto.KindText, Text: "Working on it."})
	res, err := runResult(t, s, "conv2", "agent_send", map[string]any{"session_id": "conv1", "text": "Status?"})
	if err != nil || !strings.Contains(resultText(res), "Sent to") {
		t.Fatalf("%q, %v", resultText(res), err)
	}
	assertAssignmentReceipt(t, res, "", "delivered")
	got := f.noticesTo("conv1")
	if len(got) != 1 || !strings.Contains(got[0], "Status?") || strings.Contains(got[0], `kind="owner-request"`) {
		t.Fatalf("delivered %q", got)
	}
}

// What makes no sense for a conversation is refused in one sentence, and nothing is sent.
func TestAgentSendToAConversationRefusesAgentArguments(t *testing.T) {
	s, f := newQuietService(t)
	conversationPair(f)
	for name, extra := range map[string]map[string]any{
		"task":           {"task": map[string]any{"title": "x"}},
		"interrupt":      {"interrupt": true},
		"context_policy": {"context_policy": map[string]any{"auto_compact_tokens": 120000}},
		"model":          {"model": "gpt-x"},
		"attachments":    {"attachments": []int{1}},
	} {
		args := map[string]any{"session_id": "conv1", "text": "hi"}
		for k, v := range extra {
			args[k] = v
		}
		_, err := runJSON(t, s, "conv2", "agent_send", args)
		if err == nil || !strings.Contains(err.Error(), "a conversation takes only text") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if n := f.sentTo("conv1"); n != 0 {
		t.Fatalf("%d messages went to the conversation", n)
	}
}
