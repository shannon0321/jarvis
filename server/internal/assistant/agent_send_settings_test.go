package assistant

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/workerror"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/i18n"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func modeCalls(f *fakeHub, sid string) []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []map[string]any
	for _, c := range f.calls {
		if c.Method != DeviceSessionModes {
			continue
		}
		var p map[string]any
		_ = json.Unmarshal(c.Params, &p)
		if sid == "" || p["session_id"] == sid {
			out = append(out, p)
		}
	}
	return out
}

func TestContextPolicySettingsOnlyRefusesAnOldPeerBeforeEffects(t *testing.T) {
	s, f, accepted := acceptedPlanTask(t, nil)
	longRow(f, proto.StatusDone, "done")
	args, err := json.Marshal(map[string]any{
		"session_id": longAgent, "context_policy": map[string]int{"auto_compact_tokens": 367000},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.sendFromTool(t.Context(), "server", "conv1", args)
	if code, _ := contextpolicy.ErrorDetails(err); code != contextpolicy.Unsupported {
		t.Fatalf("settings-only admission = %v", err)
	}
	if len(modeCalls(f, longAgent)) != 0 || len(sentToAgent(f)) != 0 || todoNow(s, accepted.ID).DoneAt == nil {
		t.Fatal("a refused context policy changed the Agent or its task")
	}
}

func TestAgentSendSettingsOnlyOnIdleClosedTodoDoesNotReopen(t *testing.T) {
	s, f, accepted := acceptedPlanTask(t, nil)
	longRow(f, proto.StatusDone, "done")

	// Empty text + model updates settings in place via session.modes without sending a message or reopening the closed to-do.
	res, err := runJSON(t, s, "conv1", "agent_send", map[string]any{
		"session_id": longAgent, "text": "", "model": "gemini-4-neon-xhigh",
	})
	if err != nil {
		t.Fatalf("settings-only agent_send with empty text: %v", err)
	}
	if !strings.Contains(res, "model=gemini-4-neon-xhigh") || !strings.Contains(res, "No message was sent") || strings.Contains(res, "reopens to-do") {
		t.Fatalf("unexpected settings-only receipt: %q", res)
	}
	if got := todoNow(s, accepted.ID); got.DoneAt == nil {
		t.Fatalf("settings-only update must NOT reopen accepted to-do %s: %+v", accepted.ID, got)
	}
	if sent := sentToAgent(f); len(sent) != 0 {
		t.Fatalf("settings-only update must NOT call session.send, got %q", sent)
	}
	modes := modeCalls(f, longAgent)
	if len(modes) != 1 || modes[0]["model"] != "gemini-4-neon-xhigh" || modes[0]["effort"] != nil {
		t.Fatalf("expected 1 session.modes call with model only, got %+v", modes)
	}

	// Omitted text + model & effort also works on an idle Agent without reopening the closed to-do.
	longRow(f, proto.StatusIdle, "idle")
	res2, err := runJSON(t, s, "conv1", "agent_send", map[string]any{
		"session_id": longAgent, "model": "gemini-4-neon-xhigh", "effort": "high",
	})
	if err != nil {
		t.Fatalf("settings-only agent_send with omitted text: %v", err)
	}
	if !strings.Contains(res2, "model=gemini-4-neon-xhigh, effort=high") {
		t.Fatalf("unexpected receipt: %q", res2)
	}
	if got := todoNow(s, accepted.ID); got.DoneAt == nil {
		t.Fatalf("omitted-text settings update must NOT reopen accepted to-do %s", accepted.ID)
	}
	if modes := modeCalls(f, longAgent); len(modes) != 2 || modes[1]["effort"] != "high" {
		t.Fatalf("expected 2 session.modes calls, got %+v", modes)
	}
	if sent := sentToAgent(f); len(sent) != 0 {
		t.Fatalf("expected still 0 session.send calls, got %q", sent)
	}

	// Sending a non-empty plain message to the same closed-todo Agent still reopens it as before.
	res3, err := runJSON(t, s, "conv1", "agent_send", map[string]any{
		"session_id": longAgent, "text": "one more check",
	})
	if err != nil {
		t.Fatalf("plain agent_send after settings update: %v", err)
	}
	if !strings.Contains(res3, "reopens to-do "+accepted.ID) {
		t.Fatalf("plain send should still report reopening: %q", res3)
	}
	if got := todoNow(s, accepted.ID); got.DoneAt != nil {
		t.Fatalf("plain send should reopen accepted to-do: %+v", got)
	}
}

func TestAgentSendSettingsOnlyRefusesBusyStoppedInvalidAndOtherSupervisorsTask(t *testing.T) {
	s, f := newQuietService(t)

	// Empty text with neither model nor effort still returns "text is empty".
	f.setSessions("box", proto.Session{MachineID: "box", SessionID: "idle0001", Agent: "agy", Cwd: "/code", Status: proto.StatusIdle, State: proto.StateIdle})
	if _, err := runJSON(t, s, "conv1", "agent_send", map[string]any{"session_id": "idle0001", "text": ""}); err == nil || !strings.Contains(err.Error(), "text is empty") {
		t.Fatalf("empty text without settings: %v", err)
	}

	// Busy and stopped Agents are refused without calling session.modes or session.send.
	for _, tc := range []struct {
		name string
		sess proto.Session
		want string
	}{
		{"working", proto.Session{MachineID: "box", SessionID: "busy0001", Agent: "agy", Cwd: "/code", Status: proto.StatusWorking, State: proto.StateWorking}, "busy"},
		{"needs_you", proto.Session{MachineID: "box", SessionID: "wait0001", Agent: "agy", Cwd: "/code", Status: proto.StatusIdle, State: proto.StateNeedsYou}, "busy"},
		{"stopped", proto.Session{MachineID: "box", SessionID: "stop0001", Agent: "agy", Cwd: "/code", Status: proto.StatusOffline, Capabilities: &proto.SessionCapabilities{StopCause: proto.StopIdle}}, "not running"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.setSessions("box", tc.sess)
			if _, err := runJSON(t, s, "conv1", "agent_send", map[string]any{
				"session_id": tc.sess.SessionID, "text": "", "model": "gemini-4-neon-xhigh",
			}); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("%s: got %v, want substring %q", tc.name, err, tc.want)
			}
			if got := modeCalls(f, tc.sess.SessionID); len(got) != 0 {
				t.Fatalf("%s: unexpected session.modes call: %+v", tc.name, got)
			}
		})
	}

	// Incompatible parameters and invalid model/effort values are refused.
	f.setSessions("box", proto.Session{MachineID: "box", SessionID: "idle0001", Agent: "agy", Cwd: "/code", Status: proto.StatusIdle, State: proto.StateIdle})
	for _, tc := range []struct {
		name string
		args map[string]any
		want string
	}{
		{"invalid model", map[string]any{"session_id": "idle0001", "text": "", "model": "bad model!"}, "invalid model"},
		{"invalid effort", map[string]any{"session_id": "idle0001", "text": "", "effort": "turbo"}, "invalid effort"},
		{"with task", map[string]any{"session_id": "idle0001", "text": "", "model": "gemini-4-neon-xhigh", "task": map[string]any{"title": "T", "done_when": []string{"ok"}}}, "cannot be combined"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := runJSON(t, s, "conv1", "agent_send", tc.args); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("%s: got %v, want substring %q", tc.name, err, tc.want)
			}
		})
	}

	// Another conversation's open supervised Agent refuses settings-only update.
	f.setSessions("box", boxAgent("other001"))
	onBoxTask(t, s, "other001", "conv-other", false, "criteria")
	if _, err := runJSON(t, s, "conv1", "agent_send", map[string]any{
		"session_id": "other001", "text": "", "model": "gemini-4-neon-xhigh",
	}); err == nil || !strings.Contains(err.Error(), "another conversation's open task") {
		t.Fatalf("expected refusal on another conversation's open task, got %v", err)
	}
	if got := modeCalls(f, "other001"); len(got) != 0 {
		t.Fatalf("unexpected session.modes call on another conversation's task: %+v", got)
	}
}

