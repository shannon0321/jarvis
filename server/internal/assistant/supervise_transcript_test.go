package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/history"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/conversationlog"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/todorecord"
)

func TestCheckDueMeasuresCompleteWorkersAndExcludesAHandedOffSession(t *testing.T) {
	ctx := t.Context()
	store := todoTestDB(t)
	s, f := newQuietServiceOn(t, store)
	freezeDigestTimers(ctx, s)
	task, err := s.createTaskTodo(ctx, "Review the export", "Build the report", "conv1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	workers := []proto.Session{
		{MachineID: "box", SessionID: "rollout", Agent: "codex", Status: proto.StatusIdle, Rev: 12000},
		{MachineID: "box", SessionID: "trajectory", Agent: "agy", Status: proto.StatusIdle, Rev: 1 << 51},
		{MachineID: "box", SessionID: "moved", Agent: "agy", Status: proto.StatusIdle, Rev: 1<<51 + 120},
	}
	f.setSessions("box", workers...)
	for _, worker := range workers {
		if err := s.linkTodoAgent(ctx, task.ID, "box", worker.SessionID, "Worker", "/code/report", worker.Agent); err != nil {
			t.Fatal(err)
		}
	}
	ref := agy.Ref{Root: t.TempDir(), Conversation: bareConversation}
	exportPath := filepath.Join(ref.Root, "brain", ref.Conversation, agy.TranscriptPath)
	if err := os.MkdirAll(filepath.Dir(exportPath), 0o700); err != nil {
		t.Fatal(err)
	}
	const input = `{"step_index":0,"type":"USER_INPUT","status":"DONE","created_at":"2026-01-01T00:00:00Z","content":"Build the report"}` + "\n"
	const thinking = `{"step_index":1,"type":"PLANNER_RESPONSE","status":"RUNNING","created_at":"2026-01-01T00:00:01Z","thinking":"Comparing the rows"}` + "\n"
	const answer = `{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-01-01T00:00:01Z","thinking":"Comparing the rows","content":"The report is ready."}` + "\n"
	if err := os.WriteFile(exportPath, []byte(input+thinking), 0o600); err != nil {
		t.Fatal(err)
	}
	reader := agy.New(agy.Dependencies{})
	pages := func(rows []proto.Item) {
		f.answerNode(DeviceSessionItems, func(_ string, raw json.RawMessage) (any, error) {
			var req history.Params
			if err := json.Unmarshal(raw, &req); err != nil {
				return nil, err
			}
			if req.SessionID == "trajectory" {
				projected, err := reader.Read(ref)
				if err != nil {
					return nil, err
				}
				return projected.Page(agy.PageParams{Limit: req.Limit, StrictRead: req.Strict, SourceRows: req.SourceRows}), nil
			}
			return struct {
				history.Page
				StrictRead bool `json:"strict_read"`
			}{Page: history.Page{History: "file-" + req.SessionID, FromSeq: new(0), ToSeq: new(695),
				HasMore: new(false), Items: rows}, StrictRead: req.Strict}, nil
		})
	}
	pages([]proto.Item{{ID: "input", Seq: 690}})
	plan := PlanTask{TodoID: task.ID, Title: "Worker", Cwd: "/code/report", CheckIn: "39m"}
	if err := s.supervisePlanTask(ctx, task.ID, "conv1", &plan, nil); err != nil {
		t.Fatal(err)
	}
	// Drive the independently scheduled observation synchronously. The
	// fixture disables background work, including digest timers.
	initial := todoNow(s, task.ID).Supervision
	s.observeCheckLook(ctx, task.ID, initial.Control.Look.At)
	recorded := todoNow(s, task.ID).Supervision
	if len(recorded.Control.Look.Counts) != len(workers) || !recorded.UpdatedAt.Equal(initial.UpdatedAt) {
		t.Fatalf("observed look = %+v", recorded.Control.Look)
	}
	if err := os.WriteFile(exportPath, []byte(input+thinking+answer), 0o600); err != nil {
		t.Fatal(err)
	}
	pages([]proto.Item{{ID: "input", Seq: 690}, {ID: "call", Seq: 692}, {ID: "result", Seq: 692}})
	other, err := s.createTaskTodo(ctx, "Check another report", "Review the other export", "conv1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.linkTodoAgent(ctx, other.ID, "box", "moved", "Worker", "/code/report", "agy"); err != nil {
		t.Fatal(err)
	}
	if err := s.linkTodoAgent(ctx, task.ID, "box", "moved", "Worker", "/code/report", "agy"); err != nil {
		t.Fatal(err)
	}

	r := newServiceOn(t, f, store)
	freezeDigestTimers(ctx, r)
	if err := r.ensureTodosLoaded(ctx); err != nil {
		t.Fatal(err)
	}
	current := todoNow(r, task.ID)
	signals := watchSignals(current, nil, *current.Supervision.NextCheckAt)
	if len(signals) != 1 {
		t.Fatalf("check signals = %+v", signals)
	}
	entry, ok := r.digestEntry(ctx, signals[0], "")
	if !ok {
		t.Fatal("the check was not deliverable")
	}
	entries := []prompts.SuperviseEntry{entry}
	r.addCheckCounts(ctx, entries, signals)
	entry = entries[0]
	if entry.Look == nil || entry.Look.Entries != 3 || !entry.Look.EntriesIncomplete {
		t.Fatalf("check_due = %+v, look = %+v", entry, entry.Look)
	}
	unavailable, ok := r.digestEntry(ctx, signals[0], "")
	if !ok || unavailable.Look == nil || !unavailable.Look.EntriesIncomplete || unavailable.Look.Entries != 0 {
		t.Fatalf("check without a fresh snapshot = %+v", unavailable.Look)
	}
	routine := []prompts.SuperviseEntry{unavailable, {Kind: sigWorkerFault}}
	r.addCheckCounts(ctx, routine, append(signals, superviseSignal{Kind: sigWorkerFault}))
	if routine[0].Look.Entries != 0 {
		t.Fatal("a fault batch performed an optional count")
	}
	text := prompts.RenderWorkerSupervise([]prompts.SuperviseEntry{entry})
	if !strings.Contains(text, "3 new transcript entries confirmed") {
		t.Fatalf("missing verified partial count in %q", text)
	}
}

