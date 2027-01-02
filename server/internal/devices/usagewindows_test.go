package devices

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func uw(label string, minutes int, used float64, resets time.Time) proto.UsageWindow {
	return proto.UsageWindow{Label: label, WindowMinutes: minutes, UsedPercent: used, ResetsAt: &resets}
}

func TestAgyUsagePrefersNativeForMatchingLocalLegacyQuota(t *testing.T) {
	now := time.Unix(1_800_000_000, 0).UTC()
	win := uw("7d", 10080, 50, now.Add(time.Hour))
	win.Model = "Claude and GPT models"
	native := proto.UsageAccount{Provider: "agy", Name: "Antigravity", SampledAt: now, Windows: []proto.UsageWindow{win}}
	makeSource := func(id, host string) usageSource {
		return usageSource{id: id, hostname: host, online: true, ask: func(context.Context) (proto.UsageSnapshot, error) {
			return proto.UsageSnapshot{Enabled: true, Accounts: []proto.UsageNodeAccount{{UsageAccount: native, SourceKey: "runtime:agy"}}}, nil
		}}
	}
	legacy := native
	legacy.LegacyAgyHost, legacy.Origin, legacy.Sources = "workstation", "legacy:agy-workstation", []string{"Usage exporter"}
	legacy.SampledAt = now.Add(-time.Minute)
	for _, tc := range []struct {
		name   string
		host   string
		period time.Time
		want   int
	}{
		{"same host and quota", "workstation.example.com", *win.ResetsAt, 2},
		{"different host", "other.example.com", *win.ResetsAt, 3},
		{"different quota", "workstation.example.com", now.Add(2 * time.Hour), 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			old := legacy
			old.Windows = []proto.UsageWindow{win}
			old.Windows[0].ResetsAt = &tc.period
			u := usageWindowsHub{gateways: func(time.Time) []proto.UsageAccount { return []proto.UsageAccount{old} }}
			got := u.poll(t.Context(), []usageSource{makeSource("cli-box", tc.host), makeSource("laptop", "laptop.example.com")}, now)
			if len(got) != tc.want {
				t.Fatalf("got %d accounts: %+v", len(got), got)
			}
		})
	}
}

func TestMergeUsageAccountsStillDedupesClaudeByWindow(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	h5, d7 := now.Add(2*time.Hour), now.Add(3*24*time.Hour)
	other5, other7 := now.Add(4*time.Hour), now.Add(5*24*time.Hour)
	in := []proto.UsageAccount{
		// machine A saw the account a while ago, machine B saw it just now
		{Provider: "claude", Name: "Claude Max", Plan: "max", SampledAt: now.Add(-2 * time.Hour), Windows: []proto.UsageWindow{uw("5h", 300, 10, h5), uw("7d", 10080, 20, d7)}},
		{Provider: "claude", Name: "Claude Max", Plan: "max", SampledAt: now.Add(-time.Minute), Windows: []proto.UsageWindow{uw("5h", 300, 30, h5), uw("7d", 10080, 25, d7)}},
		// another account: other reset times
		{Provider: "claude", Name: "Claude Max", Plan: "max", SampledAt: now.Add(-time.Minute), Windows: []proto.UsageWindow{uw("5h", 300, 5, other5), uw("7d", 10080, 90, other7)}},
		// the same reset second under another provider is not the same account
		{Provider: "gemini", Name: "Gemini", SampledAt: now.Add(-time.Minute), Windows: []proto.UsageWindow{uw("7d", 10080, 1, d7)}},
	}
	got := mergeUsageAccounts(in, now)
	if len(got) != 3 {
		t.Fatalf("accounts: %+v", got)
	}
	// the most used first
	if got[0].Windows[1].UsedPercent != 90 {
		t.Errorf("first = %+v", got[0])
	}
	var merged *proto.UsageAccount
	for i := range got {
		if got[i].Provider == "claude" && got[i].Windows[0].UsedPercent == 30 {
			merged = &got[i]
		}
	}
	if merged == nil || merged.Windows[1].UsedPercent != 25 || !merged.SampledAt.Equal(now.Add(-time.Minute)) {
		t.Fatalf("the newest sample must win: %+v", got)
	}
	// two accounts with one name are numbered (which one gets the 2 follows their ids, not their numbers)
	names := map[string]bool{}
	for _, a := range got {
		names[a.Name] = true
	}
	if !names["Claude Max"] || !names["Claude Max 2"] || !names["Gemini"] || len(names) != 3 {
		t.Errorf("names: %v", names)
	}
	for _, a := range got {
		if a.ID == "" || a.Stale {
			t.Errorf("account %+v", a)
		}
	}
}

// A local sample is not a bridge between two different accounts of one gateway (#7324).
func TestMergeUsageAccountsDoesNotBridgeGatewayAccounts(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	resets := now.Add(3 * 24 * time.Hour)
	in := []proto.UsageAccount{
		{Provider: "claude", Name: "Claude Max", Local: true, Origin: "mac/0", SampledAt: now, Windows: []proto.UsageWindow{uw("7d", 10080, 10, resets)}},
		{Provider: "claude", Name: "Seat A", Ref: "s1:a", Origin: "s1:a", Sources: []string{"Relay"}, SampledAt: now, Windows: []proto.UsageWindow{uw("7d", 10080, 20, resets)}},
		{Provider: "claude", Name: "Seat B", Ref: "s1:b", Origin: "s1:b", Sources: []string{"Relay"}, SampledAt: now, Windows: []proto.UsageWindow{uw("7d", 10080, 30, resets)}},
	}
	got := mergeUsageAccounts(in, now)
	if len(got) != 2 {
		t.Fatalf("two gateway seats merged through a local sample: got %d account(s), want 2: %+v", len(got), got)
	}
	used := map[string]float64{}
	for _, a := range got {
		used[a.Ref] = mostUsed(a)
	}
	if used["s1:a"] != 10 || used["s1:b"] != 30 {
		t.Fatalf("a gateway seat or its usage disappeared: %+v", got)
	}
}

