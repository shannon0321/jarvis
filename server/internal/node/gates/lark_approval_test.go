package gates

import (
	"context"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Every ex write is confirmed: followed ones by their calls, the rest whole through olWriteRe.
func TestGatedWriteInComplexCommands(t *testing.T) {
	t.Parallel()
	gate := New(Dependencies{})
	config := proto.AssistantLark{Gates: []proto.CommandGate{{Command: "ex", Script: "example/scripts/ex.sh"}}}
	for cmd, want := range map[string]bool{
		`for i in 1 2; do ex POST /messages/$i/recall; done`:               true,
		`X=$(date); ex post /conversations/1/messages "{\"text\":\"$X\"}"`: true,
		`bash ~/.claude/skills/example/scripts/ex.sh DELETE /x`:            true,
		`M=POST; ex "$M" /x`:                         true,
		`for i in 1 2; do ex GET /messages/$i; done`: false,
		`echo hello`:                                 false,
		`cat tool.go | grep "ex POST"`:               false,
	} {
		v := ClassifyLark(cmd, config.Gates, "", nil)
		_, write := gate.gateWrite(config.Gates, cmd)
		got := v.Other && write // followed or not, a write is confirmed
		for _, c := range v.Calls {
			if !v.Other && LarkDecision(config, c) == "confirm" {
				got = true
			}
		}
		if got != want {
			t.Errorf("%s: write caught %v, want %v (other %v)", cmd, got, want, v.Other)
		}
	}
}

func TestIsAssignmentMatchesShellNames(t *testing.T) {
	t.Parallel()
	for w, want := range map[string]bool{
		"A=1": true, "_x=": true, "a_B9=v=w": true, "Z9=": true,
		"=1": false, "9A=1": false, "A-B=1": false, "A": false, "é=1": false, "A B=1": false,
	} {
		if got := IsAssignment(w); got != want {
			t.Errorf("IsAssignment(%q) = %v, want %v", w, got, want)
		}
	}
}

// larkRig is CheckLark with its node facts faked: one gate, ex, whose credentials are at the proxy; lark-cli reports
// docs +fetch as a read and message sends as writes; the phone declines every card it is shown.
type larkRig struct {
	gate   *Gate
	cards  []proto.Interaction
	grants []GateGrant
	full   bool // the proxy holds as many grants as it keeps
	allow  bool // the phone approves cards
}

func (r *larkRig) Attach()             {}
func (r *larkRig) InSpace(string) bool { return false }
func (r *larkRig) Grant(_ string, grants []GateGrant) bool {
	if r.full {
		return false
	}
	r.grants = append(r.grants, grants...)
	return true
}
func (r *larkRig) Has(string, string) bool { return false }
func (r *larkRig) Remember(string, string) {}

func newLarkRig(bypass bool) *larkRig {
	r := &larkRig{}
	cfg := proto.AssistantLark{CLI: &proto.LarkCLI{}, Gates: []proto.CommandGate{{
		Command: "ex", Script: "example/scripts/ex.sh", Title: "Example", BaseEnv: "EXAMPLE_BASE",
		Env:    map[string]string{"EXAMPLE_BASE": "https://api.example.test"},
		Auth:   &proto.GateAuth{Header: "Authorization", Value: "Bearer ${EXAMPLE_TOKEN}"},
		Secret: []string{"EXAMPLE_TOKEN"},
		Rules:  []proto.LarkRule{{Method: "GET", Path: "**", Action: "allow"}, {Method: "*", Path: "**", Action: "confirm"}},
	}}}
	risk := func(words []string) string {
		switch strings.Join(words, " ") {
		case "docs +fetch":
			return "read"
		case "im +messages-send", "im +messages-reply":
			return "write"
		}
		return ""
	}
	r.gate = New(Dependencies{LarkPolicy: LarkDependencies{
		Config:           func(context.Context) proto.AssistantLark { return cfg },
		Risk:             func(proto.AssistantLark) Risk { return risk },
		RetiredInbox:     func(string) bool { return false },
		IsAssistant:      func(string) bool { return true },
		MayBypass:        func(string) bool { return bypass },
		CanDetach:        func(string) bool { return false },
		NewInteractionID: func() string { return "ix_test" },
		Ask: func(_ context.Context, ix proto.Interaction) (proto.Resolution, bool, error) {
			r.cards = append(r.cards, ix)
			allow := r.allow
			return proto.Resolution{Allow: &allow}, true, nil
		},
		Always: r, Proxy: r,
	}})
	return r
}

func (r *larkRig) check(command string) (string, string) {
	decision, reason, err := r.gate.CheckLark(context.Background(), "s1", "/tmp", command, proto.Interaction{SessionID: "s1"})
	if err != nil {
		return "error", err.Error()
	}
	return decision, reason
}

// A confirmed call the proxy has no room to grant is not run: the phone said yes, but the gate refuses rather than
// drop another confirmed grant, and says why.
func TestLarkConfirmedCallRefusedWhenGrantsAreFull(t *testing.T) {
	r := newLarkRig(false)
	r.allow, r.full = true, true
	decision, reason := r.check(`ex POST /messages/1/recall`)
	if decision != "deny" || reason != grantsFull || len(r.cards) != 1 {
		t.Fatalf("decision %q (%s) after %d cards, want the grants-full refusal after the card", decision, reason, len(r.cards))
	}
	r.full = false
	if decision, _ := r.check(`ex POST /messages/1/recall`); decision != "allow" || len(r.grants) != 1 {
		t.Fatalf("with room: decision %q, grants %+v", decision, r.grants)
	}
}
