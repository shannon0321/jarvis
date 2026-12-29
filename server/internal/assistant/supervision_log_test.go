package assistant

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestTodoDetailNamesMainAndScheduledReviewers(t *testing.T) {
	const criterion = "The report includes a total"
	for _, want := range []assistantwire.TodoConversationRef{
		{ConversationID: "conv1", IsMain: true},
		{ConversationID: "scheduled-audit", MachineID: "server", Title: "Nightly report audit"},
	} {
		t.Run(want.ConversationID, func(t *testing.T) {
			ctx := t.Context()
			s, f := newQuietServiceOn(t, todoTestDB(t))
			freezeDigestTimers(ctx, s)
			secretary(f)
			if !want.IsMain {
				f.setSessions("server",
					proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true},
					proto.Session{SessionID: want.ConversationID, MachineID: "server", Assistant: true, Status: proto.StatusIdle})
				s.originSet(ctx, "server", want.ConversationID, OriginTask, "routine-audit", "")
				s.titleSet("server", want.ConversationID, want.Title, titleByTask)
			}
			if _, err := giveTask(t, s, want.ConversationID, "sec00001", "Review the report.", map[string]any{"title": "Audit the report", "done_when": []string{criterion}}); err != nil {
				t.Fatal(err)
			}
			id := onlyTodo(s).ID
			read := func() (*assistantwire.TodoSummary, *assistantwire.TodoSupervisionLog) {
				t.Helper()
				rec := httptest.NewRecorder()
				s.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, "GET", "/api/v1/todos/"+id, nil))
				var out struct {
					Todo struct {
						View *assistantwire.TodoSummary `json:"view"`
					} `json:"todo"`
					assistantwire.TodoItemDetail
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &out); rec.Code != http.StatusOK || err != nil || out.Todo.View == nil || out.Supervision == nil {
					t.Fatalf("task detail: %d %s (%v)", rec.Code, rec.Body.String(), err)
				}
				return out.Todo.View, out.Supervision
			}
			view, _ := read()
			if got := view.SupervisingConversation; got == nil || *got != want {
				t.Fatalf("open task's supervisor = %+v, want %+v", got, want)
			}
			if _, err := runJSON(t, s, want.ConversationID, "task_review", map[string]any{
				"todo_id": id,
				"accept":  map[string]any{"evidence": []map[string]any{{"criterion": 1, "proof": "The total matches the report."}}},
			}); err != nil {
				t.Fatal(err)
			}
			_, log := read()
			v := log.Verdict
			if v == nil || !v.Final || v.By.Kind != assistantwire.TodoActorKindPersona || v.By.Conversation == nil || *v.By.Conversation != want {
				t.Fatalf("accepted verdict = %+v, want actor %+v", v, want)
			}
			if by := log.CriterionConversations[criterion]; by != want {
				t.Fatalf("criterion recorder = %+v, want %+v", by, want)
			}

			// A supervisor Agent's pending acceptance stays with the conversation that owned the task.
			pending := todoNow(s, id)
			pending.DoneAt = nil
			pending.Supervision.Above = want.ConversationID
			pending.Supervision.Supervisor = "box/lead"
			pending.Supervision.State = supervision.MainCloseout
			pending.Supervision.Reviews[len(pending.Supervision.Reviews)-1].Verdict = supervision.MainCloseout
			pending.Supervision.Control.Closeout = supervision.NewCloseout("box/lead", pending.Supervision.SpecRev, "", nil)
			facts := s.todoFactsOf(ctx, []listedTodo{{Todo: pending}})
			if got := facts[0].SupervisingConversation; got == nil || *got != want {
				t.Fatalf("final acceptance goes to %+v, want %+v", got, want)
			}
		})
	}
}

