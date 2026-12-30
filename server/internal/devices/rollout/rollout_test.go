package rollout

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

const (
	agents   = "sessions.list"
	settings = "claude.settings"
	startup  = "launchers.list"
)

// computer is one computer of the fake fleet.
type computer struct {
	id, version string
	target      string // a different program or platform
	online      bool
	takes       time.Duration // how long an update takes
	refuses     error         // Update's error
	hangs       bool          // Update never ends by itself
	// failing[q] is how long, from now or from when it runs the new build, question q still fails (0: it answers).
	failing map[string]time.Duration
	broken  map[string]bool // fails before and after
	ranNew  time.Time
}

// fleet is a fake computers' list: it logs what the rollout sends, with the time it did.
type fleet struct {
	mu        sync.Mutex
	version   string
	on        bool
	computers []*computer
	start     time.Time
	log       []string
}

func newFleet(version string, ids ...string) *fleet {
	f := &fleet{version: version, on: true, start: time.Now()}
	for _, id := range ids {
		f.computers = append(f.computers, &computer{id: id, version: "v1", online: true, takes: time.Minute,
			failing: map[string]time.Duration{}, broken: map[string]bool{}})
	}
	return f
}

func (f *fleet) note(line string) {
	f.log = append(f.log, time.Since(f.start).Round(time.Second).String()+" "+line)
}

// sends are the builds sent, "<time> <computer> <build>".
func (f *fleet) sends() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.log)
}

func (f *fleet) get(id string) *computer {
	for _, c := range f.computers {
		if c.id == id {
			return c
		}
	}
	return nil
}

func (f *fleet) set(change func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change()
}

func (f *fleet) Release() ([]Computer, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.computersLocked(), f.on
}

func (f *fleet) target(c *computer) string {
	if c.target != "" {
		return c.target
	}
	return f.version
}

func (f *fleet) Computers() []Computer {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.computersLocked()
}

func (f *fleet) computersLocked() []Computer {
	var out []Computer
	for _, c := range f.computers {
		target := f.target(c)
		out = append(out, Computer{ID: c.id, Name: strings.ToUpper(c.id), Online: c.online, Current: c.version == target, Version: c.version, Scope: c.id, Target: target})
	}
	return out
}

func (f *fleet) Update(ctx context.Context, id, version string, before func()) error {
	f.mu.Lock()
	c := f.get(id)
	if c == nil || !c.online && c.version != version {
		f.mu.Unlock()
		return ErrNotSent
	}
	if c.version == version {
		f.mu.Unlock()
		return nil
	}
	if version != f.target(c) {
		f.mu.Unlock()
		return ErrNotSent
	}
	f.mu.Unlock()
	before()
	f.mu.Lock()
	f.note("send " + id + " " + version)
	takes, hangs := c.takes, c.hangs
	f.mu.Unlock()
	if hangs {
		<-ctx.Done()
		return errors.New("did not come back")
	}
	select {
	case <-time.After(takes):
	case <-ctx.Done():
		return errors.New("still the old build")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if c.refuses != nil {
		return c.refuses
	}
	c.version, c.ranNew = version, time.Now()
	f.note("runs " + id + " " + version)
	return nil
}

func (f *fleet) Questions(string) []string {
	return []string{agents, settings, startup}
}

func (f *fleet) Ask(_ context.Context, id, q string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.get(id)
	if c == nil || !c.online {
		return errors.New("offline")
	}
	if c.broken[q] || !c.ranNew.IsZero() && time.Since(c.ranNew) < c.failing[q] {
		return errors.New(q + " fails on " + id)
	}
	return nil
}

// store keeps the record as the database does: by value.
type store struct {
	mu sync.Mutex
	kv map[string][]byte
}

func (s *store) Setting(_ context.Context, key string, out any) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.kv[key]
	if !ok {
		return false, nil
	}
	return true, json.Unmarshal(b, out)
}

func (s *store) PutSetting(_ context.Context, key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.kv == nil {
		s.kv = map[string][]byte{}
	}
	s.kv[key] = b
	return nil
}

// inbox takes the notices of a stop.
type inbox struct {
	mu   sync.Mutex
	said []string
	fail bool // the next one does not go in
}

func (i *inbox) tell(_ context.Context, machine, name, why string) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.fail {
		i.fail = false
		return errors.New("the inbox is not read yet")
	}
	i.said = append(i.said, machine+" "+name+": "+why)
	return nil
}

func (i *inbox) notices() []string {
	i.mu.Lock()
	defer i.mu.Unlock()
	return slices.Clone(i.said)
}

