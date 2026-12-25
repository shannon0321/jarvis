package assistant

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/ai"
	"github.com/shannon0321/jarvis/server/internal/assistant/agents"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// catalogEffortNodes are the hub's computers, whose nodes take a listed level wherever they answer without an Agent.
type catalogEffortNodes struct{ *fleetDevs }

func (catalogEffortNodes) NodeAnnounced(_, capability string) bool {
	return capability == nodeproto.CatalogEfforts
}

func announceCatalogEfforts(s *Service) { s.devs = catalogEffortNodes{newFleetDevs()} }

// levelService is a computer with a launcher of each kind, under its CLI's own name and as a wrapper whose name says
// nothing of the CLI. The Codex ones and Antigravity list a level that their CLI's declaration does not have.
func levelService(t *testing.T) (*Service, *fakeHub) {
	s, f, _ := modelService(t)
	plain := []proto.AgentModel{{ID: "m-usual", Default: true}}
	listed := []proto.AgentModel{{ID: "m-usual", Default: true}, {ID: "m-new", Efforts: []string{"low", "persistent"}}}
	variants := []proto.AgentModel{{ID: "m-usual", Default: true}, {ID: "m-small", Efforts: []string{"minimal", "low"}}}
	f.mu.Lock()
	f.zshrc = map[string][]proto.Launcher{"server": {{Name: "claude", Source: "zshrc"}, {Name: "cc", Source: "zshrc"},
		{Name: "codex", Source: "zshrc", Agent: "codex"}, {Name: "cx", Source: "zshrc", Agent: "codex"},
		{Name: "ag", Source: "agy", Agent: "agy", Assistant: true, BuiltinCompanion: true},
		{Name: "grok", Source: "paseo", Agent: "grok"}, {Name: "codex-app", Source: "codex_app", Agent: "codex"}}}
	f.agentModels = map[string][]proto.AgentModel{"claude": plain, "cc": plain, "codex": listed, "cx": listed, "ag": variants, "grok": plain}
	f.mu.Unlock()
	s.zshrcLaunchers(t.Context(), true)
	announceCatalogEfforts(s)
	return s, f
}

