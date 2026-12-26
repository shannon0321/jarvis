package causality

import (
	"cmp"

	"github.com/shannon0321/jarvis/server/internal/hookwire"
)

// Join keeps the first root and takes the strongest generation and weakest
// trust. The zero context is the identity of this ordered join.
func Join(cur, in hookwire.CausalContext) hookwire.CausalContext {
	trust := cmp.Or(cur.Trust, in.Trust)
	if in.Trust != "" && trustLevel(in.Trust) < trustLevel(trust) {
		trust = in.Trust
	}
	return hookwire.CausalContext{
		RootID: cmp.Or(cur.RootID, in.RootID), DispatchGen: max(cur.DispatchGen, in.DispatchGen), Trust: trust,
	}
}

func trustLevel(trust hookwire.Trust) int {
	switch trust {
	case hookwire.TrustOwner:
		return 2
	case hookwire.TrustInternal, "":
		return 1
	default:
		return 0
	}
}

func InternalChild(c hookwire.CausalContext) hookwire.CausalContext {
	return Join(c, hookwire.CausalContext{Trust: hookwire.TrustInternal})
}

// CanDispatchWork admits only the first rule-generated hop.
func CanDispatchWork(c hookwire.CausalContext) bool { return c.DispatchGen == 0 && c.Trust != "" }

// RuleWork stamps a lineage for a rule's effect at admission.
func RuleWork(c hookwire.CausalContext) (hookwire.CausalContext, bool) {
	if !CanDispatchWork(c) {
		return hookwire.CausalContext{}, false
	}
	c.DispatchGen = 1
	return c, true
}
