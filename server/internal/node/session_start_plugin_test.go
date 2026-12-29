package node

import (
	"strings"
	"sync/atomic"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The picker describes a plug-in's hosted CLI. Only an explicit agent_type
// should select that CLI's built-in companion instead of the named runtime.
func TestAgentStartKeepsThePluginHostingABuiltinCLI(t *testing.T) {
	withShellLaunchers(t, "claude")
	n, cwd := testNode(t)
	n.machineID = "box"
	n.runtimes = newRuntimeRegistry()
	n.runtimeHost = &RuntimeHost{reg: n.runtimes, autoCompanions: true}
	var builtin, plugin atomic.Int32
	switchRuntimeFixture(t, n, "claude", func(method string, _ map[string]any) (any, error) {
		if method == "session.start" {
			builtin.Add(1)
		}
		return map[string]any{"session": proto.Session{SessionID: "builtin-start", Cwd: cwd}}, nil
	})
	host := switchRuntimeFixture(t, n, "plugin", func(method string, p map[string]any) (any, error) {
		if method == "session.start" {
			plugin.Add(1)
			prompt, _ := p["prompt"].(string)
			if p["launcher"] != "remote" || strings.Count(prompt, "Inspect the project") != 1 {
				t.Errorf("plug-in input = %v", p)
			}
		}
		return map[string]any{"session": proto.Session{SessionID: "plugin-start", Cwd: cwd}}, nil
	})
	host.builtin, host.hello.Launcher, host.hello.Agent = "", "remote", "claude"
	service := assistant.New(assistant.Options{Hub: schedulePromptHub{node: n}})
	params, err := service.AgentStartParams(t.Context(), assistant.AgentStartParams{MachineID: n.machineID,
		Params: map[string]any{"launcher": "remote", "cwd": cwd, "prompt": "Inspect the project", "async": true}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = nodeCall(t, n, "session.start", params)
	if err != nil || params["agent_type"] != nil || params["async"] != false || plugin.Load() != 1 || builtin.Load() != 0 {
		t.Fatalf("params=%v, plugin=%d builtin=%d, err=%v", params, plugin.Load(), builtin.Load(), err)
	}

	explicit, err := service.AgentStartParams(t.Context(), assistant.AgentStartParams{MachineID: n.machineID,
		Params: map[string]any{"launcher": "remote", "cwd": cwd, "agent_type": "claude"}})
	if err != nil || explicit["agent_type"] != "claude" {
		t.Fatalf("explicit route = %v, err=%v", explicit, err)
	}
}
