package effectgate

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

type grants map[string]bool // action -> covered

func (g grants) Covers(_ context.Context, machine, cwd, action string) bool {
	return machine == "box" && cwd == "/work/app" && g[action]
}

func TestAdmitRefusesAMixedTaskWithTheSplitShape(t *testing.T) {
	t.Parallel()
	g := New(Dependencies{Grants: grants{}})
	// "Verify the checkout flow on staging, then merge both changes if it passes": a verify task that declares merge.
	task := Task{Machine: "box", Cwd: "/work/app", Phase: PhaseVerify, Effects: []string{Merge}}
	err := g.Admit(t.Context(), task)
	if err == nil {
		t.Fatal("mixed task admitted")
	}
	for _, want := range []string{"makes merge wait on the outcome of a check", `phase "verify"`, `phase "effect"`, "after", "require_accepted_after", `"after": ["#1"]`} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal lacks %q: %s", want, err)
		}
	}
	golden(t, "effect_split.mixed", err.Error())

	verify := Task{Machine: "box", Cwd: "/work/app", Phase: PhaseVerify}
	effect := Task{Machine: "box", Cwd: "/work/app", Phase: PhaseEffect, Effects: []string{Merge}, After: []string{"#1"}, Gated: true}
	if err := g.Admit(t.Context(), verify); err != nil {
		t.Fatalf("verify piece: %v", err)
	}
	inspect := verify
	if err := g.Admit(t.Context(), inspect); err != nil {
		t.Fatalf("a read-only verify piece: %v", err)
	}
	if err := g.Admit(t.Context(), effect); err != nil {
		t.Fatalf("effect piece: %v", err)
	}
	if err := New(Dependencies{Grants: grants{Merge: true}}).Admit(t.Context(), task); err != nil {
		t.Fatalf("an owner's standing authorization for merge does not admit the combined task: %v", err)
	}
	elsewhere := task
	elsewhere.Cwd = "/work/other"
	if err := New(Dependencies{Grants: grants{Merge: true}}).Admit(t.Context(), elsewhere); err == nil {
		t.Fatal("a grant for another directory admitted the combined task")
	}
	both := task
	both.Effects = []string{DeployProduction, Merge}
	if err := New(Dependencies{Grants: grants{Merge: true}}).Admit(t.Context(), both); err == nil || !strings.Contains(err.Error(), "makes deploy-production, merge wait") {
		t.Fatalf("a grant for one of two declared effects admitted the combined task: %v", err)
	}
}

