package assistant

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/decisions"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/todorecord"
)

// askedOwner is spec/fixtures/cockpit/asked_owner.json: a task whose Agent asked something only the owner can decide. Asked
// is what Main was told, the call it made of it, and the to-do's row of GET /api/v1/todos while the owner has the question;
// Answered the row while Main takes in the answer; Left the row once Main stopped and nobody said what comes next, and
// GivenUp the row once asking its supervisor again changed nothing. The page draws them
// (web/src/views/chat/SupervisionReportCard.test.tsx).
type askedOwner struct {
	Told     string         `json:"told"`
	Request  map[string]any `json:"request"`
	Asked    map[string]any `json:"asked"`
	Answered map[string]any `json:"answered"`
	Left     map[string]any `json:"left"`
	GivenUp  map[string]any `json:"given_up"`
}

const askedOwnerFile = "../../../spec/fixtures/cockpit/asked_owner.json"

// settle leaves out what the page does not read of the task here, and makes the story the same in every run.
func (a *askedOwner) settle(t *testing.T, id string) {
	t.Helper()
	rows := []*map[string]any{&a.Request, &a.Asked, &a.Answered, &a.Left, &a.GivenUp}
	for _, row := range rows[1:] {
		for _, key := range []string{"brief", "lineage", "notes", "plan_id"} {
			delete(*row, key)
		}
		sup, _ := (*row)["supervision"].(map[string]any)
		(*row)["supervision"] = map[string]any{"supervisor": sup["supervisor"], "done_when": sup["done_when"]}
	}
	settleRows(t, id, rows...)
	a.Told = messageIDRe.ReplaceAllString(strings.ReplaceAll(a.Told, id, givenToMainID), "${1}1")
}

// messageIDRe is an id Persona makes anew for each message.
var messageIDRe = regexp.MustCompile(`\b(relay-|env_)[0-9a-f]+`)

// ownerQuestion is Main (conv1 on server) with one task of its own, whose Agent works on box, both as their computers list
// them. Nothing is sent but by tell.
type ownerQuestion struct {
	*testing.T
	s    *Service
	f    *fakeHub
	devs *fleetDevs
	id   string
	work TodoAgent
}

func newOwnerQuestion(t *testing.T) *ownerQuestion {
	t.Helper()
	s, f := newQuietServiceOn(t, todoTestDB(t))
	devs := newFleetDevs()
	devs.add("server", "server")
	devs.add("box", "box")
	s.devs = devs
	s.tview.now = func() time.Time { return time.Now().Add(time.Minute) } // when the end of a turn is believed (projection.SettleFor)
	todo := planWithTool(t, s, f, map[string]any{"title": "Archive the logs", "prompt": "Archive them.", "machine": "box",
		"cwd": "/code/app", "done_when": []string{"The logs are archived"}})
	waitFor(t, "the dispatch to finish", func() bool { return s.taskStarting.Load() == 0 })
	freezeDigestTimers(t.Context(), s)
	q := &ownerQuestion{T: t, s: s, f: f, devs: devs, id: todo.ID, work: todo.Agents[0]}
	q.main(proto.StatusIdle)
	s.TurnEnded(t.Context(), q.ref()) // the one the test's service begins with
	return q
}

func (q *ownerQuestion) ref() SessionRef { return SessionRef{MachineID: "server", SessionID: "conv1"} }

func (q *ownerQuestion) lists(machine string, row proto.Session) {
	q.f.setSessions(machine, row)
	q.devs.setSessions(machine, []proto.Session{row})
}

