package hub

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

// hubSettingsWritePrefixes are the paths of the hub's own routes the web app's settings forms write through: a
// computer's name and manager (Machines), notifications (Settings › Notifications), hub updates, device credentials
// (Settings › Devices) and this browser's push subscription.
var hubSettingsWritePrefixes = []string{
	"/api/v1/machines/{id}/name", "/api/v1/managers/{id}/machines", "/api/v1/devices/{id}/prefs", "/api/v1/hub/update/",
	"/api/v1/auth/tokens", "/api/v1/auth/pair-codes", "/api/v1/push/web",
}

// hubSettingsWriteCoverage is, for each of those routes, the persona_settings key that makes the same change in
// conversation, or why none may ("exempt: …").
var hubSettingsWriteCoverage = map[string]string{
	"PUT /api/v1/machines/{id}/name":      "machines.name",
	"POST /api/v1/managers/{id}/machines": "machines.manager",
	"PUT /api/v1/devices/{id}/prefs":      "notifications.devices",
	"PUT /api/v1/hub/update/settings":     "hub.update_channel",
	"POST /api/v1/hub/update/check":       "exempt: looks for a new release now and saves nothing",
	"POST /api/v1/auth/tokens":            "exempt: issues a device credential, shown once to the owner",
	"DELETE /api/v1/auth/tokens/{id}":     "exempt: revokes a device credential, the owner's own decision",
	"POST /api/v1/auth/pair-codes":        "exempt: issues a pairing credential for a new device",
	"PUT /api/v1/push/web/{device}":       "exempt: this browser's push subscription, which only its own permission prompt grants",
	"DELETE /api/v1/push/web/{device}":    "exempt: this browser's push subscription",
}

// Every write the web's settings forms make to the hub has a persona_settings key that makes the same change in
// conversation, or a stated reason why it may not: a new route there fails here until it gets one. The keys are the
// hub's own settings, and the table names no route the hub stopped answering.
func TestHubSettingsWriteRoutesHaveConversationKeys(t *testing.T) {
	raw, err := os.ReadFile("testdata/hub_routes_allowed.txt")
	if err != nil {
		t.Fatal(err)
	}
	declared := map[string]bool{}
	for _, line := range strings.Split(string(raw), "\n") {
		route, _, _ := strings.Cut(line, "#")
		if route = strings.TrimSpace(route); route == "" {
			continue
		}
		declared[route] = true
		method, path, _ := strings.Cut(route, " ")
		if method == "GET" || !slices.ContainsFunc(hubSettingsWritePrefixes, func(p string) bool { return strings.HasPrefix(path, p) }) {
			continue
		}
		if _, ok := hubSettingsWriteCoverage[route]; !ok {
			t.Errorf("%s writes a hub setting from the web with no persona_settings key: add one, or the reason it may not have one", route)
		}
	}
	h, _, _ := newBusHub(t) // with the manager store machines.manager needs
	keys := map[string]bool{}
	for _, s := range h.selfSettings(assistantwire.AssistantID) {
		keys[s.Key] = true
	}
	for route, key := range hubSettingsWriteCoverage {
		if !declared[route] {
			t.Errorf("%s is not a hub route any more: drop it from the coverage", route)
		}
		if !strings.HasPrefix(key, "exempt: ") && !keys[key] {
			t.Errorf("%s is covered by %s, which is not one of the hub's settings", route, key)
		}
	}
}
