package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// diskStore keeps settings as the database does: written together or not at all, and read back as new values.
type diskStore struct {
	mu   sync.Mutex
	docs map[string][]byte
	fail bool
}

func (d *diskStore) Setting(_ context.Context, key string, out any) (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	raw, ok := d.docs[key]
	if !ok {
		return false, nil
	}
	return true, json.Unmarshal(raw, out)
}

func (d *diskStore) PutSetting(ctx context.Context, key string, v any) error {
	return d.PutSettings(ctx, map[string]any{key: v})
}

func (d *diskStore) PutSettings(_ context.Context, docs map[string]any) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.fail {
		return errors.New("disk full")
	}
	next := maps.Clone(d.docs)
	for key, v := range docs {
		raw, err := json.Marshal(v)
		if err != nil {
			return err
		}
		next[key] = raw
	}
	d.docs = next
	return nil
}

type realClock struct{}
type realTimer struct{ *time.Timer }

func (realClock) Now() time.Time                         { return time.Now() }
func (realClock) After(d time.Duration) <-chan time.Time { return time.After(d) }
func (realClock) NewTimer(d time.Duration) Timer         { return realTimer{time.NewTimer(d)} }
func (t realTimer) Done() <-chan time.Time               { return t.C }

// node is the computer the runs go to. It outlives a manager, as a real one does.
type node struct {
	mu       sync.Mutex
	sessions map[string]proto.Session
	items    map[string][]proto.Item
	turnErr  string
	sends    []ScheduleRun
	managers int
}

func (n *node) set(session string, state string, items ...proto.Item) {
	n.mu.Lock()
	defer n.mu.Unlock()
	status := proto.StatusIdle
	switch state {
	case proto.StateWorking:
		status = proto.StatusWorking
	case proto.StateIdle: // the turn left its answer
		items = append(items, proto.Item{ID: fmt.Sprint("answer-", len(n.items[session])), Role: "assistant", Kind: proto.KindText, Text: "done"})
	}
	n.sessions[session] = proto.Session{SessionID: session, Status: status, State: state}
	n.items[session] = append(n.items[session], items...)
}

// fail makes the last turn of every conversation read as failed with text.
func (n *node) fail(text string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.turnErr = text
}

func (n *node) sent() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return len(n.sends)
}

// manager is one process: a Domain and the host it calls. A second one on the same store and node is a restart.
type manager struct {
	*Domain
	Conversations
	Configuration
	node    *node
	hang    chan struct{} // a send waits here: the manager is stopped while it does
	refuse  error         // a send fails before anything was delivered (refuseSends)
	session string        // where a run goes; "" one of its own
	hold    time.Duration
	mu      sync.Mutex
	ended   []ScheduleRun
	broken  []ScheduleRun
	streaks int
}

func newManager(store Store, n *node) *manager {
	m := &manager{node: n}
	n.managers++
	number := n.managers
	var ids int
	var idMu sync.Mutex
	m.Domain = New(Dependencies{Store: func() Store { return store }, Clock: realClock{}, Dispatch: m, Conversations: m, Configuration: m, Notifications: m,
		Language: func(context.Context) i18n.Lang { return i18n.En }, RequestContextLanguage: func(context.Context) i18n.Lang { return i18n.En },
		RequestLanguage: func(*http.Request) i18n.Lang { return i18n.En }, FullRole: func(*http.Request) bool { return true },
		Location: func(context.Context) *time.Location { return time.UTC }, Logf: func(string, ...any) {},
		NewID: func(int) string {
			idMu.Lock()
			defer idMu.Unlock()
			ids++
			return fmt.Sprintf("%d-%d", number, ids)
		}})
	return m
}

func (m *manager) DispatchTask(t Task, run ScheduleRun) (proto.Session, error) {
	if t.Repeat != RepeatOnce {
		t = m.OpenRunState(run.ID, t)
	}
	if m.hang != nil {
		<-m.hang
		return proto.Session{}, errors.New("the process is gone")
	}
	m.mu.Lock()
	refuse := m.refuse
	m.mu.Unlock()
	if refuse != nil {
		run.Phase, run.Status, run.Error, run.RetryAt = "", RunFailed, refuse.Error(), time.Now().Add(RunRetryDelay).UTC()
		m.RecordRun(run)
		return proto.Session{}, refuse
	}
	run.MachineID, run.SessionID, run.Phase = "mac", m.session, PhaseRunning
	if run.SessionID == "" {
		run.SessionID = "chat-" + run.ID
	}
	m.node.mu.Lock()
	m.node.sends = append(m.node.sends, run)
	m.node.mu.Unlock()
	m.node.set(run.SessionID, proto.StateWorking, promptOf(run))
	m.RecordRun(run)
	go m.WatchRun(run, t, false)
	return proto.Session{MachineID: "mac", SessionID: run.SessionID}, nil
}

