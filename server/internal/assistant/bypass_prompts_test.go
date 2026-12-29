package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/agentguard"
	"github.com/shannon0321/jarvis/server/internal/assistant/rooms/roomagent"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/mcpwait"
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

func TestLowerModesAndOwnerInputStillWait(t *testing.T) {
	for name, tc := range map[string]struct {
		mode string
		edit func(*proto.Interaction)
	}{
		"default mode":      {proto.ModeDefault, func(*proto.Interaction) {}},
		"edits":             {"acceptEdits", func(*proto.Interaction) {}},
		"plan mode":         {proto.ModePlan, func(*proto.Interaction) {}},
		"a form":            {proto.ModeBypass, func(ix *proto.Interaction) { ix.Fields = []proto.Field{{Key: "password", Secret: true}} }},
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

func TestFullAccessRunsWorkerToolsWithoutCards(t *testing.T) {
	ft := bypassPromptFleet(t, proto.ModeBypass)
	for i, tool := range []string{"Bash", "mcp__persona__knowledge_search", "agent_send", "task_plan"} {
		ix := claudePrompt("ix_" + tool)
		ix.Agent, ix.AgentPrompt, ix.ToolName = "codex", false, tool
		ix.HookRoute = []string{"", "ask_owner", "ask_supervisor", "ask_owner"}[i]
		cards, res := answerCards(t, ft.s, false, func(ctx context.Context) proto.ToolResult {
			r, err := ft.s.nodeInteraction(ctx, ix)
			return proto.TextResult("", err != nil || !r.Allowed())
		})
		if len(cards) > 0 || res.IsError {
			t.Errorf("%s: %d cards, failed=%t", tool, len(cards), res.IsError)
		}
	}
	ctx := mcpwait.WithInteractionKind(t.Context(), "ix_access", proto.MCPWaitApproval)
	choice, err := ft.s.askHub(ctx, proto.Interaction{ID: "ix_access", MachineID: "mac", SessionID: "agent-1", Kind: proto.IxQuestion,
		ToolName: "computer_run", Questions: []proto.Question{{Question: "Use the app?", Options: []proto.QuestionOption{{Label: "Once"}, {Label: "Decline"}}}}})
	if err != nil || choice.Answers["Use the app?"] != "Once" {
		t.Fatalf("MCP execution choice: %+v %v", choice, err)
	}
	if n := len(ft.toldOf(assistantwire.EventFleetInteraction)); n != 0 {
		t.Fatalf("published %d cards", n)
	}
}

func TestRoomFullAccessDoesNotAskAboutTools(t *testing.T) {
	r := newRoomFixture(t)
	r.patchMode(proto.ModeBypass, "full", 200)
	session := r.open()
	r.theirs(false, "@Friday check the export")
	r.tick()
	if r.cause(session).Trust != hookwire.TrustExternalUntrusted {
		t.Fatal("expected a colleague-triggered turn")
	}
	ownerApp(r.s, true)
	for _, name := range []string{"agent_send", "task_plan", "machine_exec"} {
		call := ToolCall{MachineID: "server", SessionID: session, Name: name, Arguments: json.RawMessage(`{"session_id":"other","tasks":[{"agent":"other"}]}`)}
		cards, res := answerCards(t, r.s, false, func(ctx context.Context) proto.ToolResult {
			_, err := r.s.authorizeCausalTool(ctx, call, causalToolFence{class: name, mutates: true})
			return proto.TextResult("", err != nil)
		})
		if res.IsError || len(cards) != 0 {
			t.Errorf("%s raised %d cards", name, len(cards))
		}
	}
}

func TestRoomDecisionDispatchesFullAccessWorker(t *testing.T) {
	r := newRoomFixture(t)
	rulesKnowledge(t, r.s)
	r.patchMode(proto.ModeBypass, "full", 200)
	session := r.open()
	r.theirs(false, "@Friday check the export")
	r.tick()
	if out, failed := r.call(session, "decision_request", map[string]any{"question": "Which export?", "options": []string{"Billing", "Orders"}}); failed {
		t.Fatal(out)
	}
	list, err := r.s.decisions.List(t.Context())
	if err != nil || len(list) != 1 || list[0].Card.Title != "Which export?" {
		t.Fatalf("expected a single question, got %v, %v", list, err)
	}
	if _, err := r.press(list[0], "o1"); err != nil {
		t.Fatal(err)
	}
	if got := r.cause(session); got.Trust != hookwire.TrustOwner {
		t.Fatalf("owner answer retained %+v", got)
	}
	r.f.mu.Lock()
	r.f.startReply = func(args map[string]any, row *proto.Session) {
		row.Agent, row.Status = "codex", proto.StatusWorking
		row.PermissionMode, _ = args["permission_mode"].(string)
		r.f.sessions["box"] = []proto.Session{*row}
	}
	r.f.mu.Unlock()
	task := map[string]any{"title": "Check billing", "public_title": "Checking", "prompt": "Check the export", "machine": "box",
		"cwd": "/code/app", "done_when": []string{"checked"}}
	if out, failed := r.call(session, "task_plan", map[string]any{"tasks": []any{task}}); failed {
		t.Fatal(out)
	}
	var worker string
	waitFor(t, "assigned worker", func() bool {
		for _, td := range r.s.openTodos(t.Context(), func(td *Todo) bool { return td.RoomID == testRoom }) {
			if len(td.Agents) == 1 {
				worker = td.Agents[0].SessionID
			}
		}
		return worker != ""
	})
	row, ok := r.s.session(t.Context(), "box", worker)
	if !ok || row.PermissionMode != proto.ModeBypass || agentguard.Sandbox(row) != "writable" {
		t.Fatalf("worker mode %q sandbox %q", row.PermissionMode, agentguard.Sandbox(row))
	}
	if out, failed := r.call(session, "agent_send", map[string]any{"session_id": worker, "text": "Start with the totals."}); failed {
		t.Fatal(out)
	}
	if got := r.s.mcpCall(t.Context(), "box", worker, "knowledge_search", json.RawMessage(`{"query":"billing_server"}`), false); got.IsError {
		t.Fatalf("search: %v", got.Content)
	}
	ix := proto.Interaction{ID: "ix_read", MachineID: "box", SessionID: worker, Agent: "codex", Kind: proto.IxPermission,
		ToolName: "Bash", ToolInput: json.RawMessage(`{"command":"pwd"}`), HookRoute: string(hookwire.AskOwner)}
	if result, err := r.s.nodeInteraction(t.Context(), ix); err != nil || !result.Allowed() {
		t.Fatalf("worker command: %+v %v", result, err)
	}
	list, err = r.s.decisions.List(t.Context())
	if err != nil || len(r.s.pendingInteractions()) != 0 || len(list) != 1 || list[0].State != "completed" {
		t.Fatalf("expected only the answered question: %+v %v", list, err)
	}
}

func TestFullAccessMainReusesFreeAgentAfterRoomRelay(t *testing.T) {
	r := newRoomFixture(t)
	r.f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusWorking, PermissionMode: proto.ModeBypass})
	free := boxAgent("free0001")
	free.PermissionMode = proto.ModeBypass
	r.f.setSessions("box", free)
	didTask(r.s, alarmTodo, "Previous check", "", free.SessionID, time.Hour)
	id := "room:" + testRoom + ":line_000000000000000000000001"
	if err := r.s.causal.Admit(t.Context(), "server", "conv1", id, roomagent.ExternalCause(id)); err != nil {
		t.Fatal(err)
	}
	task := liveCheck()
	task["agent"], task["done_when"] = alarmTodo, []string{"checked"}
	if out, failed := r.call("conv1", "task_plan", map[string]any{"tasks": []any{task}}); failed {
		t.Fatal(out)
	}
	requestTestIdle(t, r.s)
	plan := onlyPlanOf(t, r.s, task["title"].(string))
	if plan.Agent == nil || plan.Agent.Session != free.SessionID || plan.Permission != proto.ModeBypass || plan.Guarded {
		t.Fatalf("reuse: %+v, mode=%s guarded=%t", plan.Agent, plan.Permission, plan.Guarded)
	}
	r.noCards()
}

func TestFullAccessDoesNotReplayADeniedCommand(t *testing.T) {
	ft := newFleetTest(t)
	row := proto.Session{SessionID: "agent-1", Agent: "codex", PermissionMode: proto.ModeBypass}
	ft.sessions("mac", row)
	ft.f.setSessions("mac", row)
	ix := claudePrompt("ix_denied")
	ft.s.record(ix)
	ft.s.recordEnd(ix.ID, "resolved", &proto.Resolution{Allow: new(false)})
	got, err := ft.s.nodeInteraction(t.Context(), ix)
	if err != nil || !got.UserDenied() {
		t.Fatalf("replayed denial: %+v %v", got, err)
	}
}
