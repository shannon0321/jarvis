package conditions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type testClock struct{ at time.Time }

func (c *testClock) Now() time.Time                     { return c.at }
func (*testClock) After(time.Duration) <-chan time.Time { return nil }
func (c *testClock) advance(d time.Duration)            { c.at = c.at.Add(d) }

type testStore struct{ raw json.RawMessage }

func (s *testStore) LoadConditions(context.Context) (json.RawMessage, error) {
	if s.raw == nil {
		return json.RawMessage("{}"), nil
	}
	return s.raw, nil
}
func (s *testStore) SaveConditions(_ context.Context, raw json.RawMessage) error {
	s.raw = raw
	return nil
}

type testHost struct {
	sample     proto.ConditionSample
	wakes      []Watch
	attempts   int
	checks     int
	terminated string
	fail       bool
	failed     map[string]time.Time // sessions whose latest turn failed with no automatic retry, and when
	observed   []proto.ConditionSample
	terminal   string // the observed state that ends a stream watch
	probeErr   error
	wakeErr    error // the wake does not reach its session
	onWake     func()
	gaveUp     []Watch
}

func (h *testHost) Probe(context.Context, Ref, Probe) (proto.ConditionSample, error) {
	h.checks++
	return h.sample, h.probeErr
}
func (h *testHost) Alive(_ context.Context, r Ref) bool { return r.Session != h.terminated }
func (h *testHost) WakeReady(ctx context.Context, r Ref, early bool) (bool, error) {
	if early && h.fail {
		return false, ErrTargetBusy
	}
	h.attempts++
	if h.fail {
		return false, ErrTargetBusy
	}
	return h.Alive(ctx, r), nil
}
func (h *testHost) Wake(_ context.Context, w Watch) error {
	if h.onWake != nil {
		h.onWake()
	}
	if h.wakeErr != nil {
		return h.wakeErr
	}
	h.wakes = append(h.wakes, w)
	return nil
}
func (h *testHost) Refresh(context.Context)           {}
func (h *testHost) GaveUp(_ context.Context, w Watch) { h.gaveUp = append(h.gaveUp, w) }
func (h *testHost) Failed(_ context.Context, r Ref) (time.Time, bool) {
	at, ok := h.failed[r.Session]
	return at, ok
}
func (h *testHost) Observed(_ context.Context, _ Watch, sample proto.ConditionSample) (bool, error) {
	h.observed = append(h.observed, sample)
	return sample.Value == h.terminal, nil
}

func fixture() (Dependencies, *testHost, *testClock) {
	st := &testStore{}
	h := &testHost{}
	c := &testClock{at: time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)}
	return Dependencies{Store: func() Store { return st }, Host: h, Clock: c, Logf: func(string, ...any) {}}, h, c
}

