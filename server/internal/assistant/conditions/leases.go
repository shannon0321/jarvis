package conditions

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const maxLifetime = 7 * 24 * time.Hour
const maxResourceKeyBytes = 512

func ValidateResource(r assistantwire.ResourceRequest) error {
	if strings.TrimSpace(r.Key) == "" || len(r.Key) > maxResourceKeyBytes {
		return fmt.Errorf("resource key must contain between 1 and %d bytes", maxResourceKeyBytes)
	}
	if r.Mode != "shared" && r.Mode != "exclusive" {
		return errors.New("resource mode must be shared or exclusive")
	}
	return nil
}

func (d *Domain) Acquire(ctx context.Context, owner Ref, r assistantwire.ResourceRequest, ttl, wait time.Duration) (Lease, error) {
	if err := ValidateResource(r); err != nil {
		return Lease{}, err
	}
	if ttl < time.Second || ttl > maxLifetime || wait < time.Second || wait > maxLifetime {
		return Lease{}, errors.New("lease TTL and wait must be between one second and seven days")
	}
	now := d.d.Clock.Now().UTC()
	l := Lease{LeaseSummary: assistantwire.LeaseSummary{
		ID: "lease_" + secret(), Key: r.Key, Mode: r.Mode, State: waiting, SessionID: owner.Session, TodoID: owner.Todo,
	}, Owner: owner, TTL: ttl}
	var refused error
	err := d.update(ctx, func(s *State) bool {
		if i := slices.IndexFunc(s.Leases, func(old Lease) bool {
			return old.Key == r.Key && old.Owner == owner && (old.State == waiting || now.Before(old.ExpiresAt))
		}); i >= 0 {
			l = s.Leases[i]
			if l.Mode != r.Mode {
				refused = errors.New("release the existing lease before changing its mode")
			}
			return false
		}
		if len(s.Leases) >= 2048 || len(s.Watches) >= 2048 {
			refused = errors.New("resource lease limit reached")
			return false
		}
		s.Leases = append(s.Leases, l)
		advance(s, now, nil)
		l = s.Leases[len(s.Leases)-1]
		if l.State == waiting {
			l.Wait = "watch_" + secret()
			s.Leases[len(s.Leases)-1] = l
			s.Watches[l.Wait] = Watch{
				WatchSummary: assistantwire.WatchSummary{ID: l.Wait, Kind: "event", State: waiting, Deadline: now.Add(wait)},
				Owner:        owner, Probe: Probe{ConditionProbe: proto.ConditionProbe{Kind: "lease"}, Subject: "lease_id", Target: l.ID},
			}
		}
		return true
	})
	if err != nil || refused != nil {
		return Lease{}, errors.Join(err, refused)
	}
	if l.State == waiting {
		d.Signal()
	}
	d.d.Host.Refresh(ctx)
	return l, nil
}

func (d *Domain) Renew(ctx context.Context, owner Ref, id string) (Lease, error) {
	now := d.d.Clock.Now().UTC()
	var out Lease
	err := d.update(ctx, func(s *State) bool {
		for i, l := range s.Leases {
			if l.ID == id && l.Owner == owner && l.State == held && now.Before(l.ExpiresAt) {
				l.ExpiresAt = now.Add(l.TTL)
				s.Leases[i], out = l, l
				return true
			}
		}
		return false
	})
	if err == nil && out.ID == "" {
		err = ErrNotFound
	}
	if err == nil {
		d.d.Host.Refresh(ctx)
	}
	return out, err
}

func (d *Domain) Release(ctx context.Context, owner Ref, id string) error {
	now := d.d.Clock.Now()
	found := false
	err := d.update(ctx, func(s *State) bool {
		i := slices.IndexFunc(s.Leases, func(l Lease) bool { return l.ID == id && l.Owner == owner })
		if i < 0 {
			return false
		}
		found = true
		finishLeaseWatch(s, s.Leases[i], canceled)
		s.Leases = slices.Delete(s.Leases, i, i+1)
		advance(s, now, nil)
		return true
	})
	if err != nil {
		return err
	}
	if !found {
		return ErrNotFound
	}
	d.Signal()
	d.d.Host.Refresh(ctx)
	return nil
}

func (d *Domain) sweepLeases(ctx context.Context, now time.Time) error {
	state, err := d.snapshot(ctx)
	if err != nil {
		return err
	}
	dead := make(map[Ref]bool)
	for _, l := range state.Leases {
		if _, checked := dead[l.Owner]; !checked {
			dead[l.Owner] = !d.d.Host.Alive(ctx, l.Owner) || d.ownerFailed(ctx, l.Owner, now)
		}
	}
	changed := false
	err = d.update(ctx, func(s *State) bool {
		changed = advance(s, now, dead)
		return changed
	})
	if err == nil && changed {
		d.d.Host.Refresh(ctx)
	}
	return err
}

// ownerFailed: owner's latest turn ended in an error no automatic retry takes up at least OwnerFailureGrace ago. A
// crashed owner then releases its leases to the next waiter instead of holding them until their TTL; a turn resumed
// within the grace keeps them.
func (d *Domain) ownerFailed(ctx context.Context, owner Ref, now time.Time) bool {
	at, failed := d.d.Host.Failed(ctx, owner)
	return failed && !now.Before(at.Add(OwnerFailureGrace))
}

