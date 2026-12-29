package assistant

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/agents"
	"github.com/shannon0321/jarvis/server/internal/assistant/models"
	"github.com/shannon0321/jarvis/server/internal/assistant/settings"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/launchpolicy"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// putTierProfiles stores two profiles (economy in use, unless active says otherwise) as a hub that has used them has.
func putTierProfiles(t *testing.T, s *Service, active string, economy, performance map[string]ModelTier) {
	t.Helper()
	ctx := context.Background()
	ps := models.ProfileSet{Revision: 1, Profiles: []ModelProfile{
		{ID: "economy", Name: "Economy", Tiers: economy},
		{ID: "performance", Name: "Performance", Tiers: performance},
	}}
	if err := s.store().PutSetting(ctx, models.ProfilesKey, ps); err != nil {
		t.Fatal(err)
	}
	if err := s.store().PutSetting(ctx, models.ProfileStateKey, models.ProfileState{Active: active}); err != nil {
		t.Fatal(err)
	}
}

func TestA2ACreateAppliesExplicitModelAndEffortOverPreset(t *testing.T) {
	s, f, _ := modelService(t)
	f.launcherList = []proto.Launcher{{Name: "codex", Agent: "codex"}}
	putTierProfiles(t, s, "economy", map[string]ModelTier{
		"review": {Launcher: "codex", Model: "preset-model", Effort: "high"},
	}, nil)
	for _, tc := range []struct{ pick, want agents.Run }{
		{agents.Run{}, agents.Run{Launcher: "codex", Model: "preset-model", Effort: "high"}},
		{agents.Run{Model: "gpt-6.2-sol"}, agents.Run{Launcher: "codex", Model: "gpt-6.2-sol", Effort: "high"}},
		{agents.Run{Effort: "low"}, agents.Run{Launcher: "codex", Model: "preset-model", Effort: "low"}},
		{agents.Run{Model: "gpt-6.2-sol", Effort: "xhigh"}, agents.Run{Launcher: "codex", Model: "gpt-6.2-sol", Effort: "xhigh"}},
	} {
		preset, err := (agentLaunches{s}).Tier(t.Context(), "review")
		if err != nil {
			t.Fatal(err)
		}
		if got, err := agents.ResolveRun(tc.pick, preset, proto.Session{}); err != nil || got != tc.want {
			t.Errorf("tier with %+v: %+v, %v; want %+v", tc.pick, got, err, tc.want)
		}
	}
}