// run runs a rollout over f until the returned stop (which the test also calls at its end).
func run(t *testing.T, f *fleet, s *store, i *inbox) (*Rollout, func()) {
	t.Helper()
	r := New(f, s, i.tell, t.Logf)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); r.Run(ctx) }()
	stop := sync.OnceFunc(func() { cancel(); <-done })
	t.Cleanup(stop)
	return r, stop
}

// pass moves the bubble's clock on and waits until the rollout has done all it can.
func pass(d time.Duration) {
	time.Sleep(d)
	synctest.Wait()
}

func want(t *testing.T, got []string, lines ...string) {
	t.Helper()
	if !slices.Equal(got, lines) {
		t.Fatalf("got %q, want %q", got, lines)
	}
}

// A build goes out only once it has been live for Soak, one computer after another in the fleet's order (the hub's own
// first), each only after the one before runs it and answers.
func TestABuildSoaksThenGoesOneByOne(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFleet("v2", "hub", "mac", "box")
		run(t, f, &store{}, &inbox{})
		pass(Soak - time.Second)
		want(t, f.sends())
		pass(time.Hour)
		want(t, f.sends(),
			"30m0s send hub v2", "31m0s runs hub v2",
			"31m0s send mac v2", "32m0s runs mac v2",
			"32m0s send box v2", "33m0s runs box v2")
	})
}

// A run of releases is one update: each starts the wait again, and only the newest goes out.
func TestARunOfReleasesIsOneUpdate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFleet("v2", "hub")
		r, _ := run(t, f, &store{}, &inbox{})
		for _, v := range []string{"v3", "v4"} {
			pass(10 * time.Minute)
			f.set(func() { f.version = v })
			r.Nudge()
		}
		pass(Soak - time.Second)
		want(t, f.sends())
		pass(time.Hour)
		want(t, f.sends(), "50m0s send hub v4", "51m0s runs hub v4")
	})
}

// A release taken back before it has stood Soak never reaches a computer.
func TestAReleaseTakenBackReachesNoComputer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFleet("v2", "hub", "mac")
		r, _ := run(t, f, &store{}, &inbox{})
		pass(Soak - time.Minute)
		f.set(func() { f.version = "v1" }) // the hub went back
		r.Nudge()
		pass(24 * time.Hour)
		want(t, f.sends())
	})
}

// A restart of the manager neither starts the wait again nor shortens it.
func TestARestartKeepsTheWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, s := newFleet("v2", "hub"), &store{}
		_, stop := run(t, f, s, &inbox{})
		pass(20 * time.Minute)
		stop()
		pass(time.Minute)
		run(t, f, s, &inbox{})
		pass(9*time.Minute - time.Second)
		want(t, f.sends())
		pass(time.Second)
		want(t, f.sends(), "30m0s send hub v2")
	})
}

// The next computer waits until the one before answers what it answered before the update; what did not answer
// before it is not asked for.
func TestTheNextWaitsForWhatTheOneBeforeAnswered(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, i := newFleet("v2", "hub", "mac"), &inbox{}
		f.computers[0].failing[settings] = 40 * time.Second // late after the update
		f.computers[0].broken[startup] = true               // broken before it: no fault of the update's
		run(t, f, &store{}, i)
		pass(time.Hour)
		want(t, f.sends(),
			"30m0s send hub v2", "31m0s runs hub v2",
			"31m40s send mac v2", "32m40s runs mac v2")
		want(t, i.notices())
	})
}

// The first fault stops it: no other computer is sent anything, the notice is said once, and neither a nudge, nor a
// newer release, nor a restart says it again or goes on.
func TestTheFirstFaultStopsIt(t *testing.T) {
	for name, c := range map[string]struct {
		fault func(*fleet)
		why   string
	}{
		"refused":      {func(f *fleet) { f.computers[0].refuses = errors.New("no space left") }, "no space left"},
		"never back":   {func(f *fleet) { f.computers[0].hangs = true }, "did not come back"},
		"too slow":     {func(f *fleet) { f.computers[0].takes = UpdateWait + time.Second }, "still the old build"},
		"no agents":    {func(f *fleet) { f.computers[0].failing[agents] = time.Hour * 100 }, agents + " fails on hub"},
		"lost setting": {func(f *fleet) { f.computers[0].failing[settings] = time.Hour * 100 }, settings + " fails on hub"},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f, s, i := newFleet("v2", "hub", "mac"), &store{}, &inbox{}
				c.fault(f)
				r, stop := run(t, f, s, i)
				pass(2 * time.Hour)
				notice := "hub HUB: " + c.why
				want(t, i.notices(), notice)
				for _, line := range f.sends() {
					if strings.Contains(line, "mac") {
						t.Fatalf("went on past the fault: %q", f.sends())
					}
				}
				sent := len(f.sends())
				r.Nudge()
				pass(time.Hour)
				f.set(func() { f.version = "v3" })
				r.Nudge()
				pass(2 * time.Hour)
				stop()
				run(t, f, s, i)
				pass(2 * time.Hour)
				want(t, i.notices(), notice)
				if len(f.sends()) != sent {
					t.Fatalf("sent after the stop: %q", f.sends())
				}
			})
		})
	}
}

