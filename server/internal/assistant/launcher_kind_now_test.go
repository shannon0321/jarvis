package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/agents"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// rewrittenAlias is a computer whose alias work ran was when its list was last kept, and runs is since the owner rewrote it.
func rewrittenAlias(t *testing.T, was, is string) (*Service, *fakeHub) {
	s, f, _ := modelService(t)
	list := func(agent string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.zshrc = map[string][]proto.Launcher{"server": {{Name: "claude", Source: "zshrc"}, {Name: "work", Source: "zshrc", Agent: agent}}}
	}
	list(was)
	s.zshrcLaunchers(t.Context(), true)
	list(is)
	return s, f
}

// Which CLI an alias starts is the computer's word now. By the list last kept, the main chat on an alias that ran Codex
// before refused every message, and a Claude Code conversation took a launcher that had become Codex.
func TestARewrittenAliasIsWhatItRunsNow(t *testing.T) {
	t.Run("the main chat's next message", func(t *testing.T) {
		s, f := rewrittenAlias(t, "codex", "")
		setModel(t, s, purposeMain, ModelBinding{Provider: "launcher.work"})
		setSettings(t, s, func(v *Settings) { v.Main, v.MachineID = "main", "server" })
		f.setSessions("server", proto.Session{SessionID: "main", Assistant: true, Agent: "claude", Launcher: "work"})
		if err := s.sendModel(t.Context(), "server", "main", map[string]any{"session_id": "main", "text": "hello"}, s.lang(t.Context())); err != nil {
			t.Error(err)
		}
	})
	for _, tc := range []struct {
		name, was, is string
		refused       bool
	}{{"a pick that fits now", "codex", "", false}, {"a pick that fitted before", "", "codex", true}} {
		t.Run(tc.name, func(t *testing.T) {
			s, f := rewrittenAlias(t, tc.was, tc.is)
			f.setSessions("server", proto.Session{SessionID: "chat", Assistant: true, Agent: "claude", Launcher: "claude"})
			var other *launcherOtherKind
			if err := s.otherKindPick(t.Context(), "server", "chat", "work"); errors.As(err, &other) != tc.refused {
				t.Errorf("refused %v (%v), want %v", !tc.refused, err, tc.refused)
			}
		})
	}
	t.Run("a new conversation's profile", func(t *testing.T) {
		s, _ := rewrittenAlias(t, "codex", "")
		setModel(t, s, "assistant", ModelBinding{Provider: "launcher.work", ConfigDir: "/home/me/.claude-work"})
		params := map[string]any{"launcher": "work"}
		if s.withNewConversationProfile(t.Context(), "server", params); params["config_dir"] != "/home/me/.claude-work" {
			t.Errorf("starts without it: %v", params)
		}
	})
}

// Whose a tool call is asks no computer, and a launcher hidden from the pickers is still what the main chat runs on.
func TestToolCallsOfAHiddenLauncher(t *testing.T) {
	s, f, _ := modelService(t)
	f.zshrc = map[string][]proto.Launcher{"server": {{Name: "claude", Source: "zshrc"}, {Name: "cx", Source: "zshrc", Agent: "codex"}}}
	s.zshrcLaunchers(t.Context(), true)
	setModel(t, s, "assistant", ModelBinding{Provider: "launcher.cx"})
	if err := s.putSetting(t.Context(), launchersHiddenKey, []string{"cx"}); err != nil {
		t.Fatal(err)
	}
	f.slowLaunchers = map[string]bool{"server": true}
	if got := s.callerRuntime(t.Context()); got != "codex" {
		t.Errorf("recorded for %q", got)
	}
}

// A provider kept in Persona is known here: a start on it asks its computer nothing, and a computer whose list does not
// come holds up neither a start nor a plan.
func TestAStoredProvidersStartAsksNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f, _ := modelService(t)
		stored := func(name, agent, rule string) storedLauncher {
			return storedLauncher{ManagedLauncher: proto.ManagedLauncher{Name: name, Agent: agent, BaseURL: "https://gw.example.com", Model: "m1", OwnService: rule}, Share: shareAll}
		}
		putLaunchers(t, s, stored("mine", "", proto.OwnServiceUse), stored("other", "", proto.OwnServiceSkip), stored("deep", "codex", proto.OwnServiceSkip))
		f.mu.Lock()
		f.slowLaunchers, f.calls = map[string]bool{"server": true}, nil
		f.mu.Unlock()
		began := time.Now()
		if _, err := s.AgentStartParams(context.Background(), AgentStartParams{MachineID: "server", Params: map[string]any{"launcher": "mine", "cwd": "/code", "prompt": "x"}}); err != nil {
			t.Fatal(err)
		}
		for range 5 {
			if _, err := s.fitPlanTaskSpeed(context.Background(), &PlanTask{Title: "Inspect", Prompt: "Read it.", Machine: "server", Cwd: "/code", Launcher: "mine"}); err != nil {
				t.Fatal(err)
			}
		}
		if took := time.Since(began); took > time.Second {
			t.Errorf("a start and five tasks wait %s", took)
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, c := range f.calls {
			if c.Device == "server" {
				t.Errorf("the computer is asked for %s", c.Method)
			}
		}
	})
}

