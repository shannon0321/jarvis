package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/planwire"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/launchpolicy"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// A new Agent's launcher on the computer it starts on (#2640, launcher_fit.go).

// launcherFitHub: Model configuration › Agents runs "gateway", which only box has (a ~/.zshrc function there); l4 has
// Claude Code and a launcher of its own; the hub machine's list can't be read.
func launcherFitHub(t *testing.T) (*Service, *fakeHub) {
	t.Helper()
	f := newFakeHub().withMachine()
	f.sessions["l4"], f.sessions["box"] = nil, nil
	f.devices = []Device{
		{ID: "server", Name: "server", Home: "/home/me", Online: true, Reachable: true},
		{ID: "l4", Name: "l4", Home: "/home/me", Online: true, Reachable: true, ClaudeVersion: "2.1.0"},
		{ID: "box", Name: "box", Home: "/Users/me", Online: true, Reachable: true, ClaudeVersion: "2.1.0"},
	}
	f.zshrc = map[string][]proto.Launcher{
		"l4":  {{Name: "other", Source: "zshrc"}},
		"box": {{Name: "gateway", Source: "zshrc"}},
	}
	s := newServiceOn(t, f, &profileTaskStore{memStore: &memStore{}, plans: map[string]managerstore.TaskPlanRow{}}) // plans and settings
	setModel(t, s, "agent.new", ModelBinding{Provider: "launcher.gateway", Model: "gw-model", Effort: "high"})
	return s, f
}

func planID(t *testing.T, res string) string {
	t.Helper()
	id := regexp.MustCompile(`plan_[0-9a-f]+`).FindString(res)
	if id == "" {
		t.Fatalf("no plan in %q", res)
	}
	return id
}

