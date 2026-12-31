package assistant

import (
	"context"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// 待你回复 (#5096): which stopped agents wait on the user's answer, and the manager's one reminder of those the user
// looked at and left.

func TestAwaitsReply(t *testing.T) {
	asking := proto.Session{SessionID: "s1", Status: proto.StatusDone, State: proto.StateIdle,
		Work: &proto.WorkState{Phase: proto.WorkBlocked, On: proto.WaitUser, Line: "等你选方案"}}
	for _, c := range []struct {
		name string
		edit func(*proto.Session)
		want bool
	}{
		{"seen, the triage waits on the user", func(*proto.Session) {}, true},
		{"unread", func(s *proto.Session) { s.State = proto.StateUnread }, true},
		{"no word from the triage", func(s *proto.Session) { s.Work = nil }, false},
		{"a question an older node read off the words", func(s *proto.Session) { s.Work, s.Asks = nil, "要推到 beta 吗？" }, false},
		{"working", func(s *proto.Session) { s.State = proto.StateWorking }, false},
		{"needs you (a card)", func(s *proto.Session) { s.State, s.PendingInteractions = proto.StateNeedsYou, 1 }, false},
		{"model error", func(s *proto.Session) { s.TurnError = "API Error: 529" }, false},
		{"loop", func(s *proto.Session) { s.Loop = &proto.LoopInfo{} }, false},
		{"background", func(s *proto.Session) { s.Background = []proto.BackgroundTask{{ID: "b1"}} }, false},
		{"assistant", func(s *proto.Session) { s.Assistant = true }, false},
		{"triage done", func(s *proto.Session) { s.Work = &proto.WorkState{Phase: proto.WorkDone} }, false},
		{"put off on its card", func(s *proto.Session) {
			s.Work = &proto.WorkState{Phase: proto.WorkBlocked, On: proto.WaitUser, Line: "你说先不管", Deferred: true}
		}, false},
		{"triage waits on CI", func(s *proto.Session) {
			s.Work = &proto.WorkState{Phase: proto.WorkBlocked, On: proto.WaitExternal}
		}, false},
	} {
		s := asking
		c.edit(&s)
		if got := awaitsReply(s); got != c.want {
			t.Errorf("%s: awaitsReply = %v, want %v", c.name, got, c.want)
		}
	}
}

// What an awaiting agent asks is the triage's line; no question is read off the last words, nor taken from an older
// node that read one off them.
func TestDecorateAwaitsTakesTheTriagesLine(t *testing.T) {
	s := proto.Session{Status: proto.StatusDone, State: proto.StateIdle, LastText: "改好了。要合并吗？"}
	if decorateAwaits(&s); s.AwaitsReply || s.Asks != "" {
		t.Fatalf("words alone: awaits %v asks %q", s.AwaitsReply, s.Asks)
	}
	s = proto.Session{Status: proto.StatusDone, State: proto.StateIdle, LastText: "改好了。要合并吗？", Asks: "要合并吗？", AsksRead: true}
	if decorateAwaits(&s); s.AwaitsReply || s.Asks != "" {
		t.Fatalf("an older node's question: awaits %v asks %q", s.AwaitsReply, s.Asks)
	}
	s.Work = &proto.WorkState{Phase: proto.WorkBlocked, On: proto.WaitUser, Line: "等你决定合不合并"}
	if decorateAwaits(&s); !s.AwaitsReply || s.Asks != "等你决定合不合并" {
		t.Fatalf("the triage waits on the user: awaits %v asks %q", s.AwaitsReply, s.Asks)
	}
}

func TestReplyReminderSwitch(t *testing.T) {
	off := false
	for _, c := range []struct {
		sw    TriageSwitches
		on    bool
		after time.Duration
	}{
		{TriageSwitches{}, true, 30 * time.Minute},
		{TriageSwitches{ReplyReminder: &off}, false, 30 * time.Minute},
		{TriageSwitches{ReplyReminderMinutes: 90}, true, 90 * time.Minute},
	} {
		if on, after := c.sw.replyOn(); on != c.on || after != c.after {
			t.Errorf("%+v: replyOn = %v %v", c.sw, on, after)
		}
	}
	// An app that does not know the switch leaves it as it was.
	s, _ := workService(t)
	if w := serve(s, "PUT", "/api/v1/agents/triage", `{"enabled":true,"reply_reminder":false,"reply_reminder_minutes":60}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := serve(s, "PUT", "/api/v1/agents/triage", `{"enabled":false}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	sw := s.triageSwitches(context.Background())
	if sw.ReplyReminder == nil || *sw.ReplyReminder || sw.ReplyReminderMinutes != 60 || sw.Enabled {
		t.Fatalf("switches = %+v", sw)
	}
}

// Turned off and on again, what waited meanwhile is not pushed at once; a session that worked and asks the same words
// again is a new question.
func TestReplyReminderAfterTheSwitchAndANewTurn(t *testing.T) {
	ft := newFleetTest(t)
	ft.s.work.switches = &TriageSwitches{Enabled: true}
	now := time.Now().UTC()
	ended := now.Add(-2 * time.Hour).Truncate(time.Second)
	waits := func(at time.Time) {
		ft.s.fleetTakeSnapshot(Snapshot{Work: workReport(true, map[string]proto.WorkState{
			"s1": {Phase: proto.WorkBlocked, On: proto.WaitUser, Line: "要推到 beta 吗？", TurnAt: at}})})
	}
	waits(ended)
	q := proto.Session{SessionID: "s1", Title: "修登录", Cwd: "/code/app", Status: proto.StatusDone, UpdatedAt: ended, AsksRead: true}
	ft.sessions("mac", q)
	ctx := context.Background()
	ft.s.sessionReads.Mark(ctx, "mac", "s1", time.Time{}, managerstore.SessionView{SeenAt: now.Add(-time.Hour)})
	ft.s.replyTick(now.Add(-59*time.Minute), replyAfter) // primes
	ft.s.replyOff()
	ft.s.replyTick(now.Add(-20*time.Minute), replyAfter) // on again: primes again
	if got := ft.pushesOf(assistantwire.NotifyReply, 1, 50*time.Millisecond); len(got) != 0 {
		t.Fatalf("turned on again, pushed %d at once", len(got))
	}
	// It works (the user answered), then asks the same words again in a new turn.
	w := q
	w.Status = proto.StatusWorking
	ft.sessions("mac", w)
	ft.s.replyTick(now, replyAfter)
	again := q
	again.UpdatedAt = now
	waits(now)
	ft.sessions("mac", again)
	ft.s.markSeen(ctx, "mac", "s1")
	ft.s.replyTick(now.Add(31*time.Minute), replyAfter)
	if got := ft.pushesOf(assistantwire.NotifyReply, 1, time.Second); len(got) != 1 {
		t.Fatalf("the new turn's question was not reminded of: %d", len(got))
	}
}
