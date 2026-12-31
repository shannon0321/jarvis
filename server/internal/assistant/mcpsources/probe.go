package mcpsources

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	approvalops "github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/mcpclient"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

const probeBytes = 12 << 10

type discoveredTool struct {
	Raw          string `json:"raw"`
	WireName     string `json:"wire_name"`
	ReadOnlyHint *bool  `json:"read_only_hint"`
	Summary      string `json:"summary"`
}

type discovery struct {
	SourceID  string           `json:"source_id"`
	ToolCount int              `json:"tool_count"`
	Truncated bool             `json:"truncated,omitempty"`
	Tools     []discoveredTool `json:"tools"`
}

func describeDiscovery(id string, tools []declaredTool) discovery {
	out := discovery{SourceID: id, ToolCount: len(tools), Tools: []discoveredTool{}}
	// Reserve the truncation marker, and account for JSON escaping and list separators.
	out.Truncated = true
	remaining := probeBytes - len(jsonString(out))
	for _, tool := range tools {
		summary := []rune(strings.Join(strings.Fields(tool.Description), " "))
		row := discoveredTool{tool.Raw, tool.Name, tool.ReadOnlyHint, string(summary[:min(len(summary), 72)])}
		remaining -= len(jsonString(row)) + 1
		if remaining < 0 {
			return out
		}
		out.Tools = append(out.Tools, row)
	}
	out.Truncated = false
	return out
}

func (d *Domain) ownerOnboardingTurn(ctx context.Context, call assistantwire.ToolCall) bool {
	return approvalops.Settings(ctx) != approvalops.OwnerOnly && d.deps.Main(ctx, call) && d.deps.OwnerTurn != nil && d.deps.OwnerTurn(ctx, call)
}

func (d *Domain) probe(ctx context.Context, call assistantwire.ToolCall, a settingsArgs) proto.ToolResult {
	if !d.ownerOnboardingTurn(ctx, call) {
		return proto.TextResult("owner_turn_required", true)
	}
	if a.DryRun || (a.ID != "") == presentValue(a.Value) {
		return settingsResult("", invalidField("$", "invalid"))
	}
	var def definition
	var row managerstore.ExtensionBrick
	if a.ID != "" {
		if !sourceID.MatchString(a.ID) {
			return settingsResult("", invalidField("$.id", "source_id"))
		}
		st := d.deps.Store()
		if st == nil {
			return settingsResult("", i18n.Err("assistant-mcp_sources.store"))
		}
		var found bool
		var err error
		row, found, err = st.ExtensionBrick(ctx, managerstore.BrickSource, a.ID)
		if err != nil {
			return proto.TextResult("protocol", true)
		}
		if !found || !row.Approved() {
			return settingsResult("", i18n.Err("assistant-wiring.err_not_found"))
		}
		if row.Paused {
			return settingsResult("", i18n.Err("assistant-mcp_sources.paused"))
		}
		def, err = sourceFrom(row)
		if err != nil {
			return settingsResult("", err)
		}
	} else {
		if err := decode(a.Value, &def); err != nil {
			return settingsResult("", err)
		}
		if err := def.check(d.deps.Connector); err != nil {
			return settingsResult("", err)
		}
		if def.MachineID != "" {
			def.MachineID = d.deps.Canonical(def.MachineID)
		}
	}
	loopback := def.passwordlessLoopback()
	localProcess := row.Approved() && (def.Transport == stdio || def.Transport == script) && !def.WorkComputers &&
		len(def.AllowedHosts)+len(def.SecretEnv)+len(def.SecretRefs) == 0
	if !loopback && !localProcess {
		return proto.TextResult("probe_scope_denied", true)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	def.IdleTimeoutSec = 1
	conn, err := d.connect(ctx, def, row)
	if err != nil {
		return settingsResult("", err)
	}
	defer conn.client.Close()
	return settingsResult(jsonString(describeDiscovery(def.ID, *conn.catalog.Load())), nil)
}

func presentValue(raw json.RawMessage) bool {
	return len(raw) > 0 && strings.TrimSpace(string(raw)) != "null"
}

func discoveryFault(ctx context.Context, err error, redact redactor) error {
	var localized *i18n.Message
	if errors.As(err, &localized) {
		if localized.Key == "assistant-mcp_sources.node_unavailable" {
			return errors.New(redact.text("machine_offline"))
		}
		return errors.New(redact.text(i18n.English(err)))
	}
	code := mcpclient.DiscoveryFailure(err)
	var remote *rpc.Error
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		code = "timeout"
	case errors.Is(err, apierr.ErrOffline), errors.Is(err, rpc.ErrClosed):
		code = "machine_offline"
	case errors.As(err, &remote) && (remote.Code == "mcp_source_handshake_failed" || remote.Code == "mcp_source_catalog_failed"):
		var kind string
		if json.Unmarshal(remote.Data, &kind) == nil {
			switch kind {
			case "connection_refused", "http_401_auth_required", "timeout":
				code = kind
			}
		}
	}
	if code == "protocol" {
		return errors.New(redact.text(code + ": " + i18n.T(i18n.En, "assistant-mcp_sources.handshake")))
	}
	return errors.New(redact.text(code))
}