func TestMergeUsageAccountsDropsResetStaleAndOld(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	in := []proto.UsageAccount{
		{Provider: "codex", Name: "reset", SampledAt: now, Windows: []proto.UsageWindow{uw("5h", 300, 99, now.Add(-time.Second))}},
		{Provider: "codex", Name: "old", SampledAt: now.Add(-usageHubMaxAge - time.Hour), Windows: []proto.UsageWindow{uw("7d", 10080, 1, now.Add(time.Hour))}},
		{Provider: "codex", Name: "stale", SampledAt: now.Add(-usageHubStaleAfter - time.Minute), Windows: []proto.UsageWindow{uw("7d", 10080, 80, now.Add(time.Hour))}},
		{Provider: "claude", Name: "fresh", SampledAt: now, Windows: []proto.UsageWindow{uw("7d", 10080, 5, now.Add(time.Hour))}},
	}
	got := mergeUsageAccounts(in, now)
	if len(got) != 2 || got[0].Name != "fresh" || got[1].Name != "stale" || !got[1].Stale {
		t.Fatalf("got %+v", got)
	}
	if got := mergeUsageAccounts(nil, now); got == nil || len(got) != 0 {
		t.Errorf("nothing merges to [] not nil: %#v", got)
	}
}

func TestMergeUsageAccountsCodexUsesLatestSnapshotAcrossAReset(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	week := now.Add(3 * 24 * time.Hour)
	in := []proto.UsageAccount{
		{Provider: "codex", Name: "Codex Pro", CodexAccountKey: "same", SampledAt: now.Add(-3 * time.Hour), Windows: []proto.UsageWindow{uw("5h", 300, 95, now.Add(time.Hour)), uw("7d", 10080, 95, week.Add(-time.Second))}},
		{Provider: "codex", Name: "Codex Pro", CodexAccountKey: "same", SampledAt: now.Add(-time.Minute), Windows: []proto.UsageWindow{uw("7d", 10080, 2, week)}},
	}
	got := mergeUsageAccounts(in, now)
	if len(got) != 1 || len(got[0].Windows) != 1 || got[0].Windows[0].UsedPercent != 2 || !got[0].Windows[0].ResetsAt.Equal(week) {
		t.Fatalf("want only the latest snapshot: %+v", got)
	}
	in[1].Windows = []proto.UsageWindow{uw("7d", 10080, 3, week.Add(7*24*time.Hour))}
	if after := mergeUsageAccounts(in, now); len(after) != 1 || after[0].ID != got[0].ID {
		t.Errorf("new quota cycle changed the row ID: %+v to %+v", got, after)
	}
	in[1].Windows = []proto.UsageWindow{uw("7d", 10080, 80, now.Add(-time.Second))}
	if after := mergeUsageAccounts(in, now); len(after) != 0 {
		t.Errorf("an expired latest snapshot restored an older one: %+v", after)
	}
}

func TestUsagePollAsksOnlineMachinesAndRemembersTheirLastAnswer(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	var asked atomic.Int32
	win := []proto.UsageWindow{uw("7d", 10080, 12, now.Add(time.Hour))}
	var fail atomic.Bool
	on := usageSource{id: "m1", online: true, ask: func(context.Context) (proto.UsageSnapshot, error) {
		asked.Add(1)
		if fail.Load() {
			return proto.UsageSnapshot{}, errors.New("unknown method")
		}
		return proto.UsageSnapshot{Enabled: true, Accounts: []proto.UsageNodeAccount{{UsageAccount: proto.UsageAccount{Provider: "codex", Name: "Codex", SampledAt: now, Windows: win}}}}, nil
	}}
	off := usageSource{id: "m2", online: false, ask: func(context.Context) (proto.UsageSnapshot, error) {
		t.Error("an offline machine is not asked")
		return proto.UsageSnapshot{}, nil
	}}
	var u usageWindowsHub
	got := u.poll(context.Background(), []usageSource{on, off}, now)
	if len(got) != 1 || asked.Load() != 1 {
		t.Fatalf("got %+v asked %d", got, asked.Load())
	}
	// within the fresh time: no second call
	u.poll(context.Background(), []usageSource{on, off}, now.Add(time.Second))
	if asked.Load() != 1 {
		t.Errorf("asked again within %v", usageHubFresh)
	}
	// later, the machine fails (an older node): its last answer stays
	fail.Store(true)
	got = u.poll(context.Background(), []usageSource{on, off}, now.Add(usageHubFresh+time.Second))
	if len(got) != 1 {
		t.Errorf("last answer lost: %+v", got)
	}
	// a machine taken out of hub.json is forgotten
	got = u.poll(context.Background(), nil, now.Add(2*usageHubFresh+2*time.Second))
	if len(got) != 0 {
		t.Errorf("removed machine kept: %+v", got)
	}
}

func TestUsagePollForgetsAMachineThatTurnedItOff(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	enabled := true
	src := usageSource{id: "m1", online: true, ask: func(context.Context) (proto.UsageSnapshot, error) {
		if !enabled {
			return proto.UsageSnapshot{Enabled: false}, nil
		}
		return proto.UsageSnapshot{Enabled: true, Accounts: []proto.UsageNodeAccount{{UsageAccount: proto.UsageAccount{Provider: "claude", Name: "Claude", SampledAt: now, Windows: []proto.UsageWindow{uw("5h", 300, 1, now.Add(time.Hour))}}}}}, nil
	}}
	var u usageWindowsHub
	if got := u.poll(context.Background(), []usageSource{src}, now); len(got) != 1 {
		t.Fatalf("got %+v", got)
	}
	enabled = false
	if got := u.poll(context.Background(), []usageSource{src}, now.Add(usageHubFresh+time.Second)); len(got) != 0 {
		t.Errorf("off machine still shown: %+v", got)
	}
}

