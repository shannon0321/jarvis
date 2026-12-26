package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/membership"
	"github.com/shannon0321/jarvis/server/internal/assistant/sessioncap"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistant/toolreg"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func (s *Service) runTool(ctx context.Context, machine, self, name string, args json.RawMessage) (string, error) {
	res, err := s.runToolResult(ctx, machine, self, name, args)
	if err != nil {
		return "", err
	}
	return resultText(res), nil
}

func (s *Service) runToolResult(ctx context.Context, machine, self, name string, args json.RawMessage) (proto.ToolResult, error) {
	entry, ok := s.toolRegistry(nil, nil).Builtin(name)
	if !ok || assistantHandlers[name] == nil {
		return proto.ToolResult{}, fmt.Errorf("unknown tool %s", name)
	}
	return entry.Invoke(ctx, toolreg.CallContext{MachineID: machine, SessionID: self, Role: string(sessioncap.Assistant)}, args)
}

func runJSON(t *testing.T, s *Service, self, name string, args map[string]any) (string, error) {
	t.Helper()
	return s.runTool(t.Context(), "server", self, name, mustMarshalJSON(t, args))
}

func runResult(t *testing.T, s *Service, self, name string, args map[string]any) (proto.ToolResult, error) {
	t.Helper()
	return s.runToolResult(t.Context(), "server", self, name, mustMarshalJSON(t, args))
}

// agent_send with interrupt stops a working agent's turn and sends the new instruction right after it; an agent not
// working is not stopped (the text still goes); assistant conversations are not its to stop.
func TestAgentInterruptQueuesFollowUpBehindOwnerQuestion(t *testing.T) {
	s, f := newQuietService(t)
	f.setSessions("box", proto.Session{SessionID: "s1abcdef", MachineID: "box", Agent: "codex", Status: proto.StatusBlocked})
	f.answerNode("session.interrupt", func(string, json.RawMessage) (any, error) {
		return nil, &rpc.Error{Code: proto.CodeInteractionPending, Data: json.RawMessage(`{"delivered":"none"}`)}
	})
	f.answerNode(DeviceSessionSend, func(string, json.RawMessage) (any, error) {
		return map[string]bool{"queued": true, "held_for_interaction": true}, nil
	})
	result, err := runResult(t, s, "conv1", "agent_send", map[string]any{
		"session_id": "s1abcdef", "interrupt": true, "text": "Follow-up after the question",
	})
	if err != nil || !strings.Contains(resultText(result), "until the owner answers") {
		t.Fatalf("interrupt with a follow-up: %+v, %v", result, err)
	}
	assertAssignmentReceipt(t, result, "", "waiting")
}