func (m *manager) refuseSends(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.refuse = err
}

func promptOf(run ScheduleRun) proto.Item {
	return proto.Item{ID: "ask-" + run.ID, Role: "user", Kind: proto.KindText, Text: "⏰", ClientMsgID: prompts.ScheduleDeliveryID(run.ID)}
}

func (m *manager) RunInterrupted(_ Task, run ScheduleRun) {
	run.Status, run.Error, run.DeliveryUnknown = RunFailed, ErrInterrupted.Error(), true
	m.RecordRun(run)
	m.mu.Lock()
	m.broken = append(m.broken, run)
	m.mu.Unlock()
}
func (*manager) RunResumed(Task, ScheduleRun)                 {}
func (*manager) Standby(context.Context) bool                 { return false }
func (*manager) OwnerPresence(time.Time) map[string]time.Time { return nil }
func (m *manager) RunHold(map[string]time.Time, Task, time.Time, time.Time) time.Duration {
	return m.hold
}
func (*manager) RoutineCheck(context.Context, string, proto.RoutineCheckParams) (proto.RoutineCheckResult, error) {
	return proto.RoutineCheckResult{}, nil
}
func (m *manager) PushStreak(Task, int, ScheduleRun) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.streaks++
	return true
}
func (*manager) ScheduleChanged(context.Context)       {}
func (*manager) KeepScheduledSessions(context.Context) {}
func (*manager) CoverFinishedPush(string)              {}
func (m *manager) RunEnded(_ context.Context, _ Task, run ScheduleRun, seen, _ bool) {
	if seen {
		m.mu.Lock()
		m.ended = append(m.ended, run)
		m.mu.Unlock()
	}
}
func (*manager) ForgetTaskModel(context.Context, string)    {}
func (*manager) EnrichExecutionView(context.Context, *Task) {}
func (*manager) TurnPoll() time.Duration                    { return time.Second }
func (*manager) SilentScheduledTurn(context.Context, string, string, Task, bool) bool {
	return false
}
func (m *manager) Session(_ context.Context, _, id string) (proto.Session, bool) {
	m.node.mu.Lock()
	defer m.node.mu.Unlock()
	s, ok := m.node.sessions[id]
	return s, ok
}
func (m *manager) Page(_ context.Context, _, id string, _ int) ([]proto.Item, bool) {
	m.node.mu.Lock()
	defer m.node.mu.Unlock()
	return slices.Clone(m.node.items[id]), true
}
func (m *manager) LastItemID(_ context.Context, _, id string) (string, bool) {
	m.node.mu.Lock()
	defer m.node.mu.Unlock()
	if items := m.node.items[id]; len(items) > 0 {
		return items[len(items)-1].ID, true
	}
	return "", true
}
func (m *manager) LastTurnError(context.Context, string, string) string {
	m.node.mu.Lock()
	defer m.node.mu.Unlock()
	return m.node.turnErr
}

// lab is one schedule on disk, its computer and the managers that run it one after the other.
type lab struct {
	*testing.T
	store *diskStore
	node  *node
	start time.Time
}

func newLab(t *testing.T, tasks ...Task) (*lab, *manager) {
	l := &lab{T: t, store: &diskStore{docs: map[string][]byte{}}, start: time.Now(),
		node: &node{sessions: map[string]proto.Session{}, items: map[string][]proto.Item{}}}
	if err := l.store.PutSetting(t.Context(), TasksKey, tasks); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { // every watcher ends before the bubble does
		l.node.mu.Lock()
		for id, session := range l.node.sessions {
			session.Status, session.State = proto.StatusIdle, proto.StateIdle
			l.node.sessions[id] = session
		}
		l.node.mu.Unlock()
		l.pass(RunMaxWatch + time.Hour)
	})
	return l, newManager(l.store, l.node)
}

