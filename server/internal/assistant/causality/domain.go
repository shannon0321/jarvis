package causality

import (
	"context"
	"maps"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
)

type Store interface {
	CausalState(context.Context, string, string) (managerstore.CausalState, error)
	UpdateCausalState(context.Context, string, string, time.Time, func(managerstore.CausalState) managerstore.CausalState) error
	A2AOpeningCausal(context.Context, string, string, string) (*managerstore.CausalLineage, error)
}

var _ Store = (*managerstore.Store)(nil)

type Dependencies struct {
	Store func() Store
	Clock func() time.Time
}

type Domain struct{ deps Dependencies }

func New(deps Dependencies) *Domain { return &Domain{deps: deps} }

func FromLineage(c managerstore.CausalLineage) hookwire.CausalContext {
	return hookwire.CausalContext{RootID: c.RootID, DispatchGen: c.DispatchGen, Trust: hookwire.Trust(c.Trust)}
}

func toLineage(c hookwire.CausalContext) managerstore.CausalLineage {
	return managerstore.CausalLineage{RootID: c.RootID, DispatchGen: c.DispatchGen, Trust: string(c.Trust)}
}

func FromContext(ctx context.Context) hookwire.CausalContext {
	return FromLineage(managerstore.CausalFrom(ctx))
}

func WithContext(ctx context.Context, c hookwire.CausalContext) context.Context {
	return managerstore.WithCausal(ctx, toLineage(c))
}

func (d *Domain) ForToolCall(ctx context.Context, machine, session string) (hookwire.CausalContext, error) {
	return d.ForRuleDispatch(ctx, machine, session)
}

// ForRuleDispatch preserves the last lineage for end-triggered observations.
// A session whose lineage is unknown is observation-only.
func (d *Domain) ForRuleDispatch(ctx context.Context, machine, session string) (hookwire.CausalContext, error) {
	if st := d.deps.Store(); st != nil && machine != "" && session != "" {
		s, err := st.CausalState(ctx, machine, session)
		if err != nil || s.Trust != "" {
			return FromLineage(s.CausalLineage), err
		}
	}
	return unknown(), nil
}

// ForA2AOpening gives reserved legacy launches observation-only lineage.
func (d *Domain) ForA2AOpening(ctx context.Context, id, machine, session string) (hookwire.CausalContext, error) {
	if st := d.deps.Store(); st != nil {
		c, err := st.A2AOpeningCausal(ctx, id, machine, session)
		if err != nil || c == nil {
			return hookwire.CausalContext{}, err
		}
		if c.Trust == "" {
			legacy := unknown()
			legacy.RootID = c.RootID
			return legacy, nil
		}
		return FromLineage(*c), nil
	}
	return hookwire.CausalContext{}, nil
}

// AdmitRuleWork reads the triggering session and stamps an admitted effect.
func (d *Domain) AdmitRuleWork(ctx context.Context, machine, session string) (hookwire.CausalContext, bool, error) {
	cause, err := d.ForRuleDispatch(ctx, machine, session)
	if err != nil {
		return hookwire.CausalContext{}, false, err
	}
	work, ok := RuleWork(cause)
	return work, ok, nil
}

func unknown() hookwire.CausalContext {
	return hookwire.CausalContext{DispatchGen: 1, Trust: hookwire.TrustInternal}
}

func pendingOwners(cur managerstore.CausalState) map[string]string {
	if cur.Opening == nil {
		return nil
	}
	return cur.Opening.OwnerRoots
}

func (d *Domain) Admit(ctx context.Context, machine, session, input string, cause hookwire.CausalContext) error {
	return d.update(ctx, machine, session, func(cur managerstore.CausalState) managerstore.CausalState {
		if cause.Trust == hookwire.TrustOwner && cur.Trust == string(hookwire.TrustExternalUntrusted) && cur.SourceEvent != input {
			// The previous turn keeps its authority until delivery is confirmed.
			owners := map[string]string{input: cause.RootID}
			maps.Copy(owners, pendingOwners(cur))
			cur.Opening = &managerstore.CausalOpening{OwnerRoots: owners}
			return cur
		}
		if cur.Active || len(pendingOwners(cur)) > 0 {
			cur.CausalLineage = toLineage(Join(FromLineage(cur.CausalLineage), cause))
			return keepOpening(cur)
		}
		if cur.SourceEvent == input && cur.Trust != "" {
			return cur // retry of the input that already opened this turn
		}
		return managerstore.CausalState{CausalLineage: toLineage(cause), TurnID: cur.TurnID, SourceEvent: input, Active: true,
			Opening: &managerstore.CausalOpening{InputID: input, Previous: cur.CausalLineage, PreviousEvent: cur.SourceEvent}}
	})
}

