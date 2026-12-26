package causality

import (
	"context"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
)

type Store interface {
	CausalState(context.Context, string, string) (db.CausalState, error)
	UpdateCausalState(context.Context, string, string, time.Time, func(db.CausalState) db.CausalState) error
}

var _ Store = (*db.DB)(nil)

type Dependencies struct {
	Store func() Store
	Clock func() time.Time
}

type Domain struct{ deps Dependencies }

func New(deps Dependencies) *Domain { return &Domain{deps: deps} }

func (d *Domain) ForToolCall(ctx context.Context, machine, session string) (hookwire.CausalContext, error) {
	return d.ForRuleDispatch(ctx, machine, session)
}

// ForRuleDispatch preserves the last lineage for end-triggered observations.
// A session whose lineage is unknown is observation-only.
func (d *Domain) ForRuleDispatch(ctx context.Context, machine, session string) (hookwire.CausalContext, error) {
	if st := d.deps.Store(); st != nil && machine != "" && session != "" {
		s, err := st.CausalState(ctx, machine, session)
		if err != nil || s.Trust != "" {
			return s.CausalContext, err
		}
	}
	return unknown(), nil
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

func (d *Domain) Admit(ctx context.Context, machine, session, input string, cause hookwire.CausalContext) error {
	return d.update(ctx, machine, session, func(cur db.CausalState) db.CausalState {
		if cur.Active {
			cur.CausalContext = Join(cur.CausalContext, cause)
			return cur
		}
		if cur.SourceEvent == input && cur.Trust != "" {
			return cur // retry of the input that already opened this turn
		}
		return db.CausalState{CausalContext: cause, SourceEvent: input, Active: true}
	})
}

// Start binds an admitted input to the runtime's boundary. A start without a
// known input may be a reconnect or a continuation of the last turn.
func (d *Domain) Start(ctx context.Context, machine, session, turn string) error {
	return d.update(ctx, machine, session, func(cur db.CausalState) db.CausalState {
		if cur.Trust == "" {
			cur.CausalContext = unknown()
		}
		if turn != "" && cur.TurnID == turn && !cur.Active {
			return cur
		}
		if turn != "" {
			cur.TurnID = turn
		} else if cur.TurnID == "" {
			cur.TurnID = "working"
		}
		cur.Active = true
		return cur
	})
}

// End closes only its own native turn, or the current turn on a legacy idle
// edge. It keeps the lineage for late tools and continuations.
func (d *Domain) End(ctx context.Context, machine, session, turn string) error {
	return d.update(ctx, machine, session, func(cur db.CausalState) db.CausalState {
		if cur.TurnID != "" && (turn == "" || cur.TurnID == "working" || cur.TurnID == turn) {
			cur.Active = false
		}
		return cur
	})
}

func (d *Domain) update(ctx context.Context, machine, session string, next func(db.CausalState) db.CausalState) error {
	if st := d.deps.Store(); st != nil && machine != "" && session != "" {
		return st.UpdateCausalState(ctx, machine, session, d.deps.Clock(), next)
	}
	return nil
}