func (q *ownerQuestion) main(status string) {
	q.lists("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: status, UpdatedAt: time.Now()})
}

// works starts the Agent's turn, and stops ends it.
func (q *ownerQuestion) works(turn string) { q.turn(turn, proto.StatusWorking) }
func (q *ownerQuestion) stops(turn string) { q.turn(turn, proto.StatusIdle) }

func (q *ownerQuestion) turn(id, status string) {
	row := workerRow(q.work, status, time.Now())
	row.LastText = "I asked and wait for the answer."
	row.Facets = &proto.SessionFacets{Turn: &proto.TurnState{ID: id, Open: status == proto.StatusWorking, StartedAt: time.Now()}}
	q.lists("box", row)
	if status == proto.StatusWorking {
		q.s.taskWorking(q.Context(), "box", q.work.SessionID)
		waitFor(q.T, "the stop before to be withdrawn", func() bool { // on its own (taskWorks), long before a real turn ends
			q.s.supervise.dedupMu.Lock()
			defer q.s.supervise.dedupMu.Unlock()
			q.s.supervise.mu.Lock()
			defer q.s.supervise.mu.Unlock()
			return !slices.ContainsFunc(slices.Collect(maps.Values(q.s.supervise.Pending)), func(g superviseSignal) bool { return g.Kind == sigWorkerStopped })
		})
	} else if !q.s.workerTurnSettled(q.Context(), "box", row) {
		q.Fatalf("turn %s did not settle", id)
	}
}

func (q *ownerQuestion) asks(kind, text string) {
	q.Helper()
	args, _ := json.Marshal(map[string]any{"kind": kind, "text": text})
	if res := q.s.agentTool(q.Context(), "box", q.work.SessionID, "report_to_supervisor", args); res.IsError {
		q.Fatal(resultText(res))
	}
}

// begins and ends Main's turn. What waited behind it goes in then.
func (q *ownerQuestion) begins() { q.main(proto.StatusWorking); q.s.TurnStarted(q.Context(), q.ref()) }
func (q *ownerQuestion) ends() {
	q.Helper()
	q.main(proto.StatusIdle)
	q.s.queueTurnEnded(q.Context(), q.ref(), time.Now())
	waitFor(q.T, "the run to be recorded", func() bool { return todoNow(q.s, q.id).Supervision.RunStartedAt == nil })
	q.s.drainRelays("server", []proto.Session{{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle}})
	waitFor(q.T, "what waited for Main", func() bool { return len(queuedRelays(q.s, "conv1")) == 0 })
}

// tell sends what waits for Main and has every supervision message it got so far.
func (q *ownerQuestion) tell() []string {
	q.s.sendDigest(q.Context())
	var out []string
	for _, send := range assistantSendsTo(q.f, "conv1") {
		if text, _ := send["text"].(string); strings.Contains(text, "signal=") {
			out = append(out, text)
		}
	}
	return out
}

func (q *ownerQuestion) wantTold(n int, when string) []string {
	q.Helper()
	got := q.tell()
	if len(got) != n || len(queuedRelays(q.s, "conv1")) != 0 {
		q.Fatalf("%s Main was told %d times, want %d:\n%s", when, len(got), n, strings.Join(got, "\n---\n"))
	}
	return got
}

func (q *ownerQuestion) request(args map[string]any) decisions.Decision {
	q.Helper()
	raw, _ := json.Marshal(args)
	if res := q.s.mcpCall(q.Context(), "server", "conv1", "decision_request", raw, true); res.IsError {
		q.Fatal(resultText(res))
	}
	list, err := q.s.decisions.List(q.Context())
	if err != nil || len(list) != 1 {
		q.Fatalf("the owner's queue: %+v, %v", list, err)
	}
	return list[0]
}

func (q *ownerQuestion) answer(d decisions.Decision) {
	q.Helper()
	if _, err := q.s.decisions.Resolve(q.Context(), decisions.ResolveRequest{ID: d.ID, ActionID: "o1", ExpectedStateHash: d.StateHash}); err != nil {
		q.Fatal(err)
	}
}

func (q *ownerQuestion) listed() map[string]any { return listedTodos(q.T, q.s)[q.id] }

// moves looks at the task as the supervision watch does at each time after from, and fails when it finds that nothing
// moves it.
func (q *ownerQuestion) moves(when string, from time.Time, after ...time.Duration) {
	q.Helper()
	for _, d := range after {
		q.s.superviseWatch(q.Context(), from.Add(d))
		if st, shown := q.s.supervise.stalls.Of(q.id); shown || len(pendingFaults(q.s, q.id)) != 0 {
			q.Fatalf("%s, %s on: shown %v %+v, wakes %+v", when, d, shown, st, pendingFaults(q.s, q.id))
		}
	}
}

// The incident: an Agent asks, Main puts the question to the owner and ends its turn, the Agent's own turn ends beside it,
// and the owner answers. Main is told once of the question and once of the answer, the run that asked did something, and at
// no moment does the task stand still, until Main really leaves it without a next step.
func TestATaskWhoseQuestionTheOwnerHasStandsStillOnlyOnceMainLeavesIt(t *testing.T) {
	q := newOwnerQuestion(t)
	ctx, now := t.Context(), time.Now()
	q.works("turn-a")
	q.asks(upReportQuestion, "Which logs may go?")
	got := askedOwner{Told: q.wantTold(1, "after the question")[0]}
	q.begins()
	q.stops("turn-a") // eight seconds later on the day: its stop waits behind Main's turn
	q.tell()
	if waits := queuedRelays(q.s, "conv1"); len(waits) != 1 {
		t.Fatalf("the stop does not wait behind Main's turn: %+v", waits)
	}
	got.Request = map[string]any{"question": "Which logs may be archived?", "options": []any{"Only last year's", "All of them"}, "recommend": "1", "todo_id": q.id}
	card := q.request(got.Request)
	q.ends()
	q.wantTold(1, "after the turn that asked the owner,")
	runs := todoNow(q.s, q.id).Supervision.Runs
	if len(runs) != 1 || runs[0].Summary.Action != supervision.EffectQuestion || runs[0].Summary.Detail != "Which logs may be archived?" {
		t.Fatalf("the run that asked the owner came to %+v", runs)
	}
	q.moves("while the owner has the question", now, time.Minute, 10*time.Minute, 3*time.Hour)
	got.Asked = q.listed()

	q.answer(card)
	answered := time.Now()
	q.moves("at the answer", answered, 0)
	q.s.decisions.Deliver(ctx)
	waitFor(t, "Main to have the answer", func() bool { return len(assistantSendsTo(q.f, "conv1")) == 2 })
	if text, _ := assistantSendsTo(q.f, "conv1")[1]["text"].(string); !strings.Contains(text, "The Agent of "+q.id+" has stopped, saying: I asked and wait for the answer.") {
		t.Fatalf("the answer does not say what the Agent said last: %s", text)
	}
	q.moves("before Main starts on the answer", answered, 30*time.Second)
	q.begins()
	q.moves("while Main takes in the answer", answered, 30*time.Second, 2*time.Minute, 20*time.Minute)
	got.Answered = q.listed()

	q.ends() // and sets nothing
	left := answered.Add(21 * time.Minute)
	if q.s.superviseWatch(ctx, left); len(pendingFaults(q.s, q.id)) != 0 {
		t.Fatalf("as Main's turn ends: wakes %+v", pendingFaults(q.s, q.id))
	}
	q.s.superviseWatch(ctx, left.Add(supervision.StallGrace))
	st, shown := q.s.supervise.stalls.Of(q.id)
	wake, woken := pendingFaults(q.s, q.id)[supervision.FaultTaskStalled]
	if !shown || st.Escalated || !woken {
		t.Fatalf("left without a next step: shown %v %+v, wakes %+v", shown, st, pendingFaults(q.s, q.id))
	}
	e, ok := q.s.digestEntry(ctx, wake, "")
	for _, text := range []string{q.s.renderQueuedDigest(ctx, "conv1", []prompts.SuperviseEntry{e}), prompts.RenderWorkerSupervise([]prompts.SuperviseEntry{e})} {
		if !ok || !strings.Contains(text, "): the task stands still (task_stalled) (stalled: ") {
			t.Fatalf("the wake says: %s", text)
		}
	}
	got.Left = q.listed()
	clearPending(q.s) // Main was asked, and changed nothing
	q.s.superviseWatch(ctx, left.Add(supervision.StallRecoverWithin))
	if st, shown := q.s.supervise.stalls.Of(q.id); !shown || !st.Escalated {
		t.Fatalf("asked in vain: shown %v %+v", shown, st)
	}
	got.GivenUp = q.listed()
	got.settle(t, q.id)

	var want askedOwner
	raw, err := os.ReadFile(askedOwnerFile)
	if err == nil {
		err = json.Unmarshal(raw, &want)
	}
	if os.Getenv("UPDATE_GOLDEN") != "" {
		err = os.WriteFile(askedOwnerFile, append(asJSON(t, got), '\n'), 0o644)
		want = got
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("%s is not what the manager told and listed (UPDATE_GOLDEN=1 writes it), %v:\n%s", askedOwnerFile, err, asJSON(t, got))
	}
}

// Only the stop right behind the one question open on the task, while the owner has it, says nothing new. Any other is
// told, with all that the Agent reported in its turn.
func TestAStopIsToldUnlessItsOwnQuestionIsWithTheOwner(t *testing.T) {
	ask := func(q *ownerQuestion, question ...string) decisions.Decision {
		return q.request(map[string]any{"question": cmp.Or(strings.Join(question, " "), "Which logs?"), "options": []any{"Old ones"}, "todo_id": q.id, "key": "logs"})
	}
	const news = "Archived all but last year's."
	for _, c := range []struct {
		name   string
		before func(q *ownerQuestion) // in the Agent's turn, before it asks
		do     func(q *ownerQuestion) // from Main's turn on the question to the stop
		told   int
	}{
		{"nobody asked the owner", nil, func(q *ownerQuestion) { q.stops("turn-a") }, 2},
		{"a card about no to-do", nil, func(q *ownerQuestion) {
			q.request(map[string]any{"question": "Which logs?", "options": []any{"Old ones"}})
			q.stops("turn-a")
		}, 2},
		{"only an older card", func(q *ownerQuestion) { ask(q) }, func(q *ownerQuestion) { q.stops("turn-a") }, 2},
		{"the owner has it", nil, func(q *ownerQuestion) { ask(q); q.stops("turn-a") }, 1},
		{"the owner has it on an older card", func(q *ownerQuestion) { ask(q) }, func(q *ownerQuestion) { ask(q, "Which logs, now?"); q.stops("turn-a") }, 1},
		{"another Agent started meanwhile", nil, func(q *ownerQuestion) {
			ask(q)
			q.s.taskWorks(q.Context(), todoNow(q.s, q.id), time.Now())
			q.stops("turn-a")
		}, 1},
		{"the owner answered after the stop", nil, func(q *ownerQuestion) { d := ask(q); q.stops("turn-a"); q.answer(d) }, 1},
		{"the owner answered before the stop", nil, func(q *ownerQuestion) { q.answer(ask(q)); q.stops("turn-a") }, 2},
		{"a later turn", nil, func(q *ownerQuestion) { ask(q); q.stops("turn-a"); q.works("turn-b"); q.stops("turn-b") }, 2},
		{"it went on for a while after it asked", nil, func(q *ownerQuestion) {
			ask(q)
			q.s.changeReports(q.Context(), q.id, func(_ Todo, c *todorecord.Control) bool {
				ref := q.s.sessionKey("box", q.work.SessionID)
				in := c.Inputs[ref]
				in.At = in.At.Add(-supervision.ReportSettles)
				c.Inputs[ref] = in
				return true
			})
			q.stops("turn-a")
		}, 2},
		{"another Agent's question is open too", nil, func(q *ownerQuestion) {
			q.s.keepWorkerInput(q.Context(), superviseSignal{Todo: q.id, Machine: "box", Session: "s2", Detail: "Which port?", At: time.Now()})
			ask(q)
			q.stops("turn-a")
		}, 2},
		{"it reported done before it asked", func(q *ownerQuestion) { q.asks(upReportDone, news) },
			func(q *ownerQuestion) { ask(q); q.stops("turn-a") }, 2},
		{"it reported done after it asked", nil, func(q *ownerQuestion) { ask(q); q.asks(upReportDone, news); q.stops("turn-a") }, 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			q := newOwnerQuestion(t)
			q.works("turn-a")
			if c.before != nil {
				c.before(q)
			}
			q.asks(upReportQuestion, "Which logs may go?")
			q.wantTold(1, "after the question")
			q.begins()
			c.do(q)
			q.ends()
			got := q.wantTold(c.told, "after the stop")
			if strings.Contains(c.name, "reported done") && !strings.Contains(got[1], news) {
				t.Fatalf("its report is lost:\n%s", got[1])
			}
		})
	}
}

