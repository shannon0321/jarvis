package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/agentqueue"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// queueTask hands agent sid of box a new task titled title and returns the receipt.
func queueTask(t *testing.T, s *Service, sid, title string) (proto.ToolResult, proto.WorkReceipt) {
	t.Helper()
	res, err := runResult(t, s, "conv1", "agent_send", map[string]any{"session_id": sid, "text": "please " + title,
		"task": map[string]any{"title": title, "done_when": []string{title + " is verified"}}})
	if err != nil {
		t.Fatalf("queue %s: %v", title, err)
	}
	return res, workReceipt(t, "agent_send", res)
}

// passNow runs one pass of the Agent queue and its dispatches in this goroutine.
func passNow(t *testing.T, s *Service) {
	t.Helper()
	s.passAgentQueue(t.Context(), func(dispatch func()) { dispatch() })
}

func closeTodoNow(t *testing.T, s *Service, id string) {
	t.Helper()
	if _, err := s.editTodo(t.Context(), id, db.TodoEdit{Done: new(true)}); err != nil {
		t.Fatal(err)
	}
}

// waitingFor is the to-dos queued for agent sid of box, in order.
func waitingFor(t *testing.T, s *Service, sid string) []string {
	t.Helper()
	var out []string
	s.agentQueue.Prune(t.Context(), func(e agentqueue.Entry) bool {
		if string(e.Agent.Session) == sid {
			out = append(out, e.TodoID)
		}
		return false
	})
	return out
}

// A task for an Agent on a supervised task of the same conversation waits behind it, is sent by itself once that closes,
// and the next one waits for it in turn.
func TestAgentSendQueuesBehindABusyAgentAndDispatchesInOrder(t *testing.T) {
	s, f := newQuietService(t)
	f.setSessions("box", boxAgent("work0001"))
	first := onBoxTask(t, s, "work0001", "conv1", false, "first is done")

	res, a := queueTask(t, s, "work0001", "second")
	_, b := queueTask(t, s, "work0001", "third")
	if res.IsError || a.Delivery != proto.InputAccepted || a.QueuedBehind != first.ID || a.TodoID == "" || a.InputID == "" ||
		a.At != "input:"+a.InputID || b.QueuedBehind != first.ID || b.TodoID == a.TodoID {
		t.Fatalf("receipts: %+v %+v", a, b)
	}
	if text := resultText(res); !strings.Contains(text, "Queued for") || !strings.Contains(text, "nothing was sent yet") {
		t.Fatalf("receipt text: %q", text)
	}
	queued := todoNow(s, a.TodoID)
	groupedFirst := todoNow(s, first.ID)
	if queued.PartOf == "" || queued.PartOf != groupedFirst.PartOf || todoNow(s, b.TodoID).PartOf != queued.PartOf ||
		!strings.Contains(resultText(res), queued.PartOf) {
		t.Fatalf("queue did not group related tasks: first=%q second=%q third=%q", groupedFirst.PartOf, queued.PartOf, todoNow(s, b.TodoID).PartOf)
	}
	if v := s.openTodoViews(t.Context(), []Todo{queued, todoNow(s, b.TodoID)}); len(v[a.TodoID].WaitingOn) != 1 ||
		v[a.TodoID].WaitingOn[0].ID != first.ID || len(v[b.TodoID].WaitingOn) != 1 || v[b.TodoID].WaitingOn[0].ID != a.TodoID {
		t.Fatalf("queue order in the task view: %+v", v)
	}
	if queued.Title != "second" || queued.Origin != "conv1" || queued.DoneAt != nil || len(queued.Agents) != 0 || queued.Supervision != nil {
		t.Fatalf("queued to-do: %+v", queued)
	}
	passNow(t, s)
	if len(sentToAgent(f)) != 0 || !slices.Equal(waitingFor(t, s, "work0001"), []string{a.TodoID, b.TodoID}) {
		t.Fatalf("sent %v while the Agent was busy", sentToAgent(f))
	}

	// The supervisor's acceptance closes the first task and frees the Agent.
	if out, err := runJSON(t, s, "conv1", "task_review", acceptByNumbers(first.ID, 1)); err != nil || todoNow(s, first.ID).DoneAt == nil {
		t.Fatalf("accept: %q %v", out, err)
	}
	passNow(t, s)
	sent := sentToAgent(f)
	if len(sent) != 1 || !strings.Contains(sent[0], "please second") || !strings.Contains(sent[0], "second is verified") {
		t.Fatalf("dispatch: %q", sent)
	}
	f.mu.Lock()
	inputID, _ := f.agentSent[0]["client_msg_id"].(string)
	f.mu.Unlock()
	now := todoNow(s, a.TodoID)
	if inputID != a.InputID || len(now.Agents) != 1 || now.Agents[0].SessionID != "work0001" || now.Supervision == nil ||
		!slices.Equal(now.Supervision.DoneWhen, []string{"second is verified"}) || now.Supervision.Supervisor != "conv1" {
		t.Fatalf("handed on as %q: %+v", inputID, now)
	}
	if kinds := feedKinds(s, "conv1"); !strings.Contains(kinds, feedTask) || !strings.Contains(kinds, feedRouted) {
		t.Fatalf("no card for the handed task: %s", kinds)
	}
	passNow(t, s) // the Agent is busy with the second now
	if len(sentToAgent(f)) != 1 || !slices.Equal(waitingFor(t, s, "work0001"), []string{b.TodoID}) {
		t.Fatalf("third went early: %v", sentToAgent(f))
	}
	closeTodoNow(t, s, a.TodoID)
	passNow(t, s)
	if sent := sentToAgent(f); len(sent) != 2 || !strings.Contains(sent[1], "please third") || len(waitingFor(t, s, "work0001")) != 0 {
		t.Fatalf("third: %q", sent)
	}
}