func TestSupervisionConversationsKeepTitlesAndRespectDurableDeletions(t *testing.T) {
	ctx := t.Context()
	store := todoTestDB(t)
	s, _ := newQuietServiceOn(t, store)
	s.titleSet("", "side", "Saved title", titleByUser)
	s.titleSet("server", "deleted", "Deleted title", titleByUser)
	row, err := json.Marshal(deletedConversation{Machine: "other-computer", ID: "deleted"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.PutConversationDeletion(ctx, "other-computer", "deleted", row); err != nil {
		t.Fatal(err)
	}
	read := s.supervisionConversations(ctx, "conv1")
	for _, want := range []assistantwire.TodoConversationRef{
		{ConversationID: "side", Title: "Saved title"}, {ConversationID: "deleted"},
	} {
		if got := read(want.ConversationID); got == nil || *got != want {
			t.Errorf("conversation = %+v, want %+v", got, want)
		}
	}
	if main := read("supervisor:conv1"); main == nil || !main.IsMain || main.ConversationID != "conv1" {
		t.Errorf("legacy Main supervisor = %+v", main)
	}
}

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
	log := s.supervisionLog(todoNow(s, todo.ID), nil)
	if v := log.Verdict; v == nil || v.Kind != assistantwire.TodoVerdictKindHeartbeat || v.Says != "图补完，在量首屏" || v.Until.IsZero() {
		t.Fatalf("standing verdict = %+v", v)
	}
}

// An ordinary nudge stays in the worker's conversation. The run keeps that it wrote, and to whom.
func TestAMessageToAWorkerIsNotKeptAsItsRunsSummary(t *testing.T) {
	s, f, todo, w := zeroStallTask(t)
	f.setSessions(w.MachineID, workerRow(w, proto.StatusWorking, time.Now()))
	const words = "Option A it is. End your turn so that the next one starts with all tools."
	supervisionTurn(t, s, todo.ID, time.Now().UTC(), func() {
		if _, err := runJSON(t, s, "conv1", "agent_send", map[string]any{"session_id": w.SessionID, "text": words}); err != nil {
			t.Fatal(err)
		}
	}, sigCheckDue)
	runs := storedRuns(t, s, todo.ID)
	if len(runs) != 1 || runs[0].Summary != (supervision.RunSummary{Action: supervision.EffectWorkerMessage, To: w.MachineID + "/" + w.SessionID}) {
		t.Fatalf("stored runs = %+v", runs)
	}
	log := s.supervisionLog(todoNow(s, todo.ID), nil)
	if v := log.Verdict; v == nil || v.Kind != assistantwire.TodoVerdictKindSteer || v.Says != "" || v.To == nil || v.To.SessionID != w.SessionID {
		t.Fatalf("standing verdict = %+v", v)
	}
}

func TestSupervisorAnswersReachTheTaskLog(t *testing.T) {
	for _, actor := range []string{"server/conv1", "box/s1"} {
		for _, tool := range []string{"interaction_answer", "agent_send"} {
			t.Run(actor+"/"+tool, func(t *testing.T) {
				var s *Service
				var f *fakeHub
				var task Todo
				var w TodoAgent
				if actor == "box/s1" {
					s, f, _, task = escalatingLeader(t)
					w, _ = workerAgent(task)
				} else {
					s, f, task, w = zeroStallTask(t)
					f.setSessions(w.MachineID, workerRow(w, proto.StatusWorking, time.Now()))
				}
				ctx := t.Context()
				const question = "Which region first?"
				args := map[string]any{"session_id": w.SessionID}
				choice, want := "East", "East — Closest to the users"
				if tool == "interaction_answer" {
					ix := askOn("ix_region", question, false, "East", "West")
					ix.MachineID, ix.SessionID = w.MachineID, w.SessionID
					f.withQueue(ix)
					s.fleet.mu.Lock()
					s.ixMapLocked()[ix.ID] = &pending{ix: ix, done: make(chan proto.Resolution, 1)}
					s.fleet.mu.Unlock()
					s.announce(ix)
					args["interaction_id"], args["answers"], args["reason"] = ix.ID, map[string]string{question: choice}, "Closest to\n the users"
				} else {
					report := s.agentTool(ctx, w.MachineID, w.SessionID, "report_to_supervisor", mustMarshalJSON(t, map[string]string{"kind": "question", "text": question}))
					if report.IsError {
						t.Fatal(resultText(report))
					}
					args["text"] = "Start in the East.\nUse token=example."
					choice, want = "Start in the East.\nUse token=[redacted]", "Start in the East. Use token=[redacted]"
					if actor == "box/s1" {
						args["todo_id"], args["next_check_in"], args["summary"] = task.ID, "45m", "Checking again after the export"
					}
				}
				s.sendDigest(ctx)
				s.supervise.runs.Started(actor, time.Now())
				if actor == "box/s1" {
					if result := leaderCall(s, tool, args); result.IsError {
						t.Fatal(resultText(result))
					}
				} else if _, err := runJSON(t, s, "conv1", tool, args); err != nil {
					t.Fatal(err)
				}
				s.recordSupervisionRuns(ctx, s.supervise.runs.Ended(actor, time.Now().Add(time.Millisecond))...)
				runs := storedRuns(t, s, task.ID)
				if len(runs) != 1 || runs[0].Summary.Detail != want || runs[0].Summary.Action != supervision.EffectWorkerMessage {
					t.Fatalf("runs = %+v, want %q", runs, want)
				}
				log := itemLog(t, s, task.ID).Log
				if len(log) != 1 || log[0].Kind != "steer" || log[0].Says != want || !slices.Contains(log[0].Signals, sigWorkerInput) ||
					log[0].To == nil || log[0].To.SessionID != w.SessionID || log[0].At.Before(runs[0].At) {
					t.Fatalf("wire = %+v", log)
				}
				if args["next_check_in"] != nil && log[0].Until.IsZero() {
					t.Fatal("lost the next check beside the answer")
				}
				if body := (&todoEnv{t: t, s: s}).must("GET", "/api/v1/todos?rows=1", "").Body.String(); strings.Contains(body, want) {
					t.Fatal("answer excerpt escaped into the task list")
				}
				rows, err := s.todoDB().ListTodoDecisions(ctx, task.ID, false)
				if err != nil || len(rows) != 1 || rows[0].Question != question || rows[0].Choice != choice {
					t.Fatalf("decisions = %+v, %v", rows, err)
				}
			})
		}
	}
}

func TestMainRepliesToSupervisorQuestionsStayOnTheGoal(t *testing.T) {
	ctx, store := t.Context(), todoTestDB(t)
	s, _, goal, _ := escalatingLeaderOn(t, store)
	replies := []struct{ question, answer string }{
		{"Which region?", "Use the east region."},
		{"Which report?", "Send the daily report."},
	}
	for _, r := range replies {
		escalate(t, s, "question", r.question)
		s.sendDigest(ctx)
		key := s.sessionKey("server", goal.Origin)
		s.supervise.runs.Started(key, time.Now())
		if _, err := runJSON(t, s, goal.Origin, "agent_send", map[string]any{"session_id": "s1", "text": r.answer}); err != nil {
			t.Fatal(err)
		}
		s.recordSupervisionRuns(ctx, s.supervise.runs.Ended(key, time.Now())...)
	}
	detail := itemLog(t, s, goal.ID)
	if len(detail.Log) != len(replies) || !detail.Log[0].At.After(detail.Log[1].At) {
		t.Fatalf("goal timeline = %+v", detail.Log)
	}
	env := &todoEnv{t: t, s: s}
	rows, _, err := s.todoRows(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{env.must("GET", "/api/v1/todos", "").Body.String(),
		env.must("GET", "/api/v1/todos?rows=1", "").Body.String(), string(mustMarshalJSON(t, rows))} {
		for _, r := range replies {
			if strings.Contains(body, r.answer) {
				t.Fatal("a private reply reached a list or pushed row")
			}
		}
	}
	if got := itemLog(t, s, goal.ID); !reflect.DeepEqual(got, detail) {
		t.Fatalf("timeline after list and push = %+v", got.Log)
	}
	s, _ = newQuietServiceOn(t, store)
	if got := itemLog(t, s, goal.ID); !reflect.DeepEqual(got, detail) {
		t.Fatalf("timeline after reload = %+v", got.Log)
	}
	runs := storedRuns(t, s, goal.ID)
	decisions, err := s.todoDB().ListTodoDecisions(ctx, goal.ID, false)
	if err != nil || len(runs) != len(replies) || len(decisions) != len(replies) {
		t.Fatalf("runs = %+v, decisions = %+v, %v", runs, decisions, err)
	}
	for i, r := range replies {
		if detail.Log[len(replies)-1-i].Says != r.answer || runs[i].Summary.Detail != r.answer || decisions[i].Question != r.question || decisions[i].Choice != r.answer {
			t.Fatalf("run = %+v, decision = %+v", runs[i], decisions[i])
		}
	}
	// The task panel replays the same GET response with fixed clock times.
	for i := range detail.Log {
		detail.Log[i].At = time.Date(2026, 12, 1, 9, 10-i*10, 0, 0, time.UTC)
	}
	if detail.Verdict != nil {
		detail.Verdict.At = detail.Log[0].At
	}
	const path = "../../../spec/fixtures/supervision-log/main-replies.json"
	got := append(asJSON(t, detail), '\n')
	if os.Getenv("UPDATE_GOLDEN") != "" {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	} else if want, err := os.ReadFile(path); err != nil || string(got) != string(want) {
		t.Fatalf("goal replies differ from %s (UPDATE_GOLDEN=1 writes it): %v\n%s", path, err, got)
	}
}

func TestWorkerQuestionSurvivesRestartAndIsAnsweredOnlyOnce(t *testing.T) {
	store := todoTestDB(t)
	s, _, _, task := escalatingLeaderOn(t, store)
	w, _ := workerAgent(task)
	if result := s.agentTool(t.Context(), w.MachineID, w.SessionID, "report_to_supervisor", json.RawMessage(`{"kind":"question","text":"Which format?"}`)); result.IsError {
		t.Fatal(resultText(result))
	}
	s, f := newQuietServiceOn(t, store)
	holdDigests(s)
	f.setSessions("box", proto.Session{MachineID: "box", SessionID: "s1", Status: proto.StatusIdle}, workerRow(w, proto.StatusWorking, time.Now()))
	for _, text := range []string{"CSV", "An ordinary nudge"} {
		if res := leaderCall(s, "agent_send", map[string]any{"todo_id": task.ID, "text": text}); res.IsError {
			t.Fatal(resultText(res))
		}
	}
	log := itemLog(t, s, task.ID).Log
	if len(log) != 1 || log[0].Says != "CSV" {
		t.Fatalf("ordinary turn log = %+v", log)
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

// Main asks its own question and sets its next look in the same turn. What is told is the question.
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
		if res := s.mcpCall(t.Context(), "server", "conv1", "decision_request", mustJSON(map[string]any{"todo_id": todo.ID, "question": "Which region first?", "options": []string{"East", "West"}, "recommend": "East"}), true); res.IsError {
			t.Fatal(resultText(res))
		}
		look(t, s, todo.ID, "在等答复，45 分钟后再看")
	}, sigWorkerInput)
	if log := itemLog(t, s, todo.ID).Log; len(log) != 1 || log[0].Kind != assistantwire.TodoVerdictKindEscalated || log[0].Says != "Which region first?" {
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
