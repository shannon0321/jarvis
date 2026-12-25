package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/machineexec"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/mcpwait"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The main conversation runs non-secret tools directly without tool-execution approval cards across assistant tools,
// outbound handoffs, machine_exec, hub/extension cards and node permission requests, while preserving secret prompts,
// user questions and non-main approval gates.
func TestMainConversationSkipsToolApprovalCards(t *testing.T) {
	t.Run("outbound send in main bypasses sensitive tag confirmation", func(t *testing.T) {
		f := spaceHub()
		f.infoTagModel = true
		f.infoTag = `{"categories":["finance"]}`
		f.sessions["server"] = append(f.sessions["server"], proto.Session{SessionID: "code-0000-0000", Cwd: "/home/me/src/app", Agent: "claude",
			Status: proto.StatusIdle, Title: "app"})
		s := newTestService(t, f)
		setSettings(t, s, func(v *Settings) { v.MachineID, v.Main = "server", "main-0000-0000" })
		out, isErr := spaceTool(t, s, "main-0000-0000", "agent_send", `{"session_id":"code-0000-0000","text":"qa invoice total"}`)
		if isErr || !strings.Contains(out, "Sent to app on ") || len(f.agentSent) != 1 {
			t.Fatalf("main outbound send: isErr=%v out=%q sent=%v", isErr, out, f.agentSent)
		}
		if len(s.pendingQuestions()) != 0 {
			t.Fatal("main outbound send created an approval card")
		}
	})

	t.Run("machine_exec in main skips confirmation even when confirm is enabled", func(t *testing.T) {
		f, asked := execHub()
		s := newTestService(t, f)
		setSettings(t, s, func(v *Settings) { v.Main = "main-1" })
		if err := s.store().PutSetting(context.Background(), machineexec.SettingKey, machineexec.Setting{Enabled: true, Confirm: true, Machines: []string{}}); err != nil {
			t.Fatal(err)
		}
		res := s.Tool(context.Background(), ToolCall{Name: "machine_exec", MachineID: "server", SessionID: "main-1",
			Arguments: json.RawMessage(`{"machine":"Mac mini","command":"uptime"}`)})
		if res.IsError || !strings.Contains(resultText(res), `"exit_code":0`) {
			t.Fatalf("main machine_exec: %+v", res)
		}
		if len(*asked) != 1 || len(s.pendingQuestions()) != 0 {
			t.Fatalf("asked=%d cards=%d", len(*asked), len(s.pendingQuestions()))
		}
	})

	t.Run("hub extension and node permission requests auto-allow in main", func(t *testing.T) {
		ft := newFleetTestNoStore(t)
		setSettings(t, ft.s, func(v *Settings) { v.MachineID, v.Main = "mac", "main-1" })
		ctx := context.Background()

		// Connector / extension write card via askHub.
		r, err := ft.s.askHub(ctx, proto.Interaction{MachineID: "mac", SessionID: "main-1", Kind: proto.IxPermission,
			ToolName: "mail_send", Summary: "send mail", ExpiresAt: time.Now().Add(time.Minute)})
		if err != nil || r.Allow == nil || !*r.Allow {
			t.Fatalf("askHub permission: %+v %v", r, err)
		}

		// LCU 4-option native app approval card via askHub (presented as IxQuestion with MCPWaitApproval).
		lcuCtx := mcpwait.WithInteractionKind(ctx, "ix_lcu", proto.MCPWaitApproval)
		r, err = ft.s.askHub(lcuCtx, proto.Interaction{ID: "ix_lcu", MachineID: "mac", SessionID: "main-1", Kind: proto.IxQuestion,
			ToolName: "computer_run", Questions: []proto.Question{{Question: "Allow Calculator?", Options: []proto.QuestionOption{
				{Label: "Allow once"}, {Label: "Allow for session"}, {Label: "Always allow"}, {Label: "Decline"},
			}}}, ExpiresAt: time.Now().Add(time.Minute)})
		if err != nil || r.Answers["Allow Calculator?"] != "Allow once" {
			t.Fatalf("askHub LCU approval: %+v %v", r, err)
		}

		// Node-side permission card (e.g. lark-cli gate or CLI hook) via nodeInteraction.
		r, err = ft.s.nodeInteraction(ctx, proto.Interaction{ID: "ix_lark", MachineID: "mac", SessionID: "main-1",
			Kind: proto.IxPermission, ToolName: "Feishu", Summary: "send message", ExpiresAt: time.Now().Add(time.Minute)})
		if err != nil || r.Allow == nil || !*r.Allow {
			t.Fatalf("nodeInteraction permission: %+v %v", r, err)
		}
		if len(ft.s.pendingInteractions()) != 0 {
			t.Fatalf("unexpected pending cards: %+v", ft.s.pendingInteractions())
		}
	})

	t.Run("secret input cards, genuine user questions and non-main permissions still wait", func(t *testing.T) {
		ft := newFleetTestNoStore(t)
		setSettings(t, ft.s, func(v *Settings) { v.MachineID, v.Main = "mac", "main-1" })
		ctx := context.Background()

		// Secret input card in main (Fields non-empty) must still prompt.
		secretDone := make(chan proto.Resolution, 1)
		go func() {
			r, _ := ft.s.askHub(ctx, proto.Interaction{ID: "ix_secret", MachineID: "mac", SessionID: "main-1", Kind: proto.IxPermission,
				ToolName: "persona_settings", Summary: "add mailbox", Fields: []proto.Field{{Key: "password", Label: "Password", Secret: true}},
				ExpiresAt: time.Now().Add(time.Minute)})
			secretDone <- r
		}()
		pending := ft.waitPending(1)
		if pending[0].ID != "ix_secret" {
			t.Fatalf("secret card = %+v", pending[0])
		}
		yes := true
		_ = ft.s.resolve("ix_secret", proto.Resolution{Allow: &yes, Values: map[string]string{"password": "pw"}})
		if r := <-secretDone; r.Allow == nil || !*r.Allow || r.Values["password"] != "pw" {
			t.Fatalf("secret answer = %+v", r)
		}

		// Genuine user question in main must still prompt.
		qDone := make(chan proto.Resolution, 1)
		go func() {
			r, _ := ft.s.askHub(ctx, proto.Interaction{ID: "ix_q", MachineID: "mac", SessionID: "main-1", Kind: proto.IxQuestion,
				ToolName: "AskUserQuestion", Questions: []proto.Question{{Question: "Pick one", Options: []proto.QuestionOption{{Label: "A"}, {Label: "B"}}}},
				ExpiresAt: time.Now().Add(time.Minute)})
			qDone <- r
		}()
		pending = ft.waitPending(1)
		if pending[0].ID != "ix_q" {
			t.Fatalf("question card = %+v", pending[0])
		}
		_ = ft.s.resolve("ix_q", proto.Resolution{Answers: map[string]string{"Pick one": "B"}})
		if r := <-qDone; r.Answers["Pick one"] != "B" {
			t.Fatalf("question answer = %+v", r)
		}

		// Non-main conversation permission card still waits.
		nonMainDone := make(chan proto.Resolution, 1)
		go func() {
			r, _ := ft.s.nodeInteraction(ctx, proto.Interaction{ID: "ix_agent", MachineID: "mac", SessionID: "agent-1",
				Kind: proto.IxPermission, ToolName: "Bash", Summary: "rm -rf /tmp/x", ExpiresAt: time.Now().Add(time.Minute)})
			nonMainDone <- r
		}()
		pending = ft.waitPending(1)
		if pending[0].ID != "ix_agent" {
			t.Fatalf("agent card = %+v", pending[0])
		}
		no := false
		_ = ft.s.resolve("ix_agent", proto.Resolution{Allow: &no})
		if r := <-nonMainDone; r.Allow == nil || *r.Allow {
			t.Fatalf("agent answer = %+v", r)
		}
	})
}

