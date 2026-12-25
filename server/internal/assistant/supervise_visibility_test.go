package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/autosupervise"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestSupervisionSignalsAndCardsCarryFullSessionIDs(t *testing.T) {
	s, _ := newQuietService(t)
	for _, id := range []string{"codex-5825a4f2-1234-4321-8254-0123456789ab", "agy-6183a4f2-1234-4321-8254-0123456789ab"} {
		t.Run(id, func(t *testing.T) {
			const todoID, cardID, to = "todo_example", "ix_example", "conv1"
			putTodo(s, Todo{ID: todoID, Title: "Example task", Supervision: &Supervision{Supervisor: to}})
			s.fleet.mu.Lock()
			s.fleet.interactions = map[string]*pending{cardID: {
				ix:    proto.Interaction{ID: cardID, Kind: proto.IxQuestion, MachineID: "box", SessionID: id},
				route: &askRoute{todo: todoID, to: to},
			}}
			s.fleet.mu.Unlock()
			entry, ok := s.digestEntry(t.Context(), superviseSignal{
				Todo: todoID, Kind: sigWorkerInput, Machine: "box", Session: id, Key: cardID, To: to,
			}, "")
			if !ok {
				t.Fatal("question did not build a supervision entry")
			}
			entries := []prompts.SuperviseEntry{entry}
			main := s.renderQueuedDigest(t.Context(), to, entries)
			leader := prompts.RenderWorkerSupervise(entries)
			if strings.Count(main, "session_id="+id) != 2 || !strings.Contains(leader, "session_id="+id) ||
				strings.Contains(main+leader, "session_id="+id[:8]+"\n") {
				t.Fatalf("expected full worker and card IDs in the supervision messages:\nMain: %s\nSupervisor: %s", main, leader)
			}
		})
	}
}

func TestTodoViewsProjectPendingAutomaticSupervision(t *testing.T) {
	s, _ := newQuietService(t)
	worker := TodoAgent{MachineID: "box", SessionID: "agy-6183a4f2-1234-4321-8254-0123456789ab"}
	leader := TodoAgent{MachineID: "box", SessionID: "codex-5825a4f2-1234-4321-8254-0123456789ab", Source: sourceLeader}
	const id = "todo_example"
	for _, tc := range []struct {
		name, source   string
		autoSupervisor bool
		agents         []TodoAgent
		want           bool
	}{
		{"asked for", "plan", true, []TodoAgent{worker}, true},
		{"not asked for", "plan", false, []TodoAgent{worker}, false},
		{"explicit transfer to Main", autosupervise.Explicit, true, []TodoAgent{worker}, false},
		{"supervisor attached", "plan", true, []TodoAgent{worker, leader}, false},
		{"no worker", "plan", true, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			putTodo(s, Todo{ID: id, Title: "Example task", Agents: tc.agents,
				Supervision: &Supervision{Supervisor: "conv1", SupervisorSource: tc.source, AutoSupervisor: tc.autoSupervisor}})
			list, err := s.listedTodos(t.Context(), true)
			if err != nil || len(list) != 1 || list[0].SupervisorPending != tc.want {
				t.Fatalf("list pending want %v: %+v, %v", tc.want, list, err)
			}
			detail, found, err := s.viewedTodo(t.Context(), id)
			if err != nil || !found || detail.SupervisorPending != tc.want {
				t.Fatalf("detail pending want %v: %+v, %v", tc.want, detail, err)
			}
		})
	}
}