// A planned task never gets more rights than Agents are set to: a mode that Antigravity's own list leaves out still
// reaches a provider kept in Persona, and it asks.
func TestAStoredProvidersTaskKeepsItsMode(t *testing.T) {
	for _, mode := range []string{"acceptEdits", "auto"} {
		s, f, _ := modelService(t)
		f.mu.Lock()
		f.launcherList = []proto.Launcher{{Name: "agy", Agent: "agy", Source: "agy", Assistant: true, BuiltinCompanion: true,
			Harness: &proto.HarnessCapabilities{SupportedPermissionModes: []string{"default", "plan", "bypassPermissions"}, DefaultPermissionMode: "bypassPermissions", PersonaMcp: true}}}
		f.mu.Unlock()
		if list := s.lastSeenList(t.Context(), "server"); len(list) != 0 {
			t.Fatal("the fixture has a list already")
		}
		s.zshrcLaunchers(t.Context(), true)
		if own, _ := launcherNamed(s.lastSeenList(t.Context(), "server"), "agy"); own.Harness == nil {
			t.Fatal("the computer's own Antigravity is not described")
		}
		putLaunchers(t, s, storedLauncher{ManagedLauncher: proto.ManagedLauncher{Name: "agy-gw", Agent: "agy", BaseURL: "https://gw.example.com", Model: "m1"}})
		setModel(t, s, "agent.new", ModelBinding{Provider: "launcher.agy-gw", PermissionMode: mode})
		if _, _, err := s.startTaskAgent(t.Context(), &PlanTask{Title: "Inspect", Prompt: "Read it.", Machine: "server", Cwd: "/code"}, false); err != nil {
			t.Fatal(err)
		}
		if got := f.started()[0]["permission_mode"]; got != mode {
			t.Errorf("set to %s, the task starts in %v", mode, got)
		}
	}
}

// a2a_create with no level named takes the caller's own, whatever a runtime's agent calls it.
func TestAPeerLikeItsCaller(t *testing.T) {
	s, f, _ := modelService(t)
	f.zshrc = map[string][]proto.Launcher{"server": {{Name: "claude", Source: "zshrc"}, {Name: "pi", Source: "pi", Agent: "pi"}}}
	f.answerNode(assistantwire.DeviceLaunchersModels, func(_ string, _ json.RawMessage) (any, error) {
		return proto.LauncherModels{Agent: "pi", CatalogFingerprint: "fixture-catalog",
			Models: []proto.AgentModel{{ID: "m-usual", Default: true, Efforts: []string{"off", "low"}}}}, nil
	})
	s.zshrcLaunchers(t.Context(), true)
	run, err := agents.ResolveRun(agents.Run{}, agents.Run{}, proto.Session{SessionID: "x", Status: proto.StatusWorking, Agent: "pi", Launcher: "pi",
		Model: "m-usual", Effort: "off", Efforts: []string{"off", "low"}})
	if err != nil {
		t.Fatal(err)
	}
	machine, params := Device{ID: "server", Name: "server"}, map[string]any{}
	if err := s.preparePeerLaunch(t.Context(), machine, run, agents.Named{}, params); err != nil ||
		params["launcher"] != "pi" || params["model"] != "m-usual" || params["effort"] != "off" {
		t.Fatalf("inherited start = %+v, %v", params, err)
	}
	run.Effort = "unlisted"
	if err := s.preparePeerLaunch(t.Context(), machine, run, agents.Named{Launcher: true, Model: true}, map[string]any{}); err == nil {
		t.Fatal("an unlisted explicit effort was accepted")
	}
}

// Codex takes its first message with the start unless its computer says that it need not: one from before that word says
// nothing.
func TestAnOldComputersCodexNeedsItsFirstMessage(t *testing.T) {
	for _, optional := range []bool{false, true} {
		s, f, _ := modelService(t)
		f.launcherList = []proto.Launcher{{Name: "codex", Agent: "codex", Source: "zshrc", PromptOptional: optional}}
		var out struct {
			Launchers []proto.Launcher `json:"launchers"`
		}
		if err := json.Unmarshal(request(s, "GET", "/api/v1/machines/server/launchers", "").Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		l, _ := launcherNamed(out.Launchers, "codex")
		if l.Harness == nil || l.Harness.PromptOptional != optional {
			t.Errorf("a computer that says %v is told as %+v", optional, l.Harness)
		}
	}
}
