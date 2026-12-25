package conditions

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const (
	// OwnerFailureGrace is how long an owner whose turn failed without a retry keeps its leases.
	OwnerFailureGrace = 2 * time.Minute
	// streamEvery paces a stream watch's probes: its subject changes on a person's timescale, not a process's.
	streamEvery    = 5 * time.Minute
	maxStreamArgs  = 8
	maxStreamBytes = 512
)

// ValidateStream checks a system-owned probe: a configured node command with bounded per-watch arguments, each one
// word that cannot pass for an option.
func ValidateStream(p Probe, timeout time.Duration) error {
	if p.Kind != "command" {
		return errors.New("a stream watch probes a configured command")
	}
	if len(p.Args) > maxStreamArgs {
		return errors.New("too many probe arguments")
	}
	for _, a := range p.Args {
		if a == "" || len(a) > maxStreamBytes || !utf8.ValidString(a) || strings.HasPrefix(a, "-") || strings.ContainsFunc(a, unicode.IsControl) {
			return errors.New("invalid probe argument")
		}
	}
	return validateProbe(p, timeout)
}

// Stream registers a system-owned watch of the subject probe reads when the subject's first observation is live (open
// says so), and reports whether it did. Only a later change of the subject is handed to Host.Observed. The owner names
// where the probe runs and whom the registrant reports to; neither the owner's liveness nor its to-do's state ends the
// watch. A subject watched under label already is not watched twice; a probe that fails registers nothing.
func (d *Domain) Stream(ctx context.Context, owner Ref, probe Probe, timeout time.Duration, label string, open func(proto.ConditionSample) bool) (bool, error) {
	if err := ValidateStream(probe, timeout); err != nil {
		return false, err
	}
	if len(d.streamWatches(ctx, label)) > 0 {
		return false, nil
	}
	sample, err := d.d.Host.Probe(ctx, owner, probe)
	if err != nil || !open(sample) {
		return false, err
	}
	_, err = d.registerStream(ctx, owner, probe, timeout, label, sample)
	return err == nil, err
}

// registerStream registers a stream watch whose first observation, baseline, is known.
func (d *Domain) registerStream(ctx context.Context, owner Ref, probe Probe, timeout time.Duration, label string, baseline proto.ConditionSample) (Watch, error) {
	if err := ValidateStream(probe, timeout); err != nil {
		return Watch{}, err
	}
	now := d.d.Clock.Now().UTC()
	w := Watch{
		WatchSummary: assistantwire.WatchSummary{ID: "watch_" + secret(), Kind: probe.Kind, State: waiting,
			Observation: baseline.State, StateHash: fingerprint(baseline), Deadline: now.Add(timeout)},
		Owner: owner, Probe: probe, Stream: true, Label: label, Next: now.Add(streamEvery),
	}
	if err := d.insertWatch(ctx, w); err != nil {
		return Watch{}, err
	}
	d.Signal()
	return w, nil
}

// streamWatches lists the waiting stream watches registered under label.
func (d *Domain) streamWatches(ctx context.Context, label string) []Watch {
	state, err := d.snapshot(ctx)
	if err != nil {
		return nil
	}
	var out []Watch
	for _, w := range state.Watches {
		if w.Stream && w.Label == label && w.State == waiting {
			out = append(out, w)
		}
	}
	return out
}

// stream advances one stream watch: it ends at its deadline, hands a pending observation to its registrant (ending
// when the registrant reports the subject terminal), and otherwise probes when due.
func (d *Domain) stream(ctx context.Context, w Watch, now time.Time) error {
	switch {
	case !now.Before(w.Deadline):
		d.d.Logf("conditions: stream watch %s reached its deadline", w.ID)
		return d.drop(ctx, w.ID)
	case w.Pending && w.Sample != nil:
		terminal, err := d.d.Host.Observed(ctx, w, *w.Sample)
		if err != nil {
			d.d.Logf("conditions: observation could not be delivered for %s", w.ID)
			return nil
		}
		if terminal {
			return d.drop(ctx, w.ID)
		}
		return d.update(ctx, func(s *State) bool {
			cur, ok := s.Watches[w.ID]
			if !ok || cur.StateHash != w.StateHash {
				return false
			}
			cur.Pending = false
			s.Watches[w.ID] = cur
			return true
		})
	case now.Before(w.Next):
		return nil
	}
	probeCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	sample, err := d.d.Host.Probe(probeCtx, w.Owner, w.Probe)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return d.update(ctx, func(s *State) bool {
		cur, ok := s.Watches[w.ID]
		if !ok || cur.State != waiting {
			return false
		}
		cur.Next = now.Add(streamEvery)
		cur.Observation = "unavailable"
		if err == nil {
			cur.Observation = sample.State
			if hash := fingerprint(sample); hash != cur.StateHash {
				cur.StateHash, cur.Sample, cur.Pending = hash, &sample, true
			}
		}
		s.Watches[w.ID] = cur
		return true
	})
}

func (d *Domain) drop(ctx context.Context, id string) error {
	return d.update(ctx, func(s *State) bool {
		_, ok := s.Watches[id]
		delete(s.Watches, id)
		return ok
	})
}
