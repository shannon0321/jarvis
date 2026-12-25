package assistant

import (
	"context"
	"encoding/json"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func (s *Service) taskStartDriver(ctx context.Context, role, machine string, params map[string]any) (supervision.DeviceDriver, assistantwire.DriverCapabilities, error) {
	driver := s.sessionDriver(machine)
	if role != roleLeader || !s.hasTaskDriver(machine) {
		return driver, assistantwire.DriverCapabilities{}, nil
	}
	caps, err := driver.Capabilities(ctx, supervision.RoleTarget(params, role))
	return driver, caps, err
}

func (s *Service) hasTaskDriver(machine string) bool {
	nodes, known := s.physicalDevices().(nodeAnnouncer)
	return known && nodes.NodeAnnounced(machine, nodeproto.SessionToolPreparation)
}

// taskEntry chooses native MCP or the terminal entry for a fitted launcher.
func (s *Service) taskEntry(ctx context.Context, machine string, fit startAgent) prompts.TaskHandoff {
	if fit.harness != nil && fit.harness.PersonaMcp {
		return prompts.TaskHandoff{MCP: true}
	}
	source := compat.Source(fit.source)
	// Empty is a legacy shell launcher (proto.Launcher). A runtime or app's same-family agent does not establish
	// terminal caller identity.
	terminal := source == "" || source == "zshrc" || source == "path" || source == "persona" || source == "builtin" && fit.agent == "claude"
	if source == "persona" && fit.agent == "agy" {
		terminal = false // managed agy starts on its runtime (node/runtimes_start.go), not a pane
	}
	mcp := terminal && fit.agent == "claude"
	h := prompts.TaskHandoff{MCP: mcp}
	if terminal && (fit.agent == "codex" || proto.IsWorkAgentType(fit.agent)) {
		h.Executable = s.nodeExecutable(ctx, machine)
	}
	return h
}

// nodeExecutable returns the reported absolute path as a JSON string so it stays data.
// Use the path reported at connection time. Probe node.info only when the node gave no path.
func (s *Service) nodeExecutable(ctx context.Context, machine string) string {
	exe := ""
	if s.devs != nil {
		if m, ok := s.devs.Summary(machine); ok {
			exe = m.Executable
		}
	}
	if !proto.NodeAbs(exe) {
		cctx, cancel := context.WithTimeout(ctx, min(agentStartListTimeout, time.Second))
		defer cancel()
		var info proto.NodeInfo
		if s.call(cctx, machine, "node.info", map[string]any{}, &info) != nil {
			return ""
		}
		exe = info.Executable
	}
	if !proto.NodeAbs(exe) {
		return ""
	}
	encoded, _ := json.Marshal(exe)
	return string(encoded)
}
