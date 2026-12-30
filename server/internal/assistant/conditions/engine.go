package conditions

import (
	"cmp"
	"context"
	cryptorand "crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const (
	waiting  = "waiting"
	held     = "held"
	matched  = "matched"
	changed  = "changed"
	expired  = "expired"
	canceled = "canceled"
)

var ErrNotFound = errors.New("condition or lease not found")
var ErrUnavailable = errors.New("condition store unavailable")
var ErrTargetBusy = errors.New("target session is busy")

type Domain struct {
	d Dependencies

	mu              sync.Mutex
	cached          atomic.Pointer[State] // replaced whole under mu, read without it
	kick            chan struct{}
	http            *http.Client
	sessionsChanged atomic.Bool
}

func New(d Dependencies) *Domain {
	if d.Clock == nil {
		d.Clock = wallClock{}
	}
	return &Domain{d: d, kick: make(chan struct{}, 1), http: publicHTTP()}
}

func (d *Domain) load(ctx context.Context) (State, error) {
	if cached := d.cached.Load(); cached != nil {
		return *cached, nil
	}
	st := d.d.Store()
	if st == nil {
		return State{}, ErrUnavailable
	}
	raw, err := st.LoadConditions(ctx)
	if err != nil {
		return State{}, err
	}
	state := State{Watches: make(map[string]Watch)}
	if err := json.Unmarshal(raw, &state); err != nil {
		return State{}, err
	}
	state.pinLegacyGrants()
	d.cached.Store(&state)
	return state, nil
}

func (d *Domain) update(ctx context.Context, apply func(*State) bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	state, err := d.load(ctx)
	if err != nil {
		return err
	}
	state.Watches = maps.Clone(state.Watches)
	state.Leases = slices.Clone(state.Leases)
	if !apply(&state) {
		return nil
	}
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if err := d.d.Store().SaveConditions(ctx, raw); err != nil {
		return err
	}
	d.cached.Store(&state)
	return nil
}

