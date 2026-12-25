package node

import (
	"cmp"
	"context"
	"encoding/json"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/modelhttp"

	claudeprofile "github.com/shannon0321/jarvis/server/internal/node/harness/claude/profile"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A managed Claude Code provider's gateway models, as Claude Code's /model menu adds them when its gateway model
// discovery is on (gatewayDiscoveryVar), read by the node itself (#8417). Claude Code keeps the discovered list in one
// file per config directory (<config dir>/cache/gateway-models.json) for the base URL it fetched last, and its menu
// shows that list only while it is the running gateway's. It fetches in the background at startup, so the initialize
// answer holds the list as the previous run left it: on a computer with two providers, each probe overwrote the
// other's, and a provider's gateway models showed on one computer and not on another. The node asks the gateway the way
// Claude Code does, so the picker shows the same list whichever provider was asked last.

// gatewayDiscoveryVar turns Claude Code's gateway model discovery on.
const gatewayDiscoveryVar = "CLAUDE_CODE_ENABLE_GATEWAY_MODEL_DISCOVERY"

// gatewayModelsTimeout bounds the node's own /v1/models request; it runs beside the CLI's start, which takes longer.
var gatewayModelsTimeout = 10 * time.Second

// gatewayModelKept: the ids Claude Code keeps from a gateway's list (the others are not Claude models to it).
var gatewayModelKept = lazyre.New(`(?i)(claude|anthropic)`)

// gatewayEnv is the environment a managed provider's claude reads its discovery switch, credential, headers and proxy
// from, lowest first: the node's environment, the user's settings env (Claude Code applies it over the environment) and
// the provider's own (Persona's --settings pins it over the user's; a "" value there sets the variable empty).
func (n *Node) gatewayEnv(l proto.ManagedLauncher) map[string]string {
	ours := claudeProvider.Environment(l, "", "", false)
	if l.CatalogOnly {
		return ours
	}
	env := map[string]string{}
	for _, kv := range os.Environ() {
		if k, v, ok := strings.Cut(kv, "="); ok {
			env[k] = v
		}
	}
	for k, v := range n.userSettingsEnv(map[string]any{"CLAUDE_CONFIG_DIR": ours["CLAUDE_CONFIG_DIR"]}) {
		if s, ok := settingsEnvString(v); ok {
			env[k] = s
		}
	}
	for k, v := range ours {
		env[k] = v
	}
	return env
}

// settingsEnvString is a settings env value as Claude Code puts it in the environment.
func settingsEnvString(v any) (string, bool) {
	switch v := v.(type) {
	case string:
		return v, true
	case bool:
		if v {
			return "true", true
		}
		return "false", true
	case float64:
		b, _ := json.Marshal(v)
		return string(b), true
	}
	return "", false
}

// envOn: an environment switch Claude Code reads as on.
func envOn(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// gatewayModels is what l's gateway lists for Claude Code's /model menu, nil when its discovery is off, it has no
// gateway or credential, or the gateway does not answer with a list (the CLI's own answer then stands alone).
func (n *Node) gatewayModels(ctx context.Context, l proto.ManagedLauncher) []proto.AgentModel {
	if l.AgentType() != "claude" || !l.MessagesBase() || l.BaseURL == "" {
		return nil
	}
	env := n.gatewayEnv(l)
	base := strings.TrimRight(env["ANTHROPIC_BASE_URL"], "/")
	if !envOn(env[gatewayDiscoveryVar]) || base == "" || firstPartyHost(base) {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, gatewayModelsTimeout)
	defer cancel()
	rows := modelcatalog.MessagesModels(ctx, modelhttp.GatewayClient(env), base, claudeProvider.Environment(l, "", "", false))
	var out []proto.AgentModel
	policy := modelcatalog.ForLauncher(l.Name, "claude").Catalog
	for _, m := range rows {
		if !gatewayModelKept.MatchString(m.ID) {
			continue
		}
		row := policy.ProviderModel(m.ProviderModel)
		row.Description = cmp.Or(row.Description, strings.TrimSpace(m.Description), "From gateway")
		out = append(out, row)
	}
	return out
}

// An approved snapshot never expands on refresh. Refuse a disappeared model
// or changed limits until an owner has reviewed the newly discovered catalog.
func verifiedMessagesModels(l proto.ManagedLauncher) []proto.ProviderModel {
	ctx, cancel := context.WithTimeout(context.Background(), gatewayModelsTimeout)
	defer cancel()
	env := claudeProvider.Environment(l, "", "", false)
	return modelcatalog.Verified(l.Models, modelcatalog.MessagesModels(ctx, modelhttp.GatewayClient(env), env["ANTHROPIC_BASE_URL"], env))
}

// firstPartyHost: Anthropic's own API, whose list Claude Code does not ask for (it is not a gateway).
func firstPartyHost(base string) bool {
	u, err := url.Parse(base)
	if err != nil {
		return false
	}
	h := strings.ToLower(u.Hostname())
	return h == "anthropic.com" || strings.HasSuffix(h, ".anthropic.com")
}

// withGatewayModels adds the gateway's models to a /model list, after it, leaving out those it already has (by id,
// or as an alias resolves, with or without [1m]): the CLI lists them itself when its cache was this gateway's.
func withGatewayModels(list, gateway []proto.AgentModel) []proto.AgentModel {
	if len(gateway) == 0 {
		return list
	}
	offered := make(map[string]bool, len(gateway))
	for _, m := range gateway {
		offered[m.ID] = true
	}
	list = slices.Clone(list)
	seen := map[string]bool{}
	for i, m := range list {
		seen[strings.TrimSuffix(m.ID, claudeprofile.OneMillionSuffix)] = true
		if m.Resolved != "" {
			seen[strings.TrimSuffix(m.Resolved, claudeprofile.OneMillionSuffix)] = true
			if m.ID != m.Resolved && offered[m.Resolved] {
				list[i].ResolvedOffered = true
			}
		}
	}
	for _, m := range gateway {
		id := strings.TrimSuffix(m.ID, claudeprofile.OneMillionSuffix)
		if seen[id] {
			continue
		}
		seen[id] = true
		list = append(list, m)
	}
	return list
}
