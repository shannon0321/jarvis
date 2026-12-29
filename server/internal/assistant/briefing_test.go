package assistant

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/schedule"
	"github.com/shannon0321/jarvis/server/internal/assistant/schedule/briefing"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const testWeb = "https://hub.example.com"

type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []fakeTimer
}

type fakeTimer struct {
	at time.Time
	f  func()
}

func newFakeClock() *fakeClock { return &fakeClock{now: time.Unix(1_800_000_000, 0)} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) After(d time.Duration, f func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.timers = append(c.timers, fakeTimer{c.now.Add(d), f})
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	target := c.now.Add(d)
	c.mu.Unlock()
	for {
		c.mu.Lock()
		i := slices.IndexFunc(c.timers, func(t fakeTimer) bool { return !t.at.After(target) })
		if i < 0 {
			c.now = target
			c.mu.Unlock()
			return
		}
		t := c.timers[i]
		c.timers = slices.Delete(c.timers, i, i+1)
		if t.at.After(c.now) {
			c.now = t.at
		}
		c.mu.Unlock()
		t.f()
	}
}

func (c *fakeClock) pending() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.timers)
}

type boardEnv struct {
	t   *testing.T
	s   *Service
	f   *fakeHub
	st  *memStore
	clk *fakeClock
	d   *fleetDevs
}

func newBoardEnv(t *testing.T) *boardEnv { return newBoardEnvOn(t, &memStore{}) }

func newBoardEnvOn(t *testing.T, st *memStore) *boardEnv {
	t.Helper()
	f := newFakeHub().withMachine()
	f.mu.Lock()
	f.hello.PublicURL = testWeb
	f.mu.Unlock()
	e := &boardEnv{t: t, f: f, st: st, clk: newFakeClock(), d: newFleetDevs()}
	e.d.add("server", "srv")
	e.d.add("box", "box")
	e.d.setSessions("server", []proto.Session{{SessionID: "asm", Cwd: "/home/u/.persona/assistant"}})
	e.d.setSessions("box", []proto.Session{{SessionID: "ag1", Cwd: "/code", PaneID: "%1", Title: "登录修复"}, {SessionID: "ag2", Cwd: "/code2", PaneID: "%2"}})
	e.s = withSettings(t, e.f, New(Options{Hub: e.f, Store: func() Store { return e.st }, Logf: testLogf(t), Devices: e.d}))
	e.s.fleet.interactions = map[string]*pending{}
	initializeTestTodoBook(e.s)
	e.s.fleetUp.Store(true)
	return e
}

func (e *boardEnv) card(id, machine, session, question string, age time.Duration) proto.Interaction {
	ix := proto.Interaction{ID: id, MachineID: machine, SessionID: session, Kind: proto.IxQuestion,
		Questions: []proto.Question{{Question: question}}, CreatedAt: e.clk.Now().Add(-age)}
	e.s.fleet.mu.Lock()
	e.s.fleet.interactions[ix.ID] = &pending{ix: ix}
	e.s.fleet.mu.Unlock()
	return ix
}

type briefEnv struct{ *boardEnv }

func newBriefEnv(t *testing.T) *briefEnv {
	return &briefEnv{newBoardEnv(t)}
}

func (e *briefEnv) verify(id, title string, age time.Duration) {
	putTestTodo(e.s, &Todo{ID: id, Title: title, Origin: "conv1"})
	a := &acceptAsk{NoCard: true, AskedAt: e.clk.Now().Add(-age),
		MachineID: "box", SessionID: "ag1", Changed: title + " changed", Link: testWeb + "/todos?id=" + id}
	e.s.accept.mu.Lock()
	defer e.s.accept.mu.Unlock()
	if err := e.s.saveAcceptErrLocked(e.t.Context(), id, a); err != nil {
		e.t.Fatal(err)
	}
}

func (e *briefEnv) closed(id, title string, age time.Duration, startError string) {
	at := e.clk.Now().Add(-age)
	todo := &Todo{ID: id, Title: title, Origin: "conv1", DoneAt: &at}
	if startError != "" {
		todo.DoneAt, todo.StartFailedAt, todo.StartError = nil, &at, startError
	}
	putTestTodo(e.s, todo)
}