func TestAdmitHoldsEachPhaseToItsShape(t *testing.T) {
	t.Parallel()
	g := New(Dependencies{})
	for _, c := range []struct {
		name string
		task Task
		kind string
	}{
		{"effect without after", Task{Phase: PhaseEffect, Effects: []string{Merge}, Gated: true}, "An effect task needs after"},
		{"effect after an unaccepted task, ungated", Task{Phase: PhaseEffect, Effects: []string{Merge}, After: []string{"todo_a"}}, "An effect task needs after"},
		{"verify with effects", Task{Phase: PhaseVerify, Effects: []string{Merge}}, "wait on the outcome of a check"},
	} {
		err := g.Admit(t.Context(), c.task)
		if proto.WorkRefusalCode(err) != proto.WorkErrorInvalidArguments {
			t.Errorf("%s: dispatch refusal code = %q", c.name, proto.WorkRefusalCode(err))
		}
		if err == nil || !strings.Contains(err.Error(), c.kind) || !strings.Contains(err.Error(), "require_accepted_after") {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	for _, ok := range []Task{
		{},                         // an investigation that declares no effect
		{Effects: []string{Merge}}, // "Merge PR #12": asked as it is, on no check of its own
		{Effects: []string{Push, DeployProduction}},
		// A verify task that declares no effect is never refused, whatever its words say: the command boundary holds it to checking.
		{Phase: PhaseVerify},
		{Phase: PhaseVerify},
		// An effect task alone, after a verify task review accepted already: no gated root needed.
		{Phase: PhaseEffect, Effects: []string{Merge}, After: []string{"todo_a"}, Accepted: true},
	} {
		if err := g.Admit(t.Context(), ok); err != nil {
			t.Errorf("%+v refused: %v", ok, err)
		}
	}
}

type assignments map[string]Assignment

func (a assignments) Assignment(_ context.Context, machine, session string) (Assignment, bool) {
	got, ok := a[machine+"/"+session]
	return got, ok
}

func TestDecideAllowsOnlyAnAcceptedEffectPiece(t *testing.T) {
	t.Parallel()
	work := assignments{
		"box/effect-clear":   {TodoID: "todo_b", Supervised: true, Phase: PhaseEffect, Cwd: "/work/app"},
		"box/effect-waiting": {TodoID: "todo_b", Supervised: true, Phase: PhaseEffect, Blockers: []string{"todo_a"}, Cwd: "/work/app"},
		"box/verify":         {TodoID: "todo_a", Supervised: true, Phase: PhaseVerify, Cwd: "/work/app"},
		"box/unplanned":      {TodoID: "todo_c", Supervised: true, Cwd: "/work/app"},
		"box/owner":          {TodoID: "todo_d", Cwd: "/work/app"},
	}
	g := New(Dependencies{Assignments: work, Grants: grants{}})
	for session, want := range map[string]string{
		"effect-clear": "", "effect-waiting": "todo_a must be accepted by review first",
		"verify": `effect task (phase "effect")`, "unplanned": `effect task (phase "effect")`, "owner": "", "nobody": "",
	} {
		v := g.Decide(t.Context(), Check{Machine: "box", Session: session, Action: Merge})
		if v.Allow != (want == "") || !strings.Contains(v.Reason, want) || v.Broker != nil {
			t.Errorf("%s: %+v, want %q", session, v, want)
		}
	}
	golden(t, "effect_refused.waiting", g.Decide(t.Context(), Check{Machine: "box", Session: "effect-waiting", Action: Merge}).Reason)
	covered := New(Dependencies{Assignments: work, Grants: grants{Merge: true}})
	if v := covered.Decide(t.Context(), Check{Machine: "box", Session: "verify", Action: Merge}); !v.Allow {
		t.Fatalf("an owner's standing authorization did not allow the command: %+v", v)
	}
	if v := covered.Decide(t.Context(), Check{Machine: "box", Session: "verify", Action: Push}); v.Allow {
		t.Fatal("a merge grant allowed a push")
	}
}

func TestGrantCoversNeedsReversibleForProductionDeploys(t *testing.T) {
	t.Parallel()
	if !GrantCovers([]string{Merge}, false, Merge) || GrantCovers([]string{Push}, true, Merge) ||
		GrantCovers([]string{DeployProduction}, false, DeployProduction) || !GrantCovers([]string{DeployProduction}, true, DeployProduction) {
		t.Fatal("grant coverage")
	}
}

func TestTaskAllowsOnlyWhatItDeclared(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		effects  []string
		readonly bool
		action   string
		allows   bool
	}{
		{[]string{Merge}, false, Merge, true},
		{[]string{Merge}, false, Push, false},                  // not declared: the owner's
		{nil, false, Merge, false},                             // declared nothing (planned before effects, or never planned)
		{nil, false, Edit, true},                               // its own work
		{[]string{Merge}, true, Merge, false},                  // read-only takes nothing
		{[]string{Merge}, true, Read, false},                   // nor reads under a grant
		{[]string{"merge-later"}, false, "merge-later", false}, // no action of the vocabulary
	} {
		if got := TaskAllows(c.effects, c.readonly, c.action); got != c.allows {
			t.Errorf("%v readonly=%t %s: %t", c.effects, c.readonly, c.action, got)
		}
	}
}

// golden pins a rendered prompt in the assistant's prompt goldens (UPDATE_GOLDEN=1 rewrites it).
func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("..", "testdata", "prompts", name+".golden")
	if os.Getenv("UPDATE_GOLDEN") != "" {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Fatalf("%s\ngot: %q\nwant: %q", name, got, want)
	}
}