func (d *Domain) snapshot(ctx context.Context) (State, error) {
	if cached := d.cached.Load(); cached != nil {
		return *cached, nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.load(ctx) // Mutations replace the map and slice before editing.
}

func (d *Domain) Run(ctx context.Context) {
	for {
		if err := d.Step(ctx); err != nil && ctx.Err() == nil {
			d.d.Logf("conditions: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-d.kick:
		case <-d.d.Clock.After(time.Second):
		}
	}
}

func (d *Domain) Signal() {
	select {
	case d.kick <- struct{}{}:
	default:
	}
}

// SessionsChanged advances session event watches without waiting for their next scheduled check.
func (d *Domain) SessionsChanged() {
	d.sessionsChanged.Store(true)
	d.Signal()
}

func (d *Domain) Register(ctx context.Context, owner Ref, probe Probe, timeout time.Duration, change bool) (Watch, string, error) {
	if err := Validate(probe, timeout); err != nil {
		return Watch{}, "", err
	}
	var sample proto.ConditionSample
	if probe.SessionEvent() {
		var err error
		sample, err = d.d.Host.Probe(ctx, owner, probe)
		if err != nil {
			return Watch{}, "", fmt.Errorf("cannot check the session subject: %w", err)
		}
		if sample.State == "missing" || sample.State == "deleted" {
			return Watch{}, "", errors.New("session subject not found; use a listed session_id or machine/session_id")
		}
	}
	return d.register(ctx, "watch_"+secret(), owner, probe, timeout, change, sample)
}

// WatchOpening tracks the first turn of a confirmed peer launch. The launch ID identifies the same wake on retry.
func (d *Domain) WatchOpening(ctx context.Context, launchID string, owner, peer Ref) error {
	probe := Probe{ConditionProbe: proto.ConditionProbe{Kind: "event"}, Subject: "session_id", Machine: peer.Machine, ID: peer.Session, Target: "finished"}
	now := d.d.Clock.Now().UTC()
	w := Watch{
		WatchSummary: assistantwire.WatchSummary{ID: "watch_" + launchID, Kind: probe.Kind, State: waiting, Deadline: now.Add(maxLifetime)},
		Owner:        owner, Probe: probe, Next: now, Opening: true,
	}
	if err := d.insertWatch(ctx, w); err != nil {
		return err
	}
	d.Signal()
	d.d.Host.Refresh(ctx)
	return nil
}

// CancelOpeningFor silently deletes any pending opening watch on peer owned by owner once peer has already written back
// to owner, so owner is not woken twice for the same helper turn and no canceled watch leaks in State.Watches.
func (d *Domain) CancelOpeningFor(ctx context.Context, owner, peer Ref) error {
	changed := false
	err := d.update(ctx, func(s *State) bool {
		for id, w := range s.Watches {
			if !w.Opening || w.Owner.Machine != owner.Machine || w.Owner.Session != owner.Session {
				continue
			}
			if !w.Probe.SessionEvent() || w.Probe.Machine != peer.Machine || w.Probe.ID != peer.Session {
				continue
			}
			if w.State != waiting && !w.Pending {
				continue
			}
			delete(s.Watches, id)
			changed = true
		}
		return changed
	})
	if err == nil && changed {
		d.d.Host.Refresh(ctx)
	}
	return err
}

func (d *Domain) register(ctx context.Context, id string, owner Ref, probe Probe, timeout time.Duration, change bool, sample proto.ConditionSample) (Watch, string, error) {
	now := d.d.Clock.Now().UTC()
	w := Watch{
		WatchSummary: assistantwire.WatchSummary{ID: id, Kind: probe.Kind, State: waiting, Deadline: now.Add(timeout)},
		Owner:        owner, Probe: probe, Change: change, Next: now,
	}
	if sample.State != "" {
		w.Observation, w.StateHash = sample.State, fingerprint(sample)
		if sample.Matched {
			w.State = matched
			return w, "", nil
		}
	}
	var token string
	if probe.Kind == "webhook" {
		token = secret()
		w.Callback = digest(token)
	}
	if err := d.insertWatch(ctx, w); err != nil {
		return Watch{}, "", err
	}
	d.Signal()
	d.d.Host.Refresh(ctx)
	return w, token, nil
}

func (d *Domain) insertWatch(ctx context.Context, w Watch) error {
	full := false
	if err := d.update(ctx, func(s *State) bool {
		if _, exists := s.Watches[w.ID]; exists {
			return false
		}
		full = len(s.Watches) >= 2048
		if full {
			return false
		}
		s.Watches[w.ID] = w
		return true
	}); err != nil {
		return err
	}
	if full {
		return errors.New("watch limit reached")
	}
	return nil
}

func (d *Domain) Cancel(ctx context.Context, owner Ref, id string) error {
	ok := false
	err := d.update(ctx, func(s *State) bool {
		w, exists := s.Watches[id]
		if !exists || w.Owner != owner || w.State != waiting || w.Probe.Kind == "lease" {
			return false
		}
		complete(&w, canceled)
		s.Watches[id], ok = w, true
		return true
	})
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotFound
	}
	d.Signal()
	d.d.Host.Refresh(ctx)
	return nil
}

func (d *Domain) Callback(ctx context.Context, token string, body json.RawMessage) error {
	now := d.d.Clock.Now()
	key := digest(token)
	ok := false
	err := d.update(ctx, func(s *State) bool {
		for id, w := range s.Watches {
			if w.Callback == "" || w.Callback != key || w.State != waiting || !now.Before(w.Deadline) {
				continue
			}
			sample := SampleJSON("received", body, w.Probe.Pointer, w.Probe.Equals)
			if !sample.Matched {
				return false
			}
			complete(&w, matched)
			w.StateHash = fingerprint(sample)
			s.Watches[id], ok = w, true
			return true
		}
		return false
	})
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotFound
	}
	d.Signal()
	return nil
}

func complete(w *Watch, outcome string) {
	w.State, w.Pending, w.Callback = outcome, true, ""
	w.Attempts, w.Next = 0, time.Time{} // from here on they pace its wake
}