// tick is one turn of the scheduler, with what it started settled as far as it goes by itself.
func (l *lab) tick(m *manager) {
	l.Helper()
	m.RunDue(l.Context(), time.Now())
	synctest.Wait()
}

func (l *lab) pass(d time.Duration) {
	time.Sleep(d) // sleep-ok: synctest's virtual clock
	synctest.Wait()
}

func (l *lab) task(m *manager, id string) Task {
	l.Helper()
	t, ok := m.ScheduledTask(l.Context(), id)
	if !ok {
		l.Fatalf("no task %s", id)
	}
	return t
}

func (l *lab) runs(m *manager) []ScheduleRun {
	l.Helper()
	_, runs, err := m.Snapshot(l.Context())
	if err != nil {
		l.Fatal(err)
	}
	return runs
}

func (l *lab) last(m *manager) ScheduleRun {
	l.Helper()
	runs := l.runs(m)
	if len(runs) == 0 {
		l.Fatal("no run recorded")
	}
	return runs[len(runs)-1]
}

func (l *lab) stage(m *manager, run ScheduleRun, session, text string) error {
	args, _ := json.Marshal(map[string]string{"run_key": run.ID, "text": text})
	_, err := m.ToolScheduleStateSet(l.Context(), "mac", session, args)
	return err
}

func (l *lab) note(m *manager, id string) string {
	if n := l.task(m, id).StateNote; n != nil {
		return n.Text
	}
	return ""
}

func every30(id string) Task {
	return Task{ID: id, Title: id, Prompt: "Check", Repeat: RepeatInterval, EveryMinutes: 30, At: time.Now().UTC(), Enabled: true}
}

func onceNow(id string) Task {
	return Task{ID: id, Title: id, Prompt: "Remind", Repeat: RepeatOnce, At: time.Now().UTC(), Enabled: true}
}

func TestARunIsSettledWhenItsTurnEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, m := newLab(t, every30("p"))
		l.tick(m)
		run := l.last(m)
		if run.Phase != PhaseRunning || run.Status != RunOK || run.StartedAt.IsZero() {
			t.Fatalf("a sent run: %+v", run)
		}
		if v, _ := m.TaskView(t.Context(), "p"); v.ActiveRun == nil || v.ActiveRun.ID != run.ID || v.ActiveRun.State != nil {
			t.Fatalf("the task does not show its run: %+v", v.ActiveRun)
		}
		l.pass(2 * time.Hour) // longer than any quiet limit: a run that works is watched on
		if got := l.last(m); got.Phase != PhaseRunning {
			t.Fatalf("a working run was given up: %+v", got)
		}
		l.node.fail("API Error: 529")
		l.node.set(run.SessionID, proto.StateIdle)
		l.pass(5 * time.Second)
		if got := l.last(m); got.Phase != "" || got.Status != RunFailed || got.Error != "API Error: 529" || got.State != nil {
			t.Fatalf("the failed turn: %+v", got)
		}
		if v, _ := m.TaskView(t.Context(), "p"); v.ActiveRun != nil || v.LastStatus != RunFailed {
			t.Fatalf("the task after its run: %+v", v)
		}
	})
}

// A manager that stops while a run's message is going out does not know whether it went. The run is never sent again,
// and its loss is on record: before this a one-off was gone without a word.
func TestRestartWhileARunIsStarting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, m := newLab(t, onceNow("f"), every30("p"))
		m.hang = make(chan struct{})
		m.RunDue(t.Context(), time.Now())
		synctest.Wait()
		if !m.Sending() {
			t.Fatal("a run going out does not hold back a restart")
		}

		next := newManager(l.store, l.node)
		if next.Sending() {
			t.Fatal("a run of the manager before holds back this one's restart")
		}
		l.tick(next)
		for _, run := range l.runs(next) {
			if run.Phase != "" || run.Status != RunFailed || !run.DeliveryUnknown || run.State != nil {
				t.Fatalf("an interrupted run: %+v", run)
			}
		}
		if l.node.sent() != 0 || len(next.broken) != 2 {
			t.Fatalf("sent %d, told of %d interrupted runs", l.node.sent(), len(next.broken))
		}
		l.pass(RunRetryDelay)
		l.tick(next)
		if l.node.sent() != 0 {
			t.Fatal("a run that may have been delivered was sent again")
		}
		l.pass(30 * time.Minute)
		l.tick(next)
		if l.node.sent() != 1 {
			t.Fatal("the interrupted run blocks its task's next one")
		}
		close(m.hang)
	})
}