// A run that asks the owner what they have before them already, or have answered, changed nothing, nor did one whose
// question was refused.
func TestOnlyAQuestionTheOwnerHasNotSeenCountsForARun(t *testing.T) {
	q := newOwnerQuestion(t)
	var card decisions.Decision
	for i, c := range []struct {
		question, want string
		answered       bool
	}{
		{"Which logs?", supervision.EffectQuestion, false},
		{"Which logs?", supervision.NoEffect, false},
		{"Which logs, now that last year's are gone?", supervision.EffectQuestion, false},
		{"Which logs, now that last year's are gone?", supervision.NoEffect, true},
	} {
		if c.answered {
			q.answer(card)
		}
		turn := fmt.Sprintf("turn-%d", i)
		q.works(turn)
		q.stops(turn)
		q.wantTold(i+1, turn)
		q.begins()
		card = q.request(map[string]any{"question": c.question, "options": []any{"Old ones"}, "todo_id": q.id, "key": "logs"})
		q.ends()
		if runs := todoNow(q.s, q.id).Supervision.Runs; len(runs) != i+1 || runs[i].Summary.Action != c.want {
			t.Fatalf("%s: %+v, want %s", turn, runs, c.want)
		}
	}
	q.works("turn-5")
	q.stops("turn-5")
	q.wantTold(5, "turn-5")
	q.begins()
	refused, _ := json.Marshal(map[string]any{"question": "Which logs?", "options": []any{}, "todo_id": q.id})
	res := q.s.mcpCall(t.Context(), "server", "conv1", "decision_request", refused, true)
	q.ends()
	if runs := todoNow(q.s, q.id).Supervision.Runs; !res.IsError || runs[len(runs)-1].Summary.Action != supervision.NoEffect {
		t.Fatalf("refused %v: %+v", res.IsError, runs[len(runs)-1])
	}
}

