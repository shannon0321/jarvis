// Package rollout is the cautious automatic update of the computers' nodes (auto_update_nodes, on unless turned off;
// AGENTS/10-deployment.md "Computers that update themselves"):
//
//   - the hub's build goes out once it has been live for Soak; a newer one starts the wait again, so a run of releases
//     is one update, and one taken back meanwhile reaches no computer;
//   - one computer after another, the hub's own first: the next starts only when this one runs the build and answers
//     what it answered before;
//   - the first fault stops it and is said once; it goes on once that computer runs the build and answers again (a
//     Redeploy, or by itself), or is gone.
//
// The state is one record in the manager's settings, so a restart goes on where it was.
package rollout

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
)

const (
	// Soak is how long the hub's build has been live before a computer is sent it.
	Soak = 30 * time.Minute
	// UpdateWait is how long a computer has to run the build it is sent: the transfer and the activation.
	UpdateWait = 20 * time.Minute
	// AnswerWait is how long, running it, it has to answer what it answered before.
	AnswerWait = 2 * time.Minute

	askWait      = 30 * time.Second // one question
	askEvery     = 5 * time.Second
	stoppedEvery = 10 * time.Minute // a stopped rollout looks whether its computer is put right
	storeWait    = time.Minute
	recordKey    = "node.rollout"
)

// ErrNotSent: there is nothing to send this computer now (no build from here for it, or it went away before it had the
// build). It is no fault: the rollout passes it.
var ErrNotSent = errors.New("nothing to send this computer now")

// Computer is one of the user's computers as the rollout sees it.
type Computer struct {
	ID, Name        string
	Online, Current bool   // Current: its node needs no build
	Version         string // the build its node runs
}

// Fleet is what the rollout asks of the computers (internal/devices).
type Fleet interface {
	// Release is the hub's build, and whether computers update by themselves.
	Release() (version string, on bool)
	// Computers are the user's computers, the hub's own first.
	Computers() []Computer
	// Update brings computer id to build version and returns once it runs it; before is called right before it is sent
	// the build, not when it has it already. ErrNotSent, else a fault.
	Update(ctx context.Context, id, version string, before func()) error
	// Questions are what computer id is asked. It answers the first whatever it answered before; every other one it
	// answered before it was sent the build, it answers after.
	Questions(id string) []string
	// Ask puts question to computer id: nil when it answers, else why not, in words for the owner.
	Ask(ctx context.Context, id, question string) error
}

// Store keeps the record (db.DB).
type Store interface {
	Setting(ctx context.Context, key string, out any) (bool, error)
	PutSetting(ctx context.Context, key string, v any) error
}

type record struct {
	Version string    `json:"version"` // the hub's build
	Since   time.Time `json:"since"`   // live since then
	Step    *step     `json:"step,omitempty"`
}

// step is the computer being sent a build, or the one the rollout stopped at (Fault).
type step struct {
	Machine string   `json:"machine"`
	Version string   `json:"version"`
	Before  []string `json:"before,omitempty"` // the questions it answered before it was sent the build
	Fault   string   `json:"fault,omitempty"`
	Told    bool     `json:"told,omitempty"`
}

// Rollout updates the computers, one at a time, in Run.
type Rollout struct {
	fleet Fleet
	store Store
	tell  func(ctx context.Context, machine, name, why string) error // the one notice of a stop
	logf  func(format string, args ...any)
	wake  chan struct{}
}

// New is the rollout over fleet; tell says once why it stopped at a computer.
func New(fleet Fleet, store Store, tell func(ctx context.Context, machine, name, why string) error, logf func(string, ...any)) *Rollout {
	return &Rollout{fleet: fleet, store: store, tell: tell, logf: logf, wake: make(chan struct{}, 1)}
}

// Nudge says that something may have changed: the hub's build or setting, a computer connected or done updating.
func (r *Rollout) Nudge() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// Run updates the computers until ctx ends.
func (r *Rollout) Run(ctx context.Context) {
	timer := time.NewTimer(Soak)
	defer timer.Stop()
	for {
		timer.Stop()
		if wait := r.pass(ctx); wait > 0 {
			timer.Reset(wait)
		}
		select {
		case <-ctx.Done():
			return
		case <-r.wake:
		case <-timer.C:
		}
	}
}

// pass does what can be done now; it says when there is more to do without a Nudge (0: never).
func (r *Rollout) pass(ctx context.Context) time.Duration {
	version, on := r.fleet.Release()
	if !on || version == "" {
		return 0
	}
	var rec record
	if _, err := r.store.Setting(ctx, recordKey, &rec); err != nil {
		r.logf("node rollout: read its record: %v", err)
		return storeWait
	}
	if rec.Version != version {
		rec.Version, rec.Since = version, time.Now().UTC()
		r.logf("node rollout: hub build %s: the computers get it once it has been live for %s", version, Soak)
		if !r.save(ctx, &rec) {
			return storeWait
		}
	}
	if s := rec.Step; s != nil {
		switch {
		case s.Fault == "": // the manager stopped while this computer was being updated: it is finished first
			if !r.finish(ctx, &rec) {
				return stoppedEvery
			}
		case !r.putRight(ctx, &rec):
			r.notify(ctx, &rec)
			return stoppedEvery
		}
	}
	if left := time.Until(rec.Since.Add(Soak)); left > 0 {
		return left
	}
	passed := map[string]bool{}
	for ctx.Err() == nil {
		if v, on := r.fleet.Release(); v != version || !on {
			return 0 // what changed it nudges
		}
		computers := r.fleet.Computers()
		i := slices.IndexFunc(computers, func(c Computer) bool { return c.Online && !c.Current && !passed[c.ID] })
		if i < 0 {
			return 0
		}
		passed[computers[i].ID] = true
		rec.Step = &step{Machine: computers[i].ID, Version: version}
		if !r.save(ctx, &rec) {
			return storeWait
		}
		if !r.finish(ctx, &rec) {
			return stoppedEvery
		}
	}
	return 0
}