// A sent run goes on while the manager restarts: the next one learns how it ended and saves the state it staged, before
// or after the restart.
func TestRestartWhileARunIsRunning(t *testing.T) {
	for _, tc := range []struct {
		name          string
		staged        bool // before the restart
		endedMeantime bool // its turn ended while no manager was up
		turnErr       string
		want          string
	}{
		{name: "staged before", staged: true, want: "cursor 7"},
		{name: "staged after", want: "cursor 7"},
		{name: "ended meanwhile", staged: true, endedMeantime: true, want: "cursor 7"},
		{name: "failed", staged: true, turnErr: "API Error: 503"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				l, m := newLab(t, every30("p"))
				l.tick(m)
				run := l.last(m)
				if tc.staged {
					if err := l.stage(m, run, run.SessionID, "cursor 7"); err != nil {
						t.Fatal(err)
					}
				}
				disk := &diskStore{docs: maps.Clone(l.store.docs)} // the first manager writes no more
				end := func() {
					l.node.fail(tc.turnErr)
					l.node.set(run.SessionID, proto.StateIdle)
				}
				if tc.endedMeantime {
					end()
				}
				next := newManager(disk, l.node)
				l.tick(next)
				if !tc.staged {
					if err := l.stage(next, run, run.SessionID, "cursor 7"); err != nil {
						t.Fatal(err)
					}
				}
				end()
				l.pass(5 * time.Second)
				got := l.last(next)
				if got.ID != run.ID || got.Phase != "" || got.Error != tc.turnErr || (got.Status == RunFailed) != (tc.turnErr != "") {
					t.Fatalf("the resumed run: %+v", got)
				}
				if note := l.note(next, "p"); note != tc.want {
					t.Fatalf("saved state %q, want %q", note, tc.want)
				}
				if len(next.ended) != 1 {
					t.Fatalf("the end was reported %d times", len(next.ended))
				}
			})
		})
	}
}

// Re-attached to a conversation that was on another turn since, the watcher does not take that turn for the run's.
func TestAResumedRunWaitsForItsOwnPrompt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, m := newLab(t, every30("p"))
		l.tick(m)
		run := l.last(m)
		l.node.mu.Lock()
		l.node.items[run.SessionID] = []proto.Item{{ID: "x", Role: "user", Kind: proto.KindText, Text: "the owner's own question"}}
		l.node.mu.Unlock()
		l.node.set(run.SessionID, proto.StateIdle)
		next := newManager(&diskStore{docs: maps.Clone(l.store.docs)}, l.node)
		l.tick(next)
		l.pass(time.Minute)
		if got := l.last(next); got.Phase != PhaseRunning || len(next.ended) != 0 {
			t.Fatalf("another turn ended the run: %+v", got)
		}
		l.pass(RunWatchTimeout)
		if got := l.last(next); got.Phase != "" || got.State != nil || len(next.ended) != 0 {
			t.Fatalf("a run that is not found again stays open: %+v", got)
		}
	})
}

// The retry is on the failed run's record and the scheduler starts it, so a restart inside the delay keeps it.
func TestARetrySurvivesARestart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, m := newLab(t, onceNow("f"))
		m.refuseSends(errors.New("the computer is offline"))
		l.tick(m)
		if v, ok := m.TaskView(t.Context(), "f"); !ok || v.ActiveRun == nil || v.ActiveRun.RetryAt.IsZero() {
			t.Fatalf("the task does not show its pending retry: %+v", v)
		}
		next := newManager(l.store, l.node)
		l.tick(next)
		if l.node.sent() != 0 {
			t.Fatal("retried before its time")
		}
		if at := next.NextDue(t.Context(), time.Now()); !at.Equal(l.start.Add(RunRetryDelay)) {
			t.Fatalf("the scheduler wakes at %v, want %v", at, l.start.Add(RunRetryDelay))
		}
		l.pass(RunRetryDelay)
		l.tick(next)
		if got := l.last(next); l.node.sent() != 1 || !got.Retried || got.Phase != PhaseRunning {
			t.Fatalf("sent %d, retry %+v", l.node.sent(), got)
		}
		l.tick(next)
		if l.node.sent() != 1 {
			t.Fatal("retried twice")
		}
	})
}

