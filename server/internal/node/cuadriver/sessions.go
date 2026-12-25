// Package cuadriver owns what the node knows of Cua Driver itself: which agent session opened each named driver
// session, and the driver's own status output. A driver session an agent opened belongs to that agent session: when
// its owner's turn fails or the session ends, the driver session is ended after a grace instead of holding the
// screen until the driver's idle timeout, and no other agent session may take or end it meanwhile.
package cuadriver

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

const (
	// DefaultGrace is how long a driver session outlives its owner's failed turn or ended session: a turn that runs
	// again within it (an automatic retry, a resume) keeps the driver session.
	DefaultGrace = time.Minute
	// DriverIdle is how long Cua Driver keeps a named session without a call before it ends the session itself.
	DriverIdle = 5 * time.Minute
	endTimeout = 30 * time.Second
)

// Driver ends one named Cua Driver session.
type Driver interface {
	EndSession(ctx context.Context, label string) error
}

// Clock stamps records and runs a function after a delay; the returned function cancels it.
type Clock interface {
	Now() time.Time
	AfterFunc(d time.Duration, f func()) (stop func() bool)
}

type Dependencies struct {
	Driver Driver
	Clock  Clock
	Grace  time.Duration
	Logf   func(string, ...any)
}

// record is one named driver session an agent session opened. Every change to it is logged, which is where
// diagnostics read who held the screen and when it was let go.
type record struct {
	Owner            string
	Opened, LastCall time.Time
	// Leaving: since when the owner's turn has failed or its session has been gone; zero while the owner is alive.
	Leaving time.Time
	stop    func() bool
}

// Registry holds the node's driver session records. A nil Registry records nothing and refuses nothing.
type Registry struct {
	d       Dependencies
	mu      sync.Mutex
	records map[string]*record
	closed  bool
}

func New(d Dependencies) *Registry {
	if d.Clock == nil {
		d.Clock = wallClock{}
	}
	if d.Grace <= 0 {
		d.Grace = DefaultGrace
	}
	if d.Logf == nil {
		d.Logf = func(string, ...any) {}
	}
	return &Registry{d: d, records: make(map[string]*record)}
}

// Call records one Cua Driver call agent session owner is about to make and says why it is refused, "" to let it
// go. start_session takes its label for owner and end_session gives it back; any other call under an owned label
// keeps the record fresh. Neither may start or end a label that another session holds and has called within
// DriverIdle.
func (r *Registry) Call(owner, tool string, args json.RawMessage) string {
	label := sessionLabel(args)
	if r == nil || owner == "" || label == "" {
		return ""
	}
	now := r.d.Clock.Now().UTC()
	r.mu.Lock()
	defer r.mu.Unlock()
	cur := r.records[label]
	if cur != nil && cur.Owner != owner && now.Sub(cur.LastCall) >= DriverIdle {
		r.dropLocked(label) // the driver has ended it by now: whoever comes next may start it
		cur = nil
	}
	switch tool {
	case "start_session", "end_session":
		if cur != nil && cur.Owner != owner {
			return fmt.Sprintf("Refused: the Cua Driver session %q belongs to another agent session (opened %s). Use a "+
				"session label of your own; Persona ends that session when its owner stops.", label, cur.Opened.Format(time.RFC3339))
		}
	}
	switch {
	case tool == "end_session":
		if cur != nil {
			r.dropLocked(label)
			r.d.Logf("cua: session %q ended by its owner %s", label, owner)
		}
	case cur == nil && tool == "start_session" && !r.closed:
		r.records[label] = &record{Owner: owner, Opened: now, LastCall: now}
		r.d.Logf("cua: session %q opened by %s", label, owner)
	case cur != nil && cur.Owner == owner:
		cur.LastCall = now
	}
	return ""
}

// Observe takes the node's sessions as listed now. A driver session whose owner's turn failed, or whose owner is
// archived, offline or no longer listed, is ended after the grace; an owner whose turn runs again within it keeps it.
func (r *Registry) Observe(list []proto.Session) {
	if r == nil {
		return
	}
	byID := make(map[string]proto.Session, len(list))
	for _, s := range list {
		byID[s.SessionID] = s
	}
	now := r.d.Clock.Now().UTC()
	r.mu.Lock()
	defer r.mu.Unlock()
	for label, e := range r.records {
		s, listed := byID[e.Owner]
		leaving := !listed || s.Archived || s.Status == proto.StatusOffline ||
			s.Status != proto.StatusWorking && strings.TrimSpace(s.TurnError) != ""
		switch {
		case leaving && e.Leaving.IsZero():
			e.Leaving = now
			e.stop = r.d.Clock.AfterFunc(r.d.Grace, func() { r.reap(label, now) })
		case !leaving && !e.Leaving.IsZero():
			if e.stop != nil {
				e.stop()
			}
			e.Leaving, e.stop = time.Time{}, nil
		}
	}
}

// Close forgets every record and ends no session any more. The connection that lists the owners is gone, so one that
// runs again on the next connection would not be seen here, and its session would end under it. A driver session left
// behind ends at DriverIdle.
func (r *Registry) Close() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	for label := range r.records {
		r.dropLocked(label)
	}
}

// reap ends label's driver session when its owner is still leaving as of since.
func (r *Registry) reap(label string, since time.Time) {
	r.mu.Lock()
	e := r.records[label]
	if e == nil || !e.Leaving.Equal(since) {
		r.mu.Unlock()
		return
	}
	owner := e.Owner
	delete(r.records, label)
	r.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), endTimeout)
	defer cancel()
	if err := r.d.Driver.EndSession(ctx, label); err != nil {
		r.d.Logf("cua: session %q of %s not ended after its owner stopped: %v", label, owner, err)
		return
	}
	r.d.Logf("cua: session %q of %s ended after its owner stopped", label, owner)
}

func (r *Registry) dropLocked(label string) {
	if e := r.records[label]; e != nil && e.stop != nil {
		e.stop()
	}
	delete(r.records, label)
}

// sessionLabel is the driver session a call's arguments name, "" for none.
func sessionLabel(args json.RawMessage) string {
	var in struct {
		Session string `json:"session"`
	}
	if len(args) == 0 || json.Unmarshal(args, &in) != nil {
		return ""
	}
	return strings.TrimSpace(in.Session)
}

type wallClock struct{}

func (wallClock) Now() time.Time { return time.Now() }
func (wallClock) AfterFunc(d time.Duration, f func()) func() bool {
	return time.AfterFunc(d, f).Stop
}
