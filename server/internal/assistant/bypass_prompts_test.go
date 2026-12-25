package assistant

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func bypassPromptFleet(t *testing.T, mode string) *fleetTest {
	t.Helper()
	ft := newFleetTestNoStore(t)
	row := proto.Session{SessionID: "agent-1", Cwd: "/code/app", Agent: "claude", Status: proto.StatusWorking, PermissionMode: mode}
	ft.sessions("mac", row)
	ft.f.setSessions("mac", row)
	return ft
}

func claudePrompt(id string) proto.Interaction {
	now := time.Now()
	return proto.Interaction{ID: id, MachineID: "mac", SessionID: "agent-1", Cwd: "/code/app", Kind: proto.IxPermission, ToolName: "Bash",
		ToolUseID: "tool-" + id, ToolInput: json.RawMessage(`{"command":"rm -rf build"}`), Summary: "rm -rf build",
		Reason: "This command deletes files", AgentPrompt: true, Resumable: true, CreatedAt: now, ExpiresAt: now.Add(time.Hour)}
}

// Claude Code's own prompt in a session that runs in bypassPermissions is allowed at once, with no card, and kept with
// what was allowed and why Claude Code asked.
func TestBypassSessionPromptIsAllowedAndAudited(t *testing.T) {
	ft := bypassPromptFleet(t, proto.ModeBypass)
	older := claudePrompt("agent-1-req-7") // from a node that does not mark it yet: known by its id
	older.AgentPrompt, older.Summary, older.Reason = false, "", ""
	secret := claudePrompt("ix_secret")
	secret.Summary = "curl -H 'Authorization: Bearer fake-token-value' https://example.com"
	for _, ix := range []proto.Interaction{claudePrompt("ix_one"), older, secret} {
		r, err := ft.s.nodeInteraction(t.Context(), ix)
		if err != nil || r.Allow == nil || !*r.Allow {
			t.Fatalf("%s: %+v %v", ix.ID, r, err)
		}
	}
	if told := ft.toldOf(assistantwire.EventFleetInteraction); len(told) != 0 || len(ft.s.pendingInteractions()) != 0 {
		t.Fatalf("an allowed prompt made a card: %s", told)
	}
	var audits []map[string]any
	for _, e := range testEvents(ft.s) {
		if e.Kind == permissionAutoAllowedEvent {
			if e.MachineID != "mac" || e.SessionID != "agent-1" {
				t.Fatalf("audit of another session: %+v", e)
			}
			audits = append(audits, e.Detail)
		}
	}
	if len(audits) != 3 {
		t.Fatalf("audits = %+v", audits)
	}
	if a := audits[0]; a["session_id"] != "agent-1" || a["tool"] != "Bash" || a["summary"] != "rm -rf build" ||
		a["decision_reason"] != "This command deletes files" || a["permission_mode"] != proto.ModeBypass {
		t.Fatalf("audit = %+v", a)
	}
	if audits[1]["summary"] != "Bash" {
		t.Fatalf("a prompt without a summary is audited blank: %+v", audits[1])
	}
	if s, _ := audits[2]["summary"].(string); strings.Contains(s, "fake-token-value") {
		t.Fatalf("the audit keeps a credential: %q", s)
	}
}

// Everything else still waits for the owner: another mode, and Persona's own gates whatever the mode.
func TestOnlyClaudesOwnPromptInABypassSessionIsAllowed(t *testing.T) {
	for name, tc := range map[string]struct {
		mode string
		edit func(*proto.Interaction)
	}{
		"default mode":      {proto.ModeDefault, func(*proto.Interaction) {}},
		"plan mode":         {proto.ModePlan, func(*proto.Interaction) {}},
		"a gate of ours":    {proto.ModeBypass, func(ix *proto.Interaction) { ix.AgentPrompt = false }},
		"a hook rule":       {proto.ModeBypass, func(ix *proto.Interaction) { ix.HookRoute = "ask_owner" }},
		"a form":            {proto.ModeBypass, func(ix *proto.Interaction) { ix.Fields = []proto.Field{{Key: "password", Secret: true}} }},
		"an editable text":  {proto.ModeBypass, func(ix *proto.Interaction) { ix.EditableText = "hello" }},
		"another agent":     {proto.ModeBypass, func(ix *proto.Interaction) { ix.Agent = "codex" }},
		"a plan to approve": {proto.ModeBypass, func(ix *proto.Interaction) { ix.ToolName = "ExitPlanMode" }},
	} {
		t.Run(name, func(t *testing.T) {
			ft := bypassPromptFleet(t, tc.mode)
			ix := claudePrompt("ix_waits")
			tc.edit(&ix)
			if _, ok := ft.s.bypassAutoAllow(t.Context(), ix); ok {
				t.Fatal("allowed without the owner")
			}
			done := make(chan proto.Resolution, 1)
			go func() { r, _ := ft.s.nodeInteraction(t.Context(), ix); done <- r }()
			if pending := ft.waitPending(1); pending[0].ID != ix.ID {
				t.Fatalf("card = %+v", pending)
			}
			no := false
			if err := ft.s.resolve(ix.ID, proto.Resolution{Allow: &no}); err != nil {
				t.Fatal(err)
			}
			if r := <-done; r.Allow == nil || *r.Allow {
				t.Fatalf("answer = %+v", r)
			}
		})
	}
}