// A retry never runs beside the task's next occurrence, and what the owner did since the failure wins.
func TestARetryYields(t *testing.T) {
	for name, act := range map[string]func(*lab, *manager){
		"to the next occurrence": func(l *lab, m *manager) {
			l.edit(m, func(t *Task) { t.At = l.start.Add(RunRetryDelay) })
		},
		"to a Run now": func(l *lab, m *manager) {
			_, _ = m.RunTask(l.task(m, "p"), time.Now(), time.Now(), true, false)
		},
		"to switching it off": func(l *lab, m *manager) { l.edit(m, func(t *Task) { t.Enabled = false }) },
		"to deleting it":      func(l *lab, m *manager) { _, _ = m.DeleteTask(l.Context(), "p") },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				l, m := newLab(t, every30("p"))
				m.refuseSends(errors.New("offline"))
				l.tick(m)
				m.refuseSends(nil)
				l.pass(time.Second)
				act(l, m)
				l.pass(RunRetryDelay)
				l.tick(m)
				if slices.ContainsFunc(l.runs(m), func(r ScheduleRun) bool { return r.Retried || !r.RetryAt.IsZero() }) {
					t.Fatalf("still retried: %+v", l.runs(m))
				}
			})
		})
	}
}

func (l *lab) edit(m *manager, change func(*Task)) {
	m.state.mu.Lock()
	defer m.state.mu.Unlock()
	change(&m.state.tasks[0])
}

// A task consumed and its run recorded are one write: when it fails nothing was consumed and nothing goes out.
func TestAdmissionIsOneWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, m := newLab(t, onceNow("f"))
		l.store.fail = true
		l.tick(m)
		if _, err := m.RunTask(l.task(m, "f"), time.Now(), time.Now(), true, false); !errors.Is(err, ErrScheduleSave) {
			t.Fatalf("Run now on a full disk: %v", err)
		}
		if l.node.sent() != 0 || !l.task(m, "f").Enabled || len(l.runs(m)) != 0 {
			t.Fatalf("consumed without a record: %+v, %+v", l.task(m, "f"), l.runs(m))
		}
		l.store.fail = false
		l.tick(m)
		if l.node.sent() != 1 || l.task(m, "f").Enabled {
			t.Fatal("not sent once the disk is back")
		}
	})
}

// However the scheduler's turns, Run now and edits interleave, a task has one run going out and an occurrence runs once.
func TestConcurrentTicksRunsAndEdits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, m := newLab(t, every30("p"), onceNow("f"))
		m.hang = make(chan struct{})
		var wg sync.WaitGroup
		busy := make(chan error, 8)
		for range 8 {
			wg.Go(func() { m.RunDue(t.Context(), time.Now()) })
			wg.Go(func() { _, _, _ = m.ForgetConversation(t.Context(), "p") })
		}
		wg.Wait()
		synctest.Wait()
		for range 8 {
			wg.Go(func() {
				_, err := m.RunTask(l.task(m, "p"), time.Now(), time.Now(), true, false)
				busy <- err
			})
		}
		wg.Wait()
		close(busy)
		for err := range busy {
			if !errors.Is(err, ErrTaskBusy) {
				t.Fatalf("a second run beside one going out: %v", err)
			}
		}
		starting := map[string]int{}
		for _, r := range l.runs(m) {
			if r.Phase == PhaseStarting {
				starting[r.RefID]++
			}
		}
		if starting["p"] != 1 || starting["f"] != 1 {
			t.Fatalf("runs going out: %v", starting)
		}
		close(m.hang)
		m.WaitForDueRuns()
		if m.Sending() {
			t.Fatal("a dispatch that recorded nothing left its run starting")
		}
	})
}