func TestBriefSectionsAreTheBoardsRows(t *testing.T) {
	e := newBriefEnv(t)
	e.card("ix_old", "box", "ag1", "旧的问题", 90*time.Minute)
	e.card("ix_new", "server", "asm", "新的问题", 5*time.Minute)
	e.verify("todo_v1", "修登录崩溃", 30*time.Hour)
	e.verify("todo_v2", "改设置页", 2*time.Hour)

	now := e.clk.Now()
	f := e.s.briefFactsAt(context.Background(), now, "")
	board := e.s.boardRows(context.Background(), e.s.botLang(context.Background()), testWeb, now)
	if len(board) != 4 {
		t.Fatalf("the board has %d rows, want 4", len(board))
	}
	if got := append(append([]boardRow{}, f.Waiting...), f.Accept...); !reflect.DeepEqual(got, board) {
		t.Fatalf("the briefing's rows are not the board's:\n got %+v\nwant %+v", got, board)
	}
	if len(f.Waiting) != 2 || f.Waiting[0].id != "ix_old" {
		t.Fatalf("waiting: %+v", f.Waiting)
	}
	if len(f.Accept) != 2 || f.Accept[0].id != "todo_v1" || f.Accept[0].asked.IsZero() {
		t.Fatalf("to verify: %+v (the longest waiting first, each with when it was asked)", f.Accept)
	}
}

func TestBriefWindowIsTwelveHours(t *testing.T) {
	e := newBriefEnv(t)
	e.closed("todo_in", "刚好在窗口里", 12*time.Hour-time.Minute, "")
	e.closed("todo_out", "刚好出窗口", 12*time.Hour+time.Minute, "")
	e.closed("todo_fail_in", "没开起来在窗口里", 12*time.Hour-time.Minute, "machine offline")
	e.closed("todo_fail_out", "没开起来出窗口", 12*time.Hour+time.Minute, "machine offline")
	sc := snapshotSchedule(e.s, context.Background())

	sc.runs = []schedule.ScheduleRun{
		{ID: "run_in", RefID: "r_in", Title: "窗口里的巡检", At: e.clk.Now().Add(-12*time.Hour + time.Minute), Status: schedule.RunFailed, Error: "503"},
		{ID: "run_out", RefID: "r_out", Title: "窗口外的巡检", At: e.clk.Now().Add(-12*time.Hour - time.Minute), Status: schedule.RunFailed, Error: "503"},
	}
	seedSchedule(e.s, sc)

	f := e.s.briefFactsAt(context.Background(), e.clk.Now(), "")
	if len(f.Done) != 1 || f.Done[0].ID != "todo_in" {
		t.Errorf("done: %+v, want only the task closed 11 h 59 min before", f.Done)
	}
	got := map[string]bool{}
	for _, x := range f.Failed {
		got[x.ID] = true
	}
	if len(f.Failed) != 2 || !got["todo_fail_in"] || !got["r_in"] {
		t.Errorf("failed: %+v, want the task and the run inside the window only", f.Failed)
	}
}