func TestAgentInterrupt(t *testing.T) {
	s, f := newQuietService(t)
	f.setSessions("box", proto.Session{SessionID: "s1abcdef", MachineID: "box", Cwd: "/code/app", Agent: "claude",
		Status: proto.StatusWorking, State: proto.StateWorking, UpdatedAt: time.Now()})

	res, err := runJSON(t, s, "conv1", "agent_send", map[string]any{"session_id": "s1abcdef", "interrupt": true, "text": "别等 CI 了，先把测试修好"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res, "Stopped") || !strings.Contains(res, "not undone") {
		t.Fatalf("result: %s", res)
	}
	if got := f.interrupted(); len(got) != 1 || got[0] != "box/s1abcdef" {
		t.Fatalf("interrupted %v", got)
	}
	if sent := sentToAgent(f); len(sent) != 1 || sent[0] != "别等 CI 了，先把测试修好" {
		t.Fatalf("sent %q", sent)
	}

	// Idle: nothing to stop; just stopping says so, then is sent as is.
	f.setSessions("box", proto.Session{SessionID: "s1abcdef", MachineID: "box", Cwd: "/code/app", Agent: "claude",
		Status: proto.StatusIdle, State: proto.StateIdle, UpdatedAt: time.Now()})
	if res, err := runJSON(t, s, "conv1", "agent_send", map[string]any{"session_id": "s1abcdef", "interrupt": true, "text": ""}); err != nil ||
		!strings.Contains(res, "nothing to stop") {
		t.Fatalf("idle: %s %v", res, err)
	}
	if res, err := runJSON(t, s, "conv1", "agent_send", map[string]any{"session_id": "s1abcdef", "interrupt": true, "text": "接着做"}); err != nil ||
		!strings.Contains(res, "was not working: sent") {
		t.Fatalf("idle then: %s %v", res, err)
	}
	if got := len(f.interrupted()); got != 1 {
		t.Fatalf("an idle agent was interrupted: %d", got)
	}

	// Not an assistant conversation; not a read-only source.
	f.setSessions("box", proto.Session{SessionID: "asst0001", MachineID: "box", Assistant: true, Status: proto.StatusWorking},
		proto.Session{SessionID: "ro000001", MachineID: "box", Status: proto.StatusWorking, SourceKind: "codex_history",
			Capabilities: &proto.SessionCapabilities{Read: true}, ReadOnlyReason: "只读"})
	for _, id := range []string{"asst0001", "ro000001"} {
		if _, err := runJSON(t, s, "conv1", "agent_send", map[string]any{"session_id": id, "interrupt": true, "text": ""}); err == nil {
			t.Fatalf("%s was interrupted", id)
		}
	}
	if got := len(f.interrupted()); got != 1 {
		t.Fatalf("interrupted %d", got)
	}
}

func TestAgentInterruptWithoutTextOnlyCallsNativeControl(t *testing.T) {
	for _, tc := range []struct {
		agent, status string
		text          any
	}{
		{"claude", proto.StatusWorking, nil},
		{"codex", proto.StatusBlocked, nil},
		{"agy", proto.StatusWorking, ""},
		{"omp", proto.StatusWorking, " \n\t"},
	} {
		t.Run(tc.agent, func(t *testing.T) {
			s, f := newQuietService(t)
			const id = "s1abcdef"
			f.setSessions("box", proto.Session{SessionID: id, Agent: tc.agent, Status: tc.status, UpdatedAt: time.Now()})
			args := map[string]any{"session_id": id, "interrupt": true}
			if tc.text != nil {
				args["text"] = tc.text
			}
			result, err := runJSON(t, s, "conv1", "agent_send", args)
			if err != nil || !strings.HasPrefix(result, "Stopped ") {
				t.Fatalf("interrupt = %q, %v", result, err)
			}
			if got := f.interrupted(); !slices.Equal(got, []string{"box/" + id}) {
				t.Fatalf("interrupts = %v", got)
			}
			if got := sentToAgent(f); len(got) != 0 {
				t.Fatalf("interrupt sent messages: %q", got)
			}
		})
	}
}

// agent_send with a task makes an agent the main conversation did not hand out one of its supervised tasks (a todo
// with the agent, a card in the feed), whose report gets to the main conversation in a Supervision message.
func TestAgentSendTaskAdoptsAndReport(t *testing.T) {
	s, f := newQuietService(t)
	ctx := context.Background()
	f.setSessions("box", proto.Session{SessionID: "s1abcdef", MachineID: "box", Cwd: "/code/app", Agent: "claude", Title: "修登录页",
		Status: proto.StatusWorking, State: proto.StateWorking, UpdatedAt: time.Now()})

	// Not supervised yet: a report reaches nobody, and says so without failing.
	if res := s.agentTool(ctx, "box", "s1abcdef", "report_to_supervisor", json.RawMessage(`{"kind":"question","text":"用哪个分支？"}`)); res.IsError ||
		!strings.Contains(res.Content[0].Text, "Nobody receives this") {
		t.Fatalf("unsupervised report: %+v", res)
	}

	res, err := runJSON(t, s, "conv1", "agent_send", map[string]any{"session_id": "s1abcdef", "text": "go on",
		"task": map[string]any{"title": "修登录页", "done_when": []string{"PR 合并到 master", "截图贴进 PR"}, "check_in": "30m"}})
	if err != nil {
		t.Fatal(err)
	}
	todo := onlyTodo(s)
	if !strings.Contains(res, todo.ID) || todo.Title != "修登录页" || todo.Origin != "conv1" || len(todo.Agents) != 1 ||
		todo.Agents[0].SessionID != "s1abcdef" {
		t.Fatalf("task: %s\n%+v", res, todo)
	}
	if v := todo.Supervision; v == nil || v.Supervisor != "conv1" || len(v.DoneWhen) != 2 || v.NextCheckAt == nil ||
		v.NextCheckAt.Sub(todo.CreatedAt) < 29*time.Minute || v.NextCheckAt.Sub(todo.CreatedAt) > 31*time.Minute {
		t.Fatalf("supervision: %+v", todo.Supervision)
	}
	if !strings.Contains(feedKinds(s, "conv1"), "task") {
		t.Fatalf("feed: %s", feedKinds(s, "conv1"))
	}
	// The Agent gets the criteria numbered with its message, as a new task's prompt has them: the caller states them
	// once, in task.done_when, whatever harness either side runs on.
	f.mu.Lock()
	sent, _ := f.agentSent[len(f.agentSent)-1]["text"].(string)
	f.mu.Unlock()
	if !strings.HasPrefix(sent, "go on\n\nAcceptance criteria (check each one):\n1. PR 合并到 master\n2. 截图贴进 PR\n") {
		t.Fatalf("the Agent got:\n%s", sent)
	}
	if strings.Contains(res, "PR 合并到 master") {
		t.Fatalf("the answer repeats the criteria:\n%s", res)
	}

	// Its report goes to the main conversation as a Supervision message.
	args := `{"kind":"question","text":"两种走法：A 先灰度，B 直接全量。选哪个？","evidence":["https://github.com/o/r/pull/901"]}`
	if res := s.agentTool(ctx, "box", "s1abcdef", "report_to_supervisor", json.RawMessage(args)); res.IsError ||
		!strings.Contains(res.Content[0].Text, "Sent to your supervisor") {
		t.Fatalf("report: %+v", res)
	}
	waitFor(t, "the message", func() bool { return len(f.notices()) == 1 })
	n := f.notices()[0]
	for _, want := range []string{"📋 Supervision", "Task “修登录页”", "the worker needs input", "A 先灰度，B 直接全量",
		"- https://github.com/o/r/pull/901", "signal=worker_input"} {
		if !strings.Contains(n, want) {
			t.Errorf("message lacks %q:\n%s", want, n)
		}
	}

	// A bad kind or an empty text is refused; too many reports in the window are too.
	for _, bad := range []string{`{"kind":"chat","text":"x"}`, `{"kind":"progress","text":"  "}`} {
		if res := s.agentTool(ctx, "box", "s1abcdef", "report_to_supervisor", json.RawMessage(bad)); !res.IsError {
			t.Fatalf("%s accepted", bad)
		}
	}
	for i := 1; i < reportLimit; i++ {
		if res := s.agentTool(ctx, "box", "s1abcdef", "report_to_supervisor", json.RawMessage(`{"kind":"progress","text":"在跑测试"}`)); res.IsError {
			t.Fatalf("report %d: %+v", i, res)
		}
	}
	if res := s.agentTool(ctx, "box", "s1abcdef", "report_to_supervisor", json.RawMessage(`{"kind":"progress","text":"在跑测试"}`)); !res.IsError {
		t.Fatal("the limit let one more through")
	}

	// Another conversation's task stays that conversation's.
	other, err := s.createTodo(ctx, "别人的", "x", "conv2", "")
	if err != nil {
		t.Fatal(err)
	}
	f.setSessions("box", proto.Session{SessionID: "s2abcdef", MachineID: "box", Cwd: "/code/app", Agent: "claude", Status: proto.StatusIdle})
	if err := s.linkTodoAgent(ctx, other.ID, "box", "s2abcdef", "别人的", "/code/app", "claude"); err != nil {
		t.Fatal(err)
	}
	if _, err := runJSON(t, s, "conv1", "agent_send", map[string]any{"session_id": "s2abcdef", "text": "go on",
		"task": map[string]any{"title": "接手"}}); err == nil ||
		!strings.Contains(err.Error(), "another conversation") {
		t.Fatalf("took another conversation's task: %v", err)
	}
}

// A progress report cannot replace a pending question, even if it came from a supervisor Agent.
func TestReportSignalIDs(t *testing.T) {
	s, _, todo := newSupervisedService(t)
	holdDigests(s)
	worker := todo.Agents[0]
	q := superviseSignal{Todo: todo.ID, Machine: worker.MachineID, Session: worker.SessionID, Members: true,
		Kind: sigWorkerInput, Report: upReportQuestion, Key: "question", Detail: "Which branch?", NotBefore: time.Now().Add(time.Hour)}
	s.queueSignal(q)
	for _, up := range []bool{false, true} {
		p := q
		p.Report, p.Key, p.SupervisorUp = upReportProgress, "progress", up
		s.queueSignal(p)
	}
	s.supervise.mu.Lock()
	defer s.supervise.mu.Unlock()
	if got := s.supervise.Pending[q.id()]; len(s.supervise.Pending) != 1 || got.Key != q.Key || got.Detail != q.Detail || !got.urgent() {
		t.Fatalf("progress changed the pending question: %+v", s.supervise.Pending)
	}
}

// Two queued questions keep both reports and their evidence. A progress report does not join them.
func TestReportsOfAKindAreJoined(t *testing.T) {
	a := superviseSignal{Todo: "todo_1", Kind: sigWorkerInput, Report: upReportQuestion, Key: "1", Detail: "用哪个分支？", Evidence: []string{"pr/1"}}
	b := superviseSignal{Todo: "todo_1", Kind: sigWorkerInput, Report: upReportQuestion, Key: "2", Detail: "要不要先停写？", Evidence: []string{"pr/1", "log"}}
	g := joinReports(a, b)
	if !strings.Contains(g.Detail, "用哪个分支？") || !strings.Contains(g.Detail, "要不要先停写？") || len(g.Evidence) != 2 || g.Key != "2" {
		t.Fatalf("joined: %+v", g)
	}
	merged := supervision.MergeQueuedSignals([]superviseSignal{a}, []superviseSignal{b, {Todo: "todo_1", Kind: sigWorkerInput, Report: upReportProgress, Key: "3", Detail: "跑测试"}})
	if len(merged) != 1 || !strings.Contains(merged[0].Detail, "用哪个分支？") || !strings.Contains(merged[0].Detail, "要不要先停写？") {
		t.Fatalf("merged: %+v", merged)
	}
}

// A report is the task's progress (kind, a line of its text) on the ledger the apps get, without touching what
// the ledger's review is keyed on; a ledger write afterwards keeps it.
func TestReportIsTheTasksProgress(t *testing.T) {
	s, _ := newQuietService(t)
	ctx := context.Background()
	todo, err := s.createTodo(ctx, "迁移数据库", "x", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	s.superviseTodo(ctx, todo.ID, "conv1", []string{"迁移完成"}, 0)
	if err := s.linkTodoAgent(ctx, todo.ID, "box", "s1abcdef", "迁移数据库", "/code/app", "claude"); err != nil {
		t.Fatal(err)
	}
	before := todoNow(s, todo.ID).Supervision.UpdatedAt
	res := s.agentTool(ctx, "box", "s1abcdef", "report_to_supervisor", json.RawMessage(`{"kind":"progress","text":"在跑迁移脚本\n第二行"}`))
	if res.IsError {
		t.Fatalf("report: %+v", res)
	}
	v := todoNow(s, todo.ID).Supervision
	if p := v.Progress; p == nil || p.Kind != "progress" || p.Text != "在跑迁移脚本 第二行" || p.At.IsZero() {
		t.Fatalf("progress: %+v", v.Progress)
	}
	if !v.UpdatedAt.Equal(before) {
		t.Fatal("the report moved the ledger's updated_at (the review key)")
	}
	if _, _, err := s.updateSupervision(ctx, todo.ID, func(v *Supervision) bool { v.ExpectMinutes = 40; return true }); err != nil {
		t.Fatal(err)
	}
	if v := todoNow(s, todo.ID).Supervision; v.Progress == nil || v.Progress.Kind != "progress" || v.ExpectMinutes != 40 {
		t.Fatalf("after a ledger write: %+v", v)
	}
	raw, _ := json.Marshal(formatTodo(todoNow(s, todo.ID)))
	if !strings.Contains(string(raw), `"progress":{"kind":"progress","text":"在跑迁移脚本 第二行"`) {
		t.Fatalf("the apps do not get it: %s", raw)
	}
	// Progress stays off the conversation's stream; a question goes in it.
	if strings.Contains(feedKinds(s, "conv1"), "report") {
		t.Fatalf("a progress report is in the feed: %s", feedKinds(s, "conv1"))
	}
	if res := s.agentTool(ctx, "box", "s1abcdef", "report_to_supervisor", json.RawMessage(`{"kind":"question","text":"要不要先停写？"}`)); res.IsError {
		t.Fatalf("question: %+v", res)
	}
	if !strings.Contains(feedKinds(s, "conv1"), "report") {
		t.Fatalf("the question is not in the feed: %s", feedKinds(s, "conv1"))
	}
	if p := todoNow(s, todo.ID).Supervision.Progress; p.Kind != "question" {
		t.Fatalf("progress after the question: %+v", p)
	}
}

func TestAgentInterruptRetiresWithdrawnPermission(t *testing.T) {
	s, f := newQuietService(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	const mid, sid = "box", "s1abcdef"
	devs := newFleetDevs()
	devs.add(mid, "Box")
	devs.add("server", "Server")
	s.devs = devs
	row := proto.Session{MachineID: mid, SessionID: sid, Cwd: "/code/app", Agent: "claude",
		Status: proto.StatusBlocked, State: proto.StateNeedsYou, UpdatedAt: time.Now()}
	f.setSessions(mid, row)
	devs.setSessions(mid, []proto.Session{row})
	todo, err := s.createTodo(ctx, "Inspect the build", "Read the build log.", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.linkTodoAgent(ctx, todo.ID, mid, sid, todo.Title, row.Cwd, row.Agent); err != nil {
		t.Fatal(err)
	}
	s.superviseTodo(ctx, todo.ID, "conv1", nil, 0)
	ix := proto.Interaction{ID: "ix-interrupted", MachineID: mid, SessionID: sid, Kind: proto.IxPermission, ToolName: "Bash"}
	go func() { _, _ = s.waitInteraction(ctx, ix) }()
	phase := func() string {
		current := todoNow(s, todo.ID)
		return current.Supervision.ControlPhaseFor(current)
	}
	waitFor(t, "permission holds the task", func() bool { return phase() == supervision.WaitingHuman })

	interrupted := make(chan struct{}, 1)
	f.answerNode("session.interrupt", func(string, json.RawMessage) (any, error) {
		interrupted <- struct{}{}
		return map[string]bool{"settled": true}, nil
	})
	f.answerNode(DeviceSessionSend, func(string, json.RawMessage) (any, error) {
		return map[string]string{"delivered": "sent"}, nil
	})
	if _, err := runJSON(t, s, "conv1", "agent_send", map[string]any{"session_id": sid, "interrupt": true, "text": "Continue with the summary"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-interrupted:
	case <-ctx.Done():
		t.Fatal("native interrupt did not run")
	}
	s.NodeEvent(mid, "interaction.cancel", json.RawMessage(`{"id":"ix-interrupted"}`))
	row.Status, row.State = proto.StatusWorking, proto.StateWorking
	f.setSessions(mid, row)
	devs.setSessions(mid, []proto.Session{row})
	if _, pending := s.pendingIx(ix.ID); pending || phase() != supervision.Running {
		t.Fatalf("withdrawn permission still holds the task: pending=%t, phase=%s", pending, phase())
	}
	list, err := runJSON(t, s, "conv1", "agents_list", map[string]any{})
	if err != nil || !strings.Contains(list, sid) || strings.Contains(list, "waiting for you:") {
		t.Fatalf("agents_list after resuming: %q, %v", list, err)
	}
}

// Redirecting the agent of this conversation's task shows in its feed as a line to the task, marked as cutting in.
func TestInterruptOfATaskIsInTheFeed(t *testing.T) {
	s, f := newQuietService(t)
	ctx := context.Background()
	todo, err := s.createTodo(ctx, "修登录页", "x", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	f.setSessions("box", proto.Session{SessionID: "s1abcdef", MachineID: "box", Cwd: "/code/app", Agent: "claude",
		Status: proto.StatusWorking, State: proto.StateWorking, UpdatedAt: time.Now()})
	if err := s.linkTodoAgent(ctx, todo.ID, "box", "s1abcdef", "修登录页", "/code/app", "claude"); err != nil {
		t.Fatal(err)
	}
	if _, err := runJSON(t, s, "conv1", "agent_send", map[string]any{"session_id": "s1abcdef", "interrupt": true, "text": "先修测试"}); err != nil {
		t.Fatal(err)
	}
	items, _, err := s.feed(ctx, "conv1", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	var routed string
	for _, it := range items {
		if it.Kind == feedRouted {
			routed = string(it.Body)
		}
	}
	if routed != `{"from":"assistant","interrupted":true,"machine_id":"box","session_id":"s1abcdef","text":"先修测试"}` {
		t.Fatalf("routed: %q (%s)", routed, feedKinds(s, "conv1"))
	}
	// Stopping without a new instruction adds nothing.
	n := len(items)
	if _, err := runJSON(t, s, "conv1", "agent_send", map[string]any{"session_id": "s1abcdef", "interrupt": true, "text": ""}); err != nil {
		t.Fatal(err)
	}
	if items, _, _ := s.feed(ctx, "conv1", time.Time{}); len(items) != n {
		t.Fatalf("a bare stop added to the feed: %s", feedKinds(s, "conv1"))
	}
}

// agent_send to an agent whose runtime only queued the message behind its turn says it is queued, not sent (#8097).
func TestAgentSendSaysQueued(t *testing.T) {
	s, f := newQuietService(t)
	f.setSessions("box", proto.Session{SessionID: "s1abcdef", MachineID: "box", Cwd: "/code/app", Agent: "pi",
		Status: proto.StatusWorking, State: proto.StateWorking, UpdatedAt: time.Now()})
	f.answerNode(DeviceSessionSend, func(string, json.RawMessage) (any, error) { return map[string]any{"ok": true, "queued": true}, nil })
	res, err := runJSON(t, s, "conv1", "agent_send", map[string]any{"session_id": "s1abcdef", "text": "看一下 CI"})
	if err != nil || !strings.HasPrefix(res, "Queued for") {
		t.Fatalf("queued: %s %v", res, err)
	}
}

func TestAgentSendClosedRuntimeNamesTheNextStep(t *testing.T) {
	for _, tc := range []struct{ code, data, want string }{
		{"unavailable", `{"delivered":"none"}`, "send again only once it shows idle (no task was made)"},
		{assistantwire.CodeDeliveryUnknown, `{"delivered":"unknown"}`, "the message may have arrived or may still arrive"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			s, f := newQuietService(t)
			cause := &rpc.Error{Code: tc.code, Message: "acp: connection closed", Data: json.RawMessage(tc.data)}
			f.setSessions("box", proto.Session{SessionID: "s1abcdef", MachineID: "box", Agent: "agy", Status: proto.StatusIdle})
			f.answerNode(DeviceSessionSend, func(string, json.RawMessage) (any, error) { return nil, cause })
			result, err := runResult(t, s, "conv1", "agent_send", map[string]any{"session_id": "s1abcdef", "text": "Check the build",
				"task": map[string]any{"title": "Check the build"}})
			if !errors.Is(err, cause) {
				t.Fatalf("lost original cause: %v", err)
			}
			refusal := resultText(toolreg.Result(result, err))
			if !strings.Contains(refusal, cause.Message) || !strings.Contains(refusal, tc.want) || strings.Count(refusal, "agent_read") != 1 {
				t.Fatalf("send refusal: %s", refusal)
			}
		})
	}
}

func pendingSignals(s *Service) int {
	s.supervise.mu.Lock()
	defer s.supervise.mu.Unlock()
	return len(s.supervise.Pending)
}

func TestWorkerStopsWithEvidenceOnlyAfterBackgroundWorkEnds(t *testing.T) {
	s, f, td := newSupervisedService(t)
	freezeDigestTimers(t.Context(), s)
	ctx := t.Context()
	worker := td.Agents[0]
	at := time.Now().UTC()
	due := at.Add(20 * time.Minute)
	if _, _, err := s.updateSupervision(ctx, td.ID, func(v *Supervision) bool {
		v.NextCheckAt = &due
		return true
	}); err != nil {
		t.Fatal(err)
	}
	row := proto.Session{
		MachineID: worker.MachineID, SessionID: worker.SessionID, LastText: "The checked result is ready.",
		Status: proto.StatusWorking, State: proto.StateWorking, Facets: &proto.SessionFacets{Turn: &proto.TurnState{ID: "turn-finished", StartedAt: at, Open: true}},
	}
	f.setSessions(worker.MachineID, row)
	res := s.agentTool(ctx, worker.MachineID, worker.SessionID, "report_to_supervisor", json.RawMessage(`{"kind":"done","text":"Completed","evidence":["test exited zero"]}`))
	if res.IsError || !strings.Contains(res.Content[0].Text, "Noted for your supervisor") {
		t.Fatalf("done report: %+v", res)
	}
	if pendingSignals(s) != 0 {
		t.Fatal("the done report produced a separate wake")
	}

	f.mu.Lock()
	row.Facets.Turn.Open = false // the fake's store holds this turn too, and answers lists under its lock
	f.mu.Unlock()
	row.Status, row.State = proto.StatusDone, proto.StateIdle
	row.BackgroundWorking = true
	s.workerTurnSettled(ctx, worker.MachineID, row)
	if pendingSignals(s) != 0 {
		t.Fatal("a foreground turn end woke the supervisor while background work was running")
	}
	row.BackgroundWorking = false
	s.workerTurnSettled(ctx, worker.MachineID, row)
	s.workerTurnSettled(ctx, worker.MachineID, row)
	s.supervise.mu.Lock()
	var pending []superviseSignal
	for _, g := range s.supervise.Pending {
		pending = append(pending, g)
	}
	s.supervise.mu.Unlock()
	if len(pending) != 1 || pending[0].Kind != sigWorkerStopped || pending[0].Key != "turn-finished" ||
		pending[0].ReportSaid != "Completed" || !slices.Equal(pending[0].Evidence, []string{"test exited zero"}) {
		t.Fatalf("pending signals = %+v", pending)
	}
	if current := todoNow(s, td.ID); current.Supervision.NextCheckAt == nil {
		t.Fatal("an undelivered queued stop must not cancel NextCheckAt before delivery")
	}
	f.setSessions(worker.MachineID, row)
	s.supervise.mu.Lock()
	s.supervise.Told = nil // no recipient was told recently
	s.supervise.mu.Unlock()
	s.sendDigest(ctx)
	if current := todoNow(s, td.ID); current.Supervision.NextCheckAt != nil {
		t.Fatal("a delivered stop must supersede the old timer")
	}
}

func TestDoneReportMarksItsMemberWithoutWakingSupervisor(t *testing.T) {
	s, f, todo := memberRequest(t)
	other := joinMember(t, s, f, todo, map[string]any{"title": "Another part"})
	holdDigests(s)
	before := pendingSignals(s)
	memberReport(t, s, "box", firstAgent, upReportDone, "My part is complete.")
	current := todoNow(s, todo.ID)
	states := make(map[string]string)
	for _, agent := range todoWorkingMembers(current) {
		states[agent.Session] = agent.State()
	}
	if states[firstAgent] != membership.StateDone || states[other.SessionID] != membership.StateWorking {
		t.Fatalf("member states after the report: %v", states)
	}
	if current.DoneAt != nil || pendingSignals(s) != before {
		t.Fatal("a member report closed the to-do or woke its supervisor")
	}
}

func TestCheckDueUsesTheCurrentDeadline(t *testing.T) {
	s, _, td := newSupervisedService(t)
	now := time.Now().UTC()
	before := now.Add(-time.Second)
	after := now.Add(time.Minute)
	for _, next := range []time.Time{before, after} {
		if _, _, err := s.updateSupervision(t.Context(), td.ID, func(v *Supervision) bool {
			v.NextCheckAt, v.CheckNote = &next, "check full tests"
			return true
		}); err != nil {
			t.Fatal(err)
		}
	}
	g := superviseSignal{Todo: td.ID, Kind: sigCheckDue, Key: checkKey(before), At: now}
	if _, ok := s.digestEntry(t.Context(), g, ""); ok {
		t.Fatal("a replaced deadline is stale")
	}
	current := todoNow(s, td.ID)
	if got := watchSignals(current, nil, now); len(got) != 0 {
		t.Fatalf("check before the deadline: %+v", got)
	}
	if got := watchSignals(current, nil, after); len(got) != 1 || got[0].Kind != sigCheckDue ||
		got[0].Detail != "check full tests" || got[0].Key != supervisionCheckKey(current.Supervision, current) {
		t.Fatalf("check at its deadline: %+v", got)
	}
}

func TestWorkerStartRetractsOnlyItsPreviousStop(t *testing.T) {
	s, _, td := newSupervisedService(t)
	at := time.Now()
	worker := superviseSignal{Todo: td.ID, Kind: sigWorkerStopped, Key: "same-runtime-turn-id",
		// Stop signals have their own completion deadline. Hold both
		// pending so this test observes retraction before delivery.
		Machine: "box", Session: "worker-one", Members: true, At: at, NotBefore: at.Add(time.Hour)}
	other := worker
	other.Session = "worker-two"
	s.queueSignal(worker)
	s.queueSignal(other)
	s.retractWorkerStops(td.ID, worker.Machine, worker.Session, at)
	s.supervise.mu.Lock()
	defer s.supervise.mu.Unlock()
	if _, exists := s.supervise.Pending[worker.id()]; exists {
		t.Fatal("the previous stop is still pending")
	}
	if g, exists := s.supervise.Pending[other.id()]; !exists || g.Key != other.Key {
		t.Fatalf("the other worker's stop was lost: %+v", g)
	}
}

func TestWorkerTurnErrorSuppressesOrphanWakeInTheSameCycle(t *testing.T) {
	s, _, td := newSupervisedService(t)
	freezeDigestTimers(t.Context(), s)
	worker := td.Agents[0]
	row := proto.Session{MachineID: worker.MachineID, SessionID: worker.SessionID, Status: proto.StatusInterrupted,
		TurnError: "Runtime exited", Facets: &proto.SessionFacets{Turn: &proto.TurnState{ID: "faulted-turn", StartedAt: time.Now()}}}
	s.workerTurnSettled(t.Context(), worker.MachineID, row)
	s.orphans.mu.Lock()
	s.orphans.now = map[string]TodoOrphan{td.ID: {
		key: "unreachable", machine: worker.MachineID, session: worker.SessionID, Reason: orphanClosed,
	}}
	s.orphans.mu.Unlock()
	if g, ok := s.orphanSignal(td); ok {
		t.Fatalf("a duplicate fault was raised: %+v", g)
	}
	s.supervise.mu.Lock()
	defer s.supervise.mu.Unlock()
	for _, g := range s.supervise.Pending {
		if g.Kind == sigWorkerFault && g.FaultKind == "turn_error" && g.Key == "faulted-turn" {
			return
		}
	}
	t.Fatalf("no worker fault in %+v", s.supervise.Pending)
}

func TestAgentInterruptClearsQueueBeforeFollowUp(t *testing.T) {
	for _, text := range []string{"", "New direction"} {
		s, f := newQuietService(t)
		old := boxAgent("oldtarget")
		old.Status, old.State, old.Queued = proto.StatusWorking, proto.StateWorking, []string{"first", "second"}
		f.setSessions("box", old)
		task := onBoxTask(t, s, old.SessionID, "conv1", false, "Check the answer")
		s.supervise.stalls.Observe(task.ID, supervision.StallFacts{Live: 1})
		var order []string
		f.answerNode("session.queue.edit", func(_ string, raw json.RawMessage) (any, error) {
			var req struct {
				ID   string `json:"session_id"`
				Keep []int
			}
			if json.Unmarshal(raw, &req) != nil || req.ID != old.SessionID || req.Keep == nil || len(req.Keep) != 0 {
				return nil, &rpc.Error{Code: "wrong_queue"}
			}
			order = append(order, "clear")
			return map[string]any{"queue": old.Queued}, nil
		})
		f.answerNode("session.interrupt", func(_ string, _ json.RawMessage) (any, error) {
			order = append(order, "interrupt")
			return map[string]any{"settled": true}, nil
		})
		got, err := runJSON(t, s, "conv1", "agent_send", map[string]any{"session_id": old.SessionID, "interrupt": true, "text": text})
		if err != nil || !strings.Contains(got, "Queued messages cancelled: 2") || !slices.Equal(order, []string{"clear", "interrupt"}) {
			t.Fatalf("receipt %q, %v, calls %v", got, err, order)
		}
		if text == "" {
			if live, known := s.supervise.stalls.Live(task.ID); !known || live != 0 {
				t.Fatal("stale live count after stop")
			}
			if len(sentToAgent(f)) != 0 {
				t.Fatal("unexpected new input")
			}
		} else if !slices.Equal(sentToAgent(f), []string{text}) {
			t.Fatalf("input %v", sentToAgent(f))
		}
	}
}

func TestAgentInterruptDoesNotClaimSuccessWhenQueueRefused(t *testing.T) {
	s, f := newQuietService(t)
	old := boxAgent("oldtarget")
	old.Status, old.Queued = proto.StatusWorking, []string{"first"}
	f.setSessions("box", old)
	f.answerNode("session.queue.edit", func(string, json.RawMessage) (any, error) { return nil, &rpc.Error{Code: "queue_edit_unsupported"} })
	got, err := runJSON(t, s, "conv1", "agent_send", map[string]any{"session_id": old.SessionID, "interrupt": true, "text": "Replace"})
	if err == nil || !strings.Contains(err.Error(), "clear queued") || len(f.interrupted()) != 0 || len(sentToAgent(f)) != 0 {
		t.Fatalf("unsafe stop %q, %v", got, err)
	}
}

func TestAgentSendReplacesSoleDirectExecutor(t *testing.T) {
	for _, tc := range []struct {
		name, requested, status, owner, reason string
		closed                                 bool
	}{
		{"qualified", "box/oldagent123", proto.StatusDone, "conv1", "", false},
		{"prefix", "oldagent", proto.StatusIdle, "conv1", "", false},
		{"offline", "box/oldagent", proto.StatusOffline, "conv1", "", false},
		{"wrong machine", "other/oldagent123", proto.StatusIdle, "conv1", "current leader box/oldagent123", false},
		{"short", "oldagen", proto.StatusIdle, "conv1", "8 session ID", false},
		{"busy", "oldagent123", proto.StatusWorking, "conv1", "still running", false},
		{"closed", "oldagent123", proto.StatusDone, "conv1", "is closed", true},
		{"other", "oldagent123", proto.StatusDone, "conv2", "not supervised by the main", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, f := newQuietServiceOn(t, todoTestDB(t))
			old, next := boxAgent("oldagent123"), boxAgent("executor01")
			old.Status, old.State = tc.status, proto.StateUnread
			f.setSessions("box", old, next)
			root := onBoxTask(t, s, old.SessionID, tc.owner, tc.closed, "Verify the sample")
			if tc.name == "qualified" || tc.name == "prefix" {
				if _, _, err := s.updateSupervision(t.Context(), root.ID, func(v *Supervision) bool {
					v.State = reviewRework
					if tc.name == "prefix" {
						v.State = reviewPending
					}
					v.Round = 1
					return true
				}); err != nil {
					t.Fatal(err)
				}
			}
			s.supervise.stalls.Observe(root.ID, supervision.StallFacts{Live: 1})
			got, err := runJSON(t, s, "conv1", "agent_send", map[string]any{"session_id": next.SessionID, "text": "Continue the work", "task": map[string]any{"todo_id": root.ID, "replace_leader": tc.requested, "supervisor": false}})
			task, _ := s.todoNow(root.ID)
			workers := todoWorkingMembers(task)
			if tc.reason != "" {
				if err == nil || !strings.Contains(err.Error(), tc.reason) || len(sentToAgent(f)) != 0 {
					t.Fatalf("expected %q: %s, %v", tc.reason, got, err)
				}
				return
			}
			if tc.name == "prefix" && (task.Supervision.State != reviewRework || task.Supervision.PendingSince != nil) {
				t.Fatalf("stale review %s %v", task.Supervision.State, err)
			}
			if err != nil || len(workers) != 1 || workers[0].Session != next.SessionID || !strings.Contains(got, "took over to-do "+root.ID) || len(sendsTo(f, "box", next.SessionID)) != 1 {
				t.Fatalf("handoff %s: %v %+v", got, err, workers)
			}
		})
	}
}
