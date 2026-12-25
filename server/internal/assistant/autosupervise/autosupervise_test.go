package autosupervise

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeClock struct {
	mu sync.Mutex
	at time.Time
}

func (c *fakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.at }
func (c *fakeClock) add(d time.Duration) {
	c.mu.Lock()
	c.at = c.at.Add(d)
	c.mu.Unlock()
}

func TestAStartSaysWhetherItWantsASupervisorAgent(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                    string
		wanted, agentSupervised bool
		source, wantSource      string
	}{
		{name: "not asked keeps the owner's removal", source: Explicit, wantSource: Explicit},
		{name: "asked again after the removal may attach one", wanted: true, source: Explicit, wantSource: ""},
		{name: "asked while an Agent supervises it keeps its source", wanted: true, agentSupervised: true, source: Explicit, wantSource: Explicit},
		{name: "asked the first time", wanted: true},
	} {
		dst, source := !tc.wanted, tc.source
		if Ask(&dst, &source, tc.wanted, tc.agentSupervised); dst != tc.wanted || source != tc.wantSource {
			t.Errorf("%s: wanted=%v source=%q", tc.name, dst, source)
		}
	}
}

func TestTwoAskersForOneRootGetOneStart(t *testing.T) {
	t.Parallel()
	g := New(&fakeClock{at: time.Unix(1000, 0)})
	if got := g.Begin("todo_a"); got != Start {
		t.Fatalf("first: %v", got)
	}
	if got := g.Begin("todo_a"); got != Wait {
		t.Fatalf("second while the first starts: %v", got)
	}
	if got := g.Begin("todo_b"); got != Start {
		t.Fatalf("another root: %v", got)
	}
	g.End("todo_a", true)
	if got := g.Begin("todo_a"); got != Start {
		t.Fatalf("after a good end the root may start again (its supervisor row is what stops it): %v", got)
	}
}

func TestAFailedStartCoolsDownForThirtyMinutes(t *testing.T) {
	t.Parallel()
	clock := &fakeClock{at: time.Unix(1000, 0)}
	g := New(clock)
	g.Begin("todo_a")
	g.End("todo_a", false)
	if !g.Cooling("todo_a") || g.Begin("todo_a") != Fallback {
		t.Fatal("a failed start is not tried again at once")
	}
	if g.Begin("todo_b") != Start {
		t.Fatal("the cooldown is the root's own")
	}
	clock.add(Cooldown - time.Second)
	if g.Begin("todo_a") != Fallback {
		t.Fatal("still cooling a second before the end")
	}
	clock.add(time.Second)
	if g.Cooling("todo_a") || g.Begin("todo_a") != Start {
		t.Fatal("tried again once the cooldown is over")
	}
}

func TestAnUnreachableSupervisorCoolsTheRootToo(t *testing.T) {
	t.Parallel()
	g := New(&fakeClock{at: time.Unix(1000, 0)})
	g.Fail("todo_a")
	if g.Begin("todo_a") != Fallback {
		t.Fatal("no new start right after the supervisor was found unreachable")
	}
}

func TestAboveKeepsTheRouteOrFavorsTheOriginatingConversation(t *testing.T) {
	t.Parallel()
	isAgent := func(s string) bool { return strings.Contains(s, "/") || s == "old" } // "old": a former main conversation
	for _, c := range []struct{ above, origin, supervisor, main, want string }{
		{"side", "box/s1", "main", "main", "side"},
		{"", "side", "main", "main", "side"},
		{"", "box/s1", "side", "main", "side"},
		{"", "box/s1", "box/s2", "main", "main"},
		{"", "", "", "main", "main"},
		{"old", "box/s1", "", "main", "main"},
	} {
		if got := Above(c.above, c.origin, c.supervisor, c.main, isAgent); got != c.want {
			t.Errorf("Above(%+v) = %q", c, got)
		}
	}
}

func TestFitAdoptsWhatFitsUnderTheBound(t *testing.T) {
	t.Parallel()
	take, left := Fit(6, []string{"a", "b", "c"}, 8)
	if len(take) != 2 || len(left) != 1 || left[0] != "c" {
		t.Fatalf("take %v left %v", take, left)
	}
	if take, left = Fit(9, []string{"a"}, 8); len(take) != 0 || len(left) != 1 {
		t.Fatalf("over the bound already: take %v left %v", take, left)
	}
	if take, left = Fit(0, []string{"a"}, 8); len(take) != 1 || left != nil {
		t.Fatalf("room: take %v left %v", take, left)
	}
}

func TestCoolingSaysHowLongEachWayOfFailingWaits(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		err   error
		again bool
		want  time.Duration
	}{
		{nil, false, 0},
		{ErrNothing, false, 0},
		{ErrBound, false, 0},
		{errors.New("its agent is starting again already"), true, RetryAfter},
		{errors.New("no computer to start it on"), false, Cooldown},
	} {
		if got, why := Cooling(c.err, c.again); got != c.want || why == "" {
			t.Errorf("Cooling(%v, %v) = %s, %q; want %s", c.err, c.again, got, why, c.want)
		}
	}
}

func TestAShortWaitEndsBeforeTheCooldown(t *testing.T) {
	t.Parallel()
	now := time.Now()
	g := New(ClockFunc(func() time.Time { return now }))
	if g.Begin("todo_a") != Start {
		t.Fatal("first start")
	}
	g.Wait("todo_a", RetryAfter)
	if g.Begin("todo_a") != Fallback {
		t.Fatal("no new start within the short wait")
	}
	now = now.Add(RetryAfter + time.Second)
	if g.Begin("todo_a") != Start {
		t.Fatal("a new start after the short wait")
	}
	g.Wait("todo_a", 0)
	if g.Cooling("todo_a") {
		t.Fatal("no wait asked, yet cooling")
	}
}

func TestMissedSessionsAndGoneSupervisors(t *testing.T) {
	t.Parallel()
	g := New(ClockFunc(time.Now))
	for i := 1; i <= UnlistedMost; i++ {
		if got := g.Missed("box/s2"); got != i {
			t.Fatalf("missed %d, want %d", got, i)
		}
	}
	g.Seen("box/s2")
	if g.Missed("box/s2") != 1 || g.Left("box/s2") {
		t.Fatal("seen resets the count; nothing left yet")
	}
	g.Gone("box/s2")
	if !g.Left("box/s2") || g.Missed("box/s2") != 1 {
		t.Fatal("gone is remembered and clears the count")
	}
	if b, src := Back("conv1", true); b != "conv1" || src != Explicit {
		t.Fatalf("removed: %q %q", b, src)
	}
	if _, src := Back("conv1", false); src != "" {
		t.Fatalf("stopped: source %q", src)
	}
}