// A thinking level is taken or refused alike wherever somebody names one for a launcher: a level its CLI declares, or one
// that only its models' lists name. "auto", a running session's word for its model's own level, is none.
func TestEveryEntryPointTakesTheSameLevels(t *testing.T) {
	claude, codex := []string{"low", "medium", "high", "xhigh", "max"}, []string{"minimal", "low", "medium", "high", "xhigh", "max", "ultra", "persistent"}
	takes := map[string][]string{"claude": claude, "cc": claude, "codex": codex, "cx": codex, "ag": {"minimal", "low", "medium", "high", "xhigh", "max"}}
	runtimes := map[string][]string{"grok": claude, "codex-app": codex[:7]} // no list of theirs is kept in the settings
	clis := map[string]string{"claude": "claude", "cc": "claude", "codex": "codex", "cx": "codex", "ag": "agy"}
	answer := func(code int, body fmt.Stringer) error {
		if code != http.StatusOK {
			return fmt.Errorf("%d %s", code, body)
		}
		return nil
	}
	tool := func(t *testing.T, s *Service, name, args string) error {
		if r := s.Tool(t.Context(), ToolCall{Name: name, MachineID: "server", SessionID: "c1", Arguments: json.RawMessage(args)}); r.IsError {
			return errors.New(r.Content[0].Text)
		}
		return nil
	}
	patch := func(purpose string) func(*testing.T, *Service, string, string) error {
		return func(t *testing.T, s *Service, launcher, level string) error {
			r := modelRequest(s, http.MethodPatch, purpose, fmt.Sprintf(`{"revision":%d,"provider":"launcher.%s","effort":%q}`, purposeOf(t, s, purpose).Revision, launcher, level))
			return answer(r.Code, r.Body)
		}
	}
	task := func(fields string) func(*testing.T, *Service, string, string) error {
		return func(t *testing.T, s *Service, launcher, level string) error {
			r := request(s, "POST", "/api/v1/assistant/tasks", `{"title":"Check","prompt":"Check files","repeat":"interval","every_minutes":30,"enabled":true,`+fmt.Sprintf(fields, launcher, level)+`}`)
			return answer(r.Code, r.Body)
		}
	}
	agent := `"agent_target":{"mode":"new_agent","machine_id":"server","cwd":"/code","launcher":%q,"effort":%q}`
	for name, enter := range map[string]struct {
		by       func(t *testing.T, s *Service, launcher, level string) error
		runtimes bool // it can name a runtime's launcher too
	}{
		"the main chat":          {patch("assistant"), false},
		"what new Agents run on": {patch("agent.new"), false},
		"information processing": {patch("kb"), false},
		"a scheduled chat":       {task(`"launcher":%q,"effort":%q`), false},
		"a scheduled Agent":      {task(agent), true},
		"a scheduled Agent, by the tool": {func(t *testing.T, s *Service, launcher, level string) error {
			return tool(t, s, "schedule_followup", `{"title":"Tool","prompt":"Check files","every":"60m",`+fmt.Sprintf(agent, launcher, level)+`}`)
		}, true},
		"a tier": {func(t *testing.T, s *Service, launcher, level string) error {
			putTierProfiles(t, s, "economy", map[string]ModelTier{"standard": {Launcher: "claude"}}, nil)
			return tool(t, s, "persona_settings", fmt.Sprintf(`{"action":"set","key":"model_profiles.tiers","value":{"tier":"deep","launcher":%q,"effort":%q}}`, launcher, level))
		}, true},
		"a peer's start": {func(t *testing.T, s *Service, launcher, level string) error {
			return s.preparePeerLaunch(t.Context(), Device{ID: "server", Name: "server"}, agents.Run{Launcher: launcher, Effort: level}, agents.Named{Effort: true}, map[string]any{})
		}, false},
		"a message that changes an Agent's model": {func(t *testing.T, s *Service, launcher, level string) error {
			return s.checkAgentSendSettings(t.Context(), Device{ID: "server", Name: "server"}, proto.Session{SessionID: "a1", Agent: clis[launcher], Launcher: launcher, Efforts: []string{"low"}}, "m-new", level, true)
		}, false},
		"a pick for a conversation": {func(t *testing.T, s *Service, launcher, level string) error {
			setSettings(t, s, func(v *Settings) { v.Main, v.MachineID = "chat", "server" })
			pick := proto.ModelPick{Launcher: launcher, Effort: level}
			if clis[launcher] == "codex" {
				pick.Model = "m-new" // a pick is judged by the one model it is for
			}
			_, err := s.pickModel(t.Context(), "chat", "server", pick, i18n.En)
			return err
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := levelService(t)
			check := func(launcher string, want []string) {
				for _, level := range append(slices.Clone(codex), "auto", "huge") {
					if name == "a pick for a conversation" && level == "auto" {
						continue // the one place where it is a word: a running session's
					}
					err := enter.by(t, s, launcher, level)
					if (err == nil) != slices.Contains(want, level) {
						t.Errorf("%s at %q: %v, want it taken: %v", launcher, level, err, slices.Contains(want, level))
					}
					if err != nil && !strings.Contains(err.Error(), "思考") && !strings.Contains(err.Error(), "effort") {
						t.Errorf("%s at %q refused for something else: %v", launcher, level, err)
					}
				}
			}
			for launcher, want := range takes {
				check(launcher, want)
			}
			if enter.runtimes {
				for launcher, want := range runtimes {
					check(launcher, want)
				}
			}
		})
	}
}