// A task queued before is not jumped by a new one that arrives once the Agent is free and the queue has not passed yet.
func TestAgentSendKeepsFirstInFirstOutWhenTheAgentIsJustFreed(t *testing.T) {
	s, f := newQuietService(t)
	f.setSessions("box", boxAgent("work0001"))
	first := onBoxTask(t, s, "work0001", "conv1", false, "first is done")
	_, a := queueTask(t, s, "work0001", "second")
	closeTodoNow(t, s, first.ID)
	_, b := queueTask(t, s, "work0001", "third")
	if b.QueuedBehind != a.TodoID || len(sentToAgent(f)) != 0 {
		t.Fatalf("third jumped the queue: %+v %v", b, sentToAgent(f))
	}
	passNow(t, s)
	if sent := sentToAgent(f); len(sent) != 1 || !strings.Contains(sent[0], "please second") {
		t.Fatalf("dispatch: %q", sent)
	}
}

// Closing a queued to-do drops it: nothing of it is sent, and the next one moves up.
func TestAClosedQueuedTaskIsNeverSent(t *testing.T) {
	s, f := newQuietService(t)
	f.setSessions("box", boxAgent("work0001"))
	first := onBoxTask(t, s, "work0001", "conv1", false, "first is done")
	_, a := queueTask(t, s, "work0001", "second")
	_, b := queueTask(t, s, "work0001", "third")
	_, c := queueTask(t, s, "work0001", "fourth")
	closeTodoNow(t, s, a.TodoID)
	if err := s.removeTodo(t.Context(), c.TodoID); err != nil {
		t.Fatal(err)
	}
	passNow(t, s)
	if !slices.Equal(waitingFor(t, s, "work0001"), []string{b.TodoID}) {
		t.Fatalf("queue: %v", waitingFor(t, s, "work0001"))
	}
	closeTodoNow(t, s, first.ID)
	passNow(t, s)
	if sent := sentToAgent(f); len(sent) != 1 || !strings.Contains(sent[0], "please third") {
		t.Fatalf("dispatch: %q", sent)
	}
}

// A queued task whose Agent the owner stopped meanwhile cannot be resumed: its to-do says why it did not start, and the
// conversation gets the receipt.
func TestAQueuedTaskThatCannotGoFailsWithWhy(t *testing.T) {
	s, f := newQuietService(t)
	f.setSessions("box", boxAgent("work0001"))
	first := onBoxTask(t, s, "work0001", "conv1", false, "first is done")
	_, a := queueTask(t, s, "work0001", "second")
	stopped := boxAgent("work0001")
	stopped.Status, stopped.State = proto.StatusOffline, proto.StateOffline
	stopped.Capabilities = &proto.SessionCapabilities{StopCause: proto.StopUser}
	f.setSessions("box", stopped)
	closeTodoNow(t, s, first.ID)
	passNow(t, s)
	got := todoNow(s, a.TodoID)
	if !got.FailedStart() || len(waitingFor(t, s, "work0001")) != 0 || len(sentToAgent(f)) != 0 {
		t.Fatalf("failed queued task: %+v, sent %v", got, sentToAgent(f))
	}
	if kinds := feedKinds(s, "conv1"); !strings.Contains(kinds, feedReceipt) {
		t.Fatalf("no receipt of the failure: %s", kinds)
	}
}