func TestMachineUsageWindowsSwitch(t *testing.T) {
	off := false
	if !(&Machine{}).usageWindows() || (&Machine{cfg: MachineConfig{UsageWindows: &off}}).usageWindows() {
		t.Error("usage_windows: unset is on, false is off")
	}
}

// #3794: a model's own allowance running out does not make the account the fullest; the plan windows decide the order.
func TestMergeUsageAccountsOrdersByThePlanWindows(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	fable := uw("7d", 10080, 100, now.Add(3*24*time.Hour))
	fable.Model = "fable"
	modelOnly := uw("7d", 10080, 70, now.Add(6*24*time.Hour))
	modelOnly.Model = "argon"
	in := []proto.UsageAccount{
		{Provider: "claude", Name: "A", SampledAt: now, Ref: "gw:a", Windows: []proto.UsageWindow{uw("5h", 300, 10, now.Add(time.Hour)), fable}},
		{Provider: "claude", Name: "B", SampledAt: now, Ref: "gw:b", Windows: []proto.UsageWindow{uw("5h", 300, 60, now.Add(2*time.Hour))}},
		// no plan window at all: its model window is what there is
		{Provider: "gemini", Name: "C", SampledAt: now, Ref: "gw:c", Windows: []proto.UsageWindow{modelOnly}},
	}
	got := mergeUsageAccounts(in, now)
	var names []string
	for _, a := range got {
		names = append(names, a.Name)
	}
	if len(names) != 3 || names[0] != "C" || names[1] != "B" || names[2] != "A" {
		t.Fatalf("order = %v, want [C B A]", names)
	}
}

// Each account says when it turns stale (#1905): a client that keeps the answer while refreshes fail judges it itself,
// with the threshold of where the newest sample came from (a computer's 30 minutes, a gateway's 6 hours).
func TestMergeUsageAccountsSaysWhenEachTurnsStale(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	week := now.Add(3 * 24 * time.Hour)
	in := []proto.UsageAccount{
		{Provider: "codex", Name: "machine", SampledAt: now.Add(-10 * time.Minute), Local: true, Windows: []proto.UsageWindow{uw("7d", 10080, 10, week)}},
		{Provider: "claude", Name: "gateway", SampledAt: now.Add(-time.Hour), Sources: []string{"Relay"}, Windows: []proto.UsageWindow{uw("7d", 10080, 20, week.Add(time.Hour))}},
		{Provider: "kimi", Name: "flagged", SampledAt: now, Sources: []string{"Relay"}, Stale: true, Windows: []proto.UsageWindow{uw("7d", 10080, 30, week)}},
	}
	got := map[string]proto.UsageAccount{}
	for _, a := range mergeUsageAccounts(in, now) {
		got[a.Name] = a
	}
	for name, want := range map[string]time.Time{
		"machine": now.Add(-10 * time.Minute).Add(usageHubStaleAfter),
		"gateway": now.Add(-time.Hour).Add(usageGatewayStaleAfter),
		"flagged": now.Add(usageGatewayStaleAfter),
	} {
		a := got[name]
		if a.StaleAt == nil || !a.StaleAt.Equal(want) {
			t.Errorf("%s: stale_at %v, want %v", name, a.StaleAt, want)
		}
	}
	if got["machine"].Stale || got["gateway"].Stale || !got["flagged"].Stale {
		t.Errorf("stale now: %+v", got)
	}
}

// An account read on computers names them (#1907): a phone or another computer cannot tell "this computer" apart from
// the device in hand. The same account on two computers names both; a node's own say is not taken, a rename is.
func TestUsagePollNamesTheComputersThatReadAnAccount(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	week := now.Add(3 * 24 * time.Hour)
	const accountKey = "a6604f017eb48c3a5c675159c4736adf3f68f4f3ba603c1ca4ebca6bb683ffb8"
	const sourceKey = "e7ad658cfab6ee96d59605b5273c952bddcdf31b7b93f2bc68020f2f2088c458"
	machine := func(id, name string, used float64) usageSource {
		return usageSource{id: id, name: name, online: true, ask: func(context.Context) (proto.UsageSnapshot, error) {
			return proto.UsageSnapshot{Enabled: true, Accounts: []proto.UsageNodeAccount{{
				AccountKey: accountKey, SourceKey: sourceKey,
				UsageAccount: proto.UsageAccount{Provider: "codex", Name: "Codex Pro", SampledAt: now,
					Machines: []string{"what the node says"}, Windows: []proto.UsageWindow{uw("7d", 10080, used, week)}},
			}}}, nil
		}}
	}
	var u usageWindowsHub
	u.gateways = func(time.Time) []proto.UsageAccount {
		return []proto.UsageAccount{{Provider: "claude", Name: "seat", SampledAt: now, Sources: []string{"Relay"}, Windows: []proto.UsageWindow{uw("7d", 10080, 1, week)}}}
	}
	got := u.poll(context.Background(), []usageSource{machine("m2", "Studio", 10), machine("m1", "", 20)}, now)
	if len(got) != 2 {
		t.Fatalf("got %+v", got)
	}
	body, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), accountKey) || strings.Contains(string(body), sourceKey) || strings.Contains(string(body), `"account_key"`) || strings.Contains(string(body), `"source_key"`) {
		t.Errorf("the usage response exposed an internal key: %s", body)
	}
	for _, a := range got {
		switch a.Provider {
		case "codex": // one account on two computers; one without a name goes by its id
			if !a.Local || !slices.Equal(a.Machines, []string{"Studio", "m1"}) {
				t.Errorf("codex: %+v", a)
			}
		case "claude":
			if a.Local || a.Machines != nil {
				t.Errorf("a gateway-only account names no computer: %+v", a)
			}
		}
	}
	got = u.poll(context.Background(), []usageSource{machine("m2", "Mac Studio", 10), machine("m1", "", 20)}, now.Add(usageHubFresh+time.Second))
	for _, a := range got {
		if a.Provider == "codex" && !slices.Equal(a.Machines, []string{"Mac Studio", "m1"}) {
			t.Errorf("renamed: %+v", a)
		}
	}
}