// The main chat, a scheduled chat and a background call send their level with every message, and a node from before
// nodeproto.CatalogEfforts refuses one that only a list names, and each that its Antigravity has beyond the usual five. The
// save is refused instead, in words that say what to do; an Agent's start always took such a level.
func TestAnOlderNodeIsSavedNoLevelItRefuses(t *testing.T) {
	patch := func(s *Service, purpose, launcher, level string) (int, string) {
		r := modelRequest(s, http.MethodPatch, purpose, fmt.Sprintf(`{"revision":%d,"provider":"launcher.%s","effort":%q}`, purposeOf(t, s, purpose).Revision, launcher, level))
		return r.Code, r.Body.String()
	}
	for _, tc := range []struct {
		purpose, launcher, level string
		saved                    bool
	}{
		{"assistant", "cx", "persistent", false}, {"assistant", "cx", "ultra", true}, {"assistant", "ag", "minimal", false}, {"assistant", "ag", "max", true},
		{"kb", "cx", "persistent", false}, {"kb", "cx", "ultra", true}, {"agent.new", "cx", "persistent", true},
	} {
		s, _ := levelService(t)
		s.devs = s.devs.(catalogEffortNodes).fleetDevs
		code, body := patch(s, tc.purpose, tc.launcher, tc.level)
		if saved := code == http.StatusOK; saved != tc.saved || !saved && (!strings.Contains(body, "server") || !strings.Contains(body, tc.level)) {
			t.Errorf("%s on %s at %s: %d %s, want it saved: %v", tc.purpose, tc.launcher, tc.level, code, body, tc.saved)
		}
	}
	// One saved while the node took it: the call runs at the launcher's own level, not into a refusal.
	s, _ := levelService(t)
	nodes := newFleetDevs()
	var sent proto.ModelRunParams
	nodes.add("server", "server").call = func(method string, raw json.RawMessage) (any, error) {
		if method == proto.MethodModelRun {
			return proto.ModelRunAnswer{Text: "fine"}, json.Unmarshal(raw, &sent)
		}
		return proto.LauncherModels{Agent: "codex", Models: []proto.AgentModel{{ID: "m-new", Default: true, Efforts: []string{"low", "persistent"}}}}, nil
	}
	for level, devs := range map[string]Devices{"persistent": catalogEffortNodes{nodes}, "": nodes} {
		s.devs = devs
		if _, err := s.modelRun(t.Context(), ai.Config{RunLauncher: "cx", ViaMachine: "server", ReasoningEffort: "persistent"}, ai.Request{}); err != nil || sent.Effort != level {
			t.Errorf("a call saved at persistent runs at %q, %v; want %q", sent.Effort, err, level)
		}
		sent = proto.ModelRunParams{}
	}
}

// A message that another way in brings to an older node goes without a level it refuses: Feishu's /agent runs at the
// level set for Agents, and a scheduled chat's reply on another computer at the main chat's.
func TestAnOlderNodeIsSentNoLevelItRefuses(t *testing.T) {
	s, f := levelService(t)
	var got any
	f.answerNode(DeviceAssistantSend, func(_ string, raw json.RawMessage) (any, error) {
		var p map[string]any
		_ = json.Unmarshal(raw, &p)
		got = p["effort"]
		return map[string]any{"session_id": "chat"}, nil
	})
	older := s.devs.(catalogEffortNodes).fleetDevs
	for _, tc := range []struct {
		devs            Devices
		launcher, level string
		want            any
	}{
		{older, "cx", "persistent", nil}, {older, "ag", "minimal", nil}, {older, "cx", "ultra", "ultra"}, {older, "ag", "max", "max"},
		{older, "cc", "auto", "auto"}, {older, "", "ultra", "ultra"}, {s.devs, "cx", "persistent", "persistent"}, {s.devs, "ag", "minimal", "minimal"},
	} {
		s.devs, got = tc.devs, "nothing"
		if err := s.call(t.Context(), "server", DeviceAssistantSend, map[string]any{"launcher": tc.launcher, "effort": tc.level, "text": "hello"}, nil); err != nil || got != tc.want {
			t.Errorf("%q at %s: the node gets %v (%v), want %v", tc.launcher, tc.level, got, err, tc.want)
		}
	}
	// The hub sends the owner's own reply itself, with what SendParams gives it.
	setSettings(t, s, func(v *Settings) { v.Main, v.MainMachineID = "chat", "server" })
	for devs, want := range map[Devices]any{older: nil, s.devs: "persistent"} {
		s.devs = devs
		p, err := s.SendParams(t.Context(), SendParams{MachineID: "server", SessionID: "chat",
			Params: map[string]any{"text": "hello", "launcher": "cx", "effort": "persistent"}})
		if err != nil || p["effort"] != want {
			t.Errorf("the owner's reply goes at %v (%v), want %v", p["effort"], err, want)
		}
	}
}

