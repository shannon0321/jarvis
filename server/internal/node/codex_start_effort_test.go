package node

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// A codex launcher's model catalog advertises ultra (#6181): the general execution check runs before the launcher
// dispatch, so Claude Code's own effort list, which stops at max, must not refuse a Codex start's effort.
func TestValidModesForLauncherEffort(t *testing.T) {
	ok := [][3]string{
		{"codex", "", "ultra"},
		{"codex", "", "minimal"},
		{"codex", "", "auto"},
		{"codex", "bypassPermissions", "ultra"},
		{"claude", "plan", "xhigh"},
		{"", "", "max"},
		{"", "", "auto"},
	}
	for _, c := range ok {
		if err := validModesFor(c[0], c[1], c[2]); err != nil {
			t.Errorf("validModesFor(%q, %q, %q): %v", c[0], c[1], c[2], err)
		}
	}
	bad := [][3]string{
		{"codex", "", "huge"},
		{"codex", "yolo", "ultra"},
		{"claude", "", "ultra"},
		{"", "", "ultra"},
		{"claude", "", "minimal"},
	}
	for _, c := range bad {
		if err := validModesFor(c[0], c[1], c[2]); err == nil {
			t.Errorf("validModesFor(%q, %q, %q) accepted", c[0], c[1], c[2])
		}
	}
}

func TestCheckStartCodexUltraEffort(t *testing.T) {
	n := &Node{home: t.TempDir()}
	if _, _, err := n.checkStart("", "codex", "", "", "ultra", ""); err != nil {
		t.Errorf("codex checkStart with ultra refused: %v", err)
	}
	if _, _, err := n.checkStart("", "claude", "", "", "ultra", ""); err == nil {
		t.Error("claude checkStart accepted ultra")
	}
	if _, _, err := n.checkStart("", "codex", "", "", "huge", ""); err == nil {
		t.Error("codex checkStart accepted an unknown effort")
	}
}

// An explicit agent_type wins over the launcher's name when start picks the agent (its kind): a Claude start on a
// launcher named codex still takes Claude's effort list, so ultra is refused before anything runs.
func TestStartEffortFollowsExplicitAgentType(t *testing.T) {
	_, err := (&Node{}).start(context.Background(), "", "codex", "", "", "", "", "ultra", "", "", "claude")
	if err == nil || !strings.Contains(err.Error(), "unknown effort level") {
		t.Errorf("start(agentType=claude, launcher=codex, effort=ultra) = %v, want unknown effort level", err)
	}
	// The same start as codex passes the effort check; what fails then is the empty directory, not the effort.
	_, err = (&Node{}).start(context.Background(), "", "codex", "", "", "", "", "ultra", "", "", "codex")
	if err != nil && strings.Contains(err.Error(), "unknown effort level") {
		t.Errorf("start(agentType=codex, launcher=codex, effort=ultra) refused on effort: %v", err)
	}
}

// A wrapper takes the levels of the CLI it runs, whatever it is called: one the login shell lists, one kept in Persona,
// or the CLI under its own name. A check that asks the name alone takes every wrapper for Claude Code (#8965).
func TestStartEffortFollowsTheLaunchersCLI(t *testing.T) {
	freshLaunchers(t, proto.Launcher{Name: "found-codex", Agent: "codex"}, proto.Launcher{Name: "found-claude"})
	n := &Node{home: t.TempDir()}
	n.setManaged([]proto.ManagedLauncher{{Name: "kept-codex", Agent: "codex"}, {Name: "kept-agy", Agent: agyAgent}, {Name: "kept-claude"}})
	for _, tc := range []struct {
		cli       string
		launchers []string
		beside    []string // the levels it takes beside Claude Code's five
	}{
		{"claude", []string{"claude", "found-claude", "kept-claude"}, nil},
		{"codex", []string{"codex", "found-codex", "kept-codex"}, []string{"minimal", "ultra"}},
		{agyAgent, []string{agyAgent, "kept-agy"}, nil}, // "minimal" is a model's, by its list
	} {
		for _, launcher := range tc.launchers {
			if got := n.agentKindOf(launcher, ""); got != tc.cli {
				t.Errorf("%s runs %q, want %q", launcher, got, tc.cli)
			}
			for _, effort := range append(slices.Clone(proto.EffortWords), effortAuto, "huge") {
				takes := effort == effortAuto || slices.Contains(proto.EffortLevels, effort) || slices.Contains(tc.beside, effort)
				if _, _, err := n.checkStart("", launcher, "", "", effort, ""); (err == nil) != takes {
					t.Errorf("%s with %s: %v, want accepted %v", launcher, effort, err, takes)
				}
			}
		}
	}
}

// A CLI names a new level in its catalog before Persona's declaration has it, and New Agent offers what the catalog
// lists. The start takes that level by the catalog last read, asking the CLI only where none is kept; a level neither
// names is refused with nothing started.
func TestStartTakesALevelOfItsCatalog(t *testing.T) {
	freshLaunchers(t, proto.Launcher{Name: "codex", Agent: "codex"})
	n, home := testNode(t)
	n.runtimes = newRuntimeRegistry()
	n.runtimeHost = &RuntimeHost{reg: n.runtimes, autoCompanions: true}
	n.setManaged([]proto.ManagedLauncher{{Name: "kept-codex", Agent: "codex"}})
	asked, started := make(chan string, 8), make(chan string, 8)
	h := switchRuntimeFixture(t, n, "codex", func(method string, request map[string]any) (any, error) {
		launcher, _ := request["launcher"].(string)
		switch method {
		case "launchers.models":
			asked <- launcher
			return proto.LauncherModels{Models: []proto.AgentModel{{ID: "example", Efforts: []string{"high", "persistent"}}}}, nil
		case "session.start":
			effort, _ := request["effort"].(string)
			started <- effort
			return map[string]any{"session": proto.Session{SessionID: identity.NewUUID(), Agent: "codex", Launcher: launcher,
				Cwd: home, StartedByPersona: true, Status: proto.StatusIdle}}, nil
		}
		return nil, &rpc.Error{Code: "unsupported"}
	})
	h.hello.Caps.Models = true
	for _, launcher := range []string{"codex", "kept-codex"} {
		start := func(effort string) error {
			t.Helper()
			_, err := request(t, n, "session.start", map[string]any{"cwd": home, "launcher": launcher, "effort": effort, "prompt": "hello"})
			return err
		}
		if err := start("made-up"); rpcCode(err) != "invalid_argument" {
			t.Fatalf("%s: a made-up level with no catalog kept = %v", launcher, err)
		}
		if got := <-asked; got != launcher {
			t.Fatalf("asked %q for the models of %s", got, launcher)
		}
		if err := start("persistent"); err != nil {
			t.Fatalf("%s: a level its catalog lists: %v", launcher, err)
		}
		if got := <-started; got != "persistent" {
			t.Fatalf("%s started with effort %q", launcher, got)
		}
		if err := start("made-up"); rpcCode(err) != "invalid_argument" {
			t.Fatalf("%s: a made-up level = %v", launcher, err)
		}
		if _, _, err := n.checkStart(home, launcher, "", "", "persistent", "claude"); err == nil {
			t.Fatalf("%s: a Claude Code start took a level of Codex's catalog", launcher)
		}
		if len(asked) != 0 || len(started) != 0 {
			t.Fatalf("%s: a check asked the CLI %d times, a refused start started %d", launcher, len(asked), len(started))
		}
	}
}