func TestAnOptionalTranscriptReadCannotDelayArmingACheck(t *testing.T) {
	ctx := t.Context()
	s, f := newQuietServiceOn(t, todoTestDB(t))
	freezeDigestTimers(ctx, s)
	task, err := s.createTaskTodo(ctx, "Review a result", "Inspect the report", "conv1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.linkTodoAgent(ctx, task.ID, "box", "worker", "Worker", "/code/report", "codex"); err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{})
	done := make(chan struct{})
	f.answerNode(DeviceSessionItems, func(_ string, _ json.RawMessage) (any, error) {
		close(entered)
		<-done
		return nil, errors.New("source unavailable")
	})
	defer close(done)
	running, stop := context.WithCancel(ctx)
	defer stop()
	s.running.Store(&running)
	at := time.Now().UTC()
	due := at.Add(time.Hour)
	if _, _, err := s.updateSupervisionAt(ctx, task.ID, at, func(v *Supervision) bool {
		v.NextCheckAt = &due
		v.Control.RecordLook(nil, at)
		return true
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("optional observation did not start")
	}
	if got := todoNow(s, task.ID).Supervision.NextCheckAt; got == nil || !got.Equal(due) {
		t.Fatalf("armed deadline = %v, want %v", got, due)
	}
}

func TestAFormerWorkerCannotDeferTheOldTasksCheck(t *testing.T) {
	s, _, task, worker := zeroStallTask(t)
	ctx := t.Context()
	now := time.Now().UTC()
	armed := now.Add(-20 * time.Minute)
	due := now.Add(-time.Second)
	baseline := proto.Session{MachineID: worker.MachineID, SessionID: worker.SessionID, Rev: 30, UpdatedAt: armed}
	if _, _, err := s.updateSupervisionAt(ctx, task.ID, armed, func(v *Supervision) bool {
		v.NextCheckAt = &due
		v.Control.ResetLiveness([]proto.Session{baseline}, armed)
		return true
	}); err != nil {
		t.Fatal(err)
	}
	old := todoNow(s, task.ID)
	progressing := baseline
	progressing.Rev, progressing.UpdatedAt = 100, now
	progressing.Status, progressing.State = proto.StatusWorking, proto.StateWorking
	reading := []proto.Session{progressing}
	if decision := supervision.EvaluateLiveness(supervision.LivenessInput{Now: now, CheckArmedAt: armed, NextCheckAt: due,
		ExpectedAgents: 1, Sessions: reading, Previous: old.Supervision.Control.Liveness}); !decision.Defer {
		t.Fatalf("the prior worker observation should have deferred: %+v", decision)
	}
	next, err := s.createTaskTodo(ctx, "Check another report", "Prepare the next report", "conv1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.linkTodoAgent(ctx, next.ID, worker.MachineID, worker.SessionID, worker.Title, worker.Cwd, worker.Agent); err != nil {
		t.Fatal(err)
	}
	if s.deferCheckDueIfHealthy(ctx, old, reading, now) {
		t.Fatal("a former worker silently deferred the task")
	}
	if got := todoNow(s, task.ID).Supervision.NextCheckAt; got == nil || !got.Equal(due) {
		t.Fatalf("deadline = %v, want %v", got, due)
	}
}

type checkReadFunc func(context.Context, history.PhysicalRead) (json.RawMessage, error)

func (f checkReadFunc) ReadPhysical(ctx context.Context, request history.PhysicalRead) (json.RawMessage, error) {
	return f(ctx, request)
}

func TestRearmedCheckRestoresOtherDueChecksDuringOptionalObservation(t *testing.T) {
	ctx := t.Context()
	s, f := newQuietServiceOn(t, todoTestDB(t))
	freezeDigestTimers(ctx, s)
	now := time.Now().UTC()
	lookAt, due := now.Add(-20*time.Minute), now.Add(-time.Second)
	var tasks [2]Todo
	var signals [2]superviseSignal
	for i, title := range []string{"Rearmed check", "Surviving check"} {
		worker := []string{"first", "second"}[i]
		task, err := s.createTaskTodo(ctx, title, "Review the export", "conv1", "", "")
		if err != nil {
			t.Fatal(err)
		}
		if err := s.linkTodoAgent(ctx, task.ID, "box", worker, "Worker", "/code/report", "codex"); err != nil {
			t.Fatal(err)
		}
		task = todoNow(s, task.ID)
		link, _ := checkWorker(task, "box", worker)
		if _, _, err := s.updateSupervisionAt(ctx, task.ID, lookAt, func(v *Supervision) bool {
			v.Supervisor, v.NextCheckAt = "conv1", &due
			v.Control.RecordLook(nil, lookAt)
			v.Control.Look.Counts = map[string]todorecord.WorkerCount{
				workerPositionKey(link): {LinkedAt: link.LinkedAt, Count: conversationlog.EntryCount{History: "run", Entries: 1}},
			}
			return true
		}); err != nil {
			t.Fatal(err)
		}
		tasks[i] = todoNow(s, task.ID)
		signals[i] = watchSignals(tasks[i], nil, now)[0]
	}
	f.setSessions("box",
		proto.Session{MachineID: "box", SessionID: "first", Status: proto.StatusIdle},
		proto.Session{MachineID: "box", SessionID: "second", Status: proto.StatusIdle},
	)
	rearmed := false
	s.transcriptHistory = history.New(history.Dependencies{Source: checkReadFunc(func(ctx context.Context, _ history.PhysicalRead) (json.RawMessage, error) {
		if !rearmed {
			rearmed = true
			later := now.Add(time.Hour)
			if _, _, err := s.updateSupervisionAt(ctx, tasks[0].ID, now, func(v *Supervision) bool {
				v.NextCheckAt = &later
				return true
			}); err != nil {
				return nil, err
			}
		}
		return json.RawMessage(`{"strict_read":true,"history":"run","from_seq":0,"to_seq":4,"has_more":false,"items":[{"id":"first","seq":2},{"id":"next","seq":4}]}`), nil
	})})
	for _, signal := range signals {
		s.signal(signal)
	}
	s.sendDigest(ctx)
	if len(f.notices()) != 0 || !rearmed {
		t.Fatalf("superseded batch sent or the race was not exercised: %q", f.notices())
	}
	s.sendDigest(ctx)
	got := f.notices()
	if len(got) != 1 || !strings.Contains(got[0], "Surviving check") || strings.Contains(got[0], "Rearmed check") {
		t.Fatalf("the current check did not survive the abandoned composition: %q", got)
	}
}