// Antigravity's levels are part of its models' ids: a pick of one goes to the node as the model, which every node takes.
func TestAPickThatIsAModelsVariantNeedsNoNewNode(t *testing.T) {
	s, f := levelService(t)
	rows := modelcatalog.Project("agy", proto.LauncherModels{Agent: "agy", Models: []proto.AgentModel{
		{ID: "example-minimal", Name: "Example (Minimal)"}, {ID: "example-high", Name: "Example (High)", Default: true}}}).Models
	f.mu.Lock()
	f.agentModels["ag"] = rows
	f.mu.Unlock()
	s.devs = s.devs.(catalogEffortNodes).fleetDevs
	setSettings(t, s, func(v *Settings) { v.Main, v.MachineID = "chat", "server" })
	for model, taken := range map[string]bool{rows[0].ID: true, "": false} {
		if _, err := s.pickModel(t.Context(), "chat", "server", proto.ModelPick{Launcher: "ag", Model: model, Effort: "minimal"}, i18n.En); (err == nil) != taken {
			t.Errorf("model %q at minimal on an older node: %v, want it taken: %v", model, err, taken)
		}
	}
}

// What the assistant answers with is judged by what the launcher starts now, and one that nobody knows runs Claude Code, as
// for the node: a wrapper that only hub.json names, an alias newer than the list last kept, one that ran Codex when it was
// kept.
func TestAnUnknownLauncherAnswersAsClaudeCode(t *testing.T) {
	for launcher, purposes := range map[string][]string{"wrap": {"assistant"}, "fresh": {"assistant"}, "work": {"assistant", "kb"}} {
		for _, level := range []string{"max", "ultra", "minimal", "none"} {
			s, f, _ := modelService(t)
			plain := []proto.AgentModel{{ID: "m-usual", Default: true}}
			list := func(rows ...proto.Launcher) {
				f.mu.Lock()
				defer f.mu.Unlock()
				f.zshrc = map[string][]proto.Launcher{"server": append([]proto.Launcher{{Name: "claude", Source: "zshrc"}}, rows...)}
			}
			f.agentModels = map[string][]proto.AgentModel{"claude": plain, "wrap": plain, "fresh": plain, "work": plain}
			f.hello.Models.Launchers = map[string][]proto.Launcher{"server": {{Name: "wrap"}}}
			list(proto.Launcher{Name: "work", Source: "zshrc", Agent: "codex"})
			s.zshrcLaunchers(t.Context(), true)
			list(proto.Launcher{Name: "work", Source: "zshrc"}, proto.Launcher{Name: "fresh", Source: "zshrc"})
			announceCatalogEfforts(s)
			for _, purpose := range purposes {
				r := modelRequest(s, http.MethodPatch, purpose, fmt.Sprintf(`{"revision":%d,"provider":"launcher.%s","effort":%q}`, purposeOf(t, s, purpose).Revision, launcher, level))
				if want := level == "max" || purpose == "kb" && level == "none"; (r.Code == http.StatusOK) != want {
					t.Errorf("%s on %s at %s: %d %s, want it saved: %v", purpose, launcher, level, r.Code, r.Body, want)
				}
			}
		}
	}
}

// A direct API provider is no CLI and has no running session that could go back to its own level.
func TestADirectProviderTakesNoAuto(t *testing.T) {
	s, _, _ := modelService(t)
	for level, takes := range map[string]bool{"high": true, "none": true, "auto": false, "ultra": false} {
		err := s.checkBindingEffort(t.Context(), ModelPurpose{ID: "kb", Kind: "api"}, ModelBinding{Provider: "api", Effort: level}, &ModelProvider{ID: "api", Kind: "api"})
		if (err == nil) != takes {
			t.Errorf("a direct provider at %s: %v, want it taken: %v", level, err, takes)
		}
	}
}