// finish sends the step's computer its build and holds it to it. False: nothing more goes now.
func (r *Rollout) finish(ctx context.Context, rec *record) bool {
	s := rec.Step
	err := r.send(ctx, rec)
	switch {
	case ctx.Err() != nil:
		return false // the manager is stopping: the step is finished at its next start
	case errors.Is(err, ErrNotSent):
		r.logf("node rollout: %s: nothing sent", s.Machine)
	case err != nil:
		s.Fault = err.Error()
		r.logf("node rollout: stopped at %s: %s", s.Machine, s.Fault)
		if r.save(ctx, rec) {
			r.notify(ctx, rec)
		}
		return false
	default:
		r.logf("node rollout: %s runs %s and answers", s.Machine, s.Version)
	}
	rec.Step = nil
	return r.save(ctx, rec)
}

// send: the computer runs the step's build within UpdateWait, then answers what it did before within AnswerWait.
func (r *Rollout) send(ctx context.Context, rec *record) error {
	s := rec.Step
	uctx, cancel := context.WithTimeout(ctx, UpdateWait)
	defer cancel()
	err := r.fleet.Update(uctx, s.Machine, s.Version, func() {
		s.Before = nil
		for _, q := range r.fleet.Questions(s.Machine) {
			if r.ask(uctx, s.Machine, q) == nil {
				s.Before = append(s.Before, q)
			}
		}
		r.save(ctx, rec)
	})
	if err != nil {
		return err
	}
	return r.answers(ctx, s)
}

// answers waits until the step's computer, on its build (or the hub's by now), answers what it has to; it gives up
// once it has not for AnswerWait.
func (r *Rollout) answers(ctx context.Context, s *step) error {
	deadline := time.Now().Add(AnswerWait)
	for {
		c, ok := r.computer(s.Machine)
		if !ok {
			return ErrNotSent
		}
		var err error
		if now, _ := r.fleet.Release(); !c.Online {
			err = i18n.Err("devices-deploy.rollout_gone")
		} else if c.Version != s.Version && c.Version != now {
			return i18n.Err("devices-deploy.rolled_back")
		} else {
			err = r.missing(ctx, s)
		}
		if err == nil || !time.Now().Before(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(askEvery):
		}
	}
}

// missing is why the computer does not answer what it has to, nil when it does: the first question, and every other
// it answered before it was sent the build.
func (r *Rollout) missing(ctx context.Context, s *step) error {
	first := r.fleet.Questions(s.Machine)[0]
	for _, q := range append([]string{first}, slices.DeleteFunc(slices.Clone(s.Before), func(q string) bool { return q == first })...) {
		if err := r.ask(ctx, s.Machine, q); err != nil {
			return err
		}
	}
	return nil
}

func (r *Rollout) ask(ctx context.Context, id, question string) error {
	ctx, cancel := context.WithTimeout(ctx, askWait)
	defer cancel()
	return r.fleet.Ask(ctx, id, question)
}

// putRight: the computer the rollout stopped at runs its build (or the hub's) and answers again, or is gone.
func (r *Rollout) putRight(ctx context.Context, rec *record) bool {
	s := rec.Step
	if c, ok := r.computer(s.Machine); ok {
		if !c.Online || c.Version != s.Version && c.Version != rec.Version || r.missing(ctx, s) != nil {
			return false
		}
	}
	r.logf("node rollout: %s is put right: going on", s.Machine)
	rec.Step = nil
	return r.save(ctx, rec)
}

// notify says the stop once; a notice that did not go in is put again at the next pass.
func (r *Rollout) notify(ctx context.Context, rec *record) {
	s := rec.Step
	if s.Told || ctx.Err() != nil {
		return
	}
	name := s.Machine
	if c, ok := r.computer(s.Machine); ok && c.Name != "" {
		name = c.Name
	}
	if err := r.tell(ctx, s.Machine, name, s.Fault); err != nil {
		r.logf("node rollout: say that it stopped: %v", err)
		return
	}
	s.Told = true
	r.save(ctx, rec)
}

func (r *Rollout) computer(id string) (Computer, bool) {
	for _, c := range r.fleet.Computers() {
		if c.ID == id {
			return c, true
		}
	}
	return Computer{}, false
}

func (r *Rollout) save(ctx context.Context, rec *record) bool {
	if err := r.store.PutSetting(ctx, recordKey, rec); err != nil {
		r.logf("node rollout: save its record: %v", err)
		return false
	}
	return true
}
