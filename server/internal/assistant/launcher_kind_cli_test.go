package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A computer's list says which CLI every launcher starts from the moment it is read: the node's word, an older node's
// (nothing for Claude Code), and a source under its old name.
func TestLauncherListNamesEveryCLI(t *testing.T) {
	var list launcherList
	raw := fmt.Sprintf(`[{"name":"work","agent_type":"claude"},{"name":"wrapper","agent":"codex","agent_type":"codex"},
		{"name":"grok","agent":"grok","agent_type":"grok","source":"paseo"},{"name":"old"},{"name":"old-cx","agent":"codex"},{"name":"codex"},
		{"name":"kept","source":%q}]`, proto.LegacyLauncherSource("persona"))
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, l := range list {
		got = append(got, l.Name+" "+l.AgentType+" "+l.Source)
	}
	if want := []string{"work claude ", "wrapper codex ", "grok grok paseo", "old claude ", "old-cx codex ", "codex codex ", "kept claude persona"}; !slices.Equal(got, want) {
		t.Fatalf("list = %q, want %q", got, want)
	}
	if err := json.Unmarshal([]byte(`null`), &list); err != nil || list != nil {
		t.Fatalf("a list that did not come = %v, %v, want none", list, err)
	}
}

// nodeRow is a launcher as a current node lists it.
func nodeRow(name, cli, source string, personaMCP bool) proto.Launcher {
	l := proto.Launcher{Name: name, AgentType: cli, Source: source, PromptOptional: personaMCP}
	l.Harness = harnesspolicy.DescribeLauncher(l, personaMCP)
	return l
}

// What the sessions of a launcher the node does not list can do is what the computer says of its own launcher of that
// CLI: a provider kept in Persona, plain claude, a wrapper only hub.json names, one hub.json gives another CLI. The
// Codex App's launcher and another runtime's are no example of it.
func TestALauncherTheNodeDoesNotListIsLikeItsCLI(t *testing.T) {
	ctx := context.Background()
	s, f := scopeService(t)
	app := nodeRow("codex-app", "codex", "codex_app", false)
	other := nodeRow("paseo-codex", "codex", "paseo", false)
	codex := nodeRow("cx", "codex", "zshrc", true)
	claude := nodeRow("cc", "claude", "zshrc", true)
	f.launcherList = []proto.Launcher{app, other, codex, claude}
	f.devices = []Device{{ID: "mac", Name: "mac", Online: true, ClaudeVersion: "2.1.0"}}
	addProvider(t, s, `{"name":"deep","base_url":"https://gw.example.com","agent":"codex","model":"m1","api_key":"sk-test-deep-00000"}`)
	addProvider(t, s, `{"name":"kimi","base_url":"https://gw.example.com","model":"m1","api_key":"sk-test-kimi-00000"}`)
	f.hello.Models.Launchers = map[string][]proto.Launcher{"mac": {
		{Name: "only-here", AgentType: "codex"}, {Name: "cc", AgentType: "codex", Model: "gpt"}, {Name: "tx", AgentType: "omp"},
	}}
	list, err := s.pickerLaunchers(ctx, "mac")
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]struct {
		cli     string
		harness *proto.HarnessCapabilities
	}{
		"cx": {"codex", codex.Harness}, "deep": {"codex", codex.Harness}, "only-here": {"codex", codex.Harness}, "cc": {"codex", codex.Harness},
		"kimi": {"claude", claude.Harness}, "claude": {"claude", claude.Harness}, "codex-app": {"codex", app.Harness}, "tx": {"omp", nil},
	} {
		l, ok := launcherNamed(list, name)
		if !ok || l.AgentType != want.cli || !reflect.DeepEqual(l.Harness, want.harness) {
			t.Errorf("%s = %q %+v, want %q %+v", name, l.AgentType, l.Harness, want.cli, want.harness)
		}
		if got := s.launcherCLI(ctx, "mac", name); got != want.cli {
			t.Errorf("launcherCLI(%s) = %q, want %q", name, got, want.cli)
		}
	}
	if !codex.Harness.PromptOptional || !codex.Harness.PersonaMcp {
		t.Fatalf("the example says nothing worth copying: %+v", codex.Harness)
	}
	// The web is told of every launcher, also the one nobody described.
	declared := harnesspolicy.DescribeLauncher(proto.Launcher{Name: "tx", AgentType: "omp"}, false)
	for _, l := range s.withHealth(ctx, "mac", list, "", true) {
		if l.Harness == nil || l.Name == "tx" && !reflect.DeepEqual(l.Harness, declared) {
			t.Errorf("the web hears of %s: %+v", l.Name, l.Harness)
		}
	}
}

// A provider that runs Codex is not asked whether it is signed in to Claude, and a task started on it gets Persona's
// tools the way the computer's own Codex launcher does.
func TestAManagedCodexProviderIsTreatedAsCodex(t *testing.T) {
	ctx := context.Background()
	s, f := scopeService(t)
	f.launcherList = []proto.Launcher{nodeRow("cx", "codex", "zshrc", true)}
	s.zshrcLaunchers(ctx, true)
	addProvider(t, s, `{"name":"deep","base_url":"https://gw.example.com","agent":"codex","model":"m1","api_key":"sk-test-deep-00000"}`)
	if s.launcherRunsClaude(ctx, "mac", "deep") {
		t.Error("a Codex provider counts as Claude Code")
	}
	_, fit, err := s.fitLauncher(ctx, Device{ID: "mac", Name: "mac"}, startPick{launcher: "deep"}, map[string]any{"launcher": "deep"})
	if err != nil {
		t.Fatal(err)
	}
	if fit.agent != "codex" || !s.taskEntry(ctx, "mac", fit).MCP {
		t.Errorf("fit = %+v, entry %+v, want Codex with Persona's tools", fit, s.taskEntry(ctx, "mac", fit))
	}
}