// keepOpening retains the predecessor turn ID and releases rollback authority
// once execution may have started or another admission has joined.
func keepOpening(cur managerstore.CausalState) managerstore.CausalState {
	if cur.Opening != nil && cur.Opening.InputID != "" {
		cur.Opening = &managerstore.CausalOpening{}
	}
	return cur
}

// SettleInput can undo only the solitary, unstarted admission for this input.
func (d *Domain) SettleInput(ctx context.Context, machine, session, input string, mayHaveDelivered bool) error {
	if input == "" {
		return nil
	}
	return d.update(ctx, machine, session, func(cur managerstore.CausalState) managerstore.CausalState {
		if owners := pendingOwners(cur); owners[input] != "" {
			if mayHaveDelivered {
				cur.CausalLineage = managerstore.CausalLineage{RootID: owners[input], Trust: string(hookwire.TrustOwner)}
				cur.SourceEvent, cur.Active = input, true
			}
			cur.Opening = nil
			if len(owners) > 1 {
				next := maps.Clone(owners)
				delete(next, input)
				cur.Opening = &managerstore.CausalOpening{OwnerRoots: next}
			}
			return cur
		}
		if cur.Opening == nil || cur.Opening.InputID != input {
			return cur
		}
		if mayHaveDelivered {
			return keepOpening(cur)
		}
		return managerstore.CausalState{CausalLineage: cur.Opening.Previous, TurnID: cur.TurnID, SourceEvent: cur.Opening.PreviousEvent}
	})
}

// Start binds an admitted input to the runtime's boundary. A start without a
// known input may be a reconnect or a continuation of the last turn.
func (d *Domain) Start(ctx context.Context, machine, session, turn string) error {
	return d.update(ctx, machine, session, func(cur managerstore.CausalState) managerstore.CausalState {
		if cur.Trust == "" {
			cur.CausalLineage = toLineage(unknown())
		}
		if turn != "" && cur.TurnID == turn && (!cur.Active || cur.Opening != nil) {
			return cur
		}
		if turn == "" && cur.Opening != nil {
			if len(pendingOwners(cur)) > 0 {
				return cur // An uncorrelated working observation is not delivery.
			}
			return keepOpening(cur)
		}
		if turn != "" {
			cur.TurnID = turn
		} else if !cur.Active || cur.TurnID == "" {
			cur.TurnID = "working"
		}
		cur.Active = true
		if len(pendingOwners(cur)) == 0 {
			cur.Opening = nil
		}
		return cur
	})
}

// End closes only its own native turn, or the current turn on a legacy idle
// edge. It keeps the lineage for late tools and continuations.
func (d *Domain) End(ctx context.Context, machine, session, turn string) error {
	return d.update(ctx, machine, session, func(cur managerstore.CausalState) managerstore.CausalState {
		if !cur.Active {
			return cur
		}
		if turn != "" {
			if cur.Opening != nil && cur.TurnID == turn ||
				cur.Opening == nil && cur.TurnID != "" && cur.TurnID != "working" && cur.TurnID != turn {
				return cur
			}
			cur.TurnID = turn
		}
		cur.Active = false
		if len(pendingOwners(cur)) == 0 {
			cur.Opening = nil
		}
		return cur
	})
}

func (d *Domain) update(ctx context.Context, machine, session string, next func(managerstore.CausalState) managerstore.CausalState) error {
	if st := d.deps.Store(); st != nil && machine != "" && session != "" {
		return st.UpdateCausalState(ctx, machine, session, d.deps.Clock(), next)
	}
	return nil
}