// Every account in the answer has its own id (#1904): the clients use it as a row key, and same-name numbering follows
// it. Two accounts of one gateway, and accounts with no reset time, used to share one.
func TestMergeUsageAccountsGivesEveryAccountItsOwnID(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	noReset := func(used float64) []proto.UsageWindow {
		return []proto.UsageWindow{{Label: "7d", WindowMinutes: 10080, UsedPercent: used}}
	}
	same := now.Add(3 * 24 * time.Hour)
	in := []proto.UsageAccount{
		// two seats of one gateway without a reset time, and two with the same one
		{Provider: "codex", Name: "Seat A", SampledAt: now, Ref: "s1:a", Origin: "s1:a", Sources: []string{"Relay"}, Windows: noReset(10)},
		{Provider: "codex", Name: "Seat B", SampledAt: now, Ref: "s1:b", Origin: "s1:b", Sources: []string{"Relay"}, Windows: noReset(20)},
		{Provider: "codex", Name: "Seat C", SampledAt: now, Ref: "s1:c", Origin: "s1:c", Sources: []string{"Relay"}, Windows: []proto.UsageWindow{uw("7d", 10080, 30, same)}},
		{Provider: "codex", Name: "Seat D", SampledAt: now, Ref: "s1:d", Origin: "s1:d", Sources: []string{"Relay"}, Windows: []proto.UsageWindow{uw("7d", 10080, 40, same)}},
		// a gateway account without an id of its own
		{Provider: "codex", Name: "Pooled", SampledAt: now, Origin: "s2#0", Sources: []string{"Pool"}, Windows: noReset(50)},
		// two computers, each signed in to a different Codex account, neither with a reset time; and two Codex homes on one
		{Provider: "codex", Name: "Codex Pro", SampledAt: now, Local: true, Origin: "mac/0", Windows: noReset(60)},
		{Provider: "codex", Name: "Codex Pro", SampledAt: now, Local: true, Origin: "linux/0", Windows: noReset(70)},
		{Provider: "codex", Name: "Codex Pro", SampledAt: now, Local: true, Origin: "linux/1", Windows: noReset(80)},
		// only per-model windows that reset together: nothing but the suffix tells them apart
		{Provider: "claude", Name: "Fable seat", SampledAt: now, Local: true, Origin: "mac/1", Windows: []proto.UsageWindow{{Label: "7d", WindowMinutes: 10080, UsedPercent: 5, ResetsAt: &same, Model: "Fable"}}},
		{Provider: "claude", Name: "Fable seat", SampledAt: now, Local: true, Origin: "mac/2", Windows: []proto.UsageWindow{{Label: "7d", WindowMinutes: 10080, UsedPercent: 6, ResetsAt: &same, Model: "Fable"}}},
	}
	got := mergeUsageAccounts(in, now)
	if len(got) != len(in) {
		t.Fatalf("accounts merged that are not one: %d of %d: %+v", len(got), len(in), got)
	}
	ids := map[string]string{}
	for _, a := range got {
		if prev, dup := ids[a.ID]; dup {
			t.Errorf("%q and %q share the id %s", prev, a.Name, a.ID)
		}
		ids[a.ID] = a.Name
	}

	// The same answer in another order (the machines come from a map) gives the same ids and the same names to the same accounts.
	byOrigin := func(out []proto.UsageAccount) map[string]string {
		m := map[string]string{}
		for _, a := range out {
			m[a.Origin] = a.ID + " " + a.Name
		}
		return m
	}
	want := byOrigin(got)
	for range 20 {
		shuffled := slices.Clone(in)
		rand.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
		if again := byOrigin(mergeUsageAccounts(shuffled, now)); !maps.Equal(again, want) {
			t.Fatalf("order changed ids or names:\n%v\n%v", again, want)
		}
	}

	// and the numbers moving does not move the id
	later := slices.Clone(in)
	for i := range later {
		later[i].Windows = slices.Clone(later[i].Windows)
		later[i].Windows[0].UsedPercent += 1
		later[i].SampledAt = now.Add(time.Minute)
	}
	if again := byOrigin(mergeUsageAccounts(later, now.Add(time.Minute))); !maps.Equal(again, want) {
		t.Errorf("new numbers changed ids:\n%v\n%v", again, want)
	}
}