func TestRestoredRolloutSkipsRetiredFolderChecks(t *testing.T) {
	t.Parallel()
	f := newFleet("v2", "mac")
	const old = "worktree.status ~/Music/example"
	f.computers[0].broken[old] = true
	r := &Rollout{fleet: f}
	if err := r.missing(t.Context(), &step{Machine: "mac", Before: []string{agents, settings, old}}); err != nil {
		t.Fatalf("checking after an update retried a retired question: %v", err)
	}
}

// A computer that goes back to the old build after it took the new one stops it.
func TestARollbackStopsIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, i := newFleet("v2", "hub", "mac"), &inbox{}
		f.computers[0].failing[agents] = time.Minute
		run(t, f, &store{}, i)
		pass(Soak + time.Minute + 2*askEvery) // it runs v2 and does not answer yet
		f.set(func() { f.computers[0].version = "v1" })
		pass(time.Hour)
		if n := i.notices(); len(n) != 1 || !strings.HasPrefix(n[0], "hub HUB: ") {
			t.Fatalf("notices %q", n)
		}
		want(t, f.sends(), "30m0s send hub v2", "31m0s runs hub v2")
	})
}

// The stop ends once the computer runs a build and answers again (a Redeploy), or is gone; the others then follow.
func TestAComputerPutRightLetsTheOthersFollow(t *testing.T) {
	for name, right := range map[string]func(*fleet){
		"redeployed": func(f *fleet) {
			c := f.computers[0]
			c.version, c.failing = "v2", map[string]time.Duration{}
		},
		"removed": func(f *fleet) { f.computers = f.computers[1:] },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f, i := newFleet("v2", "hub", "mac"), &inbox{}
				f.computers[0].failing[agents] = time.Hour * 100
				r, _ := run(t, f, &store{}, i)
				pass(time.Hour)
				want(t, f.sends(), "30m0s send hub v2", "31m0s runs hub v2")
				f.set(func() { right(f) })
				r.Nudge()
				pass(time.Hour)
				want(t, f.sends(), "30m0s send hub v2", "31m0s runs hub v2", "1h0m0s send mac v2", "1h1m0s runs mac v2")
				if len(i.notices()) != 1 {
					t.Fatalf("notices %q", i.notices())
				}
			})
		})
	}
}

// A computer that comes right by itself lets the others follow without a nudge; the stopped rollout looks now and then.
func TestAStoppedRolloutSeesItsComputerComeRight(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, i := newFleet("v2", "hub", "mac"), &inbox{}
		f.computers[0].failing[agents] = 40 * time.Minute // long past AnswerWait
		run(t, f, &store{}, i)
		pass(3 * time.Hour)
		sends := f.sends()
		if len(sends) != 4 || !strings.HasSuffix(sends[2], " send mac v2") {
			t.Fatalf("sends %q", sends)
		}
		at, err := time.ParseDuration(strings.Fields(sends[2])[0])
		if err != nil || at < 71*time.Minute || at > 71*time.Minute+stoppedEvery {
			t.Fatalf("mac was sent at %s, want soon after the hub came right at 71m", at)
		}
		if len(i.notices()) != 1 {
			t.Fatalf("notices %q", i.notices())
		}
	})
}

// A computer that stopped it and is offline, or on an older build, does not let it go on.
func TestAComputerNotPutRightKeepsItStopped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, i := newFleet("v2", "hub", "mac"), &inbox{}
		f.computers[0].refuses = errors.New("no")
		r, _ := run(t, f, &store{}, i)
		pass(time.Hour)
		for _, change := range []func(){
			func() { f.computers[0].online = false },
			func() { f.computers[0].online, f.computers[0].version = true, "v0" },
		} {
			f.set(change)
			r.Nudge()
			pass(time.Hour)
		}
		want(t, f.sends(), "30m0s send hub v2")
	})
}

