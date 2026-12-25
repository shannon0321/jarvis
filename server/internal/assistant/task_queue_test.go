package assistant

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// queuedStart builds a supervised todo and a started one-task plan on machine, then runs its start synchronously.
func queuedStart(t *testing.T, s *Service, machine string) (*TaskPlan, Todo) {
	t.Helper()
	ctx := context.Background()
	todo, err := s.createTodo(ctx, "排队活", "排队活", "conv1", "plan_q")
	if err != nil {
		t.Fatal(err)
	}
	s.superviseTodo(ctx, todo.ID, "conv1", nil, 0)
	task := admissionPlanTask(machine, machineFixed)
	task.TodoID = todo.ID
	p := &TaskPlan{ID: "plan_q", Conversation: "conv1", State: planStarted,
		Tasks: []PlanTask{*task}, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	if err := s.savePlan(ctx, p); err != nil {
		t.Fatal(err)
	}
	s.startPlanTask(p.ID, p.Conversation, 0, *task, false)
	loaded, err := s.loadPlan(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	return loaded, todoNow(s, todo.ID)
}

func busyOverloaded(d *resourceDevs) {
	d.machines["busy"] = admissionMachine(8)
	// load 99 on 8 cores: far over the 4x line, memory and procs fine.
	d.samples["busy"] = admissionSample(99.0, 16*1024*1024*1024, 2*1024*1024*1024, 1)
}

func busyHealthy(d *resourceDevs) {
	d.machines["busy"] = admissionMachine(8)
	d.samples["busy"] = admissionSample(0.5, 16*1024*1024*1024, 2*1024*1024*1024, 1)
}

// An admission-gate refusal parks the task: it is not failed, gets no failure receipt, and the plan carries the queue.
func TestAdmissionQueueParksInsteadOfFailing(t *testing.T) {
	s, f, d := admissionHub(t)
	busyOverloaded(d)
	p, todo := queuedStart(t, s, "busy")

	pt := p.Tasks[0]
	if pt.Queue == nil {
		t.Fatal("the refused task must be queued")
	}
	if pt.Queue.Attempt != 1 || pt.Queue.NextAt.IsZero() || pt.Queue.QueuedAt.IsZero() {
		t.Fatalf("bad queue record: %+v", pt.Queue)
	}
	if !strings.Contains(pt.Queue.Reason, admissionText(s, "admission_load", i18nArgsLoad())) {
		t.Fatalf("queue reason must name the load line, got %q", pt.Queue.Reason)
	}
	if todo.DoneAt != nil || todo.StartError != "" {
		t.Fatalf("a queued task must stay open, got done=%v error=%q", todo.DoneAt, todo.StartError)
	}
	if strings.Contains(feedKinds(s, "conv1"), "receipt") {
		t.Fatalf("a queued task must get no receipt: %s", feedKinds(s, "conv1"))
	}
	if starts := taskStartMachines(f); len(starts) != 0 {
		t.Fatalf("a refused start reached a node: %v", starts)
	}
}

// The queued task's card reads as waiting and carries the rendered queue reason (#6909).
func TestAdmissionQueueCardShowsWaiting(t *testing.T) {
	s, _, d := admissionHub(t)
	busyOverloaded(d)
	p, _ := queuedStart(t, s, "busy")

	items := []FeedItem{{ID: "plan", Kind: feedPlan, Ref: p.ID, At: time.Now()}}
	cards, err := s.taskCards(context.Background(), items, map[string]*TaskPlan{p.ID: p})
	if err != nil {
		t.Fatal(err)
	}
	if len(cards) != 1 || cards[0].State != "waiting" {
		t.Fatalf("queued card = %+v, want waiting", cards)
	}
	want := admissionText(s, "admission_queued", i18n.Args{"reason": p.Tasks[0].Queue.Reason})
	if cards[0].Reason != want {
		t.Fatalf("card reason = %q, want %q", cards[0].Reason, want)
	}
}

// A due retry after the machine recovers starts the agent and clears the queue, still with no failure receipt.
func TestAdmissionQueueRetryStartsWhenGateOpens(t *testing.T) {
	s, f, d := admissionHub(t)
	busyOverloaded(d)
	p, _ := queuedStart(t, s, "busy")
	if p.Tasks[0].Queue == nil {
		t.Fatal("precondition: the task is queued")
	}

	// The machine is healthy now; the sweep's retry goes through the ordinary async start and passes the gate.
	busyHealthy(d)
	s.sweepAdmissionQueue(context.Background()) // NextAt is in the future, so this must not retry yet
	if got := taskStartMachines(f); len(got) != 0 {
		t.Fatalf("a retry before NextAt must not start anything: %v", got)
	}
	if err := s.patchPlanTask(context.Background(), p.ID, 0, func(pt *PlanTask) { pt.Queue.NextAt = time.Now().Add(-time.Second) }); err != nil {
		t.Fatal(err)
	}
	s.sweepAdmissionQueue(context.Background())
	waitFor(t, "the queued task's retry to start an agent", func() bool { return len(taskStartMachines(f)) == 1 })
	waitFor(t, "the queue marker to clear", func() bool {
		loaded, err := s.loadPlan(context.Background(), p.ID)
		return err == nil && loaded.Tasks[0].Queue == nil
	})
	if todo := todoNow(s, p.Tasks[0].TodoID); todo.DoneAt != nil || todo.StartError != "" {
		t.Fatalf("the retried task must stay open and un-failed: %+v", todo)
	}
	if strings.Contains(feedKinds(s, "conv1"), "receipt") {
		t.Fatalf("a successful retry must leave no receipt: %s", feedKinds(s, "conv1"))
	}
}

// A task still refused after the queue bounds fails for good, with the ordinary failure receipt.
func TestAdmissionQueueTimeoutFailsWithReceipt(t *testing.T) {
	s, _, d := admissionHub(t)
	busyOverloaded(d)
	p, _ := queuedStart(t, s, "busy")

	if err := s.patchPlanTask(context.Background(), p.ID, 0, func(pt *PlanTask) {
		pt.Queue.Attempt = admissionQueueMaxAttempts
		pt.Queue.QueuedAt = time.Now().Add(-admissionQueueMaxWait - time.Minute)
		pt.Queue.NextAt = time.Now().Add(-time.Second)
	}); err != nil {
		t.Fatal(err)
	}
	s.sweepAdmissionQueue(context.Background())
	waitFor(t, "the over-bounds queued task to fail", func() bool {
		return todoNow(s, p.Tasks[0].TodoID).StartError != ""
	})
	loaded, err := s.loadPlan(context.Background(), p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Tasks[0].Queue != nil || loaded.Tasks[0].Error == "" {
		t.Fatalf("after timeout the queue must clear and the error persist: %+v", loaded.Tasks[0])
	}
	if !strings.Contains(feedKinds(s, "conv1"), "receipt") {
		t.Fatalf("the timed-out task must get a failure receipt: %s", feedKinds(s, "conv1"))
	}
}

// timeOutQueue makes task 0's queue record overdue and past the queue bounds, then sweeps it.
func timeOutQueue(t *testing.T, s *Service, planID string) {
	t.Helper()
	if err := s.patchPlanTask(context.Background(), planID, 0, func(pt *PlanTask) {
		pt.Queue.Attempt = admissionQueueMaxAttempts
		pt.Queue.QueuedAt = time.Now().Add(-admissionQueueMaxWait - time.Minute)
		pt.Queue.NextAt = time.Now().Add(-time.Second)
	}); err != nil {
		t.Fatal(err)
	}
	s.sweepAdmissionQueue(context.Background())
}

// supervisedQueueHub is admissionHub with conv1 as the main conversation on the hub machine, whose sessions the
// manager's own device layer answers for, so supervision messages reach conv1 (f.notices).
func supervisedQueueHub(t *testing.T) (*Service, *fakeHub, *resourceDevs) {
	t.Helper()
	s, f, d := admissionHub(t)
	shortSupervise(t, s)
	setSettings(t, s, func(v *Settings) { v.Main = "conv1" })
	f.known["conv1"] = true
	d.add("server", "Server")
	d.setSessions("server", []proto.Session{{SessionID: "conv1", Assistant: true, Status: proto.StatusIdle}})
	return s, f, d
}

// queuedRetryTimedOut runs a supervised task and an owner retry that both time out in the admission queue.
func queuedRetryTimedOut(t *testing.T, s *Service, f *fakeHub, d *resourceDevs, savedRemedy bool) (*TaskPlan, Todo) {
	t.Helper()
	busyOverloaded(d)
	p, todo := queuedStart(t, s, "busy")
	if p.Tasks[0].Queue == nil {
		t.Fatal("precondition: the task is queued")
	}
	timeOutQueue(t, s, p.ID)
	waitFor(t, "the first timeout", func() bool { return todoNow(s, todo.ID).FailedStart() })
	first := todoNow(s, todo.ID).StartError
	waitFor(t, "the first timeout told", func() bool { return len(f.notices()) == 1 })

	if savedRemedy {
		if err := s.patchPlanTask(t.Context(), p.ID, 0, func(pt *PlanTask) {
			pt.Start = &StartRemedy{State: remedying, Attempt: 1, By: "assistant", Reason: first, At: time.Now()}
		}); err != nil {
			t.Fatal(err)
		}
	}
	if status, body := serveJSON(t, s, "POST", "/api/v1/todos/"+todo.ID+"/retry", "en", "{}"); status != 200 {
		t.Fatalf("owner retry: %d %v", status, body)
	}
	waitFor(t, "the retry to queue again", func() bool {
		loaded, err := s.loadPlan(context.Background(), p.ID)
		return err == nil && loaded.Tasks[0].Queue != nil && todoNow(s, todo.ID).InPlay()
	})
	timeOutQueue(t, s, p.ID)
	waitFor(t, "the retry's timeout", func() bool { return todoNow(s, todo.ID).FailedStart() })
	if again := todoNow(s, todo.ID).StartError; again != first {
		t.Fatalf("precondition: the retry must time out for the same reason: %q, then %q", first, again)
	}
	return p, todoNow(s, todo.ID)
}

// A second timeout is still news to the supervisor, even if the gate gives the same reason (#6027).
func TestAdmissionQueueRetryThatTimesOutTheSameWayIsTold(t *testing.T) {
	s, f, d := supervisedQueueHub(t)
	queuedRetryTimedOut(t, s, f, d, false)
	waitFor(t, "the retry's timeout told", func() bool { return len(f.notices()) == 2 })
}

// A saved repair that times out in the queue still records its failure and can be retried by the owner (#8092).
func TestAdmissionQueueTimedOutRetryIsGivenUp(t *testing.T) {
	s, f, d := supervisedQueueHub(t)
	p, todo := queuedRetryTimedOut(t, s, f, d, true)
	if r := remedyState(t, s, p.ID); r == nil || r.State != remedyFailed || r.Attempt != 1 || r.Pane != "" {
		t.Fatalf("the timed-out retry's start must read failed: %+v", r)
	}
	waitFor(t, "the gave_up step", func() bool {
		return slices.Contains(remedyHistory(t, s, todo.ID), feedStartRemedy+"/gave_up/hub")
	})

	if status, body := serveJSON(t, s, "POST", "/api/v1/todos/"+todo.ID+"/retry", "en", "{}"); status != 200 {
		t.Fatalf("second owner retry: %d %v", status, body)
	}
	waitFor(t, "the failed task reopened and queued again", func() bool {
		loaded, err := s.loadPlan(context.Background(), p.ID)
		return err == nil && loaded.Tasks[0].Queue != nil && todoNow(s, todo.ID).InPlay()
	})
}

// failedSignalled: a failed-start supervision signal for todo id waits to go out, or went out already.
func failedSignalled(s *Service, id string) bool {
	b := &s.supervise
	b.mu.Lock()
	defer b.mu.Unlock()
	_, waits := b.Pending[id+"|"+sigWorkerFault]
	_, sent := b.Sent[id+"|"+sigWorkerFault]
	return waits || sent
}

// passGateThenFail opens the gate on busy, makes its launcher fail, and runs the queue's due retry to its end.
func passGateThenFail(t *testing.T, s *Service, f *fakeHub, d *resourceDevs, p *TaskPlan, todoID string) {
	t.Helper()
	busyHealthy(d)
	f.mu.Lock()
	f.failStart = errors.New("Failed to authenticate")
	f.mu.Unlock()
	if err := s.patchPlanTask(context.Background(), p.ID, 0, func(pt *PlanTask) { pt.Queue.NextAt = time.Now().Add(-time.Second) }); err != nil {
		t.Fatal(err)
	}
	s.sweepAdmissionQueue(context.Background())
	waitFor(t, "the queued retry to fail", func() bool {
		return strings.Contains(todoNow(s, todoID).StartError, "Failed to authenticate")
	})
	waitFor(t, "the starts to finish their bookkeeping", func() bool { return s.taskStarting.Load() == 0 })
}

// queuedCard is the card of plan p's only task as clients get it now.
func queuedCard(t *testing.T, s *Service, planID string) TaskCard {
	t.Helper()
	loaded, err := s.loadPlan(context.Background(), planID)
	if err != nil {
		t.Fatal(err)
	}
	items := []FeedItem{{ID: "plan", Kind: feedPlan, Ref: planID, At: time.Now()}}
	cards, err := s.taskCards(context.Background(), items, map[string]*TaskPlan{planID: loaded})
	if err != nil || len(cards) != 1 {
		t.Fatalf("cards %+v, %v", cards, err)
	}
	return cards[0]
}

// A first start the gate parked whose retry gets past the gate and then fails for another reason is told as a first
// start's failure is: a receipt, the supervisor's signal, no queue record left, and a card that reads failed (#8092).
func TestAdmissionQueueRetryThatFailsPastTheGateIsTold(t *testing.T) {
	s, f, d := admissionHub(t)
	busyOverloaded(d)
	p, todo := queuedStart(t, s, "busy")
	if p.Tasks[0].Queue == nil || todo.DoneAt != nil {
		t.Fatalf("precondition: the open task is queued: %+v", p.Tasks[0].Queue)
	}
	passGateThenFail(t, s, f, d, p, todo.ID)
	if starts := taskStartMachines(f); len(starts) != 1 {
		t.Fatalf("precondition: the retry passed the gate and reached the node once: %v", starts)
	}
	if got := todoNow(s, todo.ID); !got.FailedStart() {
		t.Fatalf("the task must have failed: %+v", got)
	}
	if kinds := feedKinds(s, "conv1"); strings.Count(kinds, feedReceipt) != 1 {
		t.Errorf("the failed start must leave one receipt: feed = %q", kinds)
	}
	if !failedSignalled(s, todo.ID) {
		t.Errorf("the supervisor must be signalled: pending = %v", pendingKinds(s, todo.ID))
	}
	loaded, err := s.loadPlan(context.Background(), p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Tasks[0].Queue != nil {
		t.Errorf("the failed task must not keep its queue record: %+v", loaded.Tasks[0].Queue)
	}
	if card := queuedCard(t, s, p.ID); card.State != "failed" {
		t.Errorf("the card must read failed: %q (%s)", card.State, card.Reason)
	}
}

// The owner's Retry of a failed start that the gate parks, and that then fails past the gate, stays a retry: the first
// failure's receipt is the one receipt, as for a retry that was never queued; its queue record still ends.
func TestAdmissionQueueRetriedStartThatFailsPastTheGateKeepsOneReceipt(t *testing.T) {
	s, f, d := admissionHub(t)
	busyHealthy(d)
	f.mu.Lock()
	f.failStart = errors.New("Failed to authenticate")
	f.mu.Unlock()
	p, todo := queuedStart(t, s, "busy") // the gate is open; the launcher fails: a failed first start, told
	if !todo.FailedStart() || strings.Count(feedKinds(s, "conv1"), feedReceipt) != 1 {
		t.Fatalf("precondition: a failed first start with its receipt: %+v, feed = %q", todo, feedKinds(s, "conv1"))
	}
	busyOverloaded(d)
	f.mu.Lock()
	f.failStart = nil
	f.mu.Unlock()
	if _, err := s.retryTask(context.Background(), todo.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the retry to be queued", func() bool {
		loaded, err := s.loadPlan(context.Background(), p.ID)
		return err == nil && loaded.Tasks[0].Queue != nil
	})
	waitFor(t, "the starts to finish their bookkeeping", func() bool { return s.taskStarting.Load() == 0 })
	passGateThenFail(t, s, f, d, p, todo.ID)
	if got := todoNow(s, todo.ID); !got.FailedStart() {
		t.Fatalf("the retry must have failed: %+v", got)
	}
	if kinds := feedKinds(s, "conv1"); strings.Count(kinds, feedReceipt) != 1 {
		t.Errorf("a queued retry that fails must not add a second receipt: feed = %q", kinds)
	}
	if card := queuedCard(t, s, p.ID); card.State != "failed" {
		t.Errorf("the card must read failed: %q (%s)", card.State, card.Reason)
	}
}

// A task whose todo ended while queued simply drops the queue on the next sweep.
func TestAdmissionQueueDropsEndedTodo(t *testing.T) {
	s, _, d := admissionHub(t)
	busyOverloaded(d)
	p, _ := queuedStart(t, s, "busy")
	if err := s.failTodo(context.Background(), p.Tasks[0].TodoID, "owner gave up"); err != nil {
		t.Fatal(err)
	}
	if err := s.patchPlanTask(context.Background(), p.ID, 0, func(pt *PlanTask) { pt.Queue.NextAt = time.Now().Add(-time.Second) }); err != nil {
		t.Fatal(err)
	}
	s.sweepAdmissionQueue(context.Background())
	loaded, err := s.loadPlan(context.Background(), p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Tasks[0].Queue != nil {
		t.Fatalf("the ended task's queue must clear: %+v", loaded.Tasks[0].Queue)
	}
}

// A due retry refused again keeps the first QueuedAt, counts the attempt on and schedules another wait.
func TestAdmissionQueueRepeatedRefusalCountsAttempts(t *testing.T) {
	s, _, d := admissionHub(t)
	busyOverloaded(d)
	p, _ := queuedStart(t, s, "busy")
	first := p.Tasks[0].Queue
	if first == nil || first.Attempt != 1 {
		t.Fatalf("precondition: %+v", first)
	}
	if err := s.patchPlanTask(context.Background(), p.ID, 0, func(pt *PlanTask) { pt.Queue.NextAt = time.Now().Add(-time.Second) }); err != nil {
		t.Fatal(err)
	}
	s.sweepAdmissionQueue(context.Background()) // the gate is still shut: the retry parks again
	waitFor(t, "the second refusal to be recorded", func() bool {
		loaded, err := s.loadPlan(context.Background(), p.ID)
		return err == nil && loaded.Tasks[0].Queue != nil && loaded.Tasks[0].Queue.Attempt == 2
	})
	loaded, err := s.loadPlan(context.Background(), p.ID)
	if err != nil {
		t.Fatal(err)
	}
	q := loaded.Tasks[0].Queue
	if !q.QueuedAt.Equal(first.QueuedAt) {
		t.Fatalf("QueuedAt must be preserved: first=%v now=%v", first.QueuedAt, q.QueuedAt)
	}
	if !q.NextAt.After(time.Now()) {
		t.Fatalf("the next retry must wait: NextAt=%v", q.NextAt)
	}
	if todoNow(s, p.Tasks[0].TodoID).DoneAt != nil {
		t.Fatal("the re-parked task must stay open")
	}
}

func TestIsAdmissionDenied(t *testing.T) {
	s, _, d := admissionHub(t)
	busyOverloaded(d)
	_, err := s.admitTaskStart(context.Background(), admissionPlanTask("busy", machineFixed))
	if err == nil {
		t.Fatal("the overloaded machine must refuse")
	}
	if !isAdmissionDenied(err) {
		t.Fatalf("the gate's refusal must be typed as an admission denial: %v", err)
	}
	if isAdmissionDenied(machineOffline("box")) {
		t.Fatal("an unrelated error must not be classified as an admission denial")
	}
}

func i18nArgsLoad() i18n.Args {
	return i18n.Args{"load": "99.0", "cores": 8, "multiplier": 4.0}
}

func TestSmallMachineQueuePutsOlderResourceWaitFirst(t *testing.T) {
	s, _, d := admissionHub(t)
	d.machines["busy"] = admissionMachine(4)
	sample := admissionSample(1, 8<<30, 6<<30, 1)
	sample.SwapUsed = 3 << 30
	d.samples["busy"] = sample
	p, todo := queuedStart(t, s, "busy")
	q := p.Tasks[0].Queue
	if q == nil || q.Key != "assistant-tasks.admission_swap" || todo.StartError != "" {
		t.Fatalf("wait: %+v", q)
	}
	sample.MemUsed = 4 << 30
	arrival := admissionPlanTask("busy", machineFixed)
	if _, err := s.admitTaskStart(t.Context(), arrival); !isAdmissionDenied(err) {
		t.Fatalf("jumped queue: %v", err)
	}
	release, err := s.admitTaskStart(t.Context(), &p.Tasks[0])
	if err != nil {
		t.Fatal(err)
	}
	release()
}
