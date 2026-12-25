package membership

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func rows() []Member {
	return []Member{
		{Machine: "m1", Session: "sup-aaaa", Source: SourceLeader, Active: true},
		{Machine: "m1", Session: "work-1111", Source: "manual", Active: true, Assignment: &Assignment{Title: "backend"}},
		{Machine: "m2", Session: "work-2222", Source: "manual", Active: true, Assignment: &Assignment{Title: "web", State: StateDone}},
		{Machine: "m2", Session: "old-3333", Source: "manual"},
	}
}

func TestTheSupervisorAgentAndReleasedRowsAreNoMembers(t *testing.T) {
	got := Working(rows())
	if len(got) != 2 || got[0].Session != "work-1111" || got[1].Session != "work-2222" {
		t.Fatalf("working members: %+v", got)
	}
}

func TestEverySignalKindChoosesItsScopeOnce(t *testing.T) {
	want := []string{"worker_stopped", "worker_fault", "worker_input", "check_due", "todo_ready", "parent_closeout", "accepted", "ready_for_main_closeout", "delivery_update"}
	got := Kinds()
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("the table lists %v, want %v", got, want)
	}
	session := []string{"worker_stopped", "worker_fault", "worker_input"}
	for _, kind := range want {
		if _, ok := ScopeOf(kind); !ok {
			t.Errorf("%s has no scope", kind)
		}
		if SessionBound(kind) != slices.Contains(session, kind) {
			t.Errorf("%s: session-bound %v", kind, SessionBound(kind))
		}
	}
	if _, ok := ScopeOf("a_new_kind"); ok {
		t.Error("an unknown kind has a scope")
	}
}

func TestASingleMemberKeepsTheIdItAlwaysHad(t *testing.T) {
	id := "todo_1|worker_input:question"
	if got := SignalID(id, "worker_input", "s1", false); got != id {
		t.Fatalf("one member: %q", got)
	}
	a, b := SignalID(id, "worker_input", "s1", true), SignalID(id, "worker_input", "s2", true)
	if a == b {
		t.Fatalf("several members: %q %q", a, b)
	}
	worker_stopped := SignalID("todo_1|worker_stopped", "worker_stopped", "s1", true)
	if !OfKind(worker_stopped, "todo_1", "worker_stopped") || !OfKind("todo_1|worker_stopped", "todo_1", "worker_stopped") || OfKind(worker_stopped, "todo_1", "check_due") ||
		OfKind(worker_stopped, "todo_2", "worker_stopped") {
		t.Fatalf("of kind: %q", worker_stopped)
	}
	if got := SignalID("todo_1|check_due", "check_due", "s1", true); got != "todo_1|check_due" {
		t.Fatalf("a to-do's signal took a session: %q", got)
	}
	if got := SignalID(id, "worker_input", "", true); got != id {
		t.Fatalf("a signal that names no session took one: %q", got)
	}
}