func TestPeerLaunchUsesOnlyAnEnabledAndAvailableModel(t *testing.T) {
	s, f, _ := modelService(t)
	f.launcherList = []proto.Launcher{
		{Name: "codex-custom", Agent: "codex", Source: "shell"},
		{Name: "claude", Agent: "claude", Source: "shell"},
		{Name: "agy", Agent: "agy", Source: "agy"},
	}
	f.agentModels = map[string][]proto.AgentModel{
		"codex-custom": {{ID: "custom-example"}, {ID: "premium", Resolved: "gateway/gpt-astra"}},
		"agy":          {{ID: "agy-example", Default: true}},
	}
	putTierProfiles(t, s, "economy", map[string]ModelTier{
		"review": {Launcher: "codex-custom", Model: "custom-example"},
		"newest": {Launcher: "codex-custom", Model: "newer-example"}, // the launcher's list does not have it
		"ui":     {Launcher: "agy", Model: "agy-example"},
	}, nil)
	setModel(t, s, "agent.new", ModelBinding{Provider: "launcher.agy"})
	machine := Device{ID: "server"}
	for _, tc := range []struct {
		name        string
		run         agents.Run
		explicit    bool
		want, model string
	}{
		{"inherited", agents.Run{Launcher: "codex-custom", Model: "custom-example", Effort: "xhigh"}, false, "", "custom-example"},
		{"outside profile", agents.Run{Launcher: "claude", Model: "example"}, true, "not the Agents' launcher", ""},
		{"unavailable model", agents.Run{Launcher: "codex-custom", Model: "missing"}, true, "not available", ""},
		{"a tier's model", agents.Run{Launcher: "codex-custom", Model: "newer-example"}, false, "not available", ""},
		{"a tier's model on another launcher", agents.Run{Launcher: "agy", Model: "newer-example"}, true, "not available", ""},
		{"premium alias", agents.Run{Launcher: "codex-custom", Model: "premium"}, false, "requires a named model", ""},
		{"explicit premium", agents.Run{Launcher: "codex-custom", Model: "premium"}, true, "", "premium"},
		{"launcher default", agents.Run{Launcher: "agy"}, false, "", "agy-example"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			params := map[string]any{}
			err := s.preparePeerLaunch(t.Context(), machine, tc.run, agents.Named{Model: tc.explicit}, params)
			if tc.want != "" {
				if err == nil || !strings.Contains(i18n.English(err), tc.want) {
					t.Fatalf("want %q, got %v", tc.want, err)
				}
				return
			}
			if err != nil || params["launcher"] != tc.run.Launcher || params["model"] != tc.model {
				t.Fatalf("prepared %+v, %v", params, err)
			}
		})
	}
	s.recordHealth(t.Context(), machine.ID, "codex-custom", healthResult{err: "usage limit reached", kind: errKindUsageLimit, source: healthSourceCheck})
	if err := s.preparePeerLaunch(t.Context(), machine, agents.Run{Launcher: "codex-custom", Model: "custom-example"}, agents.Named{}, map[string]any{}); err == nil || !strings.Contains(err.Error(), "unavailable on this computer") {
		t.Fatalf("exhausted launcher: %v", err)
	}
}

// A launcher that no tier has starts a peer where Main names it for the owner, with the model it named or the launcher's
// own; an Agent is refused it. The owner's word does not reach past the computer's scope, what the computer has, or a
// catalog-only launcher's exact ids.
func TestMainNamesAPeersLauncherForTheOwner(t *testing.T) {
	s, f, _ := modelService(t)
	f.launcherList = []proto.Launcher{{Name: "agy", Agent: "agy", Source: "agy"}, {Name: "claude", Agent: "claude", Source: "shell"}}
	f.agentModels = map[string][]proto.AgentModel{
		"agy":          {{ID: "agy-example", Default: true}},
		"relay":        {{ID: "relay-first", Default: true}, {ID: "relay-large"}},
		"relay-closed": {{ID: "vendor/closed"}},
	}
	if err := s.putSetting(t.Context(), launchersManagedKey, []storedLauncher{
		{ManagedLauncher: proto.ManagedLauncher{Name: "relay", Agent: "codex", BaseURL: "https://gateway.example.com", Model: "relay-large"}},
		{ManagedLauncher: proto.ManagedLauncher{Name: "relay-closed", Agent: "claude", BaseURL: "https://gateway.example.com", Model: "vendor/closed",
			CatalogOnly: true, Models: []proto.ProviderModel{{ID: "vendor/closed"}}}},
	}); err != nil {
		t.Fatal(err)
	}
	putTierProfiles(t, s, "economy", map[string]ModelTier{"ui": {Launcher: "agy", Model: "agy-example"}, "quick": {Launcher: "agy"}}, nil)
	setModel(t, s, "agent.new", ModelBinding{Provider: "launcher.agy"})
	setLaunchPolicy(t, s, &launchpolicy.Rules{Machines: map[string]launchpolicy.Scope{"box": {DenyLaunchers: []string{"relay", "agy"}}}})
	for _, tc := range []struct {
		name, machine string
		run           agents.Run
		byMain        bool
		want, model   string
	}{
		{"an Agent names it", "server", agents.Run{Launcher: "relay", Model: "relay-large"}, false, `not the Agents' launcher or one of an active tier; choose an active tier (tier "quick": agy; tier "ui": agy/agy-example; the Agents' launcher: agy)`, ""},
		{"Main names it", "server", agents.Run{Launcher: "relay", Model: "relay-large", Effort: "high"}, true, "", "relay-large"},
		{"with the launcher's own model", "server", agents.Run{Launcher: "relay"}, true, "", "relay-large"},
		{"explicit model on an open launcher", "server", agents.Run{Launcher: "relay", Model: "agy-example"}, true, "", "agy-example"},
		{"a catalog-only launcher", "server", agents.Run{Launcher: "relay-closed", Model: "closed"}, true, "It lists: vendor/closed", ""},
		{"a computer that refuses it", "box", agents.Run{Launcher: "relay", Model: "relay-large"}, true, "relay", ""},
		{"a tier's launcher where the computer refuses it", "box", agents.Run{Launcher: "agy", Model: "agy-example"}, true, "agy", ""},
		{"a launcher that is not there", "server", agents.Run{Launcher: "elsewhere"}, true, "elsewhere", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			params := map[string]any{"cwd": "/code/app"}
			err := s.preparePeerLaunch(t.Context(), Device{ID: tc.machine, Name: tc.machine}, tc.run, agents.Named{Model: tc.run.Model != "", Launcher: tc.byMain, ByMain: tc.byMain}, params)
			if tc.want != "" {
				if err == nil || !strings.Contains(i18n.English(err), tc.want) {
					t.Fatalf("want %q, got %v", tc.want, err)
				}
				return
			}
			if err != nil || params["launcher"] != "relay" || params["model"] != tc.model {
				t.Fatalf("prepared %+v, %v", params, err)
			}
		})
	}
}