func step(t *testing.T, d *Domain) {
	t.Helper()
	if err := d.Step(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// holds reports whether a watch or lease wait of who holds its to-do.
func holds(d *Domain, who Ref) bool {
	return slices.ContainsFunc(d.Holding(context.Background()), func(h Hold) bool { return h.Ref == who })
}

func register(t *testing.T, d *Domain, who Ref, p Probe, ttl time.Duration, change bool) (Watch, string) {
	t.Helper()
	w, token, err := d.Register(t.Context(), who, p, ttl, change)
	if err != nil {
		t.Fatal(err)
	}
	return w, token
}

func TestSamplesKeepTheTaskQuiescentUntilTheFirstEdgeAcrossRestart(t *testing.T) {
	t.Parallel()
	deps, h, c := fixture()
	owner := Ref{Machine: "node", Session: "worker", Todo: "work"}
	d := New(deps)
	h.sample = proto.ConditionSample{State: "open"}
	w, _ := register(t, d, owner, Probe{ConditionProbe: proto.ConditionProbe{Kind: "event"}, Subject: "todo_id", ID: "dependency", Target: "done"}, time.Hour, true)
	step(t, d)
	first := d.Watches(t.Context(), owner, "")[0]
	for range 3 {
		c.advance(time.Minute)
		step(t, d)
	}
	if got := d.Watches(t.Context(), owner, "")[0]; got.StateHash == "" || got.StateHash != first.StateHash || len(h.wakes) != 0 || !holds(d, owner) {
		t.Fatalf("unchanged: %+v, wakes=%v, holds=%v", got, h.wakes, holds(d, owner))
	}
	d = New(deps)
	h.sample.State = "done"
	c.advance(time.Minute)
	step(t, d)
	if !holds(d, owner) {
		t.Fatal("the task was let go before the edge reached its Agent")
	}
	d = New(deps) // A committed edge still wakes after the manager restarts.
	step(t, d)
	step(t, d)
	if len(h.wakes) != 1 || h.wakes[0].State != changed || h.wakes[0].ID != w.ID || holds(d, owner) {
		t.Fatalf("edge: wakes=%v holds=%v", h.wakes, holds(d, owner))
	}
}

func TestWebhookHasNoProbeAndIsConsumedOnce(t *testing.T) {
	t.Parallel()
	deps, h, c := fixture()
	d := New(deps)
	p := Probe{ConditionProbe: proto.ConditionProbe{Kind: "webhook", Pointer: "/result", Equals: json.RawMessage(`"done"`)}}
	owner := Ref{Session: "recipient"}
	_, token := register(t, d, owner, p, time.Minute, false)
	step(t, d)
	if err := d.Callback(t.Context(), token, json.RawMessage(`{"result":"pending"}`)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unmatched callback: %v", err)
	}
	if err := d.Callback(t.Context(), token, json.RawMessage(`{"result":"done"}`)); err != nil {
		t.Fatal(err)
	}
	d = New(deps)
	if err := d.Callback(t.Context(), token, json.RawMessage(`{"result":"done"}`)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("replayed callback: %v", err)
	}
	step(t, d)
	w, _ := register(t, d, owner, p, time.Minute, false)
	c.advance(time.Minute)
	step(t, d)
	step(t, d)
	if len(h.wakes) != 2 || h.wakes[1].ID != w.ID || h.wakes[1].State != expired || h.checks != 0 {
		t.Fatalf("wakes %v, probe calls %d", h.wakes, h.checks)
	}
}

func pendingWebhook(t *testing.T, d *Domain, owner Ref) Watch {
	t.Helper()
	w, token := register(t, d, owner, Probe{ConditionProbe: proto.ConditionProbe{Kind: "webhook"}}, time.Minute, false)
	if err := d.Callback(t.Context(), token, nil); err != nil {
		t.Fatal(err)
	}
	return w
}

func TestBusyWakeWaitsForSessionChangeOrBackoff(t *testing.T) {
	t.Parallel()
	deps, h, c := fixture()
	d := New(deps)
	owner := Ref{Session: "worker", Todo: "task"}
	w := pendingWebhook(t, d, owner)
	h.fail = true
	step(t, d)
	d = New(deps)
	for range 4 {
		step(t, d)
	}
	if h.attempts != 1 || !holds(d, owner) {
		t.Errorf("busy at one instant: attempts=%d, held=%v", h.attempts, holds(d, owner))
	}
	for range holdWakes - 1 {
		c.advance(2 * time.Minute)
		step(t, d)
	}
	if holds(d, owner) {
		t.Error("busy owner still holds supervision after the hold budget")
	}
	h.fail = false
	d.SessionsChanged()
	step(t, d)
	step(t, d)
	if len(h.wakes) != 1 || h.wakes[0].ID != w.ID {
		t.Fatalf("wakes after becoming idle: %v", h.wakes)
	}
}

func TestBusyWakeEndsEvenAfterRestart(t *testing.T) {
	t.Parallel()
	deps, h, c := fixture()
	d := New(deps)
	owner := Ref{Session: "worker", Todo: "task"}
	pendingWebhook(t, d, owner)
	h.fail = true
	step(t, d)
	for range 8 {
		d.SessionsChanged()
		step(t, d)
	}
	if h.attempts > 2 {
		t.Errorf("unchanged busy session: %d attempts", h.attempts)
	}
	c.advance(maxLifetime)
	h.fail = false // The target is idle now, but the delivery deadline has passed.
	d = New(deps)
	step(t, d)
	step(t, d)
	if len(h.wakes) != 0 || len(h.gaveUp) != 1 || h.gaveUp[0].Owner != owner || holds(d, owner) {
		t.Fatalf("wakes=%d gave up %d times, held=%v", len(h.wakes), len(h.gaveUp), holds(d, owner))
	}
}

func TestMainHandoverFencesInFlightWake(t *testing.T) {
	t.Parallel()
	for _, result := range []error{nil, ErrTargetBusy, errors.New("offline")} {
		deps, h, _ := fixture()
		d := New(deps)
		next := Ref{Machine: "node", Session: "new"}
		w := pendingWebhook(t, d, Ref{Session: "old"})
		h.onWake = func() {
			if err := d.ReassignSession(t.Context(), "old", next.Machine, next.Session); err != nil {
				t.Fatal(err)
			}
		}
		h.wakeErr = result
		step(t, d)
		h.onWake, h.wakeErr, h.wakes = nil, nil, nil
		d = New(deps)
		step(t, d)
		step(t, d)
		if len(h.wakes) != 1 || h.wakes[0].ID != w.ID || h.wakes[0].Owner != next || h.wakes[0].Attempts != 0 ||
			h.wakes[0].WakeID == "" || h.wakes[0].WakeID == w.ID {
			t.Errorf("old result %v, successor wakes: %+v", result, h.wakes)
		}
	}
}

func TestHTTPMatchesStatusAndAJSONPointer(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		_, _ = w.Write([]byte(`{"items":[{"result":true}]}`))
	}))
	defer srv.Close()
	sample, err := observeHTTP(t.Context(), srv.Client(), Probe{URL: srv.URL, Status: 200, ConditionProbe: proto.ConditionProbe{Pointer: "/items/0/result", Equals: json.RawMessage("true")}})
	if err != nil || !sample.Matched || sample.Value != "true" {
		t.Fatalf("GET sample %+v, %v", sample, err)
	}
	sample, err = observeHTTP(t.Context(), srv.Client(), Probe{URL: srv.URL, Method: http.MethodHead, Status: 202})
	if err != nil || !sample.Matched || sample.State != "202" {
		t.Fatalf("HEAD sample %+v, %v", sample, err)
	}
}