func (d *Domain) Step(ctx context.Context) error {
	sessionEvent := d.sessionsChanged.Swap(false)
	if d.d.Local != nil {
		if err := d.d.Local(ctx); err != nil {
			d.d.Logf("conditions: local observation unavailable")
		}
	}
	now := d.d.Clock.Now()
	if err := d.sweepLeases(ctx, now); err != nil {
		return err
	}
	state, err := d.snapshot(ctx)
	if err != nil {
		return err
	}
	for _, w := range state.Watches {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if w.Stream {
			if err := d.stream(ctx, w, now); err != nil {
				return err
			}
			continue
		}
		if w.State == waiting {
			if err := d.observe(ctx, w, now, sessionEvent && w.Probe.SessionEvent()); err != nil {
				return err
			}
		} else if w.Pending && (!now.Before(w.Next) || sessionEvent && w.Busy) {
			if err := d.deliver(ctx, w); err != nil {
				return err
			}
		}
	}
	return nil
}

func (d *Domain) observe(ctx context.Context, w Watch, now time.Time, signaled bool) error {
	if !d.d.Host.Alive(ctx, w.Owner) {
		return d.record(ctx, w, canceled, proto.ConditionSample{}, now)
	}
	if w.Probe.Kind == "lease" {
		return nil
	}
	if !now.Before(w.Deadline) {
		return d.record(ctx, w, expired, proto.ConditionSample{}, now)
	}
	if w.Probe.Kind == "webhook" || !signaled && now.Before(w.Next) {
		return nil
	}
	probeCtx, cancel := context.WithTimeout(ctx, min(8*time.Second, w.Deadline.Sub(now)))
	defer cancel()
	var sample proto.ConditionSample
	var err error
	if w.Probe.Kind == "http" {
		sample, err = observeHTTP(probeCtx, d.http, w.Probe)
	} else if w.Probe.Kind == "event" && w.Probe.Subject == "lease_id" {
		sample, err = d.leaseSample(probeCtx, w)
	} else {
		sample, err = d.d.Host.Probe(probeCtx, w.Owner, w.Probe)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	outcome := ""
	if !d.d.Clock.Now().Before(w.Deadline) {
		outcome = expired
	} else if err != nil {
		sample.State = "unavailable"
	} else if sample.Matched && (!w.Change || w.Probe.SessionEvent()) {
		outcome = matched
	} else if (w.Change || w.Probe.Kind == "process") && w.StateHash != "" && w.StateHash != fingerprint(sample) &&
		!(w.Probe.SessionEvent() && w.Observation == "missing") {
		outcome = changed
	}
	if signaled && now.Before(w.Next) && outcome == "" && sample.State == w.Observation {
		return nil
	}
	if err := d.record(ctx, w, outcome, sample, now); err != nil {
		return err
	}
	if outcome != "" {
		d.Signal()
	}
	return nil
}

// ReassignSession moves standalone session watches (such as Main's) from a replaced conversation to its successor.
func (d *Domain) ReassignSession(ctx context.Context, fromSession, toMachine, toSession string) error {
	if fromSession == "" || toSession == "" || fromSession == toSession {
		return nil
	}
	moved := false
	err := d.update(ctx, func(s *State) bool {
		for id, w := range s.Watches {
			if w.Stream || w.Owner.Todo != "" || w.Owner.Session != fromSession {
				continue
			}
			owner := w.Owner
			owner.Session = toSession
			if toMachine != "" {
				owner.Machine = toMachine
			}
			if w.Probe.Kind == "lease" {
				s.moveLease(&w, owner, d.d.Clock.Now())
			}
			w.Owner, w.WakeID = owner, "watch_"+secret()
			if w.Pending {
				w.Attempts, w.Next, w.Busy = 0, time.Time{}, false
			}
			s.Watches[id], moved = w, true
		}
		return moved
	})
	if err == nil && moved {
		d.Signal()
	}
	return err
}

func (d *Domain) record(ctx context.Context, old Watch, outcome string, sample proto.ConditionSample, now time.Time) error {
	visible := false
	err := d.update(ctx, func(s *State) bool {
		w, found := s.Watches[old.ID]
		if !found || w.State != waiting || w.WakeID != old.WakeID || w.Owner != old.Owner {
			return false
		}
		if outcome != "" {
			complete(&w, outcome)
		}
		if sample.State != "" {
			w.Observation = sample.State
		}
		if sample.State != "" && sample.State != "unavailable" {
			w.StateHash = fingerprint(sample)
		}
		visible = old.StateHash != w.StateHash || old.State != w.State || old.Observation != w.Observation
		if visible {
			w.Attempts = 0
		}
		if !w.Pending {
			w.Attempts++
			w.Next = now.Add(backoff(w.Attempts))
		}
		s.Watches[w.ID] = w
		return true
	})
	if err == nil && visible {
		d.d.Host.Refresh(ctx)
	}
	return err
}

// Both admission and the receipt belong to the same owner and outcome, even across a Main handover.
func (s State) pending(w Watch) bool {
	cur := s.Watches[w.ID]
	return cur.Pending && cur.Owner == w.Owner && cur.WakeID == w.WakeID && cur.WatchSummary == w.WatchSummary
}

// A wake that cannot be delivered is tried about once a minute for a week, the longest a watch may wait: an Agent whose
// computer was closed over the weekend is woken on Monday. Its to-do is held for the first few minutes only. Then its
// supervision goes on, which sees by itself what became of its worker.
const (
	maxWakes  = 7 * 1800
	holdWakes = 10
)

func (w Watch) wakeExpired(now time.Time) bool {
	return !w.WakeDeadline.IsZero() && !now.Before(w.WakeDeadline)
}

func (d *Domain) deliver(ctx context.Context, w Watch) error {
	now := d.d.Clock.Now()
	early := now.Before(w.Next)
	var ready bool
	var wakeErr error
	if w.State != canceled && !w.wakeExpired(now) {
		ready, wakeErr = d.d.Host.WakeReady(ctx, w.Owner, early)
	}
	// The session lookup can race a cancellation, a handover or a lease release.
	state, err := d.snapshot(ctx)
	if err != nil || !state.pending(w) {
		return err
	}
	now = d.d.Clock.Now()
	timedOut := w.wakeExpired(now)
	if early && !timedOut && errors.Is(wakeErr, ErrTargetBusy) {
		return nil // An unrelated session update spends no retry and leaves the idle edge armed.
	}
	if ready && !timedOut && (w.Probe.Kind != "lease" || w.State != matched || state.watchedLease(w, now) != nil) {
		wakeErr = d.d.Host.Wake(ctx, w)
	}
	busy := errors.Is(wakeErr, ErrTargetBusy)
	if wakeErr != nil && !busy {
		d.d.Logf("conditions: wake for %s, try %d: %v", w.ID, w.Attempts+1, wakeErr)
	}
	var refresh, gaveUp bool
	err = d.update(ctx, func(s *State) bool {
		if !s.pending(w) {
			return false
		}
		if !timedOut && wakeErr != nil && retry(&w, now, busy) {
			s.Watches[w.ID] = w
			refresh = w.Attempts == holdWakes
		} else {
			delete(s.Watches, w.ID)
			refresh, gaveUp = true, timedOut || wakeErr != nil
		}
		return true
	})
	if err != nil {
		return err
	}
	if refresh {
		d.d.Host.Refresh(ctx)
	}
	if gaveUp {
		d.d.Logf("conditions: gave up the wake for %s", w.ID)
		d.d.Host.GaveUp(ctx, w)
	}
	return nil
}

func retry(w *Watch, now time.Time, busy bool) bool {
	w.Attempts++
	if w.Attempts >= maxWakes {
		return false
	}
	w.Busy = busy
	if busy && w.WakeDeadline.IsZero() {
		w.WakeDeadline = now.Add(maxLifetime)
	}
	w.Next = now.Add(backoff(w.Attempts))
	if w.wakeExpired(w.Next) {
		w.Next = w.WakeDeadline
	}
	return true
}

// Hold is a watch or a lease that holds its owner's to-do. What is the name people know it by: a file's, a site's, or the
// resource's; "" where it has none.
type Hold struct {
	Ref
	What string
}

// Holding are the watches, lease waits included, that hold their owner's to-do, the first to end first: each until its
// outcome is delivered, could not be for a few minutes (holdWakes), or it is called off.
func (d *Domain) Holding(ctx context.Context) []Hold {
	state, err := d.snapshot(ctx)
	if err != nil {
		return nil
	}
	var held []Watch
	for _, w := range state.Watches {
		if !w.Stream && w.Owner.Todo != "" && (w.State == waiting || w.Pending && w.State != canceled && w.Attempts < holdWakes) {
			held = append(held, w)
		}
	}
	slices.SortFunc(held, func(a, b Watch) int { return cmp.Or(a.Deadline.Compare(b.Deadline), cmp.Compare(a.ID, b.ID)) })
	out := make([]Hold, len(held))
	for i, w := range held {
		out[i] = Hold{Ref: w.Owner, What: state.name(w)}
	}
	return out
}

func (s State) name(w Watch) string {
	switch w.Probe.Kind {
	case "file":
		return w.Probe.Path[strings.LastIndexAny(w.Probe.Path, `/\`)+1:]
	case "http":
		if u, err := url.Parse(w.Probe.URL); err == nil {
			return u.Hostname()
		}
	case "lease":
		if i := slices.IndexFunc(s.Leases, func(l Lease) bool { return l.ID == w.Probe.Target }); i >= 0 {
			return s.Leases[i].Key
		}
	}
	return ""
}

func (d *Domain) Watches(ctx context.Context, by Ref, todo string) []assistantwire.WatchSummary {
	state, err := d.snapshot(ctx)
	if err != nil {
		return nil
	}
	var out []assistantwire.WatchSummary
	for _, w := range state.Watches {
		if w.State == waiting && !w.Stream && (todo != "" && w.Owner.Todo == todo || todo == "" && w.Owner == by) {
			out = append(out, w.WatchSummary)
		}
	}
	sortWatches(out)
	return out
}

func sortWatches(out []assistantwire.WatchSummary) {
	slices.SortFunc(out, func(a, b assistantwire.WatchSummary) int {
		return cmp.Or(a.Deadline.Compare(b.Deadline), cmp.Compare(a.ID, b.ID))
	})
}

func backoff(attempt uint) time.Duration {
	bound := time.Second << min(attempt, 6)
	return bound/2 + rand.N(bound/2)
}

func fingerprint(sample proto.ConditionSample) string {
	raw, _ := json.Marshal(sample)
	return digest(string(raw))
}

func digest(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func secret() string {
	var b [24]byte
	_, _ = cryptorand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (d *Domain) Task(ctx context.Context, id string) *assistantwire.TaskConditions {
	watches := d.Watches(ctx, Ref{}, id)
	leases := d.Leases(ctx, "", id)
	if len(watches) == 0 && len(leases) == 0 {
		return nil
	}
	return &assistantwire.TaskConditions{Watches: watches, Leases: leases}
}

// TaskIndex projects all requested tasks from one immutable generation and
// one deadline boundary. Each task sees the whole queue of every key it has
// used, in the original interleaved order, including other tasks' holders.
func (d *Domain) TaskIndex(ctx context.Context, ids []string) map[string]*assistantwire.TaskConditions {
	if len(ids) == 0 {
		return nil
	}
	state, err := d.snapshot(ctx)
	if err != nil {
		return nil
	}
	now := d.d.Clock.Now()
	out := make(map[string]*assistantwire.TaskConditions, len(ids))
	for _, id := range ids {
		out[id] = nil
	}
	entry := func(id string) *assistantwire.TaskConditions {
		if out[id] == nil {
			out[id] = &assistantwire.TaskConditions{}
		}
		return out[id]
	}
	for _, w := range state.Watches {
		if _, ok := out[w.Owner.Todo]; ok && w.State == waiting && !w.Stream {
			row := entry(w.Owner.Todo)
			row.Watches = append(row.Watches, w.WatchSummary)
		}
	}
	for _, row := range out {
		if row != nil {
			sortWatches(row.Watches)
		}
	}
	// An expired lease still identifies a queue, but cannot be shown as held.
	byKey := make(map[string]map[string]bool)
	for _, l := range state.Leases {
		if _, ok := out[l.TodoID]; !ok {
			continue
		}
		if byKey[l.Key] == nil {
			byKey[l.Key] = make(map[string]bool)
		}
		byKey[l.Key][l.TodoID] = true
	}
	eachLease(state.Leases, now, func(l assistantwire.LeaseSummary) {
		for id := range byKey[l.Key] {
			row := entry(id)
			row.Leases = append(row.Leases, l)
		}
	})
	return out
}
