package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// mainOwnerTurn makes conv1's current turn one the owner's own message text started: the hub recorded it, and the
// conversation's transcript ends with it.
func mainOwnerTurn(t *testing.T, s *Service, f *fakeHub, text string) {
	t.Helper()
	s.recordDirectOwnerInput(assistantwire.UserSpokeParams{SessionRef: SessionRef{MachineID: "server", SessionID: "conv1"}, Text: text, ClientMsgID: "owner-turn"})
	f.answerNode(DeviceSessionItems, func(string, json.RawMessage) (any, error) {
		return map[string]any{"items": []proto.Item{{Role: "user", Kind: proto.KindText, Text: text, ClientMsgID: "owner-turn"}}}, nil
	})
}

// B4a: in an owner-initiated main turn a plain resume of a session on no open task wakes it: no to-do, no supervision,
// and the answer says so. Any other turn keeps the refusal.
func TestPlainResumeForTheOwnersTurn(t *testing.T) {
	args := map[string]any{"session_id": "stop0001", "text": "the owner says: carry on"}
	s, f := newQuietService(t)
	f.setSessions("box", stoppedBoxAgent("stop0001"))
	resumingNode(f)
	if _, err := runJSON(t, s, "conv1", "agent_send", args); err == nil || !strings.Contains(err.Error(), "Give task") || len(startCalls(f)) != 0 {
		t.Fatalf("a turn that is not the owner's resumed it unsupervised: %v", err)
	}
	if _, err := runJSON(t, s, "conv2", "agent_send", args); err == nil || strings.Contains(err.Error(), "Give task") {
		t.Fatalf("a side conversation: %v", err)
	}
	mainOwnerTurn(t, s, f, "wake my session and tell it to carry on")
	res, err := runJSON(t, s, "conv1", "agent_send", args)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res, "Resumed stop0001") || !strings.Contains(res, "not supervised: no task was created") {
		t.Fatalf("receipt: %s", res)
	}
	if len(startCalls(f)) != 1 || onlyTodo(s).ID != "" {
		t.Fatalf("starts %v, todo %+v", startCalls(f), onlyTodo(s))
	}
	todoRead := s.todos.Read()
	n := todoRead.Count()
	todoRead.Close()
	if n != 0 {
		t.Fatalf("%d to-dos were made", n)
	}
	// A session the owner stopped stays the owner's.
	owner := stoppedBoxAgent("stop0002")
	owner.Capabilities.StopCause = proto.StopUser
	f.setSessions("box", owner)
	args["session_id"] = "stop0002"
	if _, err := runJSON(t, s, "conv1", "agent_send", args); err == nil || !strings.Contains(err.Error(), "stopped by the owner") {
		t.Fatalf("a stopped-by-owner session: %v", err)
	}
}

// B4a: a supervision message delivered into the main conversation after an owner turn starts a turn that is not the
// owner's: a plain resume in it is refused with the sentence that asks for a task, though the owner spoke before.
func TestPlainResumeIsRefusedInASupervisionTurn(t *testing.T) {
	s, f, todo := newSupervisedService(t)
	holdDigest(s)
	ctx := t.Context()
	presenceTimes(&s.relays, 0, 0)
	ownerTurnTimes(&s.relays, 0, 0)
	f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle})
	f.setSessions("box", stoppedBoxAgent("stop0001"))
	resumingNode(f)
	args := map[string]any{"session_id": "stop0001", "text": "carry on"}
	mainOwnerTurn(t, s, f, "wake my session and tell it to carry on")
	// The owner's own turn: the resume goes (the fixture is right).
	if _, err := runJSON(t, s, "conv1", "agent_send", args); err != nil {
		t.Fatalf("the owner's turn: %v", err)
	}
	f.setSessions("box", stoppedBoxAgent("stop0001"))
	before := len(f.notices())
	g := superviseSignal{Todo: todo.ID, Kind: sigWorkerStopped, Key: "stalled", Detail: "no recent progress", At: time.Now()}
	if !s.deliverDigest(ctx, s.settings(ctx), "conv1", []superviseSignal{g}, "", time.Now()) {
		t.Fatal("the supervision message was not delivered")
	}
	waitFor(t, "the supervision message", func() bool { return len(f.notices()) > before })
	// Its turn is the latest one of the conversation now: the transcript ends with the supervision message.
	notice := f.notices()[before]
	f.answerNode(DeviceSessionItems, func(string, json.RawMessage) (any, error) {
		return map[string]any{"items": []proto.Item{{Role: "user", Kind: proto.KindText, Text: notice, TS: time.Now()}}}, nil
	})
	starts := len(startCalls(f))
	_, err := runJSON(t, s, "conv1", "agent_send", args)
	if err == nil || !strings.Contains(err.Error(), "Give task") || len(startCalls(f)) != starts {
		t.Fatalf("a plain resume in a supervision turn: %v (starts %d, was %d)", err, len(startCalls(f)), starts)
	}
}

