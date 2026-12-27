package assistant

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/peera2a"
	"github.com/shannon0321/jarvis/server/internal/assistant/settings"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
)

// settingsWritePrefixes are the paths of the manager routes the web app's settings forms write through: Settings
// (Models, Connections), the main chat's recovery card, the Machines page's resources and botmux switch (the devices
// manager's) and the Agents display.
var settingsWritePrefixes = []string{
	"/api/v1/model-config/", "/api/v1/launchers", "/api/v1/assistant/knowledge/", "/api/v1/assistant/saved-prompts",
	"/api/v1/agents/display-settings", "/api/v1/ui/prefs", "/api/v1/resources", "/api/v1/a2a/peers", "/api/v1/a2a/discover",
	"/api/v1/a2a/pairing-requests", "/api/v1/assistant/recovery", "/api/v1/machines/{mid}/botmux",
}

// settingsWriteCoverage is, for each of those routes, the persona_settings key that makes the same change in
// conversation, or why none may ("exempt: …": a secret, a credential, an owner's decision or a check that saves nothing).
var settingsWriteCoverage = map[string]string{
	"PUT /api/v1/assistant":                    "assistant.notes",
	"PATCH /api/v1/model-config/purposes/{id}": "models.assistant",
	"PUT /api/v1/model-config/purposes/{id}":   "models.assistant",
	assistantwire.TierContextPatch:             "model_profiles.tiers",
	"POST /api/v1/launchers":                   "launchers",
	"PUT /api/v1/launchers/{name}":             "launchers",
	"DELETE /api/v1/launchers/{name}":          "launchers",
	"POST /api/v1/launchers/{name}/restore":    "launchers",
	"POST /api/v1/launchers/import":            "launchers",
	"POST /api/v1/launchers/{name}/check":      "launchers",
	"POST /api/v1/launchers/health/check":      "launchers",
	"POST /api/v1/launchers/test":              "exempt: checks a provider the owner is typing, key included, and saves nothing",
	"POST /api/v1/launchers/discover":          "exempt: reads a gateway's models for the editor and saves nothing",
	"POST /api/v1/launchers/catalog":           "exempt: reads a gateway's catalog for the editor and saves nothing",
	"POST /api/v1/launchers/import/parse":      "exempt: parses a pasted configuration that may hold a key, and saves nothing",
	"PUT /api/v1/assistant/knowledge/store":    "knowledge.store",
	assistantwire.KnowledgeRulesPost:           "exempt: the owner ends, restores or undoes their own rule; Main records one only with their words, through the knowledge tools",
	"POST /api/v1/assistant/saved-prompts":     "assistant.saved_prompts",
	"PUT /api/v1/assistant/saved-prompts/{id}": "assistant.saved_prompts",
	"PUT /api/v1/agents/display-settings":      "agents.display",
	"PUT /api/v1/ui/prefs":                     "ui.theme",
	"PUT /api/v1/resources":                    "machines.resources",
	"POST /api/v1/a2a/peers":                   peera2a.ConnectionKey,
	"PUT /api/v1/a2a/peers/{id}":               peera2a.ConnectionKey,
	"DELETE /api/v1/a2a/peers/{id}":            peera2a.ConnectionKey,
	"POST /api/v1/a2a/peers/{id}/test":         peera2a.ConnectionKey,
	"POST /api/v1/a2a/peers/{id}/probe":        peera2a.ConnectionKey,
	"POST /api/v1/a2a/discover":                peera2a.ConnectionKey,
	assistantwire.A2ACredentialPutRoute:        "exempt: a peer's credential is a secret the owner types in the app",
	assistantwire.A2ACredentialDeleteRoute:     "exempt: a peer's credential is the owner's to drop in the app",
	assistantwire.A2APeerApproveRoute:          "exempt: the owner's own decision on a connection's card",
	assistantwire.A2APairingApproveRoute:       "exempt: the owner's own decision on a pairing request",
	assistantwire.A2APairingRejectRoute:        "exempt: the owner's own decision on a pairing request",
	"POST /api/v1/assistant/recovery/revert":   "assistant.recovery",
	"PUT /api/v1/machines/{mid}/botmux":        "machines.botmux",
}

// Every write the web's settings forms make has a persona_settings key that makes the same change in conversation, or
// a stated reason why it may not: a new settings write route fails here until it gets one. The keys answer describe
// in the main conversation, and the table names no route that is gone.
func TestSettingsWriteRoutesHaveConversationKeys(t *testing.T) {
	routes := append(slices.Clone(assistantwire.Routes), devicewire.Routes...)
	declared := map[string]bool{}
	for _, r := range routes {
		declared[r] = true
	}
	for _, r := range routes {
		method, path, _ := strings.Cut(r, " ")
		if method == "GET" || !(path == "/api/v1/assistant" || slices.ContainsFunc(settingsWritePrefixes, func(p string) bool { return strings.HasPrefix(path, p) })) {
			continue
		}
		if _, ok := settingsWriteCoverage[r]; !ok {
			t.Errorf("%s writes a setting from the web with no persona_settings key: add one, or the reason it may not have one", r)
		}
	}
	_, s, _ := mainRecoveryService(t)
	// machines.botmux is offered while the manager's devices switch botmux, as the real ones do (settings_owned_test.go);
	// the fake hub's do not, so it is read from the entries such devices get.
	withDevices := map[string]bool{}
	for _, e := range (settings.Owned{Botmux: coverageBotmux{}, Machines: func(context.Context) []assistantwire.Device { return nil }}).Entries() {
		withDevices[e.Key] = true
	}
	checked := map[string]bool{}
	for route, key := range settingsWriteCoverage {
		if !declared[route] {
			t.Errorf("%s is not a manager route any more: drop it from the coverage", route)
		}
		if strings.HasPrefix(key, "exempt: ") || checked[key] {
			continue
		}
		checked[key] = true
		if withDevices[key] {
			continue
		}
		if out, isErr := mainSettingsCall(t, s, fmt.Sprintf(`{"action":"describe","key":%q}`, key)); isErr {
			t.Errorf("%s is covered by %s, which persona_settings does not describe: %s", route, key, out)
		}
	}
}

// coverageBotmux is devices that switch botmux, for the keys such devices get.
type coverageBotmux struct{}

func (coverageBotmux) Botmux(context.Context, string) (on, ok bool)  { return false, true }
func (coverageBotmux) SetBotmux(context.Context, string, bool) error { return nil }