// A queued task whose message the node refuses, after the Agent was put on it, fails with why: a running to-do with an
// Agent that never got its brief would be left alone. One whose delivery is unknown stays for a look.
func TestAQueuedSendThatFailsAfterTheHandOffFailsItsTaskUnlessItMayHaveArrived(t *testing.T) {
	for delivered, wantFailed := range map[string]bool{"none": true, "unknown": false} {
		t.Run(delivered, func(t *testing.T) {
			s, f := newQuietService(t)
			f.setSessions("box", boxAgent("work0001"))
			first := onBoxTask(t, s, "work0001", "conv1", false, "first is done")
			_, a := queueTask(t, s, "work0001", "second")
			f.answerNode(DeviceSessionSend, func(string, json.RawMessage) (any, error) {
				return nil, &rpc.Error{Code: "refused", Message: "no", Data: json.RawMessage(`{"delivered":"` + delivered + `"}`)}
			})
			closeTodoNow(t, s, first.ID)
			passNow(t, s)
			got := todoNow(s, a.TodoID)
			if got.FailedStart() != wantFailed || len(waitingFor(t, s, "work0001")) != 0 {
				t.Fatalf("delivered=%s: %+v, queue %v", delivered, got, waitingFor(t, s, "work0001"))
			}
			if wantFailed != strings.Contains(feedKinds(s, "conv1"), feedReceipt) {
				t.Fatalf("delivered=%s: receipts in %s", delivered, feedKinds(s, "conv1"))
			}
		})
	}
}

// Tasks queued from many calls at once all wait, and passes running at once hand each on exactly once, in queue order.
func TestConcurrentQueueingAndDispatchOnClose(t *testing.T) {
	s, f := newQuietService(t)
	f.setSessions("box", boxAgent("work0001"))
	current := onBoxTask(t, s, "work0001", "conv1", false, "first is done").ID
	const n = 6
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.runTool(t.Context(), "server", "conv1", "agent_send", mustMarshalJSON(t, map[string]any{
				"session_id": "work0001", "text": "go " + string(rune('a'+i)), "task": map[string]any{"title": "Task " + string(rune('a'+i))}})); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	order := waitingFor(t, s, "work0001")
	if len(order) != n || len(sentToAgent(f)) != 0 {
		t.Fatalf("queued %d of %d, sent %v", len(order), n, sentToAgent(f))
	}
	for i := range n {
		closeTodoNow(t, s, current)
		for range 4 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				s.passAgentQueue(t.Context(), func(dispatch func()) { dispatch() })
			}()
		}
		wg.Wait()
		if sent := sentToAgent(f); len(sent) != i+1 {
			t.Fatalf("round %d: %d sent", i, len(sent))
		}
		current = order[i]
		if agents := todoNow(s, current).Agents; len(agents) != 1 || agents[0].SessionID != "work0001" {
			t.Fatalf("round %d: %s not handed on: %+v", i, current, agents)
		}
	}
	if left := waitingFor(t, s, "work0001"); len(left) != 0 {
		t.Fatalf("left %v", left)
	}
}

// Only a task the same conversation supervises is waited behind: the owner's own to-do stays theirs and is refused,
// with the code the apps word.
func TestAgentSendDoesNotQueueBehindAnOwnersToDo(t *testing.T) {
	s, f := newQuietService(t)
	f.setSessions("box", boxAgent("work0001"))
	onBoxTask(t, s, "work0001", "", false)
	res, err := runResult(t, s, "conv1", "agent_send", map[string]any{"session_id": "work0001", "text": "more",
		"task": map[string]any{"title": "Something else"}})
	if err == nil || proto.WorkRefusalCode(err) != proto.WorkErrorAgentBusy || len(waitingFor(t, s, "work0001")) != 0 || len(sentToAgent(f)) != 0 {
		t.Fatalf("%v (%v) queued %v", err, res, waitingFor(t, s, "work0001"))
	}
	// the card gets the code and why, beside the English error the model reads
	if got := workReceipt(t, "agent_send", res); got.ErrorCode != proto.WorkErrorAgentBusy || got.Reason == "" || got.Delivery != "" || got.InputID != "" {
		t.Fatalf("refusal receipt: %+v", got)
	}
}