// A provider shared with all runs on the owner's computers and on the work ones it names: a level is asked of each kind.
func TestAProviderSharedWithAllIsAskedOnTheOwnersComputer(t *testing.T) {
	s, f := scopeService(t)
	putLaunchers(t, s, storedLauncher{ManagedLauncher: proto.ManagedLauncher{Name: "deep", Agent: "codex", BaseURL: "https://gw.example.com", Model: "m1"}, Share: shareAll, ScopeMachines: []string{"work"}})
	own := s.settings(t.Context()).MachineID
	f.answerNode("launchers.models", func(machine string, _ json.RawMessage) (any, error) {
		if machine != own {
			return nil, fmt.Errorf("%s does not answer", machine)
		}
		return proto.LauncherModels{Agent: "codex", Models: []proto.AgentModel{{ID: "m1", Default: true, Efforts: []string{"low", "persistent"}}}}, nil
	})
	if !s.acceptsEffort(t.Context(), "", "deep", "persistent") {
		t.Error("a tier on deep refuses a level that the owner's computer lists")
	}
}

// A scheduled Agent that names no launcher runs what new Agents run on, and its level is that one's.
func TestAScheduledAgentWithoutALauncherTakesTheDefaultsLevels(t *testing.T) {
	for launcher, want := range map[string]int{"cx": http.StatusOK, "cc": http.StatusBadRequest} {
		s, _ := levelService(t)
		setModel(t, s, "agent.new", ModelBinding{Provider: "launcher." + launcher})
		r := request(s, "POST", "/api/v1/assistant/tasks", `{"title":"Check","prompt":"Check files","repeat":"interval","every_minutes":30,"enabled":true,
			"agent_target":{"mode":"new_agent","machine_id":"server","cwd":"/code","effort":"ultra"}}`)
		if r.Code != want {
			t.Errorf("new Agents run on %s: %d %s, want %d", launcher, r.Code, r.Body, want)
		}
	}
}

// A provider kept in Persona takes, as its own level, what its CLI declares.
func TestAStoredProvidersOwnLevel(t *testing.T) {
	for agent, want := range map[string]map[string]int{"codex": {"ultra": 200, "auto": 400, "huge": 400}, "claude": {"max": 200, "ultra": 400}} {
		for level, code := range want {
			s, _, _ := modelService(t)
			body := fmt.Sprintf(`{"name":"deep","agent":%q,"base_url":"https://gw.example.com","model":"m1","api_key":"sk-test-deep-00000","effort":%q}`, agent, level)
			if r := request(s, "POST", "/api/v1/launchers", body); r.Code != code {
				t.Errorf("a %s provider at %q: %d %s, want %d", agent, level, r.Code, r.Body, code)
			}
		}
	}
}

// Who may run a launcher is asked what its models list: the computers in a provider's scope, not the assistant's.
func TestALevelIsAskedWhereTheLauncherRuns(t *testing.T) {
	s, f := scopeService(t)
	putLaunchers(t, s, storedLauncher{ManagedLauncher: proto.ManagedLauncher{Name: "deep", Agent: "codex", BaseURL: "https://gw.example.com", Model: "m1"}, Share: shareSelected, ScopeMachines: []string{"mac"}})
	f.answerNode("launchers.models", func(machine string, _ json.RawMessage) (any, error) {
		if machine != "mac" {
			return nil, fmt.Errorf("launcher deep is not on %s", machine)
		}
		return proto.LauncherModels{Agent: "codex", Models: []proto.AgentModel{{ID: "m1", Default: true, Efforts: []string{"low", "persistent"}}}}, nil
	})
	if !s.acceptsEffort(t.Context(), "", "deep", "persistent") {
		t.Error("a tier on deep refuses a level that the computer it runs on lists")
	}
}