func TestSupervisedModelRecoveryCardKeepsOneAdjudicator(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		forward, owner, resume bool
	}{
		{name: "supervisor pauses before escalation"},
		{name: "main pauses after escalation", forward: true},
		{name: "main continues after changing settings", forward: true, resume: true},
		{name: "owner continues after Main escalates", forward: true, owner: true, resume: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ft := newFleetTest(t)
			s := ft.s
			ctx := t.Context()
			holdDigests(s)
			setSettings(t, s, func(cfg *Settings) { cfg.Main, cfg.MachineID = "main", "mac" })
			now := time.Now().UTC()
			c := proto.Session{MachineID: "mac", SessionID: "coding-worker", Agent: "codex", Cwd: "/code/app",
				Model: "original-model", Effort: "high", Status: proto.StatusBlocked, State: proto.StateNeedsYou,
				TurnError: "HTTP 409: selected model is unavailable", TurnErrorKind: proto.TurnErrorUser, UpdatedAt: now}
			leader := TodoAgent{MachineID: "mac", SessionID: "task-leader", Cwd: "/code/app", Source: sourceLeader, LinkedAt: now}
			putTodo(s, Todo{ID: "root", Origin: "main", Supervision: &Supervision{Supervisor: "main"}, Agents: []TodoAgent{leader}})
			putTodo(s, Todo{ID: "worker", Origin: "mac/task-leader", PartOf: "root", Supervision: &Supervision{Supervisor: "mac/task-leader"},
				Agents: []TodoAgent{{MachineID: c.MachineID, SessionID: c.SessionID, Cwd: c.Cwd, Source: sourceWorker, Via: "root"}}})
			rows := []proto.Session{{SessionID: "main", Assistant: true, Status: proto.StatusIdle},
				{SessionID: leader.SessionID, Cwd: leader.Cwd, Status: proto.StatusIdle}, c}
			ft.f.setSessions("mac", rows...)
			ft.d.setSessions("mac", rows)

			w := workerror.ManualErrorWork(i18n.ZhHans, c)
			w.TurnAt = now
			if tc.owner {
				w = workerror.LimitUnknownWork(i18n.ZhHans, c)
				w.TurnAt = now
			}
			id := s.openCard(c.MachineID, c, *w)
			w.InteractionID = id
			s.work.mu.Lock()
			s.work.entries[[2]string{c.MachineID, c.SessionID}] = &db.SessionWork{
				MachineID: c.MachineID, SessionID: c.SessionID, TurnAt: now, UpdatedAt: now, InteractionID: id, Work: *w}
			s.work.mu.Unlock()
			ix := workCard(c.MachineID, c, *w, id)
			s.askOnPhone([]proto.Interaction{ix})
			t.Cleanup(func() { s.askOnPhone(nil) })
			waitFor(t, "the work card routed to the supervisor", func() bool {
				return len(s.heldAsks("worker", "mac/task-leader")) == 1
			})

			mainCall := func(name string, args map[string]any) (string, error) {
				return s.runTool(ctx, "mac", "main", name, mustMarshalJSON(t, args))
			}
			leaderCall := func(name string, args map[string]any) proto.ToolResult {
				return s.mcpCall(ctx, "mac", leader.SessionID, name, mustMarshalJSON(t, args), false)
			}
			read := leaderCall("agent_read", map[string]any{"todo_id": "worker"})
			if read.IsError || !strings.Contains(resultText(read), "model=original-model") || !strings.Contains(resultText(read), "effort=high") {
				t.Fatalf("scoped model read: %s", resultText(read))
			}
			if reply, err := mainCall("agent_send", map[string]any{"session_id": c.SessionID, "text": "", "model": "replacement-model", "effort": "xhigh"}); err != nil ||
				!strings.Contains(reply, "no turn was started") {
				t.Fatalf("settings-only send: %s, %v", reply, err)
			}
			modes := modeCalls(ft.f, c.SessionID)
			if len(modes) != 1 || modes[0]["model"] != "replacement-model" ||
				modes[0]["effort"] != "xhigh" || len(sendsTo(ft.f, "mac", c.SessionID)) != 0 {
				t.Fatalf("settings update should be a single modes call: %v", modes)
			}
			if _, ok := s.pendingIx(id); !ok {
				t.Fatal("settings update answered the card")
			}
			q := ix.Questions[0]
			option := q.Options[1].Label
			if tc.resume {
				option = q.Options[0].Label
			}
			answers := map[string]string{q.Question: option}
			answer := map[string]any{"session_id": c.SessionID, "interaction_id": id, "answers": answers}
			if _, err := mainCall("interaction_answer", answer); err == nil || !strings.Contains(err.Error(), "worker's supervisor") {
				t.Fatalf("Main answered before the supervisor escalated: %v", err)
			}
			if tc.forward {
				escalation := map[string]any{"todo_id": "worker", "reason": "The chosen model needs a decision", "recommend": "Change models"}
				if got := leaderCall("ask_escalate", escalation); got.IsError {
					t.Fatalf("forward: %s", resultText(got))
				}
				if got := leaderCall("interaction_answer", answer); !got.IsError || !strings.Contains(resultText(got), "Main holds this question") {
					t.Fatalf("former adjudicator did not receive Main's route: %s", resultText(got))
				}
				if tc.owner {
					if _, err := mainCall("ask_escalate", escalation); err != nil {
						t.Fatal(err)
					}
					if _, err := mainCall("interaction_answer", answer); err == nil || !strings.Contains(err.Error(), "waiting for the owner") {
						t.Fatalf("Main answered the owner's card: %v", err)
					}
					if err := s.resolveAnswer(devicewire.WithOwnerAnswer(ctx), id, proto.Resolution{Answers: answers}, true, nil, nil); err != nil {
						t.Fatal(err)
					}
				} else if _, err := mainCall("interaction_answer", answer); err != nil {
					t.Fatal(err)
				}
			} else if got := leaderCall("interaction_answer", answer); got.IsError {
				t.Fatalf("supervisor could not pause its card: %s", resultText(got))
			}
			waitFor(t, "the work-card action", func() bool {
				e, _ := s.workEntry([2]string{"mac", c.SessionID})
				return e.InteractionID == ""
			})
			if _, ok := s.pendingIx(id); ok {
				t.Fatal("answered card is still pending")
			}
			ft.f.mu.Lock()
			var sends []map[string]any
			for _, send := range ft.f.agentSent {
				if send["session_id"] == c.SessionID {
					sends = append(sends, send)
				}
			}
			ft.f.mu.Unlock()
			e, _ := s.workEntry([2]string{"mac", c.SessionID})
			if tc.resume {
				if len(sends) != 1 || sends[0]["apply_switch"] != true || e.InteractionID != "" {
					t.Fatalf("continue did not send once with staged settings: sends %v, card %q", sends, e.InteractionID)
				}
			} else if len(sends) != 0 || !e.Work.Deferred {
				t.Fatalf("pause was not local: sends %v, deferred %v", sends, e.Work.Deferred)
			}
		})
	}
}