// The Agents' launcher is the one set now, not the one at the time the profiles were made.
func TestPeerLaunchFollowsTheCurrentAgentsLauncher(t *testing.T) {
	s, f, _ := modelService(t)
	f.launcherList = []proto.Launcher{{Name: "codex", Agent: "codex", Source: "shell"}, {Name: "claude", Agent: "claude", Source: "shell"}}
	f.agentModels = map[string][]proto.AgentModel{"codex": {{ID: "codex-example", Default: true}}}
	putTierProfiles(t, s, "economy", map[string]ModelTier{"review": {Launcher: "claude"}}, nil)
	run := agents.Run{Launcher: "codex"}
	if err := s.preparePeerLaunch(t.Context(), Device{ID: "server"}, run, agents.Named{}, map[string]any{}); err == nil {
		t.Fatal("a launcher neither set nor in a tier started an Agent")
	}
	setModel(t, s, "agent.new", ModelBinding{Provider: "launcher.codex"})
	params := map[string]any{}
	if err := s.preparePeerLaunch(t.Context(), Device{ID: "server"}, run, agents.Named{}, params); err != nil || params["launcher"] != "codex" {
		t.Fatalf("the Agents' launcher now: %v, %v", params, err)
	}
}

func storedTiers(t *testing.T, s *Service) (models.ProfileSet, models.ProfileState) {
	t.Helper()
	ps, _, err := s.readModelProfiles(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	st, err := s.readModelProfileState(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return ps, st
}

func tierOf(ps models.ProfileSet, profile, tier string) (ModelTier, bool) {
	for _, p := range ps.Profiles {
		if p.ID == profile {
			t, ok := p.Tiers[tier]
			return t, ok
		}
	}
	return ModelTier{}, false
}

// persona_settings model_profiles.tiers: a set is checked before the card, shown on it for every profile it changes,
// and saved at the revision of the card once the user approves; a conflict saves nothing.
func TestModelTiersSetting(t *testing.T) {
	ctx := context.Background()
	f := newFakeHub().withMachine()
	f.launcherList = []proto.Launcher{{Name: "claude"}, {Name: "fast", Model: "m-fast"}}
	s := newTestService(t, f)
	putTierProfiles(t, s, "economy", map[string]ModelTier{"standard": {Launcher: "claude"}}, nil)
	tool := func(args string) (string, bool) {
		r := s.Tool(ctx, ToolCall{Name: "persona_settings", Arguments: json.RawMessage(args), MachineID: "server", SessionID: "c1"})
		return r.Content[0].Text, r.IsError
	}
	set := func(value string) (string, bool) {
		return tool(`{"action":"set","key":"model_profiles.tiers","value":` + value + `}`)
	}

	if out, _ := tool(`{"action":"list","prefix":"model_profiles."}`); !strings.Contains(out, "model_profiles.tiers get,set") {
		t.Fatalf("list:\n%s", out)
	}
	// Refused before any card: a launcher no computer has, a bad model id, nothing to set.
	for _, bad := range []string{`{"tier":"review","launcher":"nope"}`, `{"tier":"review","launcher":"fast","model":"a b"}`,
		`{"tier":"review"}`, `{"tier":"Review","launcher":"fast"}`, `{"tier":"review","launcher":"fast","colour":"red"}`} {
		if out, isErr := set(bad); !isErr || len(s.pendingQuestions()) != 0 {
			t.Fatalf("%s: %s", bad, out)
		}
	}
	if out, _ := set(`{"tier":"review","launcher":"nope"}`); !strings.Contains(out, "fast") {
		t.Fatalf("an unknown launcher does not say which there are: %s", out)
	}

	// Added in every profile directly with no card, returning before → after naming both.
	out, isErr := set(`{"tier":"review","launcher":"fast","model":"m-review","effort":"high","description":"Code review"}`)
	if isErr || len(s.pendingQuestions()) != 0 || !strings.Contains(out, "economy, performance") {
		t.Fatalf("add: %s (err=%v pending=%d)", out, isErr, len(s.pendingQuestions()))
	}
	for _, w := range []string{"Economy · review", "Performance · review", "fast · m-review · high — Code review"} {
		if !strings.Contains(out, w) {
			t.Errorf("add output %q lacks %q", out, w)
		}
	}
	ps, st := storedTiers(t, s)
	want := ModelTier{Launcher: "fast", Model: "m-review", Effort: "high", Description: "Code review"}
	for _, id := range []string{"economy", "performance"} {
		if got, _ := tierOf(ps, id, "review"); got != want {
			t.Fatalf("%s review: %+v", id, got)
		}
	}
	// one event for the edit, naming each profile it changed
	if last := st.Events[len(st.Events)-1]; last.Action != "save" || last.By.Kind != "assistant" ||
		strings.Join(last.Changed, " ") != "economy.tiers.review performance.tiers.review" {
		t.Fatalf("history: %+v", st.Events)
	}

	// A field left out keeps the tier's own; a different launcher drops the old one's model and effort.
	if out, isErr := set(`{"tier":"review","description":"Careful review","profiles":["economy"]}`); isErr || len(s.pendingQuestions()) != 0 {
		t.Fatalf("description: %s", out)
	}
	ps, _ = storedTiers(t, s)
	if got, _ := tierOf(ps, "economy", "review"); got != (ModelTier{Launcher: "fast", Model: "m-review", Effort: "high", Description: "Careful review"}) {
		t.Fatalf("partial edit: %+v", got)
	}
	if got, _ := tierOf(ps, "performance", "review"); got != want {
		t.Fatalf("profiles was not kept to: %+v", got)
	}
	// A title is what people call the kind of work: it changes nothing the tier runs on, and stays with it on another launcher.
	if out, isErr := set(`{"tier":"review","title":"审查"}`); isErr || !strings.Contains(out, "审查: fast · m-review · high") {
		t.Fatalf("title: %s", out)
	}
	want.Title = "审查"
	ps, _ = storedTiers(t, s)
	if got, _ := tierOf(ps, "performance", "review"); got != want {
		t.Fatalf("a title changed the tier: %+v", got)
	}
	if out, _ := tool(`{"action":"get","key":"model_profiles.tiers"}`); !strings.Contains(out, "  - review (审查) = fast · m-review · high — Code review") {
		t.Fatalf("get does not say what people call it:\n%s", out)
	}
	if out, isErr := set(`{"tier":"review","launcher":"claude","profiles":["performance"]}`); isErr || len(s.pendingQuestions()) != 0 {
		t.Fatalf("launcher: %s", out)
	}
	ps, _ = storedTiers(t, s)
	if got, _ := tierOf(ps, "performance", "review"); got != (ModelTier{Launcher: "claude", Description: "Code review", Title: "审查"}) {
		t.Fatalf("a new launcher kept the old model: %+v", got)
	}
	if out, _ := set(`{"tier":"review","launcher":"claude","profiles":["performance"]}`); !strings.Contains(out, "Nothing to change") {
		t.Fatalf("no-op: %s", out)
	}
	// A new tier in a profile that lacks it needs its launcher.
	if out, isErr := set(`{"tier":"bulk","model":"m-fast"}`); !isErr || !strings.Contains(out, "give its launcher") {
		t.Fatalf("new without launcher: %s", out)
	}

	// Removed directly with before → after summary.
	if out, isErr := set(`{"tier":"review","remove":true}`); isErr || len(s.pendingQuestions()) != 0 || !strings.Contains(out, "Economy · review") || !strings.Contains(out, "Removed") {
		t.Fatalf("remove: %s", out)
	}
	ps, _ = storedTiers(t, s)
	if _, ok := tierOf(ps, "performance", "review"); ok {
		t.Fatal("not removed")
	}
	if out, isErr := set(`{"tier":"review","remove":true}`); !isErr {
		t.Fatalf("removing what no profile has: %s", out)
	}
	if out, _ := tool(`{"action":"get","key":"model_profiles.tiers"}`); !strings.Contains(out, "- Economy (economy), in use:\n  - standard = claude") ||
		!strings.Contains(out, "- Performance (performance): no tiers") {
		t.Fatalf("get:\n%s", out)
	}
}

// The New Agent form's presets: the profile in use's tiers this machine can start, for the Agents' picker only.
func TestPickerTiers(t *testing.T) {
	f := newFakeHub().withMachine()
	f.launcherList = []proto.Launcher{{Name: "claude"}, {Name: "fast", Model: "m-fast"}}
	s := newTestService(t, f)
	get := func(path string) map[string]json.RawMessage {
		t.Helper()
		w := request(s, http.MethodGet, path, "")
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
		var out map[string]json.RawMessage
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	for _, path := range []string{"/api/v1/machines/server/launchers", "/api/v1/model-config"} {
		if out := get(path); out["tiers"] != nil {
			t.Fatalf("%s: tiers with no profiles: %s", path, out["tiers"])
		}
	}
	putTierProfiles(t, s, "economy", map[string]ModelTier{
		"review": {Launcher: "fast", Model: "m-review", Effort: "high", Description: "Code review", Title: "审查"},
		"gone":   {Launcher: "deleted"}, // a launcher this machine does not have: never offered
		"quick":  {Launcher: "claude"},
	}, nil)
	out := get("/api/v1/machines/server/launchers")
	var tiers []map[string]string
	if err := json.Unmarshal(out["tiers"], &tiers); err != nil {
		t.Fatal(err)
	}
	if len(tiers) != 2 || tiers[0]["name"] != "quick" || tiers[1]["name"] != "review" || tiers[1]["launcher"] != "fast" ||
		tiers[1]["model"] != "m-review" || tiers[1]["effort"] != "high" || tiers[1]["description"] != "Code review" {
		t.Fatalf("tiers: %s", out["tiers"])
	}
	if string(out["tiers_profile"]) != `{"id":"economy","name":"Economy"}` {
		t.Fatalf("tiers_profile: %s", out["tiers_profile"])
	}
	// Settings › Models says what the Agents of tasks run on, so it has every tier, also one no computer can start now.
	config := get("/api/v1/model-config")
	if err := json.Unmarshal(config["tiers"], &tiers); err != nil {
		t.Fatal(err)
	}
	if len(tiers) != 3 || tiers[0]["name"] != "gone" || tiers[2]["title"] != "审查" || string(config["tiers_profile"]) != string(out["tiers_profile"]) {
		t.Fatalf("the configuration's tiers: %s of %s", config["tiers"], config["tiers_profile"])
	}
	// Hidden in Model providers, fast still runs (#4661): its tier stays among the presets, though fast leaves the list.
	if err := s.putSetting(context.Background(), launchersHiddenKey, []string{"fast"}); err != nil {
		t.Fatal(err)
	}
	if out := get("/api/v1/machines/server/launchers"); !strings.Contains(string(out["tiers"]), `"review"`) || strings.Contains(string(out["launchers"]), `"fast"`) {
		t.Fatalf("hidden fast: tiers %s launchers %s", out["tiers"], out["launchers"])
	}
	if err := s.putSetting(context.Background(), launchersHiddenKey, []string{}); err != nil {
		t.Fatal(err)
	}
	if out := get("/api/v1/machines/server/launchers?purpose=assistant"); out["tiers"] != nil {
		t.Fatal("the main chat's picker got the Agents' presets")
	}
	putTierProfiles(t, s, "", map[string]ModelTier{"quick": {Launcher: "claude"}}, nil)
	if out := get("/api/v1/machines/server/launchers"); out["tiers"] != nil {
		t.Fatal("presets with no profile in use")
	}
}

// A model saved before tiers were held to the model id rule blocks nothing: the templates leave it out, an edit of
// something else passes over it, and a tier edit checks only the tier it edits.
func TestLegacyTierModelBlocksNothing(t *testing.T) {
	s, _, st := modelService(t)
	ctx := context.Background()
	for _, id := range []string{"assistant", "agent.new"} {
		if err := st.PutSetting(ctx, modelRecordKey(id), modelRecord{Revision: 1, Binding: ModelBinding{Provider: "launcher.claude", Model: "old+model"}}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.getModelTiers(ctx); err != nil {
		t.Fatal(err)
	}
	seeded, _ := storedTiers(t, s)
	for _, p := range seeded.Profiles {
		if p.Tiers["strong"].Model != "" || p.Tiers["standard"].Model != "" {
			t.Fatalf("a template copied a model that is no model id: %+v", p.Tiers)
		}
	}
	old := map[string]ModelTier{"strong": {Launcher: "claude", Model: "old+model"}, "standard": {Launcher: "claude", Model: "old+model"}}
	storeProfiles(t, st, ModelProfile{ID: "economy", Name: "Economy", Tiers: old}, ModelProfile{ID: "performance", Name: "Performance"})
	useProfile(t, s, "economy")
	ps, _ := storedTiers(t, s)
	good, err := settings.ParseTierEdit(json.RawMessage(`{"tier":"strong","model":"good-model","profiles":["economy"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.settingsTool.ProposeTierEdit(tierProfiles(ps.Profiles), ps.Revision, good); err != nil {
		t.Fatalf("fixing one tier stopped on the other: %v", err)
	}
	bad, err := settings.ParseTierEdit(json.RawMessage(`{"tier":"standard","model":"bad+model","profiles":["economy"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.settingsTool.ProposeTierEdit(tierProfiles(ps.Profiles), ps.Revision, bad); err == nil {
		t.Fatal("an edit to a model that is no model id was accepted")
	}
}

func TestTierCardOnUnsavedTemplates(t *testing.T) {
	ctx := context.Background()
	f := newFakeHub().withMachine()
	f.launcherList = []proto.Launcher{{Name: "claude"}}
	s := newTestService(t, f)
	record := func(model string) {
		if err := s.store().PutSetting(ctx, modelRecordKey("agent.new"), modelRecord{Revision: 1, Binding: ModelBinding{Provider: "launcher.claude", Model: model}}); err != nil {
			t.Error(err)
		}
	}
	record("model-a")
	change, err := s.setModelTiers(ctx, json.RawMessage(`{"tier":"standard","description":"Everyday"}`))
	if err != nil || change == nil || change.apply == nil {
		t.Fatalf("prepare tier edit: change=%+v err=%v", change, err)
	}
	record("model-b")
	if out, err := change.apply(ctx); err == nil || !strings.Contains(err.Error(), "changed after the card") {
		t.Fatalf("applied over a changed configuration: out=%q err=%v", out, err)
	}
	if ps, _ := storedTiers(t, s); len(ps.Profiles) != 0 {
		t.Fatalf("saved: %+v", ps)
	}
}

// A rollback can put a profile deleted since back in use: the snapshot and a start on a tier say so.
func TestDeletedProfileInUse(t *testing.T) {
	s, _, _ := modelService(t)
	putTierProfiles(t, s, "gone", map[string]ModelTier{"quick": {Launcher: "claude"}}, nil)
	if _, err := s.tierModel(context.Background(), "quick"); err == nil || !strings.Contains(err.Error(), "no longer exists") {
		t.Fatalf("tier: %v", err)
	}
	if got := s.machineModelProfile(context.Background()); got.Status != "missing" || got.ID != "gone" {
		t.Fatalf("model_profile: %+v", got)
	}
}

func TestPeerLaunchNamesACatalogOnlyLaunchersExactIDs(t *testing.T) {
	s := newTestService(t, newFakeHub())
	if err := s.putSetting(t.Context(), launchersManagedKey, []storedLauncher{{ManagedLauncher: proto.ManagedLauncher{
		Name: "wrapped", Agent: "claude", BaseURL: "https://gateway.example.com", Model: "vendor/model-a[1m]", CatalogOnly: true,
		Models: []proto.ProviderModel{{ID: "vendor/model-a[1m]"}, {ID: "vendor/model-b"}},
	}}}); err != nil {
		t.Fatal(err)
	}
	setModel(t, s, "agent.new", ModelBinding{Provider: "launcher.wrapped", Model: "vendor/model-a[1m]"})
	err := s.preparePeerLaunch(t.Context(), Device{ID: "server"}, agents.Run{Launcher: "wrapped", Model: "model-a"}, agents.Named{Model: true}, map[string]any{})
	if err == nil || !strings.Contains(i18n.English(err), `It lists: vendor/model-a[1m], vendor/model-b`) {
		t.Fatalf("refusal of a misspelt catalog id: %v", err)
	}
	params := map[string]any{}
	if err := s.preparePeerLaunch(t.Context(), Device{ID: "server"}, agents.Run{Launcher: "wrapped", Model: "vendor/model-a[1m]"}, agents.Named{Model: true}, params); err != nil || params["model"] != "vendor/model-a[1m]" {
		t.Fatalf("exact catalog id: %+v, %v", params, err)
	}
}

func TestBulkTierEditIsOneRevisionAndOneReceipt(t *testing.T) {
	s, _, store := modelService(t)
	call := func(args string, wantError bool) string {
		t.Helper()
		r := s.Tool(t.Context(), ToolCall{Name: "persona_settings", MachineID: "server", SessionID: "c1", Arguments: json.RawMessage(args)})
		if r.IsError != wantError {
			t.Fatalf("%s: %+v", args, r)
		}
		return r.Content[0].Text
	}
	const set = `{"action":"set","key":"model_profiles.tiers",`
	const patch = `"value":{"all":true,"except":["keep"],"model":"next","effort":"high","speed":"fast","permission_mode":"plan","description":"Shared"}}`
	out := call(set+`"dry_run":true,`+patch, false)
	if strings.Count(out, "receipt: ") != 1 || !strings.Contains(out, `"dry_run":true`) {
		t.Fatal(out)
	}
	if ps, state := storedTiers(t, s); len(ps.Profiles) != 0 || state.Active != "" || len(state.Events) != 0 {
		t.Fatalf("dry run seeded profiles: %+v, %+v", ps, state)
	}
	old := ModelTier{Launcher: "claude", Model: "old", Title: "Daily"}
	putTierProfiles(t, s, "economy", map[string]ModelTier{"a": old, "b": old, "keep": old}, map[string]ModelTier{"c": old})
	out = call(`{"action":"describe","key":"model_profiles"}`, true)
	if !strings.Contains(out, "Did you mean model_profiles.tiers?") {
		t.Fatal(out)
	}
	out = call(`{"action":"describe","key":"model_profiles.tiers"}`, false)
	for _, field := range []string{`"tier"`, `"tiers"`, `"all"`, `"except"`, "apply_to_idle_sessions", "dry_run"} {
		if !strings.Contains(out, field) {
			t.Fatalf("describe missing %s: %s", field, out)
		}
	}
	before, puts := profileStoreSnapshot(store.memStore)
	call(set+`"value":{"tiers":["a","b"],"model":"next"}}`, true) // The second profile has neither.
	out = call(set+`"dry_run":true,`+patch, false)
	if !strings.Contains(out, "economy · a, b") || !strings.Contains(out, "performance · c") || strings.Count(out, "receipt: ") != 1 {
		t.Fatal(out)
	}
	requireProfileStoreUnchanged(t, store.memStore, before, puts)
	out = call(set+patch, false)
	if !strings.Contains(out, "Saved 3 tier changes.") || strings.Count(out, "receipt: ") != 1 {
		t.Fatal(out)
	}
	ps, state := storedTiers(t, s)
	if ps.Revision != 2 || len(state.Events) != 1 || strings.Join(state.Events[0].Changed, ",") != "economy.tiers.a,economy.tiers.b,performance.tiers.c" {
		t.Fatalf("revision %d, events %+v", ps.Revision, state.Events)
	}
	want := ModelTier{Launcher: "claude", Model: "next", Effort: "high", Speed: "fast", PermissionMode: "plan", Description: "Shared", Title: "Daily"}
	if len(ps.Profiles[0].Tiers) != 3 || len(ps.Profiles[1].Tiers) != 1 || ps.Profiles[0].Tiers["keep"] != old ||
		ps.Profiles[0].Tiers["a"] != want || ps.Profiles[0].Tiers["b"] != want || ps.Profiles[1].Tiers["c"] != want {
		t.Fatalf("tiers: %+v", ps.Profiles)
	}
	before, puts = profileStoreSnapshot(store.memStore)
	out = call(set+patch, false)
	if !strings.Contains(out, "Nothing to change") || strings.Count(out, "receipt: ") != 1 {
		t.Fatal(out)
	}
	requireProfileStoreUnchanged(t, store.memStore, before, puts)
}

func TestFirstTierSetMatchingTemplatesActivatesTheProfile(t *testing.T) {
	for _, selector := range []string{`"tier":"standard"`, `"all":true`} {
		s, _, _ := modelService(t)
		setModel(t, s, "agent.new", ModelBinding{Provider: "launcher.claude", Model: "template-model"})
		r := s.Tool(t.Context(), ToolCall{Name: "persona_settings", MachineID: "server", SessionID: "conv1",
			Arguments: json.RawMessage(`{"action":"set","key":"model_profiles.tiers","value":{` + selector + `,"speed":""}}`)})
		got, err := s.tierModel(t.Context(), "standard")
		_, state := storedTiers(t, s)
		if r.IsError || err != nil || got.Model != "template-model" || len(state.Events) != 1 || state.Events[0].Action != "seed" {
			t.Fatalf("%s: result %+v, tier %+v, %v, events %+v", selector, r, got, err, state.Events)
		}
	}
}