// What a run staged becomes the note only when the run went through, whatever it waited for and however long it took.
func TestStateIsSavedOnlyByARunThatEndedWell(t *testing.T) {
	for _, tc := range []struct {
		name string
		act  func(l *lab, m *manager, run ScheduleRun)
		want string
	}{
		{"ended", func(l *lab, m *manager, run ScheduleRun) {
			l.mustStage(m, run)
			if l.note(m, "p") != "" {
				l.Fatal("saved while the turn was going")
			}
			l.node.set(run.SessionID, proto.StateIdle)
		}, "cursor 7"},
		{"failed", func(l *lab, m *manager, run ScheduleRun) {
			l.mustStage(m, run)
			l.node.fail("API Error: 503")
			l.node.set(run.SessionID, proto.StateIdle)
		}, ""},
		{"after two hours", func(l *lab, m *manager, run ScheduleRun) {
			l.pass(2 * time.Hour)
			l.mustStage(m, run)
			l.node.set(run.SessionID, proto.StateIdle)
		}, "cursor 7"},
		{"after an approval", func(l *lab, m *manager, run ScheduleRun) {
			l.node.set(run.SessionID, proto.StateNeedsYou)
			l.pass(3 * time.Hour)
			l.node.set(run.SessionID, proto.StateWorking)
			l.mustStage(m, run)
			l.node.set(run.SessionID, proto.StateIdle)
		}, "cursor 7"},
		{"in a later turn", func(l *lab, m *manager, run ScheduleRun) {
			l.node.set(run.SessionID, proto.StateIdle)
			l.pass(10 * time.Minute)
			l.node.set(run.SessionID, proto.StateWorking)
			l.mustStage(m, run)
			l.pass(time.Minute)
			if l.note(m, "p") != "" {
				l.Fatal("saved while the later turn was going")
			}
			l.node.set(run.SessionID, proto.StateIdle)
		}, "cursor 7"},
		{"in a later turn that failed", func(l *lab, m *manager, run ScheduleRun) {
			l.node.set(run.SessionID, proto.StateIdle)
			l.pass(10 * time.Minute)
			l.node.set(run.SessionID, proto.StateWorking)
			l.mustStage(m, run)
			l.node.fail("API Error: 503")
			l.node.set(run.SessionID, proto.StateIdle)
		}, ""},
		{"too late", func(l *lab, m *manager, run ScheduleRun) {
			l.node.set(run.SessionID, proto.StateIdle)
			l.pass(RunWatchTimeout + time.Minute)
			if err := l.stage(m, run, run.SessionID, "late"); err == nil || !strings.Contains(err.Error(), "no longer accepting") {
				l.Fatalf("a run that is over took state: %v", err)
			}
		}, ""},
		{"changed by the owner", func(l *lab, m *manager, run ScheduleRun) {
			l.edit(m, func(t *Task) { t.StateNote = nextTaskState(t.StateNote, "the owner's", time.Now()) })
			if err := l.stage(m, run, run.SessionID, "cursor 7"); err == nil {
				l.Fatal("a run overwrote the owner's edit")
			}
			l.node.set(run.SessionID, proto.StateIdle)
		}, "the owner's"},
		{"changed by the owner after it was staged", func(l *lab, m *manager, run ScheduleRun) {
			l.mustStage(m, run)
			l.edit(m, func(t *Task) { t.StateNote = nextTaskState(t.StateNote, "the owner's", time.Now()) })
			l.node.set(run.SessionID, proto.StateIdle)
		}, "the owner's"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				task := every30("p")
				task.At = task.At.Add(-time.Minute)
				l, m := newLab(t, task)
				l.tick(m)
				run := l.last(m)
				if err := l.stage(m, run, "another chat", "x"); err == nil || !strings.Contains(err.Error(), "current scheduled turn") {
					t.Fatalf("another conversation used the run's key: %v", err)
				}
				tc.act(l, m, run)
				l.pass(5 * time.Second)
				if got := l.note(m, "p"); got != tc.want {
					t.Fatalf("saved state %q, want %q", got, tc.want)
				}
				if got := l.last(m); got.State != nil && tc.name != "changed by the owner" {
					t.Fatalf("the slot is still open: %+v", got.State)
				}
			})
		})
	}
}

func (l *lab) mustStage(m *manager, run ScheduleRun) {
	l.Helper()
	if err := l.stage(m, run, run.SessionID, "cursor 7"); err != nil {
		l.Fatal(err)
	}
}