// A default the computer lacks: the plan card already names the launcher that will run there (claude, with its own
// default model) and its why says so; the task starts on it, even with the default's failed start on record there.
func TestDefaultLauncherTheComputerLacksIsSwappedAndSaid(t *testing.T) {
	s, f := launcherFitHub(t)
	ctx := context.Background()
	// The first try, before this fix, failed in the terminal: a record that would hold the default there.
	s.recordHealth(ctx, "l4", "gateway", healthResult{err: "zsh:1: command not found: gateway", source: healthSourceStart, kind: errKindNotInTerminal})
	res, err := s.planTasksIn(ctx, "conv9", PlanTask{Title: "Ping", Permission: "bypassPermissions", Prompt: "Reply with pong", Machine: "l4", Cwd: "~/code/app"})
	if err != nil {
		t.Fatal(err)
	}
	id := planID(t, res)
	p, err := s.loadPlan(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	task := p.Tasks[0]
	if task.Machine != "l4" || task.Launcher != "claude" || task.Model != "" || task.Effort != "" ||
		!strings.Contains(task.Why, "gateway") || !strings.Contains(task.Why, "claude") {
		t.Fatalf("the plan does not show what runs: %+v", task)
	}
	waitFor(t, "the start", func() bool { return len(startsOf(f)) == 1 })
	st := startsOf(f)[0]
	if _, model := st["model"]; st["launcher"] != "claude" || model || !unset(st["effort"]) || taskStartMachines(f)[0] != "l4" {
		t.Fatalf("started with %v", st)
	}
	todoID := todoIDOfPlan(t, s, id)
	waitFor(t, "the agent linked", func() bool { return len(todoNow(s, todoID).Agents) == 1 })
	if e := todoNow(s, todoID).StartError; e != "" {
		t.Fatalf("start error: %s", e)
	}

	// New Agent in the apps with no launcher picked, and a message resuming an Agent started outside Persona.
	params, err := s.AgentStartParams(ctx, AgentStartParams{MachineID: "l4", Params: map[string]any{"cwd": "/home/me/code", "launcher": ""}})
	if err != nil || params["launcher"] != "claude" || params["model"] != nil || params["effort"] != nil {
		t.Fatalf("new agent: %v %v", params, err)
	}
	params, err = s.AgentResumeParams(ctx, AgentResumeParams{MachineID: "l4", SessionID: "outside-1", Params: map[string]any{}})
	if err != nil || params["launcher"] != "claude" || params["model"] != nil {
		t.Fatalf("resume: %v %v", params, err)
	}
	if params, _ = s.AgentResumeParams(ctx, AgentResumeParams{MachineID: "box", SessionID: "outside-2", Params: map[string]any{}}); params["launcher"] != "gateway" {
		t.Fatalf("resume on box: %v", params)
	}
}

func TestTaskPlanTierLauncherTheComputerLacksIsRefused(t *testing.T) {
	s, f := launcherFitHub(t)
	ctx := context.Background()
	saveTier(t, s, "standard", ModelTier{Launcher: "gateway", Model: "gw-big", Effort: "max"})
	_, err := s.planTasksIn(ctx, "conv9", PlanTask{Title: "Ping", Permission: "bypassPermissions", Prompt: "Reply with pong", Machine: "l4", Cwd: "~/code/app", Tier: "standard"})
	if err == nil || !strings.Contains(err.Error(), "task 1: ") || !strings.Contains(err.Error(), "gateway") ||
		!strings.Contains(err.Error(), "claude, other") {
		t.Fatalf("task_plan: %v", err)
	}
	if starts := startsOf(f); len(starts) != 0 {
		t.Fatalf("a tab opened: %v", starts)
	}
}

// A planned tier whose launcher the destination has is kept on the card and reaches the start with its whole preset.
func TestTaskPlanTierWithItsLauncherPresentKeepsThePreset(t *testing.T) {
	s, f := launcherFitHub(t)
	ctx := context.Background()
	f.mu.Lock()
	f.zshrc["box"] = []proto.Launcher{{Name: "gateway", Source: "zshrc", Agent: "codex"}}
	f.mu.Unlock()
	saveTier(t, s, "standard", ModelTier{Launcher: "gateway", Model: "gw-big", Effort: "max", Speed: "fast"})
	res, err := s.planTasksIn(ctx, "conv9", PlanTask{Title: "Ping", Permission: "bypassPermissions", Prompt: "Reply with pong", Machine: "box", Cwd: "~/code/app", Tier: "standard"})
	if err != nil {
		t.Fatal(err)
	}
	id := planID(t, res)
	p, err := s.loadPlan(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if task := p.Tasks[0]; task.Tier != "standard" || task.Launcher != "" {
		t.Fatalf("the plan did not keep the explicit tier: %+v", task)
	}
	waitFor(t, "the preset's start", func() bool { return len(startsOf(f)) == 1 })
	if st := startsOf(f)[0]; st["launcher"] != "gateway" || st["model"] != "gw-big" || st["effort"] != "max" || st["speed"] != "fast" {
		t.Fatalf("the preset did not reach the start: %v", st)
	}
}

// Refusal at dispatch: a tier whose launcher was present while the card was made but is gone before session.start
// starts nothing and records the refusal on the to-do (#12032).
func TestExplicitTierRefusedAtDispatchWhenLauncherDisappears(t *testing.T) {
	s, f := launcherFitHub(t)
	ctx := context.Background()
	saveTier(t, s, "standard", ModelTier{Launcher: "gateway", Model: "gw-big", Effort: "max"})
	id := saveStoredPlan(t, s, "conv9", PlanTask{Title: "Ping", Permission: "bypassPermissions", Prompt: "Reply with pong", Machine: "box", Cwd: "/Users/me/code/app", Tier: "standard"})
	f.mu.Lock()
	f.zshrc["box"] = []proto.Launcher{{Name: "claude", Source: "zshrc"}}
	f.mu.Unlock()
	if _, err := dispatchStoredPlan(ctx, s, id); err != nil {
		t.Fatal(err)
	}
	todoID := todoIDOfPlan(t, s, id)
	waitFor(t, "the refusal", func() bool { return todoNow(s, todoID).StartError != "" })
	if e := todoNow(s, todoID).StartError; !strings.Contains(e, "gateway") || len(startsOf(f)) != 0 {
		t.Fatalf("start error %q, starts %v", e, startsOf(f))
	}
}

// A tier on a computer whose launcher list cannot be read is not second-guessed: the start goes out with the preset,
// as a named launcher already does on an unreadable list (#12032).
func TestExplicitTierOnAnUnreadableLauncherListIsNotRefused(t *testing.T) {
	s, f := launcherFitHub(t)
	ctx := context.Background()
	saveTier(t, s, "standard", ModelTier{Launcher: "gateway", Model: "gw-big", Effort: "max"})
	res, err := s.planTasksIn(ctx, "conv9", PlanTask{Title: "Ping", Permission: "bypassPermissions", Prompt: "Reply with pong", Machine: "server", Cwd: "~/code/app", Tier: "standard"})
	if err != nil {
		t.Fatalf("refused on a guess: %v", err)
	}
	_ = res
	waitFor(t, "the start", func() bool { return len(startsOf(f)) == 1 })
	if st := startsOf(f)[0]; st["launcher"] != "gateway" || st["model"] != "gw-big" || st["effort"] != "max" {
		t.Fatalf("the preset did not reach the start: %v", st)
	}
}

// A tier the start-defaults policy selected for this start is a choice too: a preset whose launcher the computer lacks
// at fit time is refused rather than substituted (#12032). The candidate source says the preset can start (its view
// when the rule chose it), while the computer's live launcher list no longer has gateway: a stale read or a launcher
// removed between selection and the fit.
func TestStartDefaultsPresetTierMissingLauncherIsRefused(t *testing.T) {
	s, f := defaultsHub(t)
	stubStartDefaults(s, func(StartFacts) (StartDefaults, bool) { return fullDefaults("deep"), true })
	s.startCandidates = stubCandidateSource{rows: map[string]startCandidate{
		"deep": {Name: "deep", Launcher: "gateway", Agent: "codex", Available: true},
	}}
	task := defaultsTask()
	task.Machine, task.Cwd = "l4", "/home/me/code/app"
	_, _, err := s.startTaskAgent(context.Background(), &task, false)
	if err == nil || !strings.Contains(err.Error(), "gateway") || !strings.Contains(err.Error(), "claude, other") {
		t.Fatalf("policy start: %v", err)
	}
	if starts := startsOf(f); len(starts) != 0 {
		t.Fatalf("a tab opened: %v", starts)
	}
}

// A launcher the caller named that the computer lacks starts nothing, and the refusal lists what that computer has.
func TestNamedLauncherTheComputerLacksIsRefused(t *testing.T) {
	s, f := launcherFitHub(t)
	ctx := context.Background()
	_, err := s.planTasksIn(ctx, "conv9", PlanTask{Title: "Ping", Prompt: "Reply with pong", Machine: "l4", Cwd: "~/code/app", Launcher: "gateway"})
	if err == nil || !strings.Contains(err.Error(), "task 1: ") || !strings.Contains(err.Error(), "gateway") || !strings.Contains(err.Error(), "claude, other") {
		t.Fatalf("task_plan: %v", err)
	}
	if starts := startsOf(f); len(starts) != 0 {
		t.Fatalf("a tab opened: %v", starts)
	}
	_, err = s.AgentStartParams(ctx, AgentStartParams{MachineID: "l4", Params: map[string]any{"launcher": "gateway"}, Lang: "en"})
	var re *rpc.Error
	if !errors.As(err, &re) || re.Code != CodeBadRequest || !strings.Contains(re.Message, "Launcher gateway isn’t on l4") || !strings.Contains(re.Message, "claude, other") {
		t.Fatalf("new agent: %v", err)
	}
	// Where it is, it runs; so do claude and a managed launcher everywhere.
	if params, err := s.AgentStartParams(ctx, AgentStartParams{MachineID: "box", Params: map[string]any{"launcher": "gateway"}}); err != nil || params["launcher"] != "gateway" {
		t.Fatalf("box: %v %v", params, err)
	}
	if params, err := s.AgentStartParams(ctx, AgentStartParams{MachineID: "l4", Params: map[string]any{"launcher": "claude"}}); err != nil || params["launcher"] != "claude" {
		t.Fatalf("claude: %v %v", params, err)
	}
}

// A computer whose list can't be read (offline, too slow, an old node) is not second-guessed: the default and a named
// launcher go out as they are.
func TestUnreadableLauncherListDoesNotBlock(t *testing.T) {
	s, f := launcherFitHub(t)
	ctx := context.Background()
	res, err := s.planTasksIn(ctx, "conv9", PlanTask{Title: "Ping", Permission: "bypassPermissions", Prompt: "Reply with pong", Machine: "server", Cwd: "~/code/app"})
	if err != nil {
		t.Fatal(err)
	}
	id := planID(t, res)
	p, err := s.loadPlan(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if task := p.Tasks[0]; task.Launcher != "" || task.Why != "" {
		t.Fatalf("changed on a guess: %+v", task)
	}
	waitFor(t, "the start", func() bool { return len(startsOf(f)) == 1 })
	if st := startsOf(f)[0]; st["launcher"] != "gateway" || st["model"] != "gw-model" {
		t.Fatalf("started with %v", st)
	}
	if params, err := s.AgentStartParams(ctx, AgentStartParams{MachineID: "server", Params: map[string]any{"launcher": "gateway"}}); err != nil || params["launcher"] != "gateway" {
		t.Fatalf("new agent: %v %v", params, err)
	}
	// An answer that names none of the node's own launchers is no list either (a node that read its shell names
	// claude at least): l4 says nothing now.
	f.mu.Lock()
	f.zshrc["l4"] = []proto.Launcher{}
	f.mu.Unlock()
	if params, err := s.AgentStartParams(ctx, AgentStartParams{MachineID: "l4", Params: map[string]any{"launcher": "gateway"}}); err != nil || params["launcher"] != "gateway" {
		t.Fatalf("an empty answer: %v %v", params, err)
	}
	if params, err := s.AgentStartParams(ctx, AgentStartParams{MachineID: "l4", Params: map[string]any{}}); err != nil || params["launcher"] != "gateway" || params["model"] != "gw-model" {
		t.Fatalf("an empty answer, the default: %v %v", params, err)
	}
}

// A plan made while the list could not be read swaps at dispatch, and the card then shows it.
func TestDispatchSwapsWhenThePreviewCouldNotTell(t *testing.T) {
	s, f := launcherFitHub(t)
	ctx := context.Background()
	l4 := f.zshrc["l4"]
	f.mu.Lock()
	delete(f.zshrc, "l4") // no list from l4 while the plan was saved
	f.mu.Unlock()
	id := saveStoredPlan(t, s, "conv9", PlanTask{Title: "Ping", Permission: "bypassPermissions", Prompt: "Reply with pong", Machine: "l4", Cwd: "/home/me/code/app"})
	f.mu.Lock()
	f.zshrc["l4"] = l4
	f.mu.Unlock()
	if _, err := dispatchStoredPlan(ctx, s, id); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the start", func() bool { return len(startsOf(f)) == 1 })
	if st := startsOf(f)[0]; st["launcher"] != "claude" || st["model"] != nil {
		t.Fatalf("started with %v", st)
	}
	waitFor(t, "the card", func() bool {
		p, err := s.loadPlan(ctx, id)
		return err == nil && p.Tasks[0].Launcher == "claude" && strings.Contains(p.Tasks[0].Why, "gateway")
	})
}

func TestLauncherInstead(t *testing.T) {
	runtime := proto.Launcher{Name: "dsh", Source: "dsh"}
	codex := proto.Launcher{Name: "codex", Agent: "codex", Source: "zshrc"}
	agy := proto.Launcher{Name: "agy", AgentType: "agy", Source: "agy", Assistant: true}
	codexApp := proto.Launcher{Name: "codex-app", Agent: "codex", Source: "codex_app"}
	for _, c := range []struct {
		m    Device
		list []proto.Launcher
		want string
	}{
		{Device{ClaudeVersion: "2.1.0"}, []proto.Launcher{codex}, "claude"},
		{Device{}, []proto.Launcher{{Name: "claude", Source: "zshrc"}, codex}, "claude"},
		{Device{}, []proto.Launcher{runtime, codex}, "codex"}, // no Claude Code there: the first that takes a prompt
		{Device{}, []proto.Launcher{runtime, agy}, "agy"},     // installed Antigravity CLI
		{Device{}, []proto.Launcher{runtime}, ""},
		{Device{}, nil, ""},
		// the Codex App's launcher is only ever an explicit pick: a default gives way to plain codex, never to it (#10437)
		{Device{}, []proto.Launcher{codexApp, codex}, "codex"},
		{Device{}, []proto.Launcher{codexApp}, ""},
	} {
		if got := launcherInstead(c.m, c.list); got != c.want {
			t.Errorf("launcherInstead(%+v, %v) = %q, want %q", c.m, c.list, got, c.want)
		}
	}
	if got := strings.Join(launcherNamesOn(Device{ClaudeVersion: "2.1.0"}, []proto.Launcher{codex, {Name: "claude"}}), ", "); got != "claude, codex" {
		t.Errorf("names: %s", got)
	}
}

// unset: a start param that says nothing (absent, or "" as the node takes it).
func unset(v any) bool {
	s, _ := v.(string)
	return s == ""
}

// saveTier makes a model profile with tier name in use.
func saveTier(t *testing.T, s *Service, name string, tier ModelTier) {
	t.Helper()
	ctx := context.Background()
	ps := modelProfiles{Revision: 1, Profiles: []ModelProfile{{ID: "p", Name: "P", Tiers: map[string]ModelTier{name: tier}}}}
	if err := s.store().PutSetting(ctx, modelProfilesKey, ps); err != nil {
		t.Fatal(err)
	}
	if err := s.store().PutSetting(ctx, modelProfileStateKey, modelProfileState{Active: "p"}); err != nil {
		t.Fatal(err)
	}
}

// todoIDOfPlan is the todo the first task of started plan id became.
func todoIDOfPlan(t *testing.T, s *Service, id string) string {
	t.Helper()
	p, err := s.loadPlan(context.Background(), id)
	if err != nil || p.Tasks[0].TodoID == "" {
		t.Fatalf("plan %s: %+v %v", id, p, err)
	}
	return p.Tasks[0].TodoID
}

// overrideHub: Agents run "gateway", the profile in use has the tier "quick" on it, and box also has "relay", a launcher of
// another CLI that no tier uses. conv1 is the main conversation.
func overrideHub(t *testing.T) (*Service, *fakeHub) {
	t.Helper()
	s, f := launcherFitHub(t)
	f.mu.Lock()
	f.zshrc["box"] = append(f.zshrc["box"], proto.Launcher{Name: "relay", Source: "zshrc", Agent: "codex"}, proto.Launcher{Name: "claude", Source: "zshrc"})
	f.agentModels = map[string][]proto.AgentModel{
		"gateway": {{ID: "gw-model", Default: true}, {ID: "gw-quick"}, {ID: "claude/gw-routed"}},
		"relay":   {{ID: "relay-small", Default: true}, {ID: "relay-large"}},
		"claude":  {{ID: "claude-example", Default: true}},
	}
	f.mu.Unlock()
	lastSeen(t, s, f.zshrc)
	putTierProfiles(t, s, "economy", map[string]ModelTier{"quick": {Launcher: "gateway", Model: "gw-quick", Effort: "high"}}, nil)
	setSettings(t, s, func(v *Settings) { v.Main = "conv1" })
	if err := s.putSetting(t.Context(), launchersManagedKey, []storedLauncher{{ManagedLauncher: proto.ManagedLauncher{
		Name: "vendorapi", Kind: "api", API: "responses", BaseURL: "https://api.example.com", Model: "model-a"}}}); err != nil {
		t.Fatal(err)
	}
	return s, f
}

func overridePlan(machine, model string, more ...string) json.RawMessage {
	return json.RawMessage(`{"tasks":[{"title":"Ping","prompt":"Reply with pong","done_when":["It says pong"],"machine":"` + machine +
		`","cwd":"~/code/app","effort":"xhigh","model":"` + model + `"` + strings.Join(more, "") + `}]}`)
}

// Main names a launcher for the owner as "<launcher>/<model>", one that no tier uses among them: the task runs on it with
// that model, and the plan keeps both. It once ran the default launcher, which was sent the whole as its model.
func TestMainNamesATasksLauncherWithItsModel(t *testing.T) {
	for _, c := range []struct {
		name, model, tier, launcher, sent string
		remembered, refused               bool
	}{
		{name: "no tier uses it", model: "relay/relay-large", launcher: "relay", sent: "relay-large"},
		{name: "over a tier", model: "relay/relay-large", tier: "quick", launcher: "relay", sent: "relay-large"},
		{name: "its own default model", model: "relay/", launcher: "relay"},
		{name: "a model its list lacks", model: "relay/relay-next", launcher: "relay", sent: "relay-next"},
		{name: "a tier's own launcher", model: "gateway/gw-model", launcher: "gateway", sent: "gw-model"},
		{name: "a vendor is no launcher", model: "vendor/model-a", launcher: "gateway", sent: "vendor/model-a", remembered: true},
		{name: "an id that begins like one", model: "claude/gw-routed", launcher: "gateway", sent: "claude/gw-routed"},
		{name: "an API provider starts no Agent", model: "vendorapi/model-a", launcher: "gateway", sent: "vendorapi/model-a", remembered: true},
		{name: "an unverified model on a tier", model: "gw-next", tier: "quick", refused: true},
		{name: "a remembered model on a tier", model: "gw-next", tier: "quick", launcher: "gateway", sent: "gw-next", remembered: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, f := overrideHub(t)
			if c.remembered {
				s.rememberCustomModel(t.Context(), "box", c.launcher, c.model)
			}
			res, err := s.toolTaskPlan(t.Context(), "conv1", overridePlan("box", c.model, `,"tier":"`+c.tier+`"`))
			if c.refused {
				if err == nil || !strings.Contains(err.Error(), "Model gw-next is not available on launcher gateway") || len(startsOf(f)) != 0 {
					t.Fatalf("unverified model = %v, starts = %v", err, startsOf(f))
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			waitFor(t, "the start", func() bool { return len(startsOf(f)) == 1 })
			start := startsOf(f)[0]
			if model, _ := start["model"].(string); start["launcher"] != c.launcher || model != c.sent || start["effort"] != "xhigh" {
				t.Fatalf("started with %v", start)
			}
			p, err := s.loadPlan(t.Context(), planID(t, res))
			if err != nil {
				t.Fatal(err)
			}
			if named := strings.HasPrefix(c.model, c.launcher+"/"); named && (p.Tasks[0].NamedLauncher != c.launcher || p.Tasks[0].Launcher != c.launcher || p.Tasks[0].Model != c.sent) ||
				!named && p.Tasks[0].NamedLauncher != "" {
				t.Fatalf("the plan does not record what was named: %+v", p.Tasks[0])
			}
		})
	}
}

// What cannot run is refused with the plan, and nothing starts: a launcher that the computer lacks or refuses, one that
// only Main may name, and another launcher's model.
func TestATasksLauncherAndModelAreCheckedBeforeAnythingStarts(t *testing.T) {
	for _, c := range []struct{ name, conversation, machine, model, tier, want string }{
		{"not on that computer", "conv1", "l4", "relay/relay-large", "", "l4 上没有启动器 relay"},
		{"a scope that denies it", "conv1", "server", "relay/relay-large", "", "server"},
		{"another conversation", "side1", "box", "relay/relay-large", "",
			`not the Agents' launcher or one of an active tier; choose an active tier (tier "quick": gateway/gw-quick; the Agents' launcher: gateway/gw-model)`},
		{"another launcher's model", "conv1", "box", "relay-large", "", `relay/relay-large`},
		{"another launcher's model for a tier", "conv1", "box", "relay-large", "quick", `Model relay-large is not available on launcher gateway`},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, f := overrideHub(t)
			f.mu.Lock()
			f.zshrc["server"] = f.zshrc["box"]
			f.mu.Unlock()
			setLaunchPolicy(t, s, &launchpolicy.Rules{Machines: map[string]launchpolicy.Scope{"server": {DenyLaunchers: []string{"relay"}}}})
			var calls []DeviceCall
			ctx := context.WithValue(t.Context(), deviceCallsForTest{}, &calls)
			if c.name == "another launcher's model" {
				s.models.picker = modelcatalog.NewCache("", time.Now, t.Logf)
				if _, err := s.askLauncherModels(t.Context(), "box", "relay", false); err != nil {
					t.Fatal(err)
				}
			}
			_, err := s.toolTaskPlan(ctx, c.conversation, overridePlan(c.machine, c.model, `,"tier":"`+c.tier+`"`))
			if err == nil || !strings.Contains(err.Error(), "Task plan rejected") || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want a rejection with %q, got %v", c.want, err)
			}
			if starts := startsOf(f); len(starts) != 0 {
				t.Fatalf("started %v", starts)
			}
			if c.name == "another launcher's model" {
				f.mu.Lock()
				defer f.mu.Unlock()
				for _, call := range calls {
					if call.Method != assistantwire.DeviceLaunchersModels {
						continue
					}
					var ask struct{ Name string }
					if err := json.Unmarshal(call.Params, &ask); err != nil {
						t.Fatal(err)
					}
					if ask.Name == "relay" {
						t.Fatalf("hint asked the alternative launcher %q", ask.Name)
					}
				}
			}
		})
	}
	s, _ := overrideHub(t)
	if _, err := s.toolTaskPlan(t.Context(), "side1", overridePlan("box", "gateway/gw-model")); err != nil {
		t.Fatalf("another conversation naming a launcher that Agents start on: %v", err)
	}
	// With no profile in use there are no tiers: another conversation still names only the launcher set for Agents.
	s, f := launcherFitHub(t)
	f.mu.Lock()
	f.zshrc["box"] = append(f.zshrc["box"], proto.Launcher{Name: "relay", Source: "zshrc", Agent: "codex"})
	f.mu.Unlock()
	setSettings(t, s, func(v *Settings) { v.Main = "conv1" })
	if _, err := s.toolTaskPlan(t.Context(), "side1", overridePlan("box", "relay/relay-large")); err == nil || !strings.Contains(err.Error(), "not the Agents' launcher") || len(startsOf(f)) != 0 {
		t.Fatalf("another conversation named a launcher with no profile in use: %v, %v", err, startsOf(f))
	}
}

// The other workers of a task start from what the task names, each on its own tier's launcher and model: what the first
// one's start filled in is its own, and the launcher named for the task goes with it only where no tier says otherwise.
func TestAWorkerRunsItsOwnTiersModel(t *testing.T) {
	filled := PlanTask{Machine: "box", Tier: "quick", Launcher: "gateway", Model: "gw-quick", Effort: "high", Permission: "default", defaulted: true,
		callerPick: &startPick{tier: "quick", permission: "default"}}
	preset := PlanTask{Machine: "box", Tier: "quick", Launcher: "gateway", Model: "gw-quick", Permission: "bypassPermissions", defaulted: true,
		callerPick: &startPick{permission: "default"}, startFilled: startFill{preset: true}}
	named := PlanTask{Machine: "box", Launcher: "relay", NamedLauncher: "relay", Model: "relay-large", Effort: "xhigh"}
	retried := named // the owner's Retry with another launcher of that computer, read from the store
	retried.Launcher, retried.Model = "other", ""
	for _, c := range []struct {
		name string
		task PlanTask
		w    planwire.Worker
		want startPick
	}{
		{"another tier", filled, planwire.Worker{Tier: "review"}, startPick{tier: "review"}},
		{"what a policy filled in is the first one's", preset, planwire.Worker{}, startPick{permission: "default"}},
		{"a launcher named for the task goes along", named, planwire.Worker{Machine: "l4"}, startPick{launcher: "relay", model: "relay-large", effort: "xhigh"}},
		{"but not over a tier", named, planwire.Worker{Tier: "review"}, startPick{tier: "review", effort: "xhigh"}},
		{"one fitted to the task's computer stays", PlanTask{Machine: "l4", Launcher: "claude"}, planwire.Worker{Machine: "box"}, startPick{}},
		{"so does one picked for a retry there", retried, planwire.Worker{Machine: "l4"}, startPick{effort: "xhigh"}},
	} {
		if d := planWorkerTask(c.task, c.w); d.launchPick() != c.want {
			t.Errorf("%s: the worker starts with %+v, want %+v", c.name, d.launchPick(), c.want)
		}
	}
}

// The model named for a task is checked against each worker's launcher too.
func TestAWorkersLauncherIsNotSentAnothersModel(t *testing.T) {
	s, f := overrideHub(t)
	putTierProfiles(t, s, "economy", map[string]ModelTier{
		"quick":  {Launcher: "gateway", Model: "gw-quick", Effort: "high"},
		"review": {Launcher: "relay", Model: "relay-small"},
	}, nil)
	workers := `,"workers":[{"title":"app","prompt":"Build it.","tier":"quick"},{"title":"reviewer","prompt":"Review it.","tier":"review"}]`
	_, err := s.toolTaskPlan(t.Context(), "conv1", overridePlan("box", "gw-model", workers))
	if err == nil || !strings.Contains(err.Error(), `worker 2: Model gw-model is not available on launcher relay`) || len(startsOf(f)) != 0 {
		t.Fatalf("want a rejection of worker 2, got %v and starts %v", err, startsOf(f))
	}
}