func TestBriefSortsDoneFailedAndSkipped(t *testing.T) {
	e := newBriefEnv(t)
	e.closed("todo_done", "做完的", 3*time.Hour, "")
	e.closed("todo_nostart", "没开起来的", 2*time.Hour, "machine offline")
	e.verify("todo_verify", "等验收的", time.Hour)
	at := e.clk.Now().Add(-time.Hour)
	todoEdit := e.s.todos.Edit()
	todoEdit.Item("todo_verify").DoneAt, todoEdit.Item("todo_verify").DoneBy = &at, managerstore.DoneByAuto
	todoEdit.Close()
	putTestTodo(e.s, &Todo{ID: "todo_open", Title: "还在做的", Origin: "conv1"})
	sc := snapshotSchedule(e.s, context.Background())

	sc.runs = []schedule.ScheduleRun{
		{ID: "run_ok", RefID: "r_ok", Title: "好的", At: e.clk.Now().Add(-4 * time.Hour), Status: schedule.RunOK},
		{ID: "run_failed", RefID: "r_failed", Title: "坏的", At: e.clk.Now().Add(-5 * time.Hour), Status: schedule.RunFailed, Error: "503"},
		{ID: "run_skipped", RefID: "r_skipped", Title: "错过的", At: e.clk.Now().Add(-6 * time.Hour), Status: schedule.RunSkipped, Error: "Persona was down"},
	}
	seedSchedule(e.s, sc)

	f := e.s.briefFactsAt(context.Background(), e.clk.Now(), "")
	if len(f.Done) != 1 || f.Done[0].ID != "todo_done" || f.DoneTotal != 1 {
		t.Errorf("done: %+v (%d)", f.Done, f.DoneTotal)
	}
	want := map[string]todayFailed{}
	for _, x := range f.Failed {
		want[x.ID] = x
	}
	if len(f.Failed) != 3 || f.FailedTotal != 3 || want["todo_nostart"].Kind != "task" || want["r_failed"].Skipped || !want["r_skipped"].Skipped {
		t.Errorf("failed: %+v", f.Failed)
	}
	if len(f.Accept) != 1 || f.Accept[0].id != "todo_verify" {
		t.Errorf("to verify: %+v", f.Accept)
	}
}

func TestBriefLeavesOutTheRoutinesOwnFailedAttempt(t *testing.T) {
	e := newBriefEnv(t)
	sc := snapshotSchedule(e.s, context.Background())

	sc.runs = []schedule.ScheduleRun{
		{ID: "run_own", RefID: "morning", Title: "早报", At: e.clk.Now().Add(-4 * time.Minute), Status: schedule.RunFailed, Error: "503"},
		{ID: "run_other", RefID: "patrol", Title: "巡检", At: e.clk.Now().Add(-time.Hour), Status: schedule.RunFailed, Error: "503"},
	}
	seedSchedule(e.s, sc)

	f := e.s.briefFactsAt(context.Background(), e.clk.Now(), "morning")
	if len(f.Failed) != 1 || f.Failed[0].ID != "patrol" || f.FailedTotal != 1 {
		t.Fatalf("failed: %+v (%d), want only the other routine's", f.Failed, f.FailedTotal)
	}
	if f := e.s.briefFactsAt(context.Background(), e.clk.Now(), "evening"); f.FailedTotal != 2 {
		t.Fatalf("another routine's run is told both: %d", f.FailedTotal)
	}
}

func TestBriefDoesNotSayNothingWaitsBeforeTheCardsAreRead(t *testing.T) {
	e := newBriefEnv(t)
	e.card("ix_old", "box", "ag1", "旧的问题", 90*time.Minute)
	e.verify("todo_v1", "修登录崩溃", 30*time.Hour)
	e.s.fleetUp.Store(false)

	f := e.s.briefFactsAt(context.Background(), e.clk.Now(), "")
	if !f.WaitingUnknown || len(f.Waiting) != 0 || len(f.Accept) != 1 {
		t.Fatalf("waiting unknown %v: %+v / %+v", f.WaitingUnknown, f.Waiting, f.Accept)
	}
	plain := e.s.briefPlainWithHeader(f, "早报", "总述", "")
	if !strings.Contains(plain, "还没读到等你处理的卡片") || strings.Contains(plain, "等你处理（") {
		t.Errorf("the plain briefing:\n%s", plain)
	}
	if strings.Contains(f.countsText(), "等你") || !strings.Contains(f.countsText(), "待验收 1") {
		t.Errorf("counts: %q", f.countsText())
	}
	if text := f.modelText(); !strings.Contains(text, "just restarted and not read yet; do not say “none”") {
		t.Errorf("the model is told: %s", text)
	}
}

func (s *Service) briefClaim(session, asked, turn string, cut bool) (*briefing.Run[*briefFacts], bool) {
	eligible := !cut && strings.HasPrefix(strings.TrimSpace(stripContext(asked)), "⏰")
	return s.brief.ClaimMirror(session, turn, eligible)
}

// countsText is the counts the chat list says, in the bot's language.
func (f *briefFacts) countsText() string { return f.countsIn(f.l) }