// A computer that is away is passed, and gets the build when it is back; one there is nothing to send is passed too.
func TestAnAwayComputerIsPassedAndSentWhenBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, i := newFleet("v2", "hub", "mac", "box"), &inbox{}
		f.computers[1].online = false
		r, _ := run(t, f, &store{}, i)
		pass(time.Hour)
		want(t, f.sends(), "30m0s send hub v2", "31m0s runs hub v2", "31m0s send box v2", "32m0s runs box v2")
		f.set(func() { f.computers[1].online = true })
		r.Nudge()
		pass(time.Hour)
		want(t, f.sends()[4:], "1h0m0s send mac v2", "1h1m0s runs mac v2")
		want(t, i.notices())
	})
}

// Off means off: nothing is sent or waited for, however long, and turning it on starts from now.
func TestOffSendsNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, s := newFleet("v2", "hub"), &store{}
		f.on = false
		r, _ := run(t, f, s, &inbox{})
		pass(48 * time.Hour)
		want(t, f.sends())
		if len(s.kv) != 0 {
			t.Fatalf("kept %q", s.kv)
		}
		f.set(func() { f.on = true })
		r.Nudge()
		pass(Soak)
		want(t, f.sends(), "48h30m0s send hub v2")
	})
}

// A restart while a computer is being updated finishes that one first, holding it to what it answered before; one
// that does not come back stops it.
func TestARestartFinishesTheComputerItWasOn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, s, i := newFleet("v2", "hub", "mac"), &store{}, &inbox{}
		f.computers[0].broken[startup] = true
		f.computers[0].takes = 10 * time.Minute
		_, stop := run(t, f, s, i)
		pass(Soak + time.Minute)
		stop() // mid-update
		f.set(func() { f.computers[0].version, f.computers[0].ranNew = "v2", time.Now() })
		run(t, f, s, i)
		pass(time.Hour)
		want(t, f.sends(), "30m0s send hub v2", "31m0s send mac v2", "32m0s runs mac v2")
		want(t, i.notices())
	})
}

// A notice that did not go into the Inbox is said again the next time the rollout looks, and only once.
func TestANoticeThatDidNotGoInIsSaidAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, i := newFleet("v2", "hub"), &inbox{fail: true}
		f.computers[0].refuses = errors.New("no")
		r, _ := run(t, f, &store{}, i)
		pass(Soak + time.Minute)
		want(t, i.notices())
		r.Nudge()
		synctest.Wait()
		want(t, i.notices(), "hub HUB: no")
		for range 3 {
			r.Nudge()
			pass(time.Hour)
		}
		want(t, i.notices(), "hub HUB: no")
	})
}

func TestEachNodeGenerationSoaksIndependently(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		linux, mac := strings.Repeat("a", 64), strings.Repeat("b", 64)
		f, s := newFleet("hub-1", "linux", "mac"), &store{}
		f.computers[0].target, f.computers[1].target = linux, mac
		r, stop := run(t, f, s, &inbox{})
		pass(10 * time.Minute)
		f.set(func() { f.version = "hub-2" })
		r.Nudge()
		pass(10 * time.Minute)
		mac = strings.Repeat("c", 64)
		f.set(func() { f.computers[1].target = mac })
		r.Nudge()
		pass(5 * time.Minute)
		stop()
		run(t, f, s, &inbox{})
		pass(time.Hour)
		want(t, f.sends(), "30m0s send linux "+linux, "31m0s runs linux "+linux,
			"50m0s send mac "+mac, "51m0s runs mac "+mac)
	})
}

func TestExistingRolloutTimeBelongsOnlyToTheSameTarget(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC()
	var rec record
	raw := []byte(`{"version":"v2","since":"2020-01-01T00:00:00Z"}`)
	if err := json.Unmarshal(raw, &rec); err != nil {
		t.Fatal(err)
	}
	since := rec.Since
	rec.observe([]Computer{{Scope: "one", Target: "v2"}, {Scope: "two", Target: "v3"}}, now)
	if since.IsZero() || rec.Targets["one"].Since != since || rec.Targets["two"].Since != now {
		t.Fatalf("migrated timers: %+v", rec)
	}
}

func TestCurrentOfferCannotConfirmAnUnservedStep(t *testing.T) {
	t.Parallel()
	f := newFleet("a", "box")
	f.computers[0].version = "a"
	r := &Rollout{fleet: f}
	if err := r.answers(t.Context(), &step{Machine: "box", Version: "b"}); err == nil {
		t.Fatal("the offer returned to a without the staged build b ever serving")
	}
}