// The latest run owns the note. Sending one closes the slot of the run before it; an earlier run that saves while a
// later one is still starting does not make the later one's state stale.
func TestTheLatestRunOwnsTheState(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, m := newLab(t, every30("p"))
		l.tick(m)
		first := l.last(m)
		l.mustStage(m, first)
		l.node.set(first.SessionID, proto.StateIdle)
		task := l.task(m, "p")
		second := m.newRun(task, time.Now(), time.Now(), false, false)
		m.state.mu.Lock()
		m.state.runs = putRun(m.state.runs, second)
		m.state.mu.Unlock()
		m.OpenRunState(second.ID, task) // read the note before the first run saved its own
		if err := l.stage(m, second, "chat-2", "cursor 8"); err != nil {
			t.Fatalf("a new conversation that stages before its start returned: %v", err)
		}
		l.pass(5 * time.Second)
		if got := l.note(m, "p"); got != "cursor 7" {
			t.Fatalf("the first run saved %q", got)
		}
		second.Phase, second.MachineID, second.SessionID = PhaseRunning, "mac", "chat-2"
		l.node.set("chat-2", proto.StateWorking, promptOf(second))
		m.RecordRun(second)
		go m.WatchRun(second, task, false)
		if err := l.stage(m, first, first.SessionID, "stale"); err == nil || !strings.Contains(err.Error(), "no longer accepting") {
			t.Fatalf("a run replaced by a later one took state: %v", err)
		}
		synctest.Wait()
		l.pass(2 * time.Second)
		l.node.set("chat-2", proto.StateIdle)
		l.pass(5 * time.Second)
		if n := l.task(m, "p").StateNote; n.Text != "cursor 8" || n.Revision != 2 {
			t.Fatalf("the later run's state was lost: %+v", n)
		}
	})
}

// A state staged from a conversation that turns out not to be the run's is dropped when the run is sent.
func TestStateOfAnotherConversationIsDropped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, m := newLab(t, every30("p"))
		task := l.task(m, "p")
		run := m.newRun(task, time.Now(), time.Now(), false, false)
		m.state.runs = putRun(m.state.runs, run)
		m.OpenRunState(run.ID, task)
		if err := l.stage(m, run, "elsewhere", "x"); err != nil {
			t.Fatal(err)
		}
		run.Phase, run.MachineID, run.SessionID = PhaseRunning, "mac", "chat"
		m.RecordRun(run)
		if staged, open := m.runStaged(run.ID); staged || !open {
			t.Fatalf("staged %v, open %v", staged, open)
		}
	})
}

// The first occurrence of a task is owed from the moment it was set up: a restart across it runs or records it.
func TestAFirstOccurrenceMissedAcrossARestart(t *testing.T) {
	for _, tc := range []struct {
		up   time.Duration // after 09:00
		runs int
		skip bool
	}{{10 * time.Minute, 1, false}, {2 * time.Hour, 0, true}} {
		synctest.Test(t, func(t *testing.T) {
			time.Sleep(time.Until(time.Now().Truncate(24 * time.Hour).Add(32 * time.Hour))) // sleep-ok: virtual, to 08:00
			for _, rule := range []Task{{Repeat: RepeatDaily, Time: "09:00"}, {Repeat: RepeatCron, Cron: "0 9 * * *"}} {
				rule.ID, rule.Title, rule.Prompt, rule.Enabled = "d", "d", "x", true
				Rearm(Task{}, &rule, time.Now())
				l, _ := newLab(t, rule)
				up := newManager(l.store, l.node)
				at := time.Now().Add(time.Hour + tc.up)
				up.RunDue(t.Context(), at)
				synctest.Wait()
				if got := l.last(up); l.node.sent() != tc.runs || (got.Status == RunSkipped) != tc.skip || got.Due.Hour() != 9 {
					t.Fatalf("%s up %s late: sent %d, %+v", rule.Repeat, tc.up, l.node.sent(), got)
				}
			}
		})
	}
}

// The end time is one rule: what the views announce is what runs, and the scheduler wakes for it.
func TestTheEndTimeIsOneRule(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		task := every30("p")
		task.At, task.Until = now.Add(30*time.Minute), now.Add(60*time.Minute)
		l, m := newLab(t, task)
		if runs := task.nextRuns(now, time.UTC, 5); len(runs) != 1 {
			t.Fatalf("announced %v, the run at the end time does not go", runs)
		}
		l.pass(30 * time.Minute)
		l.tick(m)
		if v, _ := m.TaskView(t.Context(), "p"); !v.NextRun.IsZero() || v.CanSkipNext {
			t.Fatalf("a next run after the end: %v", v.NextRun)
		}
		if at := m.NextDue(t.Context(), time.Now()); !at.Equal(task.Until) {
			t.Fatalf("the scheduler wakes at %v, want the end time", at)
		}
		l.pass(30 * time.Minute)
		l.tick(m)
		if got := l.last(m); l.task(m, "p").Enabled || !got.Ended || l.node.sent() != 1 {
			t.Fatalf("at the end time: %+v", got)
		}
	})
}