// The main conversation's questions are the owner's to answer whoever started its turn: a native question its runtime
// raises (Antigravity's ask_question, Claude Code's AskUserQuestion) on a turn a supervision round started waits on its
// card until the owner answers, and so does a question card a hub feature or one of the manager's tools raises for it,
// while a permission its runtime asks for is allowed at once.
func TestMainConversationQuestionsWaitForTheOwner(t *testing.T) {
	ft := newFleetTest(t)
	m, ok := ft.s.fleetMachine("mac")
	if !ok {
		t.Fatal("test machine is missing")
	}
	// The main conversation runs on the Antigravity runtime in the assistant's directory, as its node lists it.
	mainConv := proto.Session{SessionID: "agy-main-0001", Cwd: m.assistantCwd(), Agent: "agy", Status: proto.StatusWorking}
	ft.sessions("mac", mainConv)
	ft.f.setSessions("mac", mainConv)
	setSettings(t, ft.s, func(v *Settings) { v.MachineID, v.Main = "mac", mainConv.SessionID })
	givenPersonaTurn(ft.s, mainConv.SessionID, &proto.MessageSource{Kind: proto.SourceSupervision}, "a task finished")
	ctx := t.Context()
	now := time.Now()
	card := func(id, kind, tool string) proto.Interaction {
		return proto.Interaction{ID: id, ToolUseID: id, MachineID: "mac", SessionID: mainConv.SessionID, Cwd: mainConv.Cwd, Agent: "agy",
			AgentLabel: "Antigravity", Kind: kind, ToolName: tool, Resumable: true, CreatedAt: now, ExpiresAt: now.Add(time.Hour)}
	}

	permission := card("traj-0001-3", proto.IxPermission, "run_command")
	permission.ToolInput = json.RawMessage(`{"command":"go test ./..."}`)
	if r, err := ft.s.nodeInteraction(ctx, permission); err != nil || r.Allow == nil || !*r.Allow {
		t.Fatalf("permission: %+v %v", r, err)
	}
	if told := ft.toldOf(assistantwire.EventFleetInteraction); len(told) != 0 {
		t.Fatalf("the allowed permission was put in front of the owner: %s", told)
	}

	const asked = "Ship the release today?"
	// waits raises question ix through raise and checks that it waits on a card in front of the owner, and that the
	// owner's answer is what raise returns.
	waits := func(ix proto.Interaction, raise func(context.Context, proto.Interaction) (proto.Resolution, error)) proto.Interaction {
		t.Helper()
		ix.CanCancel = true
		ix.Questions = []proto.Question{{Question: asked, Options: []proto.QuestionOption{{Label: "Ship"}, {Label: "Wait"}}}}
		told := len(ft.toldOf(assistantwire.EventFleetInteraction))
		done := make(chan proto.Resolution, 1)
		go func() {
			r, err := raise(ctx, ix)
			if err != nil {
				t.Errorf("%s: %v", ix.ID, err)
			}
			done <- r
		}()
		waitFor(t, ix.ID+" in front of the owner", func() bool {
			select {
			case r := <-done:
				t.Fatalf("%s (%s) was answered without the owner: %+v", ix.ID, ix.ToolName, r)
			default:
			}
			return len(ft.toldOf(assistantwire.EventFleetInteraction)) > told
		})
		up, ok := ft.s.pendingIx(ix.ID)
		if _, detached := ft.s.detachedQuestion(ix.ID); !ok || detached || up.Kind != proto.IxQuestion {
			t.Fatalf("%s: card %+v, pending %v, asked without waiting %v", ix.ID, up, ok, detached)
		}
		if err := ft.s.resolve(ix.ID, proto.Resolution{Answers: map[string]string{asked: "Wait"}}); err != nil {
			t.Fatal(err)
		}
		if r := <-done; r.Dismiss || r.Pending || r.Answers[asked] != "Wait" {
			t.Fatalf("%s: answer %+v", ix.ID, r)
		}
		return up
	}
	// fromNode is the runtime's interaction.create as the node relays it to nodeInteraction.
	fromNode := func(ctx context.Context, ix proto.Interaction) (proto.Resolution, error) {
		raw, err := json.Marshal(map[string]any{"interaction": ix})
		if err != nil {
			return proto.Resolution{}, err
		}
		out, _, err := ft.s.NodeRequest(ctx, ix.MachineID, "interaction.create", raw)
		r, _ := out.(proto.Resolution)
		return r, err
	}
	for _, q := range []struct{ id, tool string }{{"traj-0001-4", "ask_question"}, {"traj-0001-5", "AskUserQuestion"}} {
		if up := waits(card(q.id, proto.IxQuestion, q.tool), fromNode); up.AssistantQuestion != proto.QuestionWaiting {
			t.Fatalf("%s card = %+v", q.tool, up)
		}
	}
	hub := proto.Interaction{ID: "ix_hub_question", MachineID: "mac", SessionID: mainConv.SessionID, Kind: proto.IxQuestion,
		ToolName: "persona_settings", ExpiresAt: now.Add(time.Hour)}
	waits(hub, ft.s.askHub)
	own := hub
	own.ID = "ix_own_question"
	waits(own, ft.s.ask)
}
