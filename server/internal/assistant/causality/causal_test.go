package causality

import (
	"encoding/json"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/hookwire"
)

func TestJoinIsAnOrderedMonoid(t *testing.T) {
	identity := hookwire.CausalContext{}
	owner := hookwire.CausalContext{RootID: "own:first", Trust: hookwire.TrustOwner}
	internal := hookwire.CausalContext{RootID: "sys:second", DispatchGen: 1, Trust: hookwire.TrustInternal}
	external := hookwire.CausalContext{RootID: "demo", Trust: hookwire.TrustExternalUntrusted}
	basis := []hookwire.CausalContext{identity, owner, internal, external}
	for _, a := range basis {
		if Join(identity, a) != a || Join(a, identity) != a || Join(a, a) != a {
			t.Fatalf("identity or idempotence failed for %+v", a)
		}
		for _, b := range basis {
			for _, c := range basis {
				if Join(Join(a, b), c) != Join(a, Join(b, c)) {
					t.Fatalf("associativity failed for %+v %+v %+v", a, b, c)
				}
			}
		}
	}
	want := hookwire.CausalContext{RootID: owner.RootID, DispatchGen: 1, Trust: hookwire.TrustExternalUntrusted}
	if got := Join(owner, Join(internal, external)); got != want || InternalChild(got) != want {
		t.Fatalf("mixed lineage = %+v, want %+v", got, want)
	}
}

func TestTaintFenceMatrix(t *testing.T) {
	for _, tc := range []struct {
		name, args      string
		mutates, fenced bool
	}{
		{"", "{}", true, true},   // an untagged broker or mutating extension
		{"", "{}", false, false}, // an owner-declared read-only broker
		{"machine_exec", "{}", false, true},
		{"machine_redeploy", "{}", false, true},
		{"channel_send", "{}", false, true},
		{"persona_settings", `{"action":"get"}`, true, false},
		{"persona_settings", `{"action":"list"}`, true, false},
		{"persona_settings", `{"action":"describe"}`, true, false},
		{"persona_settings", `{"action":"set"}`, false, true},
		{"persona_settings", `{"action":"add"}`, false, true},
		{"persona_settings", `{"action":"remove"}`, false, true},
		{"persona_settings", `{"action":"revert"}`, false, true},
		{"persona_settings", `{"action":"import"}`, false, true},
		{"persona_settings", `{}`, false, true},
		{"knowledge_read", "{}", false, false},
		{"persona_call", "{}", true, false},
		{"task_plan", "{}", true, false},
		{"agent_send", "{}", true, false},
		{"a2a_create", "{}", true, false},
		{"a2a_send", "{}", true, false},
	} {
		for _, reach := range []bool{true, false} {
			want := hookwire.Pass
			if tc.fenced {
				want = hookwire.Deny
				if reach {
					want = hookwire.AskOwner
				}
			}
			for _, trust := range []hookwire.Trust{hookwire.TrustExternalUntrusted, hookwire.TrustInternal, hookwire.TrustOwner} {
				expected := want
				if trust != hookwire.TrustExternalUntrusted {
					expected = hookwire.Pass
				}
				if got := Fence(hookwire.CausalContext{Trust: trust}, tc.name, json.RawMessage(tc.args), tc.mutates, reach); got != expected {
					t.Fatalf("%q %s, reach=%t trust=%s: got %s want %s", tc.name, tc.args, reach, trust, got, expected)
				}
			}
		}
	}
}
