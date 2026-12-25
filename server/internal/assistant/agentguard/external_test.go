package agentguard

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Every outside source is treated alike: a found history Persona can neither send to nor resume is hidden unless it is
// in the work at hand.
func TestHideExternalCoversEverySourceAndKeepsWhatIsInTheWork(t *testing.T) {
	t.Parallel()
	readOnly := func() *proto.SessionCapabilities { return &proto.SessionCapabilities{Read: true} }
	cases := []struct {
		name             string
		edit             func(*proto.Session)
		onTodo, waiting  bool
		hide, externally bool
	}{
		{"idle history", func(*proto.Session) {}, false, false, true, true},
		{"no capabilities", func(c *proto.Session) { c.Capabilities = nil }, false, false, true, true},
		{"finished unread", func(c *proto.Session) { c.State = proto.StateUnread }, false, false, true, true},
		{"ended", func(c *proto.Session) { c.Status, c.State = proto.StatusOffline, proto.StateOffline }, false, false, true, true},
		{"an unfolded child", func(c *proto.Session) { c.IsSubagent, c.ParentSessionID = true, "parent" }, false, false, true, true},
		{"working", func(c *proto.Session) { c.Status, c.State = proto.StatusWorking, proto.StateWorking }, false, false, false, true},
		{"working by state only", func(c *proto.Session) { c.State = proto.StateWorking }, false, false, false, true},
		{"needs the owner", func(c *proto.Session) { c.State = proto.StateNeedsYou }, false, false, false, true},
		{"blocked turn", func(c *proto.Session) { c.Status = proto.StatusBlocked }, false, false, false, true},
		{"asks the owner", func(c *proto.Session) { c.AwaitsReply = true }, false, false, false, true},
		{"background work", func(c *proto.Session) { c.BackgroundWorking = true }, false, false, false, true},
		{"on an open to-do", func(*proto.Session) {}, true, false, false, true},
		{"a card waits", func(*proto.Session) {}, false, true, false, true},
		{"sendable", func(c *proto.Session) { c.Capabilities.Send = true }, false, false, false, false},
		{"started by Persona", func(c *proto.Session) { c.StartedByPersona = true }, false, false, false, false},
		{"assistant conversation", func(c *proto.Session) { c.Assistant = true }, false, false, false, false},
	}
	sources := []string{"codex_history", proto.SourceClaudeDesktop, proto.SourceClaudeBg, proto.SourceClaudeTerminal, proto.SourceRuntime, "future_history"}
	for _, source := range sources {
		for _, tc := range cases {
			c := proto.Session{SessionID: "s1", SourceKind: source, SourceInstanceID: "inst", Status: proto.StatusIdle,
				State: proto.StateIdle, Capabilities: readOnly()}
			tc.edit(&c)
			if got := ExternalHistory(c); got != tc.externally {
				t.Errorf("%s/%s: ExternalHistory = %v, want %v", source, tc.name, got, tc.externally)
			}
			if got := HideExternal(c, tc.onTodo, tc.waiting); got != tc.hide {
				t.Errorf("%s/%s: HideExternal = %v, want %v", source, tc.name, got, tc.hide)
			}
		}
	}
	// A row of Persona's own terminals is never external, sendable or not.
	if own := (proto.Session{SessionID: "s2", Status: proto.StatusOffline, Capabilities: readOnly()}); ViewOnly(own) || HideExternal(own, false, false) {
		t.Error("a stopped Agent of Persona's terminals was taken for an outside history")
	}
	// A stopped history that agent_send resumes (StoppedSession) is reusable, not view-only.
	resumable := proto.Session{SessionID: "s3", SourceKind: "codex_history", Status: proto.StatusOffline,
		Capabilities: &proto.SessionCapabilities{Read: true, Terminal: true}}
	if ViewOnly(resumable) || HideExternal(resumable, false, false) {
		t.Error("a resumable stopped history was hidden")
	}
}

func TestReuseHintNeverOffersAgentSendForAViewOnlyRow(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		s    proto.Session
		want string
	}{
		{"live view-only", proto.Session{SourceKind: "future_history", Status: proto.StatusIdle, Capabilities: &proto.SessionCapabilities{Read: true}},
			"view-only (start a new Agent for more work)"},
		{"ended view-only", proto.Session{SourceKind: "future_history", Status: proto.StatusOffline}, "view-only (start a new Agent for more work)"},
		{"live sendable", proto.Session{SourceKind: "future_history", Status: proto.StatusIdle, Capabilities: &proto.SessionCapabilities{Send: true}},
			"agent_send (live: it goes on in its own context)"},
		{"working view-only", proto.Session{SourceKind: "future_history", Status: proto.StatusWorking}, ""},
		{"ended own", proto.Session{Status: proto.StatusOffline, Capabilities: &proto.SessionCapabilities{Send: true}}, "agent_send (its node starts it again)"},
	} {
		state := proto.StateIdle
		if c.s.Status == proto.StatusWorking {
			state = proto.StateWorking
		}
		if got := ReuseHint(c.s, state, false); got != c.want {
			t.Errorf("%s: ReuseHint = %q, want %q", c.name, got, c.want)
		}
	}
}