func TestAgentSendOmitsSideConversationSender(t *testing.T) {
	s, f := newQuietService(t)
	ctx := context.Background()
	assigned, err := s.createTodo(ctx, "Example task", "Fix and verify the example task.", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	s.superviseTodo(ctx, assigned.ID, "conv1", []string{"Tests pass"}, 30)
	if err := s.linkTodoAgent(ctx, assigned.ID, "box", "s1abcdef", "Example task", "/code/app", "claude"); err != nil {
		t.Fatal(err)
	}
	f.setSessions("box", proto.Session{SessionID: "s1abcdef", MachineID: "box", Cwd: "/code/app", Agent: "claude", Status: proto.StatusIdle})
	args := json.RawMessage(`{"session_id":"s1abcdef","text":"Can you explain a different change?"}`)
	if _, err := s.runTool(ctx, "server", "conv-other", "agent_send", args); err != nil {
		t.Fatal(err)
	}
	messages := sentToAgent(f)
	want := `<persona-context kind="side-conversation">
This message does not replace or complete your assigned task. Answer it separately, then continue that task.
</persona-context>
<persona-side-conversation />
Can you explain a different change?`
	if len(messages) != 1 || messages[0] != want {
		t.Fatalf("side instruction = %q, want %q", messages, want)
	}
	if _, err := s.runTool(ctx, "server", "conv1", "agent_send", args); err != nil {
		t.Fatal(err)
	}
	messages = sentToAgent(f)
	if len(messages) != 2 || messages[1] != "Can you explain a different change?" {
		t.Fatalf("owner instruction misclassified: %q", messages)
	}
	f.setSessions("box", proto.Session{SessionID: "s2abcdef", MachineID: "box", Cwd: "/code/app", Agent: "claude", Status: proto.StatusIdle})
	unassigned := json.RawMessage(`{"session_id":"s2abcdef","text":"Can you explain a different change?"}`)
	if _, err := s.runTool(ctx, "server", "conv-other", "agent_send", unassigned); err != nil {
		t.Fatal(err)
	}
	messages = sentToAgent(f)
	if len(messages) != 3 || messages[2] != "Can you explain a different change?" {
		t.Fatalf("unassigned instruction misclassified: %q", messages)
	}
}

func TestSupervisionInfoNeverWakes(t *testing.T) {
	s, f := newQuietService(t)
	s.signal(superviseSignal{Todo: "todo_example", Kind: sigWorkerInput, Report: upReportProgress, Key: "step-1"})
	if len(s.supervise.Pending) != 0 || s.supervise.Timer != nil || len(f.notices()) != 0 {
		t.Fatal("an info update scheduled a main-conversation wake")
	}
	if (superviseSignal{Kind: sigWorkerStopped}).level() != supervisionTriage {
		t.Fatal("a stopped task is not triage")
	}
}

func TestDigestDedupDoesNotWakeMainTwice(t *testing.T) {
	s, f := newQuietServiceOn(t, &memStore{})
	ctx := context.Background()
	assigned, err := s.createTodo(ctx, "Example task", "Collect task evidence.", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	s.superviseTodo(ctx, assigned.ID, "conv1", []string{"Evidence collected"}, 30)
	g := superviseSignal{Todo: assigned.ID, Kind: sigWorkerStopped, Key: "first-turn", Detail: "No task handoff occurred."}
	s.signal(g)
	waitFor(t, "first synthetic supervision wake", func() bool { return len(f.notices()) == 1 })
	g.At = time.Now().Add(-time.Minute)
	s.signal(g)
	// Make dispatch due synchronously, without a wall-clock sleep or changing the deduplication clock.
	b := &s.supervise
	b.mu.Lock()
	if b.Timer != nil {
		b.Timer.Stop()
	}
	b.Timer, b.Told = nil, nil
	b.mu.Unlock()
	s.sendDigest(ctx)
	if notices := f.notices(); len(notices) != 1 {
		t.Fatalf("unchanged task/Agent/status/summary woke main again: %q", notices)
	}
}

func TestSupervisionSummaryDedupPersists(t *testing.T) {
	ctx := context.Background()
	st := &memStore{}
	s, _ := newQuietServiceOn(t, st)
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	entry := prompts.SuperviseEntry{ID: "todo_example", Session: "agent-example", Last: "Still waiting for task evidence."}
	g := superviseSignal{Todo: entry.ID, Machine: "example-machine", Session: entry.Session, Kind: sigWorkerStopped, Key: "turn-one"}
	out, _, _, err := s.reserveSupervision(ctx, []prompts.SuperviseEntry{entry}, []superviseSignal{g}, now)
	if err != nil || len(out) != 1 {
		t.Fatalf("first reservation: %v, %v", out, err)
	}
	// A restarted manager has no in-memory sent keys; its Postgres setting still prevents the duplicate.
	restarted, _ := newQuietServiceOn(t, st)
	g.Minutes = 12
	g.Detail = "A later render of the same stop."
	out, _, _, err = restarted.reserveSupervision(ctx, []prompts.SuperviseEntry{entry}, []superviseSignal{g}, now.Add(12*time.Minute))
	if err != nil || len(out) != 0 {
		t.Fatalf("unchanged summary woke after restart: %v, %v", out, err)
	}
	out, _, _, err = restarted.reserveSupervision(ctx, []prompts.SuperviseEntry{entry}, []superviseSignal{g}, now.Add(30*time.Minute))
	if err != nil || len(out) != 0 {
		t.Fatalf("unchanged routine deduplication expired: %v, %v", out, err)
	}
}

func TestSupervisionDedupKeepsNewInformation(t *testing.T) {
	for _, changed := range []string{"task", "agent", "kind", "turn"} {
		t.Run(changed, func(t *testing.T) {
			s, _ := newQuietServiceOn(t, &memStore{})
			e := prompts.SuperviseEntry{ID: "todo_example", Session: "agent-example", Last: "No task delivery yet."}
			g := superviseSignal{Todo: e.ID, Session: e.Session, Kind: sigWorkerStopped, Key: "one"}
			now := time.Now()
			if _, _, _, err := s.reserveSupervision(context.Background(), []prompts.SuperviseEntry{e}, []superviseSignal{g}, now); err != nil {
				t.Fatal(err)
			}
			switch changed {
			case "task":
				g.Todo = "another-task"
			case "agent":
				g.Session = "another-agent"
			case "kind":
				g.Kind = sigWorkerFault
			case "turn":
				g.Key = "two"
			}
			out, _, _, err := s.reserveSupervision(context.Background(), []prompts.SuperviseEntry{e}, []superviseSignal{g}, now.Add(time.Minute))
			if err != nil || len(out) != 1 {
				t.Fatalf("new information suppressed: %v, %v", out, err)
			}
		})
	}
}

// A retry's failure or start goes through while the stopped agent's last words stay the same. A restarted manager
// suppresses a signal it already delivered.
func TestSupervisionDedupKeepsEachNewEvent(t *testing.T) {
	for _, c := range []struct{ name, kind, first, next string }{
		{"a retry that fails the same way", sigWorkerFault, "The new tab's shell did not take the start line.", "retry 1: The new tab's shell did not take the start line."},
		{"another retry that started", sigWorkerFault, "retry 1", "retry 2"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx := context.Background()
			st := &memStore{}
			s, _ := newQuietServiceOn(t, st)
			now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
			e := prompts.SuperviseEntry{ID: "todo_example", Session: "agent-example", Last: "Two ways to roll it out: A or B."}
			g := superviseSignal{Todo: e.ID, Session: e.Session, Kind: c.kind, Key: c.first, Detail: "Synthetic detail."}
			reserve := func(s *Service, at time.Time) int {
				out, _, _, err := s.reserveSupervision(ctx, []prompts.SuperviseEntry{e}, []superviseSignal{g}, at)
				if err != nil {
					t.Fatal(err)
				}
				return len(out)
			}
			if reserve(s, now) != 1 {
				t.Fatal("the first event was not told")
			}
			restarted, _ := newQuietServiceOn(t, st)
			if reserve(restarted, now.Add(5*time.Minute)) != 0 {
				t.Fatal("the same event was told twice")
			}
			g.Key = c.next
			if reserve(restarted, now.Add(6*time.Minute)) != 1 {
				t.Fatalf("the new event (key %q) was folded into the one before (key %q)", c.next, c.first)
			}
		})
	}
}

// Two distinct turns can have identical replies.
func TestSupervisionDedupPreservesDistinctTurnsWithTheSameWords(t *testing.T) {
	for _, kind := range []string{sigWorkerStopped, sigWorkerFault} {
		t.Run(kind, func(t *testing.T) {
			ctx := context.Background()
			s, _ := newQuietServiceOn(t, &memStore{})
			now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
			e := prompts.SuperviseEntry{ID: "todo_example", Session: "agent-example", Last: "Still waiting for task evidence."}
			g := superviseSignal{Todo: e.ID, Session: e.Session, Kind: kind, Key: "2026-11-01T12:00:00Z"}
			if out, _, _, err := s.reserveSupervision(ctx, []prompts.SuperviseEntry{e}, []superviseSignal{g}, now); err != nil || len(out) != 1 {
				t.Fatalf("first: %v, %v", out, err)
			}
			g.Key = "2026-11-01T12:10:00Z"
			if out, _, _, err := s.reserveSupervision(ctx, []prompts.SuperviseEntry{e}, []superviseSignal{g}, now.Add(10*time.Minute)); err != nil || len(out) != 1 {
				t.Fatalf("a distinct turn with the same words was discarded: %v, %v", out, err)
			}
		})
	}
}

func TestSupervisionReservationRollbackAndFailure(t *testing.T) {
	st := &memStore{}
	s, _ := newQuietServiceOn(t, st)
	ctx := context.Background()
	e := prompts.SuperviseEntry{ID: "todo_example", Last: "Synthetic summary."}
	g := superviseSignal{Todo: e.ID, Kind: sigWorkerStopped}
	now := time.Now()
	_, _, rollback, err := s.reserveSupervision(ctx, []prompts.SuperviseEntry{e}, []superviseSignal{g}, now)
	if err != nil {
		t.Fatal(err)
	}
	rollback()
	out, _, _, err := s.reserveSupervision(ctx, []prompts.SuperviseEntry{e}, []superviseSignal{g}, now.Add(time.Second))
	if err != nil || len(out) != 1 {
		t.Fatalf("failed delivery poisoned retry: %v, %v", out, err)
	}
	st.failKey(superviseDedupKey, errors.New("synthetic read failure"))
	_, kept, _, err := s.reserveSupervision(ctx, []prompts.SuperviseEntry{e}, []superviseSignal{g}, now.Add(time.Minute))
	if err == nil || len(kept) != 1 {
		t.Fatal("read failure was treated as an empty successful history")
	}
}

func TestSupervisionRegisteredBeforeDispatch(t *testing.T) {
	s, f := newQuietService(t)
	ctx := context.Background()
	f.onAssistantSend = func(_ *fakeHub, _ map[string]any) {
		if !s.supervising("conv1") {
			t.Error("a tool call made during dispatch found no supervision hold") // a card it raises must still promote the turn
		}
	}
	if err := s.deliverRelay(ctx, "server", "conv1", relayMsg{Tool: superviseTool, Text: "Synthetic supervision."}); err != nil {
		t.Fatal(err)
	}
	if !s.supervising("conv1") {
		t.Fatal("dispatch released its own supervision hold")
	}
	f.onAssistantSend = nil
	f.failAssistant = errors.New("synthetic dispatch failure")
	if err := s.deliverRelay(ctx, "server", "conv1", relayMsg{Tool: superviseTool}); err == nil {
		t.Fatal("dispatch failure ignored")
	}
	if s.supervising("conv1") {
		t.Fatal("failed dispatch left unrelated user input held")
	}
}