func TestLeasesBatchReadersButNeverLetThemPassAQueuedWriter(t *testing.T) {
	t.Parallel()
	deps, h, c := fixture()
	d := New(deps)
	acquire := func(session, mode string) Lease {
		l, err := d.Acquire(t.Context(), Ref{Session: session, Todo: "todo_" + session}, assistantwire.ResourceRequest{Key: "release", Mode: mode}, time.Minute, 2*time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	a, b := acquire("a", "shared"), acquire("b", "shared")
	writer, late := acquire("writer", "exclusive"), acquire("late", "shared")
	if a.State != held || b.State != held || writer.State != waiting || late.State != waiting || !holds(d, writer.Owner) || holds(d, a.Owner) {
		t.Fatalf("grants: %+v %+v %+v %+v", a, b, writer, late)
	}
	if _, err := d.Renew(t.Context(), Ref{Session: "b"}, a.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another holder renewed a lease: %v", err)
	}
	step(t, d)
	if len(h.wakes) != 0 {
		t.Fatal("woke a queued request before the grant")
	}
	c.advance(30 * time.Second)
	if _, err := d.Renew(t.Context(), a.Owner, a.ID); err != nil {
		t.Fatal(err)
	}
	h.terminated = "b"
	c.advance(30 * time.Second)
	step(t, d)
	if len(h.wakes) != 0 {
		t.Fatal("woke writer with a renewed reader still held")
	}
	c.advance(30 * time.Second)
	d = New(deps)
	step(t, d)
	if len(h.wakes) != 1 || h.wakes[0].Probe.Target != writer.ID || holds(d, writer.Owner) {
		t.Fatalf("writer not woken once: %#v", h.wakes)
	}
	if states := d.Leases(t.Context(), "release", ""); len(states) != 2 || states[0].State != held || states[0].Fence <= b.Fence || states[1].Position != 1 {
		t.Fatalf("grants after restart: %+v", states)
	}
	if err := d.Release(t.Context(), writer.Owner, writer.ID); err != nil {
		t.Fatal(err)
	}
	step(t, d)
	step(t, d)
	if got := d.Leases(t.Context(), "release", ""); len(got) != 1 || got[0].ID != late.ID || len(h.wakes) != 2 {
		t.Fatalf("after writer release: %+v, wakes=%d", got, len(h.wakes))
	}
	if !slices.Equal([]string{h.wakes[0].Owner.Session, h.wakes[1].Owner.Session}, []string{"writer", "late"}) {
		t.Fatalf("wake order %+v", h.wakes)
	}
}

func queuedLease(t *testing.T, d *Domain) (Lease, Lease) {
	t.Helper()
	acquire := func(session string) Lease {
		t.Helper()
		l, err := d.Acquire(t.Context(), Ref{Session: session}, assistantwire.ResourceRequest{Key: "build", Mode: "exclusive"}, time.Minute, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	return acquire("first"), acquire("main")
}

func TestPendingLeaseWakeRequiresTheLiveGrant(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"expire", "release", "owner", "fence"} {
		t.Run(change, func(t *testing.T) {
			deps, h, c := fixture()
			d := New(deps)
			first, next := queuedLease(t, d)
			if err := d.Release(t.Context(), first.Owner, first.ID); err != nil {
				t.Fatal(err)
			}
			h.fail = true
			step(t, d)
			h.fail = false
			switch change {
			case "expire":
				c.advance(time.Minute)
			case "release":
				if err := d.Release(t.Context(), next.Owner, next.ID); err != nil {
					t.Fatal(err)
				}
			case "owner", "fence":
				if err := d.update(t.Context(), func(s *State) bool {
					if change == "owner" {
						s.Leases[0].Owner.Session = "other"
					} else {
						s.Leases[0].Fence++
					}
					return true
				}); err != nil {
					t.Fatal(err)
				}
			}
			c.advance(3 * time.Second)
			d = New(deps)
			step(t, d)
			state, err := d.snapshot(t.Context())
			if err != nil || len(h.wakes) != 0 || len(state.Watches) != 0 {
				t.Fatalf("stale grant: wakes=%d watches=%d err=%v", len(h.wakes), len(state.Watches), err)
			}
		})
	}
}

func TestLeaseHandoverMovesTheWaitAndFencesTheGrant(t *testing.T) {
	t.Parallel()
	deps, h, _ := fixture()
	d := New(deps)
	first, next := queuedLease(t, d)
	move := func(from, to string) {
		t.Helper()
		if err := d.ReassignSession(t.Context(), from, "node", to); err != nil {
			t.Fatal(err)
		}
	}
	move("main", "second")
	if err := d.Release(t.Context(), first.Owner, first.ID); err != nil {
		t.Fatal(err)
	}
	grant := d.Leases(t.Context(), "build", "")[0]
	if grant.State != held || grant.SessionID != "second" {
		t.Errorf("queued lease after handover: %+v", grant)
	}
	move("second", "third")
	d = New(deps)
	step(t, d)
	step(t, d)
	owner := Ref{Machine: "node", Session: "third"}
	if len(h.wakes) != 1 || h.wakes[0].Owner != owner || h.wakes[0].Probe.Target != next.ID || h.wakes[0].State != matched {
		t.Fatalf("successor wakes: %+v", h.wakes)
	}
	if _, err := d.Renew(t.Context(), next.Owner, next.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("old owner renewed transferred grant: %v", err)
	}
	if l, err := d.Renew(t.Context(), owner, next.ID); err != nil || l.Fence <= grant.Fence || l.SessionID != owner.Session {
		t.Errorf("transferred grant: %+v, %v", l, err)
	}
}

func TestLegacyGrantStillWakesItsHolderAfterRestart(t *testing.T) {
	t.Parallel()
	deps, h, _ := fixture()
	d := New(deps)
	first, next := queuedLease(t, d)
	if err := d.Release(t.Context(), first.Owner, first.ID); err != nil {
		t.Fatal(err)
	}
	if err := d.update(t.Context(), func(s *State) bool {
		w := s.Watches[next.Wait]
		w.StateHash = fingerprint(proto.ConditionSample{State: matched, Matched: true, Value: next.ID})
		s.Watches[next.Wait] = w
		return true
	}); err != nil {
		t.Fatal(err)
	}
	step(t, New(deps))
	if len(h.wakes) != 1 || h.wakes[0].Owner != next.Owner || h.wakes[0].State != matched {
		t.Fatalf("legacy grant: %+v", h.wakes)
	}
}

func TestAnEventWatchNeedsAKnownSubject(t *testing.T) {
	t.Parallel()
	for _, subject := range []string{"todo_id", "session_id", "lease_id"} {
		if err := Validate(Probe{ConditionProbe: proto.ConditionProbe{Kind: "event"}, Subject: subject, ID: "x", Target: "done"}, time.Hour); err != nil {
			t.Errorf("%s: %v", subject, err)
		}
	}
	if err := Validate(Probe{ConditionProbe: proto.ConditionProbe{Kind: "event"}, Subject: "message_id", ID: "x", Target: "sent"}, time.Hour); err == nil {
		t.Fatal("an unknown subject was accepted")
	}
}

// What a wait is called on the to-do's row: by the name people know it by, never by an address, a path or an id.
func TestAHoldIsNamedAsPeopleKnowIt(t *testing.T) {
	probe := func(p Probe, kind string) Watch { p.Kind = kind; return Watch{Probe: p} }
	state := State{Leases: []Lease{{LeaseSummary: assistantwire.LeaseSummary{ID: "lease_1", Key: "release"}}}}
	for want, w := range map[string]Watch{
		"build.log":   probe(Probe{ConditionProbe: proto.ConditionProbe{Path: "/home/user/project/build.log"}}, "file"),
		"notes.txt":   probe(Probe{ConditionProbe: proto.ConditionProbe{Path: `C:\work\notes.txt`}}, "file"),
		"example.com": probe(Probe{URL: "https://example.com:8443/a/b?token=x"}, "http"),
		"release":     probe(Probe{Target: "lease_1"}, "lease"),
		"":            probe(Probe{}, "webhook"),
	} {
		if got := state.name(w); got != want {
			t.Errorf("%s: called %q, want %q", w.Probe.Kind, got, want)
		}
	}
}

func TestTaskIndexMatchesIndividualReadsAtOneDeadline(t *testing.T) {
	t.Parallel()
	deps, _, clock := fixture()
	d := New(deps)
	state := State{Watches: map[string]Watch{}}
	var ids []string
	for i := range 100 {
		id := fmt.Sprint(i)
		ids = append(ids, id)
		for _, name := range []string{"later", "z", "a", "finished"} {
			w := Watch{Owner: Ref{Todo: id}, WatchSummary: assistantwire.WatchSummary{ID: name, Deadline: clock.Now(), State: waiting}}
			if name == "later" {
				w.Deadline = w.Deadline.Add(time.Second)
			}
			if name == "finished" {
				w.State = matched
			}
			state.Watches[id+name] = w
		}
	}
	add := func(id, key, owner, status string, expires time.Time) {
		state.Leases = append(state.Leases, Lease{LeaseSummary: assistantwire.LeaseSummary{ID: id, Key: key, TodoID: owner, State: status, ExpiresAt: expires}})
	}
	add("expired", "a", "0", held, clock.Now())
	add("first", "a", "1", waiting, time.Time{})
	add("holder", "b", "0", held, clock.Now().Add(time.Second))
	add("outside", "c", "other", waiting, time.Time{})
	add("second", "a", "other", waiting, time.Time{})
	add("last", "b", "0", waiting, time.Time{})
	d.cached.Store(&state)
	got := d.TaskIndex(t.Context(), ids)
	for _, id := range ids {
		if want := d.Task(t.Context(), id); !reflect.DeepEqual(got[id], want) {
			t.Fatalf("%s got %+v want %+v", id, got[id], want)
		}
	}
	if _, ok := got["other"]; ok {
		t.Fatal("unrequested task projected")
	}
	row := got["0"]
	if len(row.Watches) != 3 || row.Watches[0].ID != "a" || row.Watches[1].ID != "z" || row.Watches[2].ID != "later" {
		t.Fatal(row.Watches)
	}
	if len(row.Leases) != 4 || row.Leases[0].ID != "first" || row.Leases[1].ID != "holder" || row.Leases[2].Position != 2 || row.Leases[3].Position != 1 {
		t.Fatal(row.Leases)
	}
	clock.advance(time.Second)
	if len(d.TaskIndex(t.Context(), ids)["0"].Leases) != 3 || len(row.Leases) != 4 {
		t.Fatal("deadline leaked between requests")
	}
	if state.Leases[1].Position != 0 {
		t.Fatal("queue positions changed in the source snapshot")
	}
}

// A wake that does not reach its session is tried with growing pauses, not at every step, and goes as soon as a try gets
// through, after a weekend too. Its to-do is held for the first minutes only, so that its supervision sees what became of
// the worker. After a week it is given up, which its Agent's owner is told.
func TestAWakeThatCannotBeDeliveredIsPacedAndEnds(t *testing.T) {
	t.Parallel()
	owner := Ref{Machine: "node", Session: "worker", Todo: "work"}
	ended := func() (*Domain, *testHost, *testClock) {
		deps, h, c := fixture()
		d := New(deps)
		h.wakeErr = errors.New("the computer is away")
		_, token := register(t, d, owner, Probe{ConditionProbe: proto.ConditionProbe{Kind: "webhook"}}, time.Hour, false)
		if err := d.Callback(t.Context(), token, nil); err != nil {
			t.Fatal(err)
		}
		return d, h, c
	}
	pass := func(d *Domain, c *testClock, every time.Duration, n int) {
		for range n {
			c.advance(every)
			step(t, d)
		}
	}
	d, h, c := ended()
	if pass(d, c, time.Second, 1); h.attempts != 1 || !holds(d, owner) {
		t.Fatalf("the first try: %d made, holds %v; want one at once, and the to-do held", h.attempts, holds(d, owner))
	}
	if pass(d, c, time.Second, 60); !holds(d, owner) {
		t.Fatal("a computer away for a minute let go of the to-do")
	}
	if pass(d, c, time.Second, 3600); h.attempts > 150 || holds(d, owner) {
		t.Fatalf("%d tries in an hour, holds %v; want about one a minute, and the to-do held no longer", h.attempts, holds(d, owner))
	}
	pass(d, c, time.Minute, 60*60) // Friday evening to Monday morning
	h.wakeErr = nil
	if pass(d, c, time.Second, 90); len(h.wakes) != 1 || len(h.gaveUp) != 0 {
		t.Fatalf("once it can be delivered: %d wakes, given up %d times", len(h.wakes), len(h.gaveUp))
	}
	d, h, c = ended()
	if pass(d, c, 5*time.Second, 6*24*720); len(h.gaveUp) != 0 {
		t.Fatalf("given up within six days, after %d tries", h.attempts)
	}
	if pass(d, c, 5*time.Second, 3*24*720); h.attempts != maxWakes || len(h.gaveUp) != 1 || h.gaveUp[0].Owner != owner {
		t.Fatalf("after nine days: %d tries, given up %+v; want %d and its Agent named once", h.attempts, h.gaveUp, maxWakes)
	}
}

func TestConditionToolsUseReturnedIDsAndEnforceOwnership(t *testing.T) {
	t.Parallel()
	deps, _, clock := fixture()
	d := New(deps)
	owner, other := Ref{Session: "reader"}, Ref{Session: "other"}
	call := func(who Ref, name, args string) (any, error) {
		t.Helper()
		return d.Tool(t.Context(), who, name, json.RawMessage(args), func(context.Context, *Probe) error { return nil }, nil, "")
	}
	for _, tc := range []struct{ name, args, fields string }{
		{"lease_acquire", `{"resource":"project","mode":"shared"}`, "key, mode, ttl_seconds, wait_seconds"},
		{"lease_renew", `{"lease_id":"example","ttl_seconds":50}`, "lease_id"},
		{"lease_release", `{"id":"example"}`, "lease_id"},
		{"watch_cancel", `{"id":"example"}`, "watch_id"},
	} {
		if _, err := call(owner, tc.name, tc.args); err == nil || !strings.Contains(err.Error(), "unknown field") || !strings.HasSuffix(err.Error(), tc.fields) {
			t.Fatalf("%s: %v", tc.name, err)
		}
	}
	var receipt struct {
		ID        string
		State     string
		ExpiresAt time.Time `json:"expires_at"`
	}
	run := func(name, args string) {
		t.Helper()
		out, err := call(owner, name, args)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		raw, err := json.Marshal(out)
		if err != nil || json.Unmarshal(raw, &receipt) != nil {
			t.Fatalf("%s: %v, %s", name, err, raw)
		}
	}
	owned := func(name, args string) {
		t.Helper()
		if _, err := call(other, name, args); !errors.Is(err, ErrNotFound) {
			t.Fatalf("other session %s: %v", name, err)
		}
		run(name, args)
	}
	run("watch_register", `{"kind":"file","action":"exists","path":"output"}`)
	owned("watch_cancel", fmt.Sprintf(`{"watch_id":%q}`, receipt.ID))
	run("lease_acquire", `{"key":"project","mode":"shared","ttl_seconds":50}`)
	if receipt.State != "held" {
		t.Fatalf("lease state %q", receipt.State)
	}
	args := fmt.Sprintf(`{"lease_id":%q}`, receipt.ID)
	clock.advance(time.Second)
	owned("lease_renew", args)
	if !receipt.ExpiresAt.Equal(clock.Now().Add(50 * time.Second)) {
		t.Fatal(receipt)
	}
	owned("lease_release", args)
	if _, err := call(owner, "lease_renew", args); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}