// Left to itself the loop starts occurrences and retries and ends a task, each at its time.
func TestTheLoopKeepsEveryTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		task := every30("p")
		task.At, task.Until = task.At.Add(10*time.Minute), task.At.Add(50*time.Minute)
		reminder := onceNow("f")
		reminder.At = reminder.At.Add(time.Minute)
		l, m := newLab(t, task, reminder)
		m.refuseSends(errors.New("offline"))
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		go m.ScheduleLoop(ctx)
		l.pass(2 * time.Minute)
		m.refuseSends(nil)
		l.pass(2 * time.Hour)
		var at []string
		for _, r := range l.runs(m) {
			at = append(at, fmt.Sprint(r.RefID, " ", r.At.Sub(l.start), " ", r.Status))
		}
		want := []string{"f 1m0s failed", "f 4m0s ok", "p 10m0s ok", "p 40m0s ok", "p 50m0s skipped"}
		if !slices.Equal(at, want) {
			t.Fatalf("ran %q, want %q", at, want)
		}
		if got := l.task(m, "p"); got.Enabled || !got.DisabledAt.Equal(task.Until) {
			t.Fatalf("ended at %v (enabled %v), want %v", got.DisabledAt, got.Enabled, task.Until)
		}
	})
}

// The history keeps what is still open however many runs came after it.
func TestTheHistoryKeepsOpenRuns(t *testing.T) {
	runs := []ScheduleRun{{ID: "open", Phase: PhaseRunning}, {ID: "old"}, {ID: "retry", RetryAt: time.Unix(1, 0)}}
	for i := range MaxRuns {
		runs = putRun(runs, ScheduleRun{ID: fmt.Sprint(i)})
	}
	if len(runs) != MaxRuns || runs[0].ID != "open" || runs[1].ID != "retry" || runIndex(runs, "old") >= 0 {
		t.Fatalf("%d kept, first %+v %+v", len(runs), runs[0], runs[1])
	}
}

// What the apps read of runs in every state, from the real routes: web/src/lib/routines-active-run.test.ts reads the
// same file. UPDATE_GOLDEN=1 writes it.
func TestActiveRunsWire(t *testing.T) {
	const golden = "../../../../spec/fixtures/schedule-runs/states.json"
	synctest.Test(t, func(t *testing.T) {
		ended := every30("ended")
		ended.At, ended.Until = ended.At.Add(20*time.Minute), ended.At.Add(20*time.Minute)
		l, m := newLab(t, every30("running"), every30("busy"), onceNow("retrying"), ended)
		going := m.newRun(l.task(m, "busy"), time.Now(), time.Now().Add(-time.Minute), false, false)
		m.RecordRun(going)
		m.RunDue(t.Context(), time.Now())
		synctest.Wait()
		m.UpdateRun(going, RunSkipped, "example reason")
		for _, r := range l.runs(m) {
			if r.RefID == "retrying" {
				r.Phase, r.Status, r.Error, r.MachineID, r.SessionID = "", RunFailed, "example failure", "", ""
				r.RetryAt = time.Now().Add(RunRetryDelay).UTC()
				m.RecordRun(r)
			}
			if r.RefID == "running" {
				l.mustStage(m, r)
			}
		}
		mux := http.NewServeMux()
		m.RegisterRoutes(func(pattern string, handle http.HandlerFunc) { mux.Handle(pattern, handle) })
		read := func(path string) map[string]any {
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
			var out map[string]any
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != http.StatusOK {
				t.Fatalf("%s: %d %s", path, w.Code, w.Body)
			}
			return out
		}
		sample := read("/api/v1/assistant/tasks")
		maps.Copy(sample, read("/api/v1/assistant/runs"))
		raw, err := json.MarshalIndent(sample, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), "cursor 7") {
			t.Fatal("staged state left the manager")
		}
		raw = append(raw, '\n')
		if os.Getenv("UPDATE_GOLDEN") != "" {
			if err := os.WriteFile(golden, raw, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		want, err := os.ReadFile(golden)
		if err != nil || string(want) != string(raw) {
			t.Fatalf("%s is not what the routes answer (%v); UPDATE_GOLDEN=1 writes it", golden, err)
		}
	})
}
