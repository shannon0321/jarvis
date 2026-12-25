package assistant

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// supervisionTurn runs do in a supervision turn of conv1 about todo, woken by signals, and records it.
func supervisionTurn(t *testing.T, s *Service, todo string, start time.Time, do func(), signals ...string) {
	t.Helper()
	key := s.sessionKey("server", "conv1")
	delivered := s.supervise.runs.Offer(key, supervision.Targets{todo: signals})
	s.supervise.runs.Started(key, start)
	delivered(true)
	do()
	s.recordSupervisionRuns(t.Context(), s.supervise.runs.Ended(key, time.Now().UTC().Add(time.Millisecond))...)
}

func storedRuns(t *testing.T, s *Service, todo string) []supervision.Run {
	t.Helper()
	rows, err := s.supervisionDB().ListTodoSupervision(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var runs []supervision.Run
	for _, r := range rows {
		if r.TodoID == todo && len(r.Runs) > 0 {
			if err := json.Unmarshal(r.Runs, &runs); err != nil {
				t.Fatal(err)
			}
		}
	}
	return runs
}

// A wait on an Agent at work records no review. Its sentence is the conclusion of that look, so the run keeps it, beside the
// summary the stall watch and the circuit breaker read, which still says that nothing changed.
func TestALookAtAnAgentAtWorkKeepsItsSentence(t *testing.T) {
	s, f, todo, w := zeroStallTask(t)
	f.setSessions(w.MachineID, workerRow(w, proto.StatusWorking, time.Now()))
	for _, says := range []string{"时区改完，在补图", "图补完，在量首屏"} {
		supervisionTurn(t, s, todo.ID, time.Now().UTC(), func() {
			if out, err := reviewErr(s, todo.ID, map[string]any{"wait": map[string]any{"in": "45m", "summary": says}}); err != nil || !strings.Contains(out, "keeps running") {
				t.Fatalf("task_review wait = %q, %v", out, err)
			}
		}, sigCheckDue)
	}
	runs := storedRuns(t, s, todo.ID)
	if len(runs) != 2 || supervision.TrailingNoEffect(runs) != 2 {
		t.Fatalf("stored runs = %+v, want two without an effect", runs)
	}
	for i, says := range []string{"时区改完，在补图", "图补完，在量首屏"} {
		if look := runs[i].Look; look == nil || look.Says != says || look.Until.Before(time.Now().Add(44*time.Minute)) {
			t.Fatalf("run %d keeps the look %+v, want %q", i, look, says)
		}
	}
	log := s.supervisionLog(todoNow(s, todo.ID))
	if v := log.Verdict; v == nil || v.Kind != assistantwire.TodoVerdictKindHeartbeat || v.Says != "图补完，在量首屏" || v.Until.IsZero() {
		t.Fatalf("standing verdict = %+v", v)
	}
}

// What a supervisor writes to a worker is in the worker's conversation. The run keeps that it wrote, and to whom.
func TestAMessageToAWorkerIsNotKeptAsItsRunsSummary(t *testing.T) {
	s, f, todo, w := zeroStallTask(t)
	f.setSessions(w.MachineID, workerRow(w, proto.StatusWorking, time.Now()))
	const words = "Option A it is. End your turn so that the next one starts with all tools."
	supervisionTurn(t, s, todo.ID, time.Now().UTC(), func() {
		if _, err := runJSON(t, s, "conv1", "agent_send", map[string]any{"session_id": w.SessionID, "text": words}); err != nil {
			t.Fatal(err)
		}
	}, sigWorkerInput)
	runs := storedRuns(t, s, todo.ID)
	if len(runs) != 1 || runs[0].Summary != (supervision.RunSummary{Action: supervision.EffectWorkerMessage, To: w.MachineID + "/" + w.SessionID}) {
		t.Fatalf("stored runs = %+v", runs)
	}
	log := s.supervisionLog(todoNow(s, todo.ID))
	if v := log.Verdict; v == nil || v.Kind != assistantwire.TodoVerdictKindSteer || v.Says != "" || v.To == nil || v.To.SessionID != w.SessionID {
		t.Fatalf("standing verdict = %+v", v)
	}
}

// What was wrong goes with the run beside that something was.
func TestARunSaysWhichFaultWokeItsSupervisor(t *testing.T) {
	s, _, todo, _ := zeroStallTask(t)
	got := s.runTargets([]superviseSignal{{Todo: todo.ID, Kind: sigWorkerFault, FaultKind: supervision.StallWorkerOffline}, {Todo: todo.ID, Kind: sigCheckDue}}, "conv1")
	if want := []string{sigWorkerFault, supervision.StallWorkerOffline, sigCheckDue}; !slices.Equal(got[todo.ID], want) {
		t.Fatalf("targets = %v, want %v", got[todo.ID], want)
	}
}

// The log is read with the one to-do it belongs to: a list has no part of it, and neither has what Main reads.
func TestTheSupervisionLogGoesWithOneTaskAlone(t *testing.T) {
	database := todoTestDB(t)
	e := newTodoEnv(t, database)
	plain, watched := e.create("Answer the letters").ID, e.create("File the letters").ID
	at := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	e.s.superviseTodo(t.Context(), watched, "conv1", []string{"They are filed"}, 30)
	if _, ok, err := e.s.writeSupervisionChange(t.Context(), watched, at, nil, func(v *Supervision) bool {
		v.State, v.Round = reviewRework, 1
		v.Reviews = append(v.Reviews, TaskReview{At: at, Reviewer: "conv1", Verdict: reviewRework, Round: 1, Note: "两封没有归档"})
		return true
	}, ledgerWrite{}); err != nil || !ok {
		t.Fatalf("send back: %v, %v", ok, err)
	}
	var item struct {
		Supervision *assistantwire.TodoSupervisionLog `json:"supervision"`
	}
	if err := json.Unmarshal(e.must("GET", "/api/v1/todos/"+watched, "").Body.Bytes(), &item); err != nil || item.Supervision == nil {
		t.Fatalf("one task: %+v, %v", item, err)
	}
	if v := item.Supervision.Verdict; v == nil || v.Kind != assistantwire.TodoVerdictKindRework || v.Says != "两封没有归档" || v.Round != 1 || len(item.Supervision.Log) != 1 {
		t.Fatalf("its verdict = %+v of %+v", v, item.Supervision)
	}
	if body := e.must("GET", "/api/v1/todos/"+plain, "").Body.String(); strings.Contains(body, `"supervision"`) {
		t.Fatalf("a task nobody supervises: %s", body)
	}
	const mark = `"kind":"` + assistantwire.TodoVerdictKindRework + `"`
	if body := e.must("GET", "/api/v1/todos?rows=1", "").Body.String(); strings.Contains(body, mark) {
		t.Fatalf("the list carries a log: %s", body)
	}
	if out, err := runJSON(t, e.s, "conv1", "todo_get", map[string]any{"id": watched}); err != nil || strings.Contains(out, mark) {
		t.Fatalf("what Main reads carries a log: %s, %v", out, err)
	}
}

// itemLog is the log as the page of to-do id reads it.
func itemLog(t *testing.T, s *Service, id string) *assistantwire.TodoSupervisionLog {
	t.Helper()
	var item struct {
		Supervision *assistantwire.TodoSupervisionLog `json:"supervision"`
	}
	if err := json.Unmarshal((&todoEnv{t: t, s: s}).must("GET", "/api/v1/todos/"+id, "").Body.Bytes(), &item); err != nil || item.Supervision == nil {
		t.Fatalf("to-do %s: %+v, %v", id, item, err)
	}
	return item.Supervision
}

// look has Main set its next look at to-do id, whose Agent is at work.
func look(t *testing.T, s *Service, id, says string) {
	t.Helper()
	if out, err := reviewErr(s, id, map[string]any{"wait": map[string]any{"in": "45m", "summary": says}}); err != nil || !strings.Contains(out, "keeps running") {
		t.Fatalf("task_review wait = %q, %v", out, err)
	}
}

func verdictKind(v *assistantwire.TodoVerdict) string {
	if v == nil {
		return ""
	}
	return v.Kind
}

// Main looks at a task in an ordinary turn, or in one that was about another task. That look is told too, of the task it was at,
// and with that task alone: no list carries it, nor what Main reads. Once the owner closes the task nobody looks again.
func TestALookOutsideARunIsTold(t *testing.T) {
	s, f, todo, w := zeroStallTask(t)
	other := planWithTool(t, s, f, map[string]any{"title": "Another", "prompt": "Do it.", "machine": "box", "cwd": "/code/other", "done_when": []string{"Done"}})
	f.setSessions(w.MachineID, workerRow(w, proto.StatusWorking, time.Now()), workerRow(other.Agents[0], proto.StatusWorking, time.Now()))
	look(t, s, todo.ID, "导出还在改")
	if v := itemLog(t, s, todo.ID).Verdict; verdictKind(v) != assistantwire.TodoVerdictKindHeartbeat || v.Says != "导出还在改" || v.Until.Before(time.Now()) {
		t.Fatalf("after an ordinary turn: %+v", v)
	}
	supervisionTurn(t, s, todo.ID, time.Now().UTC(), func() { look(t, s, other.ID, "另一份导出在排队") }, sigCheckDue)
	if v := itemLog(t, s, other.ID).Verdict; verdictKind(v) != assistantwire.TodoVerdictKindHeartbeat || v.Says != "另一份导出在排队" {
		t.Fatalf("of the other task: %+v", v)
	}
	if log := itemLog(t, s, todo.ID); slices.ContainsFunc(log.Log, func(v assistantwire.TodoVerdict) bool { return v.Says == "另一份导出在排队" }) {
		t.Fatalf("a look at the other task is told of this one: %+v", log)
	}

	supervisionTurn(t, s, todo.ID, time.Now().UTC(), func() { look(t, s, todo.ID, "导出改完了") }, sigCheckDue)
	e := &todoEnv{t: t, s: s, f: f}
	for _, path := range []string{"/api/v1/todos", "/api/v1/todos?rows=1"} {
		if body := e.must("GET", path, "").Body.String(); strings.Contains(body, `"look"`) {
			t.Errorf("GET %s carries looks: %s", path, body)
		}
	}
	e.must("PATCH", "/api/v1/todos/"+todo.ID, `{"done":true}`)
	if v := itemLog(t, s, todo.ID).Verdict; v != nil {
		t.Fatalf("closed by its owner, it rests on %+v", v)
	}
}

// A task that was accepted and is opened again starts over: the gap it was once sent back for was met.
func TestATaskOpenedAgainDoesNotRestOnAnOldGap(t *testing.T) {
	s, f, todo, w := zeroStallTask(t)
	f.setSessions(w.MachineID, workerRow(w, proto.StatusIdle, time.Now()))
	e := &todoEnv{t: t, s: s, f: f}
	for _, step := range []struct {
		do   func()
		want string
	}{
		{func() { reviewVerb(t, s, todo.ID, reworkArgs("The screenshots are missing")) }, assistantwire.TodoVerdictKindRework},
		{func() { acceptTodo(t, s, todo.ID) }, assistantwire.TodoVerdictKindVerified},
		{func() { e.must("PATCH", "/api/v1/todos/"+todo.ID, `{"done":false}`) }, ""},
	} {
		if step.do(); verdictKind(itemLog(t, s, todo.ID).Verdict) != step.want {
			t.Fatalf("state %q rests on %+v, want %q", todoNow(s, todo.ID).ReviewState(), itemLog(t, s, todo.ID).Verdict, step.want)
		}
	}
}

// Main hands a worker's question to the owner and sets its next look in the same turn. What is told is the question.
func TestAQuestionKeepsItsWordsBesideALook(t *testing.T) {
	s, f, todo, w := zeroStallTask(t)
	f.setSessions(w.MachineID, workerRow(w, proto.StatusBlocked, time.Now()))
	ix := askOn("ix_region", "Which region first?", false, "East", "West")
	ix.MachineID, ix.SessionID, ix.CreatedAt = w.MachineID, w.SessionID, time.Now()
	s.fleet.mu.Lock()
	s.ixMapLocked()[ix.ID] = &pending{ix: ix, done: make(chan proto.Resolution, 1)}
	s.fleet.mu.Unlock()
	s.announce(ix)
	supervisionTurn(t, s, todo.ID, time.Now().UTC(), func() {
		if _, err := runJSON(t, s, "conv1", "ask_escalate", map[string]any{"todo_id": todo.ID, "reason": "先上哪个地区要你定", "recommend": "East"}); err != nil {
			t.Fatal(err)
		}
		look(t, s, todo.ID, "在等答复，45 分钟后再看")
	}, sigWorkerInput)
	if log := itemLog(t, s, todo.ID).Log; len(log) != 1 || log[0].Kind != assistantwire.TodoVerdictKindEscalated || log[0].Says != "先上哪个地区要你定" {
		t.Fatalf("log = %+v", log)
	}
}

// What a supervisor Agent did stays its own once the task went back to Main: a piece of its task has no row of it, and the page
// is not told one that was taken off.
func TestTheTurnsOfAFormerSupervisorAgentStayItsOwn(t *testing.T) {
	s, f, root, worker := escalatingLeader(t)
	key := s.sessionKey("box", "s1")
	delivered := s.supervise.runs.Offer(key, supervision.Targets{worker.ID: {sigWorkerInput}})
	s.supervise.runs.Started(key, time.Now().UTC())
	delivered(true)
	s.supervise.runs.NoteEffect("s1", worker.ID, supervision.RunSummary{Action: supervision.EffectWorkerMessage, To: "box/" + worker.Agents[0].SessionID}, time.Now().UTC())
	s.recordSupervisionRuns(t.Context(), s.supervise.runs.Ended(key, time.Now().UTC().Add(time.Millisecond))...)
	(&todoEnv{t: t, s: s, f: f}).must("PATCH", "/api/v1/todos/"+root.ID, `{"done":true}`)
	s.rehomeLeaderlessWorkers(t.Context())
	if got := todoNow(s, worker.ID).Supervision.Supervisor; got != "conv1" {
		t.Fatalf("the piece is supervised by %q", got)
	}
	if log := itemLog(t, s, worker.ID).Log; len(log) != 1 || log[0].By.Run == nil || log[0].By.Run.SessionID != "s1" {
		t.Fatalf("log = %+v", log)
	}
}