func TestAnAssignmentNamesCriteriaByNumberOrText(t *testing.T) {
	todo := []string{"tests pass", "PR merged", "screenshots"}
	a, err := NewAssignment(" web ", []string{"#3", "tests pass", "3"}, 20, todo)
	if err != nil || a.Title != "web" || !slices.Equal(a.Criteria, []string{"screenshots", "tests pass"}) || a.State != StateWorking {
		t.Fatalf("%+v %v", a, err)
	}
	if got := a.Numbers(todo); !slices.Equal(got, []int{1, 3}) {
		t.Fatalf("numbers %v", got)
	}
	for _, bad := range []struct {
		title  string
		crit   []string
		expect int
		want   string
	}{
		{"", nil, 0, "needs a title"},
		{"x", []string{"4"}, 0, "none of the to-do's"},
		{"x", []string{"nope"}, 0, "1. tests pass"},
		{"x", nil, -1, "expect_minutes"},
		{strings.Repeat("a", 61), nil, 0, "at most 60"},
	} {
		if _, err := NewAssignment(bad.title, bad.crit, bad.expect, todo); err == nil || !strings.Contains(err.Error(), bad.want) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
}

func TestAMessageNeedsTheMemberNamedWhenThereAreSeveral(t *testing.T) {
	title := func(m Member) string { return "row-" + m.Session }
	if _, found, refusal := Pick(rows(), "", title); found || !strings.Contains(refusal, "work-111") || !strings.Contains(refusal, "(backend, working)") ||
		!strings.Contains(refusal, "(web, done)") || strings.Contains(refusal, "sup-aaaa") || !strings.Contains(refusal, "nothing was done") {
		t.Fatalf("unnamed: %v %q", found, refusal)
	}
	m, found, _ := Pick(rows(), "work-2", title)
	if !found || m.Session != "work-2222" {
		t.Fatalf("named by prefix: %+v", m)
	}
	if _, found, refusal := Pick(rows(), "work", title); found || !strings.Contains(refusal, "more than one") {
		t.Fatalf("ambiguous: %q", refusal)
	}
	if _, found, refusal := Pick(rows(), "zzzz", title); found || !strings.Contains(refusal, "none of the to-do's members") {
		t.Fatalf("unknown: %q", refusal)
	}
	one := rows()[:2]
	if m, found, refusal := Pick(one, "", title); !found || m.Session != "work-1111" || refusal != "" {
		t.Fatalf("one member: %+v %q", m, refusal)
	}
	if _, found, refusal := Pick(rows()[:1], "", title); found || refusal != "" {
		t.Fatalf("only a supervisor: %v %q", found, refusal)
	}
}

func TestOthersAreThoseStillGoing(t *testing.T) {
	if n := Others(rows(), "m1", "work-1111", nil); n != 0 { // work-2222 reported its part done
		t.Fatalf("others %d", n)
	}
	r := rows()
	r[2].Assignment.State = ""
	if n := Others(r, "m1", "work-1111", nil); n != 1 {
		t.Fatalf("others %d", n)
	}
	if n := Others(r, "m1", "work-1111", func(Member) bool { return false }); n != 0 {
		t.Fatalf("others, none alive: %d", n)
	}
}

func TestAttachRules(t *testing.T) {
	two := View{ID: "a", Open: true, Supervised: true, Members: rows()}
	cases := []struct {
		name   string
		agent  string
		target View
		want   string // "" allowed
	}{
		{"attach a new one", "new-4444", two, ""},
		{"attach a member again", "work-1111", two, "member of to-do a already"},
		{"attach to a closed to-do", "new-4444", View{ID: "z", Supervised: true}, "closed"},
		{"attach to one not supervised", "new-4444", View{ID: "z", Open: true}, "not supervised from here"},
	}
	for _, c := range cases {
		err := CheckAttach("m1", c.agent, c.target)
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
	full := View{ID: "f", Open: true, Supervised: true}
	for i := range Most {
		full.Members = append(full.Members, Member{Machine: "m", Session: string(rune('a'+i)) + "-session", Active: true, Source: "manual"})
	}
	if err := CheckAttach("m", "ninth", full); err == nil || !strings.Contains(err.Error(), "the most") {
		t.Errorf("the bound: %v", err)
	}
}

func TestTheBoundCountsMembers(t *testing.T) {
	if got := Load([]int{0, 2, 1}, 3); got != 3+1+2+1 {
		t.Fatalf("load %d", got)
	}
}

func TestAMemberHasItsOwnClockOnlyWhenItHasAnEstimate(t *testing.T) {
	at := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	m := Member{LinkedAt: at, Active: true, Session: "s", Assignment: &Assignment{Title: "x", ExpectMinutes: 30}}
	if !m.OwnClock() || !m.DueAt().Equal(at.Add(30*time.Minute)) || m.Expect(90) != 30 {
		t.Fatalf("own clock: %v %v", m.OwnClock(), m.DueAt())
	}
	m.Assignment.State = StateDone
	if !m.DueAt().IsZero() {
		t.Fatal("a member that reported done is still due")
	}
	plain := Member{LinkedAt: at, Active: true, Session: "s"}
	if plain.OwnClock() || !plain.DueAt().IsZero() || plain.Expect(90) != 90 {
		t.Fatal("a member with no assignment has the to-do's clock")
	}
}

func TestTheClockCountsFromTheLatestStartAndKeepsItsToldMark(t *testing.T) {
	t.Parallel()
	linked := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	m := Member{Session: "s1", Active: true, LinkedAt: linked, Assignment: &Assignment{Title: "x", ExpectMinutes: 30}}
	if got := m.DueAt(); !got.Equal(linked.Add(30 * time.Minute)) {
		t.Fatalf("from the link: %v", got)
	}
	again := linked.Add(5 * time.Hour)
	told := m.Assignment.Restarted(again)
	told.DueToldAt = again.Add(time.Hour)
	m.Assignment = told
	if got := m.DueAt(); !got.Equal(again.Add(30*time.Minute)) || !m.Told() {
		t.Fatalf("after a restart: %v told %v", got, m.Told())
	}
	if m.Assignment = m.Assignment.Restarted(again.Add(time.Hour)); m.Told() {
		t.Fatal("a restarted clock keeps the told mark")
	}
}

func TestWhoLeftWhoIsDoneAsideAndWhoIsTheOnlyMatch(t *testing.T) {
	t.Parallel()
	rows := []Member{
		{Machine: "a", Session: "s1", Active: true, Assignment: &Assignment{State: StateDone}},
		{Machine: "b", Session: "s2", Active: true},
		{Machine: "b", Session: "s3", Active: false},
		{Machine: "c", Session: "sup", Active: true, Source: SourceLeader},
	}
	if !DoneAside(rows, "a", "s1") || DoneAside(rows, "b", "s2") {
		t.Fatal("done aside")
	}
	if !Left(rows, "s3") || Left(rows, "s2") || Left(rows, "never") || Left(rows, "sup") {
		t.Fatal("left")
	}
	if m, ok := Only(rows, func(m Member) bool { return m.Machine == "b" }); !ok || m.Session != "s2" {
		t.Fatalf("only: %v %v", m, ok)
	}
	if _, ok := Only(rows, func(Member) bool { return true }); ok {
		t.Fatal("two members match: none is picked")
	}
}

func TestTheWorkStartsWithTheFirstLinkOfAnyAgentThatIsNotASupervisorAgent(t *testing.T) {
	at := time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)
	rows := []Member{
		{Session: "lead", Source: SourceLeader, LinkedAt: at.Add(-time.Hour), Active: true},
		{Session: "first", LinkedAt: at, Active: false}, // released
		{Session: "second", LinkedAt: at.Add(time.Hour), Active: true},
	}
	if got := Started(rows); !got.Equal(at) {
		t.Fatalf("started %v, want %v", got, at)
	}
	if got := Started(rows[:1]); !got.IsZero() {
		t.Fatalf("a supervisor Agent alone started the work: %v", got)
	}
}

func TestReplacementRequiresOneIdleAgent(t *testing.T) {
	t.Parallel()
	for _, row := range []proto.Session{
		{Status: proto.StatusDone, State: proto.StateUnread, Facets: &proto.SessionFacets{Turn: &proto.TurnState{Open: true}}},
		{Status: proto.StatusIdle, PendingInteractions: 1},
		{Status: proto.StatusIdle, AwaitsReply: true},
		{Status: proto.StatusDone, Queued: []string{"follow up"}},
		{Status: proto.StatusWorking},
		{Status: proto.StatusIdle, Starting: true},
		{Status: proto.StatusIdle, BackgroundWorking: true},
	} {
		if CheckRest(row) == nil {
			t.Fatalf("active work was replaceable: %+v", row)
		}
	}
	if err := CheckRest(proto.Session{Status: proto.StatusDone, State: proto.StateUnread}); err != nil {
		t.Fatal(err)
	}
	// A running or queued leader is busy by its refusal code; one waiting for an answer is refused without it.
	for row, code := range map[*proto.Session]string{
		{Status: proto.StatusWorking}:                     proto.WorkErrorLeaderBusy,
		{Status: proto.StatusDone, Queued: []string{"x"}}: proto.WorkErrorLeaderBusy,
		{Status: proto.StatusIdle, AwaitsReply: true}:     "",
	} {
		if got := proto.WorkRefusalCode(CheckRest(*row)); got != code {
			t.Errorf("%+v: code %q, want %q", *row, got, code)
		}
	}
	single := []Member{{Machine: "box", Session: "lead-1234abcd", Active: true, Source: SourceLeader}}
	if _, err := Replacement(single, "box/other-1234abcd"); proto.WorkRefusalCode(err) != proto.WorkErrorLeaderChanged {
		t.Fatalf("another Agent named as the leader: %v", err)
	}
	if _, err := Replacement(rows(), "m1/sup-aaaa"); err == nil {
		t.Fatal("replaced one of several agents")
	}
	if _, err := Replacement([]Member{{Machine: "box", Session: "worker01", Active: true, Source: "worker"}}, "worker01"); err == nil {
		t.Fatal("worker link treated as direct leadership")
	}
}

func TestPickTakesTheSessionOfAMachineQualifiedName(t *testing.T) {
	t.Parallel()
	rows := []Member{{Machine: "desk", Session: "agy-1234abcd", Active: true}, {Machine: "desk", Session: "agy-9999ffff", Active: true}}
	m, found, refusal := Pick(rows, "desk/agy-1234abcd", nil)
	if !found || m.Session != "agy-1234abcd" || refusal != "" {
		t.Fatalf("%+v %v %q", m, found, refusal)
	}
}

// A task planned for several Agents has two to Most of them: one is a task as any other.
func TestCheckTeamBoundsTheAgentsOfOneTask(t *testing.T) {
	t.Parallel()
	for n, ok := range map[int]bool{0: false, 1: false, 2: true, Most: true, Most + 1: false} {
		if err := CheckTeam(n); (err == nil) != ok {
			t.Errorf("CheckTeam(%d) = %v, want ok %v", n, err, ok)
		}
	}
}

// DoneAside says machine/session reported its part done while another working member's part is not: its silence is the
// end of its part, not something to report. With every part done, or the Agent alone, nothing is aside.
func DoneAside(rows []Member, machine, session string) bool {
	done, others := false, false
	for _, m := range Working(rows) {
		switch {
		case m.Same(machine, session):
			done = m.State() == StateDone
		case m.State() != StateDone:
			others = true
		}
	}
	return done && others
}