func TestUsagePollKeepsCodexSamplesWithoutMatchingKeysApart(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	week := now.Add(3 * 24 * time.Hour)
	machine := func(id, accountKey, sourceKey string) usageSource {
		return usageSource{id: id, online: true, ask: func(context.Context) (proto.UsageSnapshot, error) {
			return proto.UsageSnapshot{Enabled: true, Accounts: []proto.UsageNodeAccount{{
				AccountKey: accountKey, SourceKey: sourceKey,
				UsageAccount: proto.UsageAccount{Provider: "codex", Name: "Codex Pro", SampledAt: now, Windows: []proto.UsageWindow{uw("7d", 10080, 10, week)}},
			}}}, nil
		}}
	}
	var u usageWindowsHub
	u.gateways = func(time.Time) []proto.UsageAccount {
		return []proto.UsageAccount{{Provider: "codex", Name: "Codex Pro", Ref: "s1:seat", Sources: []string{"Relay"}, SampledAt: now, Windows: []proto.UsageWindow{uw("7d", 10080, 10, week)}}}
	}
	sources := []usageSource{machine("mac", "a", ""), machine("linux", "b", ""), machine("old-node", "", ""), machine("new-node", "", "home")}
	got := u.poll(context.Background(), sources, now)
	if len(got) != 5 {
		t.Fatalf("got %+v", got)
	}
	ids := map[string]string{}
	for _, a := range got {
		source := a.Machines
		if len(source) == 0 {
			source = a.Sources
		}
		if len(source) != 1 {
			t.Fatalf("sources merged: %+v", a)
		}
		ids[source[0]] = a.ID
		if a.CodexAccountKey == "" && a.Name != "Codex Pro" {
			t.Errorf("an unidentified row was named as another account: %+v", a)
		}
	}
	week = week.Add(7 * 24 * time.Hour)
	got = u.poll(context.Background(), sources, now.Add(usageHubFresh+time.Second))
	if len(got) != len(ids) {
		t.Fatalf("new quota cycle changed the row count: %+v", got)
	}
	for _, a := range got {
		source := append(slices.Clone(a.Machines), a.Sources...)
		if len(source) != 1 || ids[source[0]] != a.ID {
			t.Errorf("new quota cycle changed the source's row ID: %+v", a)
		}
	}
}

func TestUsagePollDistinguishesUnidentifiedCodexHomesOnOneMachine(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	sample := func(key string, used float64) proto.UsageNodeAccount {
		return proto.UsageNodeAccount{
			SourceKey:    key,
			UsageAccount: proto.UsageAccount{Provider: "codex", Name: "Codex Pro", SampledAt: now, Windows: []proto.UsageWindow{uw("7d", 10080, used, now.Add(time.Hour))}},
		}
	}
	accounts := []proto.UsageNodeAccount{sample("home-a", 10), sample("home-b", 20)}
	source := usageSource{id: "mac", online: true, ask: func(context.Context) (proto.UsageSnapshot, error) {
		return proto.UsageSnapshot{Enabled: true, Accounts: accounts}, nil
	}}
	type row struct{ id, name string }
	rows := func(accounts []proto.UsageAccount) map[float64]row {
		result := map[float64]row{}
		for _, account := range accounts {
			result[mostUsed(account)] = row{account.ID, account.Name}
		}
		return result
	}
	var u usageWindowsHub
	first := rows(u.poll(context.Background(), []usageSource{source}, now))
	names := []string{first[10].name, first[20].name}
	slices.Sort(names)
	if len(first) != 2 || first[10].id == first[20].id || !slices.Equal(names, []string{"Codex Pro", "Codex Pro 2"}) {
		t.Fatalf("two same-name homes on one machine need distinct IDs and names: %v", first)
	}
	slices.Reverse(accounts)
	after := rows(u.poll(context.Background(), []usageSource{source}, now.Add(usageHubFresh)))
	if !maps.Equal(first, after) {
		t.Errorf("changing the source order changed the row IDs or names: %v to %v", first, after)
	}
}