// A scheduled chat runs at the level it was saved at, with a model of its own too, also when its computer cannot say just
// now what its models list.
func TestAScheduledRunKeepsItsLevel(t *testing.T) {
	for _, model := range []string{"", "m-new"} {
		scheduledRunKeepsItsLevel(t, model)
	}
}

func scheduledRunKeepsItsLevel(t *testing.T, model string) {
	t.Helper()
	s, f := levelService(t)
	if r := request(s, "POST", "/api/v1/assistant/tasks", fmt.Sprintf(`{"title":"Check","prompt":"Check files","repeat":"interval","every_minutes":30,"enabled":true,"launcher":"cx","model":%q,"effort":"persistent"}`, model)); r.Code != http.StatusOK {
		t.Fatalf("save with model %q: %d %s", model, r.Code, r.Body)
	}
	f.answerNode("launchers.models", func(string, json.RawMessage) (any, error) { return nil, errors.New("the CLI did not answer") })
	s.models.cacheMu.Lock() // as after the manager started again
	s.models.cacheAt, s.models.declared, s.models.efforts, s.models.aliases, s.models.have, s.models.defaults = nil, nil, nil, nil, nil, nil
	s.models.cacheMu.Unlock()
	for _, v := range s.taskViews(t.Context()) {
		if task, _ := s.scheduledTask(t.Context(), v.ID); task.Title == "Check" {
			if ex, err := s.taskExecution(t.Context(), task, true); err != nil || ex.Effort != "persistent" {
				t.Errorf("its run with model %q is refused: %v (%+v)", model, err, ex)
			}
			return
		}
	}
	t.Error("the task is not listed")
}

// A save beside a level that not every CLI has judges it before anybody waits for the settings, and once.
func TestAKeptLevelHoldsUpNoSettings(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := levelService(t)
		setModel(t, s, "kb", ModelBinding{Provider: "launcher.cx", Effort: "persistent"})
		rev := purposeOf(t, s, "kb").Revision
		time.Sleep(6 * time.Minute) // the lists kept are old
		f.mu.Lock()
		f.slowLaunchers = map[string]bool{"server": true}
		f.mu.Unlock()
		done := make(chan int)
		go func() {
			done <- modelRequest(s, http.MethodPatch, "kb", fmt.Sprintf(`{"revision":%d,"model":"m-usual"}`, rev)).Code
		}()
		began := time.Now()
		for time.Sleep(time.Millisecond); ; time.Sleep(100 * time.Millisecond) {
			if s.models.mu.TryLock() {
				s.models.mu.Unlock()
				break
			}
		}
		if took := time.Since(began); took > time.Second {
			t.Errorf("the settings are locked for %s", took)
		}
		if code := <-done; code != http.StatusOK {
			t.Errorf("another field is not saved: %d", code)
		}
	})
}

// A level nobody declares has a computer asked for its models: once, and nobody else waits for the settings meanwhile.
func TestASilentComputerHoldsUpNoSettings(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := levelService(t)
		rev, asked := purposeOf(t, s, "agent.new").Revision, 0
		f.answerNode("launchers.models", func(string, json.RawMessage) (any, error) {
			asked++
			f.mu.Unlock()
			time.Sleep(10 * time.Second)
			f.mu.Lock()
			return nil, errors.New("late")
		})
		if s.acceptsEffort(t.Context(), "", "cx", "persistent"); asked != 1 {
			t.Errorf("one computer is asked %d times", asked)
		}
		done := make(chan int)
		go func() {
			done <- modelRequest(s, http.MethodPatch, "agent.new", fmt.Sprintf(`{"revision":%d,"provider":"launcher.cx","effort":"huge"}`, rev)).Code
		}()
		synctest.Wait()
		if !s.models.mu.TryLock() {
			t.Error("the settings are locked while the computer is asked")
		} else {
			s.models.mu.Unlock()
		}
		if code := <-done; code != http.StatusBadRequest {
			t.Errorf("huge is saved: %d", code)
		}
	})
}
