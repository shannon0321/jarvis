package supervision

import (
	"slices"
	"testing"
)

func TestSupervisorResolvesTheSharedTierOrMostCommonLaunch(t *testing.T) {
	t.Parallel()
	astra := Launch{"codex", "gpt-6.3-astra", "xhigh"}
	complex := Launch{"claude", "complex-example", "high"}
	neon := Launch{"agy", "neon", "high"}
	tiers := Tiers{
		"easy":    {Launcher: "codex", Model: "small"},
		"complex": {Launcher: complex.Launcher, Model: complex.Model, Effort: complex.Effort},
		"browser": {Launcher: "agy", Model: "browser-model", Effort: "high"},
	}
	mixed := Tiers{
		"simple":             {Launcher: "personal", Model: "small"},
		"project":            {Launcher: "work", Model: "worker"},
		"supervisor-project": {Launcher: "work", Model: "reviewer"},
	}
	simple, project := mixed.Worker("simple", Launch{}), mixed.Worker("project", Launch{})
	general := Tiers{"supervisor": {Launcher: "general"}, "supervisor-complex": {Launcher: "paired"}}
	a, c, n := tiers.Worker("", astra), tiers.Worker("", complex), tiers.Worker("", neon)
	if n.Tier != "" {
		t.Fatalf("reviewer bound to %q", n.Tier)
	}
	wave := append(slices.Repeat([]Route{a}, 9), c, c, n, n)
	for _, tc := range []struct {
		name    string
		profile Tiers
		workers []Route
		want    Route
	}{
		{"paired", general, []Route{c, c}, Route{"supervisor-complex", Launch{Launcher: "paired"}}},
		{"general", general, []Route{c, n}, Route{"supervisor", Launch{Launcher: "general"}}},
		{"mixed paired majority", mixed, []Route{simple, project, project}, Route{"supervisor-project", Launch{Launcher: "work", Model: "reviewer"}}},
		{"wave 13", tiers, wave, Route{Launch: astra}},
		{"exact preset", tiers, []Route{n, c, c}, Route{"complex", complex}},
		{"earliest on a final tie", tiers, []Route{a, n, n, a}, Route{Launch: astra}},
		{"no profile", nil, []Route{n}, Route{Launch: neon}},
		{"unknown", Tiers{"simple": {Launcher: "old"}}, nil, Route{}},
		{"effort override", tiers, []Route{tiers.Worker("complex", Launch{Effort: "low"})}, Route{Launch: Launch{"claude", "complex-example", "low"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.profile.Supervisor(tc.workers); got != tc.want {
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}