// A supervisor Agent has no queue of the owner's: it passes a question up with report_to_supervisor, which answers for the
// stop of the turn that asked as Main's card does. A card of Main's about its task does not: the answer goes to Main.
func TestASupervisorAgentIsNotToldTheStopOfAQuestionItPassedUp(t *testing.T) {
	up := func(s *Service, id string) error {
		if res := leaderCall(s, "report_to_supervisor", map[string]any{"kind": upReportQuestion, "text": "Which logs may go?", "todo_id": id}); res.IsError {
			return errors.New(resultText(res))
		}
		return nil
	}
	for _, c := range []struct {
		name          string
		before, after func(s *Service, id string) error // the worker's question
		told          bool
	}{
		{"it keeps it", nil, nil, true},
		{"it passed it up", nil, up, false},
		{"an older one is still up", up, nil, true},
		{"Main asked the owner about the task", nil, func(s *Service, id string) error {
			_, err := s.decisions.Request(t.Context(), decisions.RequestArgs{Question: "Ship today?", Options: []string{"Yes"}, TodoID: id})
			return err
		}, true},
	} {
		s, f := newQuietServiceOn(t, todoTestDB(t))
		devs := newFleetDevs()
		devs.add("box", "Box")
		s.devs = devs
		startTaskLeader(t, s, f)
		worker := planWorker(t, s, f, nil)
		freezeDigestTimers(t.Context(), s)
		session := worker.Agents[0].SessionID
		list := func(status string) proto.Session {
			row := proto.Session{SessionID: session, MachineID: "box", Cwd: "/code/app", Agent: "codex", Status: status, UpdatedAt: time.Now(),
				Facets: &proto.SessionFacets{Turn: &proto.TurnState{ID: "turn-a", Open: status == proto.StatusWorking, StartedAt: time.Now()}}}
			rows := []proto.Session{{SessionID: "s1", MachineID: "box", Cwd: "/code/app", Agent: "claude", Status: proto.StatusIdle}, row}
			f.setSessions("box", rows...)
			devs.setSessions("box", rows)
			return row
		}
		list(proto.StatusWorking)
		s.taskWorking(t.Context(), "box", session)
		if c.before != nil {
			if err := c.before(s, worker.ID); err != nil {
				t.Fatal(c.name, err)
			}
		}
		if res := s.agentTool(t.Context(), "box", session, "report_to_supervisor", json.RawMessage(`{"kind":"question","text":"Which logs may go?"}`)); res.IsError {
			t.Fatal(resultText(res))
		}
		if c.after != nil {
			if err := c.after(s, worker.ID); err != nil {
				t.Fatal(c.name, err)
			}
		}
		if !s.workerTurnSettled(t.Context(), "box", list(proto.StatusIdle)) {
			t.Fatal("the turn did not settle")
		}
		s.supervise.mu.Lock()
		stop, raised := s.supervise.Pending[superviseSignal{Todo: worker.ID, Kind: sigWorkerStopped, Session: session, Members: true}.id()]
		s.supervise.mu.Unlock()
		if _, told := s.digestEntry(t.Context(), stop, ""); !raised || told != c.told {
			t.Errorf("%s: stop raised %v, told %v", c.name, raised, told)
		}
	}
}