// A to-do change wakes the queue without blocking, and the restarted manager reads the queue back.
func TestToDoChangesWakeTheAgentQueue(t *testing.T) {
	store := todoTestDB(t)
	s, f := newQuietServiceOn(t, store)
	f.setSessions("box", boxAgent("work0001"))
	first := onBoxTask(t, s, "work0001", "conv1", false, "first is done")
	_, a := queueTask(t, s, "work0001", "second")
	for len(s.agentQueueWake) > 0 {
		<-s.agentQueueWake
	}
	closeTodoNow(t, s, first.ID)
	select {
	case <-s.agentQueueWake:
	default:
		t.Fatal("closing the to-do did not wake the queue")
	}
	restarted := newServiceOn(t, f, store)
	setSettings(t, restarted, func(v *Settings) { v.Main = "conv1" })
	if got := waitingFor(t, restarted, "work0001"); !slices.Equal(got, []string{a.TodoID}) {
		t.Fatalf("after restart: %v", got)
	}
}

// Several tasks that arrive at once for a free Agent: one takes it, the others wait behind it, none is refused.
func TestConcurrentTasksForAFreeAgentTakeItOnceAndQueueTheRest(t *testing.T) {
	s, f := newQuietService(t)
	f.setSessions("box", boxAgent("work0001"))
	const n = 5
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.runTool(t.Context(), "server", "conv1", "agent_send", mustMarshalJSON(t, map[string]any{
				"session_id": "work0001", "text": "go " + string(rune('a'+i)), "task": map[string]any{"title": "Task " + string(rune('a'+i))}})); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if queued := waitingFor(t, s, "work0001"); len(sentToAgent(f)) != 1 || len(queued) != n-1 {
		t.Fatalf("sent %d, queued %d", len(sentToAgent(f)), len(queued))
	}
	if _, ok := s.openTodoOfAgent("box", "work0001"); !ok {
		t.Fatal("nobody took the Agent")
	}
}

// A task behind an Agent whose computer is away waited silently for good. Its dispatcher hears of it once, and the
// task keeps its place.
func TestTheDispatcherHearsOnceThatAQueuedTasksComputerIsAway(t *testing.T) {
	s, f := newQuietService(t)
	f.setSessions("box", boxAgent("work0001"))
	now := time.Now()
	s.agentQueue = agentqueue.New(nil, func() time.Time { return now })
	onBoxTask(t, s, "work0001", "conv1", false, "first is done")
	_, queued := queueTask(t, s, "work0001", "second")
	freezeDigestTimers(t.Context(), s)
	f.mu.Lock()
	f.down = map[string]bool{"box": true}
	f.mu.Unlock()
	told := func() (superviseSignal, bool) {
		g, ok := pendingFaults(s, queued.TodoID)[supervision.FaultTaskStalled]
		return g, ok
	}
	passNow(t, s)
	if g, ok := told(); ok {
		t.Fatalf("told at once: %+v", g)
	}
	now = now.Add(agentQueueAwayAfter)
	passNow(t, s)
	g, ok := told()
	if !ok || g.To != "conv1" || !strings.Contains(g.Detail, "work0001") {
		t.Fatalf("after ten minutes: %+v %v", g, ok)
	}
	if e, renders := s.digestEntry(t.Context(), g, testWeb); !renders || e.Detail != g.Detail {
		t.Fatalf("the notice does not reach a message: %+v %v", e, renders)
	}
	s.sendDigest(t.Context())
	now = now.Add(time.Hour)
	passNow(t, s)
	if g, again := told(); again {
		t.Fatalf("told twice: %+v", g)
	}
	if got := waitingFor(t, s, "work0001"); !slices.Equal(got, []string{queued.TodoID}) {
		t.Fatalf("the task lost its place: %v", got)
	}
}

