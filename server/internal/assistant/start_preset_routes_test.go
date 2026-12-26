package assistant

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/agents"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A list read in pieces starts with the computers, whole, ahead of far more sessions than one piece holds. Another Agent
// is offered only the launchers a start admits; Main, which names any launcher for the owner, all of them.
func TestPresetsStartTheListAndNameOnlyWhatTheCallerMayStart(t *testing.T) {
	f := newFakeHub().withMachine()
	f.ownModels = true
	s := newServiceOn(t, f, todoTestDB(t)) // A2A needs a durable store
	f.launcherList = []proto.Launcher{{Name: "codex", Agent: "codex", Source: "shell"}, {Name: "claude", Agent: "claude", Source: "shell"},
		{Name: "agy", Agent: "agy", Source: "agy"}}
	putTierProfiles(t, s, "economy", map[string]ModelTier{"ui": {Launcher: "agy", Model: "agy-example"}}, nil)
	setModel(t, s, "agent.new", ModelBinding{Provider: "launcher.codex"})
	setSettings(t, s, func(v *Settings) { v.Main = "main-0001" })
	rows := []proto.Session{{SessionID: "main-0001", Status: proto.StatusIdle, Assistant: true}}
	for i := range 80 {
		rows = append(rows, proto.Session{SessionID: fmt.Sprintf("peer-%04d", i), Status: proto.StatusIdle, Agent: "codex",
			Title: strings.Repeat("t", 80), Attached: true, SourceKind: "runtime",
			Capabilities: &proto.SessionCapabilities{Send: true, StopCause: proto.StopIdle}})
	}
	f.setSessions("server", rows...)
	f.mu.Lock()
	f.devices = []Device{{ID: "server", Online: true, Reachable: true}}
	f.mu.Unlock()

	for caller, want := range map[string][]string{"peer-0000": {"agy", "codex"}, "main-0001": {"agy", "claude", "codex"}} {
		res := s.mcpCall(t.Context(), "server", caller, "a2a_sessions", json.RawMessage(`{"presets":true,"max_bytes":4096}`), caller == "main-0001")
		var page struct {
			Text string `json:"text"`
			Next string `json:"next_cursor"`
		}
		var computers []struct {
			Machine   string          `json:"machine_id"`
			Launchers []string        `json:"launchers"`
			Presets   []agents.Preset `json:"presets"`
		}
		if res.IsError || json.Unmarshal([]byte(resultText(res)), &page) != nil {
			t.Fatalf("%s: %s", caller, resultText(res))
		}
		line, _, more := strings.Cut(page.Text, "\n")
		if !more || page.Next == "" || json.Unmarshal([]byte(line), &computers) != nil || len(computers) != 1 {
			t.Fatalf("%s: the first piece does not start with the computers: %s", caller, page.Text)
		}
		slices.Sort(computers[0].Launchers)
		if c := computers[0]; c.Machine != "server" || !slices.Equal(c.Launchers, want) || len(c.Presets) != 1 || c.Presets[0].Name != "ui" {
			t.Errorf("%s: computers %+v, want launchers %v", caller, c, want)
		}
	}
}

// Every refused start names what would work, so the next call is right: the tiers with their models and the Agents'
// launcher, the launcher's own models, or the efforts it takes.
func TestARefusedPeerLaunchNamesWhatWorks(t *testing.T) {
	s, f, _ := modelService(t)
	f.launcherList = []proto.Launcher{{Name: "codex-custom", Agent: "codex", Source: "shell"}, {Name: "claude", Agent: "claude", Source: "shell"},
		{Name: "agy", Agent: "agy", Source: "agy"}}
	f.agentModels = map[string][]proto.AgentModel{
		"codex-custom": {{ID: "custom-example"}, {ID: "premium", Resolved: "gateway/gpt-astra"}},
		"agy":          {{ID: "agy-example", Default: true}},
	}
	putTierProfiles(t, s, "economy", map[string]ModelTier{
		"review": {Launcher: "codex-custom", Model: "custom-example"},
		"ui":     {Launcher: "agy", Model: "agy-example"},
		"fast":   {Launcher: "agy", Model: "agy-example"},
	}, nil)
	setModel(t, s, "agent.new", ModelBinding{Provider: "launcher.agy"})
	choices := `(tier "fast", "ui": agy/agy-example; tier "review": codex-custom/custom-example; the Agents' launcher: agy)`
	listed := "it lists: custom-example, premium, gateway/gpt-astra"
	for _, tc := range []struct {
		name  string
		run   agents.Run
		named agents.Named
		want  string
	}{
		{"a launcher of no tier", agents.Run{Launcher: "claude"}, agents.Named{},
			`launcher "claude" is not the Agents' launcher or one of an active tier; choose an active tier ` + choices},
		{"a model the list lacks", agents.Run{Launcher: "codex-custom", Model: "missing"}, agents.Named{Model: true},
			`model "missing" is not available on launcher "codex-custom"; ` + listed},
		{"no default model", agents.Run{Launcher: "codex-custom"}, agents.Named{},
			"invalid A2A request: the launcher has no known default model; name a model or an active tier; " + listed + " " + choices},
		{"an effort it does not take", agents.Run{Launcher: "agy", Model: "agy-example", Effort: "turbo"}, agents.Named{Effort: true},
			`effort "turbo" is not one that launcher "agy" takes; it takes: low, medium, high, xhigh, max`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := s.preparePeerLaunch(t.Context(), Device{ID: "server"}, tc.run, tc.named, map[string]any{})
			if err == nil || err.Error() != tc.want {
				t.Fatalf("got %v\nwant %s", err, tc.want)
			}
		})
	}
	ids := []string{"a", "a"}
	for i := range 13 {
		ids = append(ids, fmt.Sprint("m", i))
	}
	if got, want := retryList("it lists:", ids), "; it lists: a, m0, m1, m2, m3, m4, m5, m6, m7, m8, m9, m10, and 2 more"; got != want {
		t.Errorf("a long list: %q, want %q", got, want)
	}
}