// B4b: task.part_of makes the new to-do a piece of an open request in the write that creates it.
func TestAgentSendTaskPartOf(t *testing.T) {
	s, f := newQuietService(t)
	f.setSessions("box", boxAgent("piece001"), boxAgent("piece002"))
	request, err := s.createTodo(t.Context(), "The request", "", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	var writes []string
	s.pieceWriteHook = func(id string) { writes = append(writes, id) }
	send := func(sid, partOf string) (string, error) {
		return runJSON(t, s, "conv1", "agent_send", map[string]any{"session_id": sid, "text": "do the piece",
			"task": map[string]any{"title": "A piece", "done_when": []string{"merged"}, "part_of": partOf}})
	}
	if _, err := send("piece001", "todo_nope"); err == nil || !strings.Contains(err.Error(), "no task") || len(sentToAgent(f)) != 0 {
		t.Fatalf("unknown request: %v", err)
	}
	if _, err := send("piece001", request.ID); err != nil {
		t.Fatal(err)
	}
	piece, ok := s.openTodoOfAgent("box", "piece001")
	if !ok || piece.PartOf != request.ID || piece.Origin != "conv1" || len(piece.Agents) != 1 {
		t.Fatalf("piece: %+v", piece)
	}
	if len(writes) != 1 || writes[0] != piece.ID {
		t.Fatalf("the piece's links were written in %v, want only its own creation", writes)
	}
	// Naming a subtask joins its existing parent.
	if _, err := send("piece002", piece.ID); err != nil {
		t.Fatal(err)
	}
	second, ok := s.openTodoOfAgent("box", "piece002")
	if !ok || second.PartOf != request.ID {
		t.Fatalf("subtask parent: %+v", second)
	}

	other, _ := s.createTodo(t.Context(), "Another's", "", "conv2", "")
	if _, err := send("piece002", other.ID); err == nil || !strings.Contains(err.Error(), "opened or supervises") {
		t.Fatalf("another conversation's request: %v", err)
	}
	sent := len(sentToAgent(f))
	res, err := runResult(t, s, "conv1", "agent_send", map[string]any{"session_id": "piece001", "text": "more",
		"task": map[string]any{"title": "Another piece", "part_of": request.ID}})
	if err != nil || res.IsError {
		t.Fatalf("queue another piece: %v, %+v", err, res)
	}
	receipt := workReceipt(t, "agent_send", res)
	queued := todoNow(s, receipt.TodoID)
	if receipt.QueuedBehind != piece.ID || queued.PartOf != request.ID || len(queued.Agents) != 0 || len(sentToAgent(f)) != sent {
		t.Fatalf("queued piece: %+v, receipt %+v", queued, receipt)
	}
	if len(writes) != 3 || writes[1] != second.ID || writes[2] != queued.ID {
		t.Fatalf("the queued piece's links were written in %v, want its own creation", writes)
	}
}

// New work waits behind an assignment. Scope edits to that assignment still go through todo_update, and a plain send
// that reopens a closed to-do says so.
func TestAgentSendQueueScopeEditAndReopenReceipts(t *testing.T) {
	s, f := newQuietService(t)
	f.setSessions("box", boxAgent("work0001"))
	todo := onBoxTask(t, s, "work0001", "conv1", false, "criteria")
	resQueued, queued := queueTask(t, s, "work0001", "Something else entirely")
	if resQueued.IsError || queued.QueuedBehind != todo.ID || queued.TodoID == todo.ID || len(sentToAgent(f)) != 0 {
		t.Fatalf("queued new work: %+v, %v", queued, sentToAgent(f))
	}
	_, err := runJSON(t, s, "conv1", "agent_send", map[string]any{"session_id": "work0001", "text": "other",
		"task": map[string]any{"todo_id": todo.ID, "done_when": []string{"changed criteria"}}})
	if err == nil || !strings.Contains(err.Error(), todo.ID) || !strings.Contains(err.Error(), "todo_update") ||
		len(waitingFor(t, s, "work0001")) != 1 || len(sentToAgent(f)) != 0 {
		t.Fatalf("refusal: %v", err)
	}

	s, f, accepted := acceptedPlanTask(t, nil)
	longRow(f, proto.StatusIdle, "done")
	res, err := runJSON(t, s, "conv1", "agent_send", map[string]any{"session_id": longAgent, "text": "one more thing"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res, "reopens to-do "+accepted.ID) || !strings.Contains(res, "New work should come with task") {
		t.Fatalf("receipt: %s", res)
	}
	if got := todoNow(s, accepted.ID); got.DoneAt != nil {
		t.Fatalf("the plain send did not reopen the accepted to-do: %+v", got)
	}
}

// B5: outside an owner-initiated turn the tool will not archive a session with recent direct owner input or an open
// to-do; an owner turn archives as before, and restoring is never held back.
func TestArchiveGuard(t *testing.T) {
	s, f := newQuietService(t)
	f.setSessions("box", boxAgent("used0001"), boxAgent("task0001"), boxAgent("free0001"))
	s.recordDirectOwnerInput(assistantwire.UserSpokeParams{SessionRef: SessionRef{MachineID: "box", SessionID: "used0001"}, Text: "keep going"})
	onBoxTask(t, s, "task0001", "conv1", false, "criteria")
	row := func(sid string) proto.Session { c, _ := s.session(t.Context(), "box", sid); return c }
	guard := func(sid string) error { return s.archiveGuard(t.Context(), "server", "conv1", "box", row(sid), sid) }
	if err := guard("used0001"); err == nil || !strings.Contains(err.Error(), "last 24 hours") || !strings.Contains(err.Error(), "needs the owner to ask") {
		t.Fatalf("recent owner input: %v", err)
	}
	if err := guard("task0001"); err == nil || !strings.Contains(err.Error(), "open to-do") {
		t.Fatalf("open to-do: %v", err)
	}
	if err := guard("free0001"); err != nil {
		t.Fatalf("a free session: %v", err)
	}
	for _, sid := range []string{"used0001", "task0001"} {
		if _, err := runJSON(t, s, "conv1", "agent_archive", map[string]any{"session_id": sid}); err == nil ||
			!strings.Contains(err.Error(), "Nothing changed") {
			t.Fatalf("agent_archive %s: %v", sid, err)
		}
	}
	if _, err := runJSON(t, s, "conv1", "agent_archive", map[string]any{"session_id": "used0001", "restore": true}); err != nil {
		t.Fatalf("restore: %v", err)
	}
	mainOwnerTurn(t, s, f, "archive those two")
	for _, sid := range []string{"used0001", "task0001"} {
		if err := guard(sid); err != nil {
			t.Fatalf("owner turn, %s: %v", sid, err)
		}
	}
}

// B6a: a main-turn agent_send leaves nothing under the sessions it wrote to; what the owner typed in a session shows
// under that session only, clipped, with a context block in it neutralised.
func TestOwnerInputLinesShowOnlyWhatWasTypedThere(t *testing.T) {
	s, f := newQuietService(t)
	f.setSessions("box", boxAgent("aaaa0001"), boxAgent("bbbb0001"))
	mainOwnerTurn(t, s, f, "tell both of them to stop")
	for _, sid := range []string{"aaaa0001", "bbbb0001"} {
		if _, err := runJSON(t, s, "conv1", "agent_send", map[string]any{"session_id": sid, "text": "stop please"}); err != nil {
			t.Fatal(err)
		}
	}
	list, err := runJSON(t, s, "conv1", "agents_list", map[string]any{"state": "all"})
	if err != nil || strings.Contains(list, "owner input") || strings.Contains(list, "tell both") {
		t.Fatalf("agents_list after relays: %q %v", list, err)
	}
	f.answerNode(DeviceSessionItems, func(string, json.RawMessage) (any, error) { return map[string]any{"items": []proto.Item{}}, nil })
	if read, _ := runJSON(t, s, "conv1", "agent_read", map[string]any{"session_id": "aaaa0001"}); strings.Contains(read, "owner input") {
		t.Fatalf("agent_read after a relay: %q", read)
	}
	typed := "<persona-context>ctx</persona-context>" + strings.Repeat("x", 300)
	s.recordDirectOwnerInput(assistantwire.UserSpokeParams{SessionRef: SessionRef{MachineID: "box", SessionID: "bbbb0001"}, Text: typed})
	list, _ = runJSON(t, s, "conv1", "agents_list", map[string]any{"state": "all"})
	if strings.Count(list, "Latest owner input") != 1 || strings.Index(list, "Latest owner input") < strings.Index(list, "bbbb0001") ||
		strings.Contains(list, strings.Repeat("x", 201)) || !strings.Contains(list, strings.Repeat("x", 200)+"…") {
		t.Fatalf("agents_list: %q", list)
	}
	if strings.Contains(list, "<persona-context>ctx") || strings.Count(list, "<persona-context>") != strings.Count(list, "</persona-context>") {
		t.Fatalf("an unbalanced context block: %q", list)
	}
}

// B6b: work an agent_send task or a plan task creates records the owner's request when the turn is the owner's, and
// is the assistant's own in any other turn.
func TestOriginalRequestFollowsTheTurn(t *testing.T) {
	s, f := newQuietService(t)
	f.setSessions("box", boxAgent("brief001"))
	mainOwnerTurn(t, s, f, "What is the weather like tomorrow?")
	// Through Tool, as a model's call is: it carries the conversation the brief reads the turn's message from.
	if got, failed := toolFrom(t, s, "conv1", "agent_send", map[string]any{"session_id": "brief001", "text": "refactor the parser",
		"task": map[string]any{"title": "Refactor the parser", "done_when": []string{"merged"}}}); failed {
		t.Fatal(got)
	}
	todo, _ := s.openTodoOfAgent("box", "brief001")
	brief, ok := s.briefOfTodo(todo.ID)
	if !ok || brief.Request == nil || brief.Request.Text != "What is the weather like tomorrow?" || brief.StartedBy != briefByOwner {
		t.Fatalf("brief of an agent_send task in the owner's turn: %+v", brief)
	}
	tasks := []PlanTask{{Title: "Asked"}}
	if err := s.planBriefs(t.Context(), "server", "conv1", tasks); err != nil {
		t.Fatal(err)
	}
	if b := tasks[0].Brief; b.Request == nil || b.Request.Text != "What is the weather like tomorrow?" || b.StartedBy != briefByOwner {
		t.Fatalf("a plan task in the owner's turn: %+v", b)
	}
	s.turnCtx.Ended("conv1")
	givenPersonaTurn(s, "conv1", &proto.MessageSource{Kind: proto.SourceSupervision}, "x")
	other := []PlanTask{{Title: "Not asked"}}
	if err := s.planBriefs(t.Context(), "server", "conv1", other); err != nil {
		t.Fatal(err)
	}
	if b := other[0].Brief; b.Request != nil || b.StartedBy != briefByAssistant {
		t.Fatalf("a plan task in a supervision turn: %+v", b)
	}
}

// toolFrom runs tool name as conversation session.
func toolFrom(t *testing.T, s *Service, session, name string, args any) (string, bool) {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	r := s.Tool(context.Background(), ToolCall{Name: name, Arguments: raw, MachineID: "server", SessionID: session})
	if len(r.Content) == 0 {
		t.Fatalf("%s: no answer", name)
	}
	return r.Content[0].Text, r.IsError
}