func TestAgentSendFollowUpReopensParentWithoutReopeningSubtask(t *testing.T) {
	s, f := newQuietService(t)
	f.setSessions("box", boxAgent("work0001"))
	first := onBoxTask(t, s, "work0001", "conv1", false, "first is done")
	parent, err := s.newTodo(t.Context(), "Example release", "", "conv1", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.editTodo(t.Context(), first.ID, db.TodoEdit{PartOf: &parent.ID}); err != nil {
		t.Fatal(err)
	}
	acceptTodo(t, s, first.ID)
	closedFirst := todoNow(s, first.ID)
	if closedFirst.DoneAt == nil {
		t.Fatal("first task was not accepted")
	}
	if _, err := s.editTodo(t.Context(), parent.ID, db.TodoEdit{Done: new(true)}); err != nil {
		t.Fatal(err)
	}
	res, followup := queueTask(t, s, "work0001", "Verify release")
	got := todoNow(s, followup.TodoID)
	reopened := todoNow(s, parent.ID)
	if got.PartOf != parent.ID || reopened.DoneAt != nil || reopened.ReopenedAt == nil || !strings.Contains(resultText(res), parent.ID) {
		t.Fatalf("parent/subtask after follow-up: %+v %+v %q", reopened, got, resultText(res))
	}
	if kept := todoNow(s, first.ID); kept.DoneAt == nil || !kept.DoneAt.Equal(*closedFirst.DoneAt) || kept.DoneBy != closedFirst.DoneBy {
		t.Fatalf("first task acceptance changed: %+v", kept)
	}
}

var errSubtaskWrite = errors.New("fixture refused subtask write")

type subtaskFailureStore struct {
	*db.DB
	queue, reopen, create bool
}

func (st subtaskFailureStore) PutSetting(ctx context.Context, key string, v any) error {
	if st.queue && key == agentqueue.Key {
		return errSubtaskWrite
	}
	return st.DB.PutSetting(ctx, key, v)
}

func (st subtaskFailureStore) EditTodo(ctx context.Context, id string, edit db.TodoEdit, at time.Time) (*db.TodoRow, error) {
	if st.reopen && edit.Done != nil && !*edit.Done {
		return nil, errSubtaskWrite
	}
	return st.DB.EditTodo(ctx, id, edit, at)
}

func (st subtaskFailureStore) CreateTodo(ctx context.Context, row db.TodoRow) error {
	if st.create && row.PartOf != "" {
		return errSubtaskWrite
	}
	return st.DB.CreateTodo(ctx, row)
}

func TestAgentSendGroupingFailureKeepsClosedParentAndQueue(t *testing.T) {
	for _, name := range []string{"queue write", "parent reopen"} {
		t.Run(name, func(t *testing.T) {
			st := subtaskFailureStore{DB: todoTestDB(t), queue: name == "queue write", reopen: name == "parent reopen"}
			env := newTodoEnv(t, st)
			s, ctx := env.s, t.Context()
			setSettings(t, s, func(settings *Settings) { settings.Main = "conv1" })
			env.f.setSessions("box", boxAgent("work0001"))
			onBoxTask(t, s, "work0001", "conv1", false, "current task is done")
			parent := env.create("Earlier release")
			if _, err := s.editTodo(ctx, parent.ID, db.TodoEdit{Done: new(true)}); err != nil {
				t.Fatal(err)
			}
			closed := todoNow(s, parent.ID)
			count := todoCount(s)
			_, err := runResult(t, s, "conv1", "agent_send", map[string]any{
				"session_id": "work0001", "text": "Verify the release",
				"task": map[string]any{"title": "Release check", "part_of": parent.ID, "done_when": []string{"Report the result"}},
			})
			if err == nil || !strings.Contains(err.Error(), errSubtaskWrite.Error()) {
				t.Fatalf("expected rejected handoff, got %v", err)
			}
			var saved []agentqueue.Entry
			if _, err := st.Setting(ctx, agentqueue.Key, &saved); err != nil || len(saved) != 0 {
				t.Fatalf("durable queue: %v (%v)", saved, err)
			}
			queue, err := s.agentQueue.Waiting(ctx)
			if err != nil || len(queue) != 0 {
				t.Fatalf("in-memory queue: %v (%v)", queue, err)
			}
			reloadTodos(t, s)
			got := todoNow(s, parent.ID)
			if got.DoneAt == nil || !got.DoneAt.Equal(*closed.DoneAt) || got.ReopenedAt != nil || todoCount(s) != count ||
				len(sentToAgent(env.f)) != 0 {
				t.Fatalf("failed handoff changed persisted state: %+v tasks=%d want %d", got, todoCount(s), count)
			}
		})
	}
}