func advance(s *State, now time.Time, dead map[Ref]bool) bool {
	updated := false
	s.Leases = slices.DeleteFunc(s.Leases, func(l Lease) bool {
		w := s.Watches[l.Wait]
		switch {
		case dead[l.Owner]:
			finishLeaseWatch(s, l, canceled)
		case l.State == held && now.Before(l.ExpiresAt):
			return false
		case l.State == waiting && (w.ID == "" || now.Before(w.Deadline)):
			return false
		default:
			finishLeaseWatch(s, l, expired)
		}
		updated = true
		return true
	})
	heldByKey := make(map[string]string)
	for _, l := range s.Leases {
		if l.State == held {
			heldByKey[l.Key] = l.Mode
		}
	}
	queued := make(map[string]bool)
	for i, l := range s.Leases {
		if l.State != waiting {
			continue
		}
		mode := heldByKey[l.Key]
		if queued[l.Key] || mode == "exclusive" || mode == "shared" && l.Mode == "exclusive" {
			queued[l.Key] = true
			continue
		}
		l.State, l.Fence, l.ExpiresAt = held, s.nextFence(), now.Add(l.TTL)
		finishLeaseWatch(s, l, matched)
		s.Leases[i], heldByKey[l.Key] = l, l.Mode
		updated = true
	}
	return updated
}

func (s *State) nextFence() uint64 {
	s.Fence++
	return s.Fence
}

func finishLeaseWatch(s *State, l Lease, outcome string) {
	w, exists := s.Watches[l.Wait]
	if !exists {
		return
	}
	if w.State != waiting {
		// Release or expiry revokes a grant that has not reached its holder yet.
		delete(s.Watches, l.Wait)
		return
	}
	complete(&w, outcome)
	w.StateHash = leaseHash(l, outcome)
	s.Watches[l.Wait] = w
}

func leaseHash(l Lease, outcome string) string {
	value := l.ID
	if outcome == matched {
		value = fmt.Sprintf("%s:%d", l.ID, l.Fence)
	}
	return fingerprint(proto.ConditionSample{State: outcome, Matched: outcome == matched, Value: value})
}

// Older stores hashed only the lease ID. Those grants never changed fence or owner in place.
func (s State) pinLegacyGrants() {
	for _, l := range s.Leases {
		w, ok := s.Watches[l.Wait]
		if !ok || w.State != matched || w.Owner != l.Owner || w.Probe.Target != l.ID {
			continue
		}
		if w.StateHash == fingerprint(proto.ConditionSample{State: matched, Matched: true, Value: l.ID}) {
			w.StateHash = leaseHash(l, matched)
			s.Watches[l.Wait] = w
		}
	}
}

// A lease watch represents a queue position or one specific grant, never a later holder.
func (s State) watchedLease(w Watch, now time.Time) *Lease {
	for i := range s.Leases {
		l := &s.Leases[i]
		if l.ID != w.Probe.Target || l.Wait != w.ID || l.Owner != w.Owner {
			continue
		}
		if w.State == waiting && l.State == waiting ||
			w.State == matched && l.State == held && now.Before(l.ExpiresAt) && w.StateHash == leaseHash(*l, matched) {
			return l
		}
		return nil
	}
	return nil
}

// Transfer a queue position with its watch. A pending grant needs a new fence for its new holder.
func (s *State) moveLease(w *Watch, owner Ref, now time.Time) {
	l := s.watchedLease(*w, now)
	if l == nil {
		return
	}
	l.Owner, l.SessionID = owner, owner.Session
	if l.State == held {
		l.Fence = s.nextFence()
		w.StateHash = leaseHash(*l, matched)
	}
}

func (d *Domain) Leases(ctx context.Context, key, todo string) []assistantwire.LeaseSummary {
	state, err := d.snapshot(ctx)
	if err != nil {
		return nil
	}
	now := d.d.Clock.Now()
	show := make(map[string]bool)
	for _, l := range state.Leases {
		if l.TodoID == todo {
			show[l.Key] = true
		}
	}
	var out []assistantwire.LeaseSummary
	eachLease(state.Leases, now, func(l assistantwire.LeaseSummary) {
		if (key == "" || l.Key == key) && (todo == "" || show[l.Key]) {
			out = append(out, l)
		}
	})
	return out
}

func eachLease(leases []Lease, now time.Time, visit func(assistantwire.LeaseSummary)) {
	positions := make(map[string]int)
	for _, l := range leases {
		if l.State == held && !now.Before(l.ExpiresAt) {
			continue
		}
		if l.State == waiting {
			positions[l.Key]++
			l.Position = positions[l.Key]
		}
		visit(l.LeaseSummary)
	}
}

func (d *Domain) leaseSample(ctx context.Context, w Watch) (proto.ConditionSample, error) {
	state, err := d.snapshot(ctx)
	if err != nil {
		return proto.ConditionSample{}, err
	}
	status := "released"
	for _, l := range state.Leases {
		if l.ID == w.Probe.ID {
			status = l.State
			break
		}
	}
	return proto.ConditionSample{State: status, Matched: status == w.Probe.Target}, nil
}

// ValidateResources checks the byte limit and key uniqueness after the task_plan
// schema checks the resource fields and their character limits.
func ValidateResources(resources []assistantwire.ResourceRequest) error {
	var problems []error
	seen := make(map[string]bool)
	for i, request := range resources {
		key := request.Key
		// The schema already reports keys over the character limit.
		if len(key) > maxResourceKeyBytes && utf8.RuneCountInString(key) <= maxResourceKeyBytes {
			problems = append(problems, fmt.Errorf("resources[%d].key: should be at most %d UTF-8 bytes", i+1, maxResourceKeyBytes))
		}
		if seen[key] {
			problems = append(problems, fmt.Errorf("resources[%d]: a resource key may be declared only once", i+1))
		}
		seen[key] = true
	}
	return errors.Join(problems...)
}