func TestUsageWindowsRouteRefreshQueryBypassesFreshCache(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	reset := now.Add(4 * time.Hour)
	d, _, m := machineDevices(t)
	var polls atomic.Int32
	toNode, nodeIn := io.Pipe()
	toHub, hubIn := io.Pipe()
	hubPeer := rpc.New("h", nodeIn)
	nodePeer := rpc.New("n", hubIn)
	nodePeer.OnRequest = func(_ context.Context, method string, _ json.RawMessage) (any, error) {
		if method != "usage.windows" {
			return nil, errors.New("unexpected method")
		}
		n := polls.Add(1)
		snap := proto.UsageSnapshot{Enabled: true, CollectedAt: now}
		if n >= 2 {
			snap.Accounts = []proto.UsageNodeAccount{{
				SourceKey: "runtime:agy",
				UsageAccount: proto.UsageAccount{
					Provider: "agy", Name: "Antigravity", SampledAt: now,
					Windows: []proto.UsageWindow{{Label: "5h", WindowMinutes: 300, UsedPercent: 12, ResetsAt: &reset, Model: "Gemini Models"}},
				},
			}}
		}
		return snap, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); toNode.Close(); toHub.Close() })
	go hubPeer.Serve(ctx, toHub)
	go nodePeer.Serve(ctx, toNode)
	m.mu.Lock()
	m.peer, m.online = hubPeer, true
	m.mu.Unlock()

	mux := d.Handler(http.NotFoundHandler())
	get := func(path string) []proto.UsageAccount {
		t.Helper()
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d", path, rec.Code)
		}
		var body struct {
			Accounts []proto.UsageAccount `json:"accounts"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body.Accounts
	}

	if got := get("/api/v1/usage/windows"); len(got) != 0 {
		t.Fatalf("initial accounts = %+v, want empty", got)
	}
	if got := get("/api/v1/usage/windows"); len(got) != 0 || polls.Load() != 1 {
		t.Fatalf("cached read polled again: accounts=%+v polls=%d", got, polls.Load())
	}
	if got := get("/api/v1/usage/windows?refresh=1"); len(got) != 1 || got[0].Provider != "agy" || polls.Load() != 2 {
		t.Fatalf("manual refresh did not pick up new agy sample: accounts=%+v polls=%d", got, polls.Load())
	}
}

// The answer of a node whose Claude printed a quota event after a /usage report (node/testdata, written by the node's own
// test): the window the event left out is shown with the rest, and gives way to a newer measurement of it elsewhere even
// though the row's newest sample is the event's.
func TestUsagePollReplaysAPartialEvent(t *testing.T) {
	raw, err := os.ReadFile("../node/testdata/usagewindows/partial-event.json")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	source := func(id string, change func(*proto.UsageSnapshot)) usageSource {
		return usageSource{id: id, online: true, ask: func(context.Context) (proto.UsageSnapshot, error) {
			var snap proto.UsageSnapshot
			err := json.Unmarshal(raw, &snap)
			if change != nil {
				change(&snap)
			}
			return snap, err
		}}
	}
	used := func(accounts []proto.UsageAccount) map[string]float64 {
		t.Helper()
		if len(accounts) != 1 {
			t.Fatalf("want one account: %+v", accounts)
		}
		out := map[string]float64{}
		for _, w := range accounts[0].Windows {
			out[w.Label+w.Model] = w.UsedPercent
			if w.SampledAt != nil {
				t.Errorf("%s%s tells clients when it was measured", w.Label, w.Model)
			}
		}
		return out
	}
	var alone, both usageWindowsHub
	if got, want := used(alone.poll(t.Context(), []usageSource{source("laptop", nil)}, now)), (map[string]float64{"5h": 12, "7d": 29, "7dOpus 5.5": 63}); !maps.Equal(got, want) {
		t.Fatalf("one computer: %v, want %v", got, want)
	}
	report := source("desktop", func(snap *proto.UsageSnapshot) { // a full report an hour before the event
		a := &snap.Accounts[0]
		a.SampledAt = now.Add(-time.Hour)
		for i := range a.Windows {
			a.Windows[i].UsedPercent, a.Windows[i].SampledAt = 80, nil
		}
	})
	if got, want := used(both.poll(t.Context(), []usageSource{source("laptop", nil), report}, now)), (map[string]float64{"5h": 12, "7d": 29, "7dOpus 5.5": 80}); !maps.Equal(got, want) {
		t.Fatalf("two computers: %v, want %v", got, want)
	}
}

// A row keeps its id when its windows start over, so a pinned row stays pinned.
func TestUsageRowKeepsItsIDAcrossAReset(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	row := func(origin, ref string, resets time.Time) string {
		got := mergeUsageAccounts([]proto.UsageAccount{{Provider: "claude", Name: "Claude", SampledAt: now, Origin: origin, Ref: ref,
			Windows: []proto.UsageWindow{uw("7d", 10080, 10, resets)}}}, now)
		return got[0].ID
	}
	first, next := now.Add(time.Hour), now.Add(7*24*time.Hour)
	if row("mac/source/a", "", first) != row("mac/source/a", "", next) || row("s1:a", "s1:a", first) != row("s1:a", "s1:a", next) {
		t.Error("a reset gave the row another id")
	}
	if row("mac/source/a", "", first) == row("mac/source/b", "", first) {
		t.Error("two sources share an id")
	}
}

// A computer whose clock is hours ahead does not win every merge, and one behind is not stale on arrival.
func TestUsagePollReadsSampleTimesOnTheNodesClock(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	week := now.Add(24 * time.Hour)
	source := func(id string, skew, age time.Duration, used float64) usageSource {
		return usageSource{id: id, online: true, ask: func(context.Context) (proto.UsageSnapshot, error) {
			clock := now.Add(skew)
			return proto.UsageSnapshot{Enabled: true, CollectedAt: clock, Accounts: []proto.UsageNodeAccount{{UsageAccount: proto.UsageAccount{
				Provider: "claude", Name: "Claude", SampledAt: clock.Add(-age), Windows: []proto.UsageWindow{uw("7d", 10080, used, week)}}}}}, nil
		}}
	}
	var u, slow usageWindowsHub
	got := u.poll(t.Context(), []usageSource{source("ahead", 2*time.Hour, 10*time.Minute, 20), source("right", 0, time.Minute, 30)}, now)
	if len(got) != 1 || got[0].Windows[0].UsedPercent != 30 {
		t.Fatalf("the sample of a minute ago lost to a fast clock: %+v", got)
	}
	if got := slow.poll(t.Context(), []usageSource{source("behind", -40*time.Minute, time.Minute, 20)}, now); len(got) != 1 || got[0].Stale {
		t.Fatalf("a slow clock made a fresh sample stale: %+v", got)
	}
}

// Cold-start regression test: polling while computers are still connecting (or before the computer list arrives, or
// while background quota pollers are warming) must NEVER poison the 30s cache with an empty list.
func TestUsagePollDoesNotCacheColdStartEmptyWhileMachinesConnectOrWarming(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	reset := now.Add(4 * time.Hour)
	var polls atomic.Int32
	ask := func(context.Context) (proto.UsageSnapshot, error) {
		polls.Add(1)
		return proto.UsageSnapshot{
			Enabled:     true,
			CollectedAt: now,
			Accounts: []proto.UsageNodeAccount{{
				SourceKey: "runtime:agy",
				UsageAccount: proto.UsageAccount{
					Provider: "agy", Name: "Antigravity", SampledAt: now,
					Windows: []proto.UsageWindow{{Label: "5h", WindowMinutes: 300, UsedPercent: 18, ResetsAt: &reset, Model: "Gemini Models"}},
				},
			}},
		}, nil
	}

	var u usageWindowsHub
	// 1. Before any machines are configured: empty result must not be cached.
	if got := u.poll(t.Context(), nil, now); len(got) != 0 {
		t.Fatalf("before config = %+v, want empty", got)
	}
	// 2. Machine configured but still connecting (online: false): empty result must not be cached.
	offline := usageSource{id: "box", name: "Box", online: false, ask: ask}
	if got := u.poll(t.Context(), []usageSource{offline}, now.Add(time.Second)); len(got) != 0 {
		t.Fatalf("while offline = %+v, want empty", got)
	}
	// 3. Machine connects 2s later (well within usageHubFresh): next poll immediately reads it without needing ?refresh=1.
	online := usageSource{id: "box", name: "Box", online: true, ask: ask}
	got := u.poll(t.Context(), []usageSource{online}, now.Add(2*time.Second))
	if len(got) != 1 || got[0].Provider != "agy" || polls.Load() != 1 {
		t.Fatalf("after machine connected = %+v (polls=%d), want 1 agy account", got, polls.Load())
	}

	// 4. While a background poller is still warming, an empty poll with online machines must not cache empty either.
	warming := true
	var lqAccounts []proto.UsageAccount
	u2 := usageWindowsHub{
		warming:        func() bool { return warming },
		launcherQuotas: func(time.Time) []proto.UsageAccount { return lqAccounts },
	}
	emptyOnline := usageSource{id: "box", name: "Box", online: true, ask: func(context.Context) (proto.UsageSnapshot, error) {
		return proto.UsageSnapshot{Enabled: true, CollectedAt: now}, nil
	}}
	if got := u2.poll(t.Context(), []usageSource{emptyOnline}, now); len(got) != 0 {
		t.Fatalf("while warming = %+v", got)
	}
	warming = false
	lqAccounts = []proto.UsageAccount{{
		Provider: "team-gw", Name: "Team Gateway", SampledAt: now, Pass: true, Origin: "launcher-quota:work",
		Launchers: []string{"work"}, Sources: []string{"Team Gateway"},
		Windows: []proto.UsageWindow{{Label: "5h", WindowMinutes: 300, UsedPercent: 35, ResetsAt: &reset}},
	}}
	if got := u2.poll(t.Context(), []usageSource{emptyOnline}, now.Add(time.Second)); len(got) != 1 || got[0].Provider != "team-gw" {
		t.Fatalf("after warming finished = %+v, want team-gw account", got)
	}
}

func TestUsageEventInvalidatesCachedSnapshotAndLauncherQuotaPollerRetainsLastGood(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	reset := now.Add(3 * time.Hour)
	d, _, m := machineDevices(t)
	d.usageWin.mu.Lock()
	d.usageWin.merged, d.usageWin.at = []proto.UsageAccount{}, now
	d.usageWin.mu.Unlock()

	m.onEvent(proto.EventUsageWindowsChanged, json.RawMessage(`{}`))
	d.usageWin.mu.Lock()
	at := d.usageWin.at
	d.usageWin.mu.Unlock()
	if !at.IsZero() {
		t.Fatalf("EventUsageWindowsChanged did not invalidate cache: at=%v", at)
	}

	step := 0
	var q usageLauncherQuotas
	q.init(func(context.Context, map[string]bool) ([]LauncherQuotaGroup, bool) {
		switch step {
		case 0:
			return []LauncherQuotaGroup{{
				Key: "ext-auto:pool:team",
				Accounts: []proto.UsageAccount{
					{
						Provider: "claude", Name: "Seat A", SampledAt: now, Pass: true, Origin: "ext-auto:pool:team#0",
						Launchers: []string{"team"}, Sources: []string{"Pool"},
						Windows: []proto.UsageWindow{{Label: "5h", WindowMinutes: 300, UsedPercent: 40, ResetsAt: &reset}},
					},
					{
						Provider: "claude", Name: "Seat B", SampledAt: now, Pass: true, Origin: "ext-auto:pool:team#1",
						Launchers: []string{"team"}, Sources: []string{"Pool"},
						Windows: []proto.UsageWindow{{Label: "5h", WindowMinutes: 300, UsedPercent: 15, ResetsAt: &reset}},
					},
				},
			}}, true
		case 1:
			// Transient error retains ALL seats in the multi-account group marked stale with Problem.
			return []LauncherQuotaGroup{{Key: "ext-auto:pool:team", Problem: "unreachable"}}, true
		default:
			// Mid-poll context cancellation marks Skipped=true and retains cached seats untouched.
			return []LauncherQuotaGroup{{Key: "ext-auto:pool:team", Skipped: true}}, true
		}
	}, nil, nil, nil, nil)

	q.pollDue(t.Context(), now)
	first := q.accounts(now)
	if len(first) != 2 || first[0].Problem != "" || first[1].Problem != "" {
		t.Fatalf("first poll = %+v, want 2 healthy seats", first)
	}
	step = 1
	q.pollDue(t.Context(), now.Add(usageBalancePoll))
	kept := q.accounts(now.Add(usageBalancePoll))
	if len(kept) != 2 || kept[0].Problem != "unreachable" || !kept[0].Stale || kept[1].Problem != "unreachable" || !kept[1].Stale {
		t.Fatalf("failed refresh lost seats in multi-account group: %+v", kept)
	}
	step = 2
	q.pollDue(t.Context(), now.Add(2*usageBalancePoll))
	skipped := q.accounts(now.Add(2 * usageBalancePoll))
	if len(skipped) != 2 {
		t.Fatalf("skipped refresh dropped cached seats: %+v", skipped)
	}

	// First-read failure on an auto-wired gateway with a failure row retains the stale failure row instead of dropping it.
	var qFirstFail usageLauncherQuotas
	qFirstFail.init(func(context.Context, map[string]bool) ([]LauncherQuotaGroup, bool) {
		return []LauncherQuotaGroup{{
			Key:     "launcher-quota:work",
			Problem: "rejected",
			Accounts: []proto.UsageAccount{{
				Provider: "work", Name: "Work Gateway", Launchers: []string{"work"}, Pass: true, Origin: "launcher-quota:work#0",
			}},
		}}, true
	}, nil, nil, nil, nil)
	qFirstFail.pollDue(t.Context(), now)
	firstFail := qFirstFail.accounts(now)
	if len(firstFail) != 1 || firstFail[0].Problem != "rejected" || !firstFail[0].Stale || len(firstFail[0].Launchers) != 1 || firstFail[0].Launchers[0] != "work" {
		t.Fatalf("first-read failure row = %+v, want 1 stale rejected row", firstFail)
	}
}

func TestUsageLauncherQuotasWaitsForExtensionReadinessAndHonorsConfigDisable(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	reset := now.Add(3 * time.Hour)

	ready := false
	var q usageLauncherQuotas
	var g usageGateways
	off := false
	g.init(UsageConfig{Sources: []UsageSourceConfig{{ID: "s1", Name: "Disabled Ext", Type: "extension", Extension: "pool", Launcher: "disabled-launcher", Enabled: &off}}}, nil, nil)
	g.onConfig = q.configChanged

	var sawSkip map[string]bool
	q.init(func(_ context.Context, skip map[string]bool) ([]LauncherQuotaGroup, bool) {
		sawSkip = skip
		if !ready {
			return nil, false
		}
		return []LauncherQuotaGroup{{
			Key: "launcher-quota:team",
			Accounts: []proto.UsageAccount{{
				Provider: "team-gw", Name: "Team", SampledAt: now, Pass: true, Origin: "launcher-quota:team",
				Launchers: []string{"team"}, Sources: []string{"Team"},
				Windows: []proto.UsageWindow{{Label: "5h", WindowMinutes: 300, UsedPercent: 25, ResetsAt: &reset}},
			}},
		}}, true
	}, g.explicitExtensions, g.enabled, nil, nil)

	// Before extensions start (known=false), warming stays true and lastTry is not locked for 5m.
	q.pollDue(t.Context(), now)
	if !q.warming() {
		t.Fatal("warming turned false after known=false before extensions started")
	}
	if !sawSkip["pool\x00disabled-launcher"] {
		t.Fatalf("disabled explicit extension source not included in skip map: %v", sawSkip)
	}

	// Immediately once extensions are ready (1 second later, well within 5m), poll succeeds.
	ready = true
	q.pollDue(t.Context(), now.Add(time.Second))
	if q.warming() || len(q.accounts(now.Add(time.Second))) != 1 {
		t.Fatalf("after extensions ready: warming=%v accounts=%+v", q.warming(), q.accounts(now.Add(time.Second)))
	}

	// Turning usage.enabled=false immediately clears auto-wired gateway accounts.
	g.setConfig(UsageConfig{Enabled: &off})
	if got := q.accounts(now.Add(2 * time.Second)); len(got) != 0 {
		t.Fatalf("usage.enabled=false kept auto-wired accounts: %+v", got)
	}
}

func TestUsageWarmRestoreNotPrunedBeforeMachinesStartAndPreservesCodexRowID(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	reset := now.Add(4 * time.Hour)
	digest := "abcdef0123456789"

	ready := false
	u := usageWindowsHub{sourcesReady: func() bool { return ready }}
	u.restoreWarm(map[string]warmUsage{
		"box": {
			At: now.Add(-10 * time.Second),
			Accounts: []proto.UsageNodeAccount{{
				SourceKey: digest,
				UsageAccount: proto.UsageAccount{
					Provider: "codex", Name: "Codex Pro", SampledAt: now.Add(-10 * time.Second),
					Windows: []proto.UsageWindow{{Label: "5h", WindowMinutes: 300, UsedPercent: 20, ResetsAt: &reset}},
				},
			}},
		},
	}, now)

	// Poll arrives before startMachines initializes the computer list: warm snapshot must be served and NOT wiped.
	warm := u.poll(t.Context(), nil, now)
	if len(warm) != 1 || warm[0].Provider != "codex" || warm[0].Windows[0].UsedPercent != 20 {
		t.Fatalf("pre-ready warm poll = %+v, want warm codex account", warm)
	}
	warmID := warm[0].ID

	// Second pre-ready poll still has the warm snapshot (was not deleted on the first poll).
	if again := u.poll(t.Context(), nil, now.Add(time.Second)); len(again) != 1 {
		t.Fatalf("warm snapshot was wiped on first pre-ready poll: %+v", again)
	}

	// Once machines initialize and box answers with a live app-server sample using the same bare digest SourceKey,
	// UsageAccount.ID stays identical (so pinned rows survive rollout -> live transitions).
	ready = true
	box := usageSource{id: "box", name: "Workstation", online: true, ask: func(context.Context) (proto.UsageSnapshot, error) {
		return proto.UsageSnapshot{
			Enabled:     true,
			CollectedAt: now.Add(2 * time.Second),
			Accounts: []proto.UsageNodeAccount{{
				SourceKey: digest,
				UsageAccount: proto.UsageAccount{
					Provider: "codex", Name: "Codex Pro", SampledAt: now.Add(2 * time.Second), Launchers: []string{"codex"},
					Windows: []proto.UsageWindow{{Label: "5h", WindowMinutes: 300, UsedPercent: 45, ResetsAt: &reset}},
				},
			}},
		}, nil
	}}
	live := u.poll(t.Context(), []usageSource{box}, now.Add(2*time.Second))
	if len(live) != 1 || live[0].Windows[0].UsedPercent != 45 || live[0].ID != warmID {
		t.Fatalf("live poll = %+v (want ID %q and 45%%)", live, warmID)
	}
}
