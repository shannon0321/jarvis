package models

import (
	"maps"
	"slices"
	"testing"
	"time"
)

func TestUsageLimitRuleFoldTable(t *testing.T) {
	now := time.Now().UTC()
	past, h1, d3 := now.Add(-time.Minute), now.Add(time.Hour), now.Add(72*time.Hour)
	at := func(t time.Time) *time.Time { return &t }
	type limit struct {
		families []string
		resets   map[string]time.Time
		agg      *time.Time
	}
	for _, tc := range []struct {
		name    string
		rec     LauncherHealth
		event   limit
		want    limit
		changed bool
	}{
		{"no family, later reset", LauncherHealth{ResetsAt: at(h1)}, limit{agg: at(d3)}, limit{agg: at(d3)}, true},
		{"no family, unknown learns reset", LauncherHealth{}, limit{agg: at(h1)}, limit{agg: at(h1)}, true},
		{"no family, unknown says nothing", LauncherHealth{ResetsAt: at(h1)}, limit{}, limit{agg: at(h1)}, false},
		{"bare later reset moves known resets only", LauncherHealth{LimitModels: []string{"opus", "sonnet"}, LimitResets: map[string]time.Time{"opus": h1}},
			limit{agg: at(d3)}, limit{[]string{"opus", "sonnet"}, map[string]time.Time{"opus": d3}, nil}, true},
		{"bare earlier reset says nothing", LauncherHealth{LimitModels: []string{"opus"}, LimitResets: map[string]time.Time{"opus": d3}, ResetsAt: at(d3)},
			limit{agg: at(h1)}, limit{[]string{"opus"}, map[string]time.Time{"opus": d3}, at(d3)}, false},
		{"bare unknown says nothing", LauncherHealth{LimitModels: []string{"opus"}, LimitResets: map[string]time.Time{"opus": d3}, ResetsAt: at(d3)},
			limit{}, limit{[]string{"opus"}, map[string]time.Time{"opus": d3}, at(d3)}, false},
		{"new family with unknown reset", LauncherHealth{LimitModels: []string{"opus"}, LimitResets: map[string]time.Time{"opus": h1}, ResetsAt: at(h1)},
			limit{families: []string{"sonnet"}}, limit{[]string{"opus", "sonnet"}, map[string]time.Time{"opus": h1}, nil}, true},
		{"own family, later reset", LauncherHealth{LimitModels: []string{"opus"}, LimitResets: map[string]time.Time{"opus": h1}, ResetsAt: at(h1)},
			limit{[]string{"opus"}, nil, at(d3)}, limit{[]string{"opus"}, map[string]time.Time{"opus": d3}, at(d3)}, true},
		{"own family, earlier reset", LauncherHealth{LimitModels: []string{"opus"}, LimitResets: map[string]time.Time{"opus": d3}, ResetsAt: at(d3)},
			limit{[]string{"opus"}, nil, at(h1)}, limit{[]string{"opus"}, map[string]time.Time{"opus": d3}, at(d3)}, false},
		{"own family, unknown reset", LauncherHealth{LimitModels: []string{"opus"}, LimitResets: map[string]time.Time{"opus": h1}, ResetsAt: at(h1)},
			limit{families: []string{"opus"}}, limit{[]string{"opus"}, map[string]time.Time{"opus": h1}, at(h1)}, false},
		{"unknown family learns its reset", LauncherHealth{LimitModels: []string{"opus", "sonnet"}, LimitResets: map[string]time.Time{"opus": h1}},
			limit{[]string{"sonnet"}, nil, at(d3)}, limit{[]string{"opus", "sonnet"}, map[string]time.Time{"opus": h1, "sonnet": d3}, at(d3)}, true},
		{"passed reset named again is a new limit", LauncherHealth{LimitModels: []string{"opus", "sonnet"}, LimitResets: map[string]time.Time{"opus": past}},
			limit{families: []string{"opus"}}, limit{[]string{"opus", "sonnet"}, nil, nil}, true},
		{"no-family limit named: its reset is a floor", LauncherHealth{ResetsAt: at(d3)},
			limit{[]string{"opus"}, nil, at(h1)}, limit{[]string{"opus"}, map[string]time.Time{"opus": d3}, at(d3)}, true},
		{"no-family limit named with unknown reset", LauncherHealth{ResetsAt: at(d3)},
			limit{families: []string{"opus"}}, limit{[]string{"opus"}, nil, nil}, true},
		{"main's format, nothing new", LauncherHealth{Error: "You've hit your Opus limit", ResetsAt: at(d3)},
			limit{[]string{"opus"}, nil, at(d3)}, limit{[]string{"opus"}, map[string]time.Time{"opus": d3}, at(d3)}, false},
		{"first commit's format, bare failure", LauncherHealth{LimitModels: []string{"opus"}, ResetsAt: at(d3)},
			limit{}, limit{[]string{"opus"}, map[string]time.Time{"opus": d3}, at(d3)}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := tc.rec
			rec.Kind = ErrKindUsageLimit
			changed := foldLimit(&rec, tc.event.families, tc.event.agg, time.Now())
			if changed != tc.changed || !slices.Equal(rec.LimitModels, tc.want.families) ||
				!maps.EqualFunc(rec.LimitResets, tc.want.resets, time.Time.Equal) || !sameReset(rec.ResetsAt, tc.want.agg) {
				t.Fatalf("changed=%v models=%v resets=%v reset=%v; want changed=%v %+v", changed, rec.LimitModels, rec.LimitResets, rec.ResetsAt, tc.changed, tc.want)
			}
		})
	}
}
