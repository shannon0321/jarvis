package agents

import (
	"encoding/json"
	"maps"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestA2AUsesThePublicCodexSenderAcrossQueuedDelivery(t *testing.T) {
	t.Parallel()
	s, h, st, _, from, to := a2aFixture(t)
	const native = "10000000-0000-0000-0000-000000000001"
	const title = "Review the release"
	h.setSession(from.Ref.Machine, from.Ref.Session, func(row *proto.Session) {
		row.SourceThreadID, row.Title = native, title
	})
	h.offline[to.Machine] = true
	args := map[string]any{"session_id": to.Session, "text": "The checks passed."}
	sent := a2aSendOK(t, s, Ref{Machine: from.Ref.Machine, Session: native}, args)
	if sent.Delivery != "waiting" {
		t.Fatalf("message should be queued: %+v", sent)
	}
	if retry := a2aSendOK(t, s, from.Ref, args); retry.InputID != sent.InputID {
		t.Fatalf("retry under the public ID created a second message: %+v", retry)
	}
	id := strings.TrimPrefix(sent.InputID, proto.A2ADeliveryPrefix)
	stored := a2aReload(t, st, id)
	if stored.source() != from.Ref || stored.SourceTitle != title {
		t.Fatalf("stored sender: %+v, %q", stored.source(), stored.SourceTitle)
	}

	delete(h.sessions, from.Ref.Machine)
	h.offline[to.Machine] = false
	if err := s.ProcessMessage(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	sends := h.sends()
	if len(sends) != 1 {
		t.Fatalf("sent %d messages, want one", len(sends))
	}
	text := sends[0]["text"].(string)
	if !strings.Contains(text, `"conversation_id":"`+from.Ref.Session+`"`) || !strings.Contains(text, `"title":"`+title+`"`) || strings.Contains(text, native) {
		t.Fatalf("wrong sender in the peer message: %s", text)
	}
	source := sends[0]["message_source"].(map[string]any)
	if source["conversation_id"] != from.Ref.Session || source["title"] != title {
		t.Fatalf("wrong message source: %+v", source)
	}
}

func TestA2ARefusesAnAmbiguousNativeSender(t *testing.T) {
	t.Parallel()
	s, h, _, _, from, to := a2aFixture(t)
	const native = "10000000-0000-0000-0000-000000000001"
	h.sessions[from.Ref.Machine][0].SourceThreadID = native
	h.sessions[from.Ref.Machine] = append(h.sessions[from.Ref.Machine], proto.Session{
		SessionID: "another-profile", SourceThreadID: native,
	})
	if text, failed := a2aTool(t, s, Ref{from.Ref.Machine, native}, "a2a_send", map[string]any{"session_id": to.Session, "text": "Hello."}); !failed || !strings.Contains(text, "cannot identify your session") {
		t.Fatalf("ambiguous sender accepted: %q", text)
	}
	if sent := h.sends(); len(sent) != 0 {
		t.Fatalf("ambiguous sender reached the peer: %+v", sent)
	}
}

// For a while after the manager restarted a computer has not said what it runs. A call that finds no session there is
// told that it passes, whether the session is the caller's own, the one it writes to or the one it reads. Once the
// computer has said, a session it does not list is not found.
func TestA2ASaysAComputerHasNotListedItsSessionsYet(t *testing.T) {
	t.Parallel()
	s, h, _, _, from, to := a2aFixture(t)
	known := h.sessions
	calls := map[string]func() (string, bool){
		"a2a_create": func() (string, bool) {
			return a2aTool(t, s, from.Ref, "a2a_create", map[string]any{"prompt": "Check the build."})
		},
		"a2a_read": func() (string, bool) {
			return a2aTool(t, s, from.Ref, "a2a_read", map[string]any{"machine_id": to.Machine, "session_id": to.Session})
		},
		"a2a_send": func() (string, bool) {
			return a2aTool(t, s, from.Ref, "a2a_send", map[string]any{"session_id": to.Session, "text": "Hello."})
		},
		"a2a_send to a computer": func() (string, bool) {
			return a2aTool(t, s, from.Ref, "a2a_send", map[string]any{"machine_id": to.Machine, "session_id": to.Session, "text": "Hello."})
		},
	}
	for name, unknown := range map[string][]string{"a2a_create": {from.Ref.Machine}, "a2a_read": {to.Machine},
		"a2a_send": {from.Ref.Machine, to.Machine}, "a2a_send to a computer": {from.Ref.Machine, to.Machine}} {
		for _, machine := range unknown {
			h.sessions = maps.Clone(known)
			delete(h.sessions, machine)
			h.unlisted = map[string]bool{machine: true}
			if text, failed := calls[name](); !failed || text != errA2AUnlisted.Error() {
				t.Errorf("%s with %s unknown: %q, want %q", name, machine, text, errA2AUnlisted)
			}
			h.unlisted = nil
			if text, failed := calls[name](); !failed || text == errA2AUnlisted.Error() {
				t.Errorf("%s with the session gone from %s: %q, want it not found", name, machine, text)
			}
		}
	}
	if sent, started := h.sends(), h.started(); len(sent)+len(started) != 0 {
		t.Fatalf("sent %+v, started %+v", sent, started)
	}
}

// An Agent's address for a conversation its computer now lists under another id still names it (#14395): an
// Antigravity CLI conversation moved from its pane's row to its own, and the row listed names the pane's id among its
// aliases. a2a_send delivers to that row; an id no row names, or two rows do, is left as the Agent gave it.
func TestA2ASendFollowsAnIDTheConversationWentBy(t *testing.T) {
	t.Parallel()
	s, h, st, cfg, parent, to := a2aFixture(t)
	ctx := t.Context()
	const pane = "agy-w1-p1"
	h.sessions[to.Machine][0].SetAliases([]string{pane})

	for _, c := range []struct {
		name     string
		ref, out Ref
	}{
		{"listed under its own id", to, to},
		{"an id it went by", Ref{to.Machine, pane}, to},
		{"an id no row names", Ref{to.Machine, "agy-w1-p9"}, Ref{to.Machine, "agy-w1-p9"}},
		{"another computer's", Ref{parent.Ref.Machine, pane}, Ref{parent.Ref.Machine, pane}},
		{"a computer out of scope", Ref{"elsewhere", pane}, Ref{"elsewhere", pane}},
		{"no session", Ref{to.Machine, ""}, Ref{to.Machine, ""}},
	} {
		if got := s.a2aResolve(ctx, cfg, c.ref); got != c.out {
			t.Errorf("%s: %+v resolved to %+v, want %+v", c.name, c.ref, got, c.out)
		}
	}

	args, _ := json.Marshal(map[string]string{"machine_id": to.Machine, "session_id": pane, "text": "Run the checks."})
	out, err := s.a2aToolCall(ctx, st, cfg, parent, "a2a_send", args)
	if err != nil {
		t.Fatalf("a2a_send to an id the conversation went by: %v", err)
	}
	if sent := out.(a2aSent); sent.Ref != to {
		t.Fatalf("sent to %+v, want the row listed now %+v", sent.Ref, to)
	}
	// Without machine_id the id it went by names it too.
	args, _ = json.Marshal(map[string]string{"session_id": pane, "text": "Run the checks again."})
	if out, err := s.a2aToolCall(ctx, st, cfg, parent, "a2a_send", args); err != nil || out.(a2aSent).Ref != to {
		t.Fatalf("a2a_send to an id it went by, without machine_id: %+v, %v", out, err)
	}

	// A row listed under the id itself is the one meant, whatever another row names.
	h.sessions[to.Machine] = append(h.sessions[to.Machine], proto.Session{SessionID: pane, Status: proto.StatusIdle, Agent: "agy"})
	if got := s.a2aResolve(ctx, cfg, Ref{to.Machine, pane}); got.Session != pane {
		t.Fatalf("a listed id resolved to %+v", got)
	}
	// Two rows naming one id: neither is guessed.
	h.sessions[to.Machine] = h.sessions[to.Machine][:1]
	second := proto.Session{SessionID: "runtime.worker-0002", Status: proto.StatusIdle, Agent: "pi", SourceKind: "runtime",
		Capabilities: &proto.SessionCapabilities{Send: true, Read: true}}
	second.SetAliases([]string{pane})
	h.sessions[to.Machine] = append(h.sessions[to.Machine], second)
	if got := s.a2aResolve(ctx, cfg, Ref{to.Machine, pane}); got.Session != pane {
		t.Fatalf("an id two rows name resolved to %+v", got)
	}
}
