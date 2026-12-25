package assistant

import (
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The push of a routine with facts says the counts Persona worked out, not the first words of the model's answer
// (briefing.go): the same numbers as the card. A conversation that is on no such run is pushed as ever.
func TestBriefRoutinePushSaysTheCounts(t *testing.T) {
	ft := newFleetTestNoStore(t)
	fastDone(ft)
	ft.s.brief.Start("brief", &briefFacts{At: time.Now(), l: i18n.ZhHans,
		Waiting: make([]boardRow, 3), Failed: []todayFailed{{ID: "r1"}}, FailedTotal: 1, Accept: make([]boardRow, 2)}, "", false)
	ft.s.brief.Attach("brief", "s1")
	work := proto.Session{SessionID: "s1", Title: "早报", Cwd: "/code/app", Agent: "claude", Status: proto.StatusWorking, PaneID: "p1",
		UpdatedAt: time.Now()}
	turn := func(session, text string) {
		w := work
		w.SessionID, w.UpdatedAt = session, time.Now()
		ft.sessions("mac", w)
		w.Status, w.LastText, w.UpdatedAt = proto.StatusDone, text, time.Now()
		ft.sessions("mac", w)
	}

	ft.s.noteReportTurn("s1")
	turn("s1", "今天先看登录崩溃的验收，其余都不急。")
	got := ft.pushesOf(assistantwire.NotifyDone, 1, 2*time.Second)
	if len(got) != 1 || got[0].Body != "等你 3 · 没成 1 · 待验收 2" {
		t.Fatalf("the push of the routine: %+v", got)
	}

	ft.s.noteReportTurn("s2")
	turn("s2", "另一个对话的总述")
	got = ft.pushesOf(assistantwire.NotifyDone, 2, 2*time.Second)
	if len(got) != 2 || got[1].Body != "另一个对话的总述" {
		t.Fatalf("a conversation on no run is pushed as before: %+v", got)
	}
}

// Only the turn a scheduled run started says the counts: what the owner types into the routine's conversation later is
// pushed as ever, and a turn that asks a question pushes the question.
func TestBriefRoutinePushLeavesOtherTurnsAlone(t *testing.T) {
	ft := newFleetTestNoStore(t)
	fastDone(ft)
	ft.s.brief.Start("brief", &briefFacts{At: time.Now(), l: i18n.ZhHans, Waiting: make([]boardRow, 3)}, "", false)
	ft.s.brief.Attach("brief", "s1")
	turn := func(text string, asks bool) {
		w := proto.Session{SessionID: "s1", Title: "早报", Cwd: "/code/app", Agent: "claude", Status: proto.StatusWorking, PaneID: "p1", UpdatedAt: time.Now()}
		ft.sessions("mac", w)
		w.Status, w.LastText, w.UpdatedAt = proto.StatusDone, text, time.Now()
		if asks { // the triage found the turn waiting on the owner's answer
			ft.s.fleetTakeSnapshot(Snapshot{Work: workReport(true, map[string]proto.WorkState{
				"s1": {Phase: proto.WorkBlocked, On: proto.WaitUser, Line: text, TurnAt: w.UpdatedAt}})})
		}
		ft.sessions("mac", w)
	}

	turn("第二条是什么意思？这是我自己问的。", false) // no run was sent into it: not a report turn
	got := ft.pushesOf(assistantwire.NotifyDone, 1, 2*time.Second)
	if len(got) != 1 || got[0].Body != "第二条是什么意思？这是我自己问的。" {
		t.Fatalf("the owner's own turn is pushed as ever: %+v", got)
	}

	ft.s.noteReportTurn("s1")
	turn("要我先发预发还是直接上线？", true)
	got = ft.pushesOf(assistantwire.NotifyDone, 2, 2*time.Second)
	if len(got) != 2 || got[1].Body != "要我先发预发还是直接上线？" {
		t.Fatalf("a question was replaced by the counts: %+v", got)
	}
}
