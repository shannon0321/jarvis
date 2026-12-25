package assistant

import (
	"context"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The work line of an agent waiting on the user reads in the language asked for, Chinese when none was said.
func TestInteractionLineLanguages(t *testing.T) {
	plan := proto.Interaction{Kind: proto.IxPlan}
	perm := proto.Interaction{Kind: proto.IxPermission, Summary: "Bash: go test"}
	for _, c := range []struct {
		l    i18n.Lang
		ix   proto.Interaction
		want string
	}{
		{"", plan, "计划等你审批"},
		{i18n.ZhHans, perm, "需要你授权：Bash: go test"},
		{i18n.En, plan, "Plan awaiting approval"},
		{i18n.En, perm, "Needs your permission: Bash: go test"},
	} {
		if got := interactionLine(c.l, c.ix); got != c.want {
			t.Errorf("%q %s: %q, want %q", c.l, c.ix.Kind, got, c.want)
		}
	}
}

func TestWorkState(t *testing.T) {
	done := &proto.WorkState{Phase: proto.WorkDone}
	wake := time.Now()
	ext := &proto.WorkState{Phase: proto.WorkBlocked, On: proto.WaitExternal, Wait: "部署", WakeAt: &wake}
	unwoken := &proto.WorkState{Phase: proto.WorkBlocked, On: proto.WaitExternal, Wait: "部署"}
	background := &proto.WorkState{Phase: proto.WorkBlocked, On: proto.WaitExternal, Line: "后台 1 个任务在跑"}
	user := &proto.WorkState{Phase: proto.WorkBlocked, On: proto.WaitUser}
	for _, c := range []struct {
		state string
		w     *proto.WorkState
		want  string
	}{
		{proto.StateUnread, done, proto.StateIdle},
		{proto.StateUnread, ext, proto.StateIdle},
		{proto.StateUnread, user, proto.StateUnread},
		{proto.StateUnread, unwoken, proto.StateUnread},
		{proto.StateUnread, background, proto.StateIdle},
		{proto.StateUnread, nil, proto.StateUnread},
		{proto.StateNeedsYou, done, proto.StateNeedsYou},
		{proto.StateWorking, done, proto.StateWorking},
	} {
		if got := workState(c.state, c.w); got != c.want {
			t.Errorf("workState(%s, %+v) = %s, want %s", c.state, c.w, got, c.want)
		}
	}
}

func listed(t *testing.T, s *Service, machine, sid string) proto.Session {
	t.Helper()
	sess, ok := s.decoratedSession(machine, sid)
	if !ok {
		t.Fatalf("no session %s", sid)
	}
	return sess
}

func workReport(on bool, ws map[string]proto.WorkState) *WorkReport {
	r := &WorkReport{On: on, Sessions: []assistantwire.SessionWork{}}
	for sid, w := range ws {
		r.Sessions = append(r.Sessions, assistantwire.SessionWork{MachineID: "mac", SessionID: sid, Work: w})
	}
	return r
}

// A done turn nobody has seen is Just finished on the lists while it ended less than the window ago (#9751); not one
// already seen, nor one past the window, nor a turn the triage did not call done, nor any with the triage off. Seeing
// it takes it out, and so does a new turn.
func TestJustFinished(t *testing.T) {
	ft := newFleetTestNoStore(t)
	s := ft.s
	now := time.Now().UTC().Truncate(time.Second)
	recent, old := now.Add(-time.Hour), now.Add(-4*time.Hour)
	ended := func(id string, at time.Time) proto.Session {
		c := stopped(id, "合好了")
		c.UpdatedAt = at
		return c
	}
	done := func(at time.Time) proto.WorkState {
		return proto.WorkState{Phase: proto.WorkDone, Line: "已合并", TurnAt: at}
	}
	ft.d.setSessions("mac", []proto.Session{ended("fresh", recent), ended("old", old), ended("seen", recent), ended("asks", recent)})
	s.markSeen(context.Background(), "mac", "seen")
	s.fleetTakeSnapshot(Snapshot{Work: workReport(true, map[string]proto.WorkState{"fresh": done(recent), "old": done(old),
		"seen": done(recent), "asks": {Phase: proto.WorkBlocked, On: proto.WaitUser, Line: "选哪个", TurnAt: recent}})})
	for _, c := range []struct {
		sid   string
		state string
		just  bool
	}{
		{"fresh", proto.StateIdle, true},
		{"old", proto.StateIdle, false},
		{"seen", proto.StateIdle, false},
		{"asks", proto.StateUnread, false},
	} {
		sess := listed(t, s, "mac", c.sid)
		if sess.State != c.state || sess.Work == nil || sess.Work.JustFinished != c.just {
			t.Errorf("%s: %s %+v, want %s just finished %v", c.sid, sess.State, sess.Work, c.state, c.just)
		}
	}
	s.fleet.rep.mu.RLock()
	report := s.fleet.rep.work[[2]string{"mac", "fresh"}]
	s.fleet.rep.mu.RUnlock()
	if report.JustFinished {
		t.Error("the flag reached the report the lists are made from")
	}
	var told bool
	for _, sess := range ft.lastList("mac") {
		told = told || sess.SessionID == "fresh" && sess.Work != nil && sess.Work.JustFinished
	}
	if !told {
		t.Error("the hub was not told the Just finished row")
	}

	s.markSeen(context.Background(), "mac", "fresh")
	if sess := listed(t, s, "mac", "fresh"); sess.Work == nil || sess.Work.JustFinished {
		t.Fatalf("seen: %+v", sess.Work)
	}

	ft.d.setSessions("mac", []proto.Session{ended("next", recent)})
	s.fleetTakeSnapshot(Snapshot{Work: workReport(true, map[string]proto.WorkState{"next": done(recent)})})
	if sess := listed(t, s, "mac", "next"); sess.Work == nil || !sess.Work.JustFinished {
		t.Fatalf("before the next turn: %+v", sess.Work)
	}
	working := ended("next", now)
	working.Status = proto.StatusWorking
	ft.d.setSessions("mac", []proto.Session{working})
	if sess := listed(t, s, "mac", "next"); sess.Work == nil || sess.Work.JustFinished {
		t.Fatalf("a new turn: %+v", sess.Work)
	}

	ft.d.setSessions("mac", []proto.Session{ended("next", recent)})
	s.fleetTakeSnapshot(Snapshot{Work: &WorkReport{On: false}})
	if sess := listed(t, s, "mac", "next"); sess.Work != nil || sess.State != proto.StateUnread {
		t.Fatalf("the triage off: %s %+v", sess.State, sess.Work)
	}
}

// Nothing else tells a list again when only time passes: once the first Just finished row's window ends, the manager
// tells the hub the machine's list without it, and notes the next one (#9751).
func TestJustFinishedRunsOut(t *testing.T) {
	ft := newFleetTestNoStore(t)
	s := ft.s
	now := time.Now().UTC().Truncate(time.Second)
	first, second := now.Add(-2*time.Hour), now.Add(-30*time.Minute)
	ended := func(id string, at time.Time) proto.Session {
		c := stopped(id, "合好了")
		c.UpdatedAt = at
		return c
	}
	ft.d.setSessions("mac", []proto.Session{ended("a", first), ended("b", second)})
	s.fleetTakeSnapshot(Snapshot{Work: workReport(true, map[string]proto.WorkState{
		"a": {Phase: proto.WorkDone, TurnAt: first}, "b": {Phase: proto.WorkDone, TurnAt: second}})})
	justFinished := func() map[string]bool {
		out := map[string]bool{}
		for _, sess := range ft.lastList("mac") {
			out[sess.SessionID] = sess.Work != nil && sess.Work.JustFinished
		}
		return out
	}
	if got := justFinished(); !got["a"] || !got["b"] {
		t.Fatalf("told before: %v", got)
	}
	s.fleet.shownMu.Lock()
	due := s.fleet.finishedDue["mac"]
	s.fleet.shownMu.Unlock()
	if !due.Equal(first.Add(3 * time.Hour)) {
		t.Fatalf("due %v, want the first row's end and three hours", due)
	}

	before := len(ft.toldOf(assistantwire.EventFleetSessions))
	s.republishFinished(due.Add(-time.Second))
	if len(ft.toldOf(assistantwire.EventFleetSessions)) != before {
		t.Fatal("told again before the window ended")
	}
	// The window ends for "a" (an hour-long window stands in for three hours passing).
	ft.f.mu.Lock()
	ft.f.hello.Agents.Triage.JustFinishedHours = 1
	ft.f.mu.Unlock()
	s.republishFinished(due)
	if got := justFinished(); got["a"] || !got["b"] {
		t.Fatalf("told after a's window: %v", got)
	}
	s.fleet.shownMu.Lock()
	next := s.fleet.finishedDue["mac"]
	s.fleet.shownMu.Unlock()
	if !next.Equal(second.Add(time.Hour)) {
		t.Fatalf("next due %v, want b's end and the window", next)
	}
}

func TestFinishedDue(t *testing.T) {
	at := func(id string, end time.Time, just bool) proto.Session {
		return proto.Session{SessionID: id, UpdatedAt: end.Add(time.Second), Work: &proto.WorkState{Phase: proto.WorkDone, TurnAt: end, JustFinished: just}}
	}
	early, late := turnEnd, turnEnd.Add(time.Hour)
	if due := finishedDue([]proto.Session{at("a", late, true), at("b", early, false), {SessionID: "c"}}, time.Hour); !due.Equal(late.Add(time.Hour)) {
		t.Fatalf("due %v: the Just finished row's end and the window", due)
	}
	if due := finishedDue([]proto.Session{at("a", late, true), at("b", early, true)}, time.Hour); !due.Equal(early.Add(time.Hour)) {
		t.Fatalf("due %v: the first to run out", due)
	}
	if due := finishedDue([]proto.Session{at("b", early, false)}, time.Hour); !due.IsZero() {
		t.Fatalf("due %v with none", due)
	}
}

// The assistant's own cards (its snapshot's interactions) are shown like any card; one that left the snapshot is
// withdrawn and nothing is said to its Action.
func TestWithdrawnCardSaysNothing(t *testing.T) {
	ft := newFleetTestNoStore(t)
	s := ft.s
	card := proto.Interaction{ID: "work_z", MachineID: "mac", SessionID: "s1", Kind: proto.IxQuestion, ToolName: assistantwire.WorkCardTool,
		Questions: []proto.Question{{Question: "A？", Options: []proto.QuestionOption{{Label: "A"}, {Label: "B"}}}},
		ExpiresAt: time.Now().Add(time.Hour)}
	s.askOnPhone([]proto.Interaction{card})
	ft.waitPending(1)
	s.askOnPhone(nil)
	ft.waitPending(0)
	time.Sleep(100 * time.Millisecond)
	if s.answerKept(card.ID) {
		t.Fatal("a dismiss was kept for the Action")
	}
}

// A plan's work line says what the plan is, and a card of several questions says more follow (#4331): the user tells
// one agent's plan from another's and knows a question is not the only one before opening the card.
func TestInteractionLineSaysWhatIsAsked(t *testing.T) {
	plan := proto.Interaction{Kind: proto.IxPlan, Plan: "# Move the cache to Postgres\n\n1. add a table"}
	long := strings.Repeat("问", 80)
	two := proto.Interaction{Kind: proto.IxQuestion, Questions: []proto.Question{{Question: "部署到哪？"}, {Question: "要回滚吗？"}}}
	three := proto.Interaction{Kind: proto.IxQuestion, Questions: []proto.Question{{Question: long}, {Question: "b"}, {Question: "c"}}}
	for _, c := range []struct {
		l    i18n.Lang
		ix   proto.Interaction
		want string
	}{
		{i18n.ZhHans, plan, "计划等你审批：Move the cache to Postgres"},
		{i18n.En, plan, "Plan awaiting approval: Move the cache to Postgres"},
		{i18n.ZhHans, two, "部署到哪？（还有 1 个问题）"},
		{i18n.En, two, "部署到哪？ (1 more question)"},
		{i18n.En, proto.Interaction{Kind: proto.IxQuestion, Questions: []proto.Question{{Question: " "}, {Question: "b"}, {Question: "c"}}}, "Has a question (2 more questions)"},
		{i18n.ZhHans, proto.Interaction{Kind: proto.IxQuestion, Questions: []proto.Question{{Question: "部署到哪？"}}}, "部署到哪？"},
		{i18n.ZhHans, proto.Interaction{Kind: proto.IxPlan, Plan: " \n#\n"}, "计划等你审批"},
		// The plan's first line without its Markdown marks (#4387).
		{i18n.ZhHans, proto.Interaction{Kind: proto.IxPlan, Plan: "- [ ] **第一步**：改 `cache.go`\n- [ ] 第二步"}, "计划等你审批：第一步：改 cache.go"},
	} {
		if got := interactionLine(c.l, c.ix); got != c.want {
			t.Errorf("%q %s: %q, want %q", c.l, c.ix.Kind, got, c.want)
		}
	}
	// A long first question is what gets cut, never the count after it; the line is 60 runes and an ellipsis, as
	// every other work line.
	got := interactionLine(i18n.ZhHans, three)
	if !strings.HasSuffix(got, "…（还有 2 个问题）") || utf8.RuneCountInString(got) != 61 {
		t.Errorf("long question: %q (%d runes)", got, utf8.RuneCountInString(got))
	}
}

// setMutes is the user's mutes as the hub told them (GET /api/v1/mutes).
func setMutes(s *Service, p Pins) {
	s.fleet.mutesMu.Lock()
	s.fleet.mutes = &p
	s.fleet.mutesMu.Unlock()
}

func TestWorkProjectionRejectsStoredUnsupportedModelWait(t *testing.T) {
	at := time.Now().UTC()
	row := proto.Session{SessionID: "s1", Status: proto.StatusDone, State: proto.StateIdle, UpdatedAt: at,
		AsksRead: true, ReadOnlyReason: "Read-only history"}
	for _, tc := range []struct {
		name      string
		edit      func(*proto.WorkState)
		wantReply bool
	}{
		{name: "only a model summary"},
		{name: "verified question", edit: func(w *proto.WorkState) {
			w.Questions = []proto.Question{{Question: "Which file should I use?"}}
		}, wantReply: true},
		{name: "authorization link", edit: func(w *proto.WorkState) {
			w.Link = &proto.WorkLink{URL: "https://example.com/authorize"}
		}, wantReply: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := proto.WorkState{Phase: proto.WorkBlocked, On: proto.WaitUser, By: "model", TurnAt: at, Line: "Waiting for approval"}
			if tc.edit != nil {
				tc.edit(&w)
			}
			c := row
			c.Work = workOf(i18n.Default, c, &w, nil)
			if got := awaitsReply(c); got != tc.wantReply || (c.Work != nil) != tc.wantReply {
				t.Fatalf("awaits reply = %v, work = %+v, want reply %v", got, c.Work, tc.wantReply)
			}
			if w.Phase != proto.WorkBlocked {
				t.Fatal("projection rewrote the stored work")
			}
		})
	}
}

func TestOfflineTurnKeepsOnlyMatchingCompletion(t *testing.T) {
	at := time.Unix(100, 0)
	row := proto.Session{Status: proto.StatusOffline, UpdatedAt: at}
	report := &proto.WorkState{TurnAt: at, Phase: proto.WorkDone}
	if w := workOf(i18n.En, row, report, nil); w == nil || w.Phase != proto.WorkDone {
		t.Fatal("missing completed turn after retirement")
	}
	for _, change := range []func(*proto.Session, *proto.WorkState){
		func(s *proto.Session, _ *proto.WorkState) { s.TurnError = "failed" },
		func(s *proto.Session, _ *proto.WorkState) { s.UpdatedAt = at.Add(time.Minute) },
		func(_ *proto.Session, w *proto.WorkState) { w.Phase = proto.WorkBlocked },
	} {
		s, w := row, *report
		change(&s, &w)
		if workOf(i18n.En, s, &w, nil) != nil {
			t.Fatal("projected stale work for an offline session")
		}
	}
}
