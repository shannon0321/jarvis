package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func callMachineNetworkRoute(h *Hub, role, target string, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, target, strings.NewReader(body))
	r.SetPathValue("mid", "m1")
	r = r.WithContext(context.WithValue(r.Context(), principalKey{}, principal{Role: role, ID: "dev"}))
	w := httptest.NewRecorder()
	h.machineNetwork()(w, r)
	return w
}

func TestMachineNetworkRouteNeedsFullDeviceAndIgnoresCallerParams(t *testing.T) {
	const sampleReport = `{"checked_at":1700000000,"interfaces":[{"name":"eth0","up":true,"addresses":["192.0.2.10"]}],"proxy":{"https_proxy":"http://[redacted]@proxy.example.com:8080","active":true},"probes":[{"id":"github_https","name":"GitHub HTTPS","target":"https://github.com","protocol":"https","via_proxy":true,"reachable":true,"status_code":200,"latency_ms":42}]}`
	tn := newTermNode(t)
	tn.answers = map[string]any{proto.MethodMachineNetwork: json.RawMessage(sampleReport)}
	h := tn.hub

	// Query parameters and request body must never be forwarded to the node (no SSRF targets).
	w := callMachineNetworkRoute(h, roleFull, "/api/v1/machines/m1/network?target=https://custom.example.com", `{"target":"http://evil.example"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("full device status = %d: %s", w.Code, w.Body.String())
	}
	if w.Body.String() != sampleReport {
		t.Errorf("body = %s, want %s", w.Body.String(), sampleReport)
	}
	got := tn.await(t, 1)
	if len(got) != 1 || got[0] != proto.MethodMachineNetwork {
		t.Fatalf("node log = %q, want [%s]", got, proto.MethodMachineNetwork)
	}
	tn.mu.Lock()
	args := tn.args[proto.MethodMachineNetwork]
	tn.mu.Unlock()
	if args != `{}` {
		t.Errorf("node params = %s, want {}", args)
	}
}

func TestMachineNetworkRouteIsFullCredentialsOnly(t *testing.T) {
	data, err := os.ReadFile("testdata/route_scopes.txt")
	if err != nil {
		t.Fatal(err)
	}
	const urlPath = "/api/v1/machines/m1/network"
	for _, p := range []principal{{ID: "dev_watch", Role: roleRetiredAnswer}, {ID: "dev_link", Role: roleLink}} {
		if allowed(p, http.MethodGet, urlPath) {
			t.Errorf("%s may GET %s", p.Role, urlPath)
		}
	}
	const line = "-                    GET /api/v1/machines/{mid}/network\n"
	if !strings.Contains(string(data), line) {
		t.Errorf("route_scopes.txt is missing full-credentials-only entry %q", strings.TrimSpace(line))
	}
}

// A node that predates a computer panel's method answers "unknown method"; the panels read the hub's code for it.
func TestComputerPanelRoutesAnswerNodeOutdatedForAnOldNode(t *testing.T) {
	tn := newTermNode(t)
	tn.where.mu.Lock()
	tn.where.peer = oldStorageCaller{}
	tn.where.mu.Unlock()
	for name, w := range map[string]*httptest.ResponseRecorder{
		"network":   callMachineNetworkRoute(tn.hub, roleFull, "/api/v1/machines/m1/network", ""),
		"ports":     callMachineProcRoute(tn.hub, roleFull, http.MethodGet, "/api/v1/machines/m1/ports", ""),
		"processes": callMachineProcRoute(tn.hub, roleFull, http.MethodGet, "/api/v1/machines/m1/processes", ""),
		"kill":      callMachineProcRoute(tn.hub, roleFull, http.MethodPost, "/api/v1/machines/m1/processes/4321/kill", `{"signal":"SIGTERM","confirm":true}`),
		"services":  callServicesRoute(tn.hub, roleFull, http.MethodGet, "services", ""),
		"logs":      callServicesRoute(tn.hub, roleFull, http.MethodGet, "services/logs?kind=systemd&id=redis.service", ""),
		"action":    callServicesRoute(tn.hub, roleFull, http.MethodPost, "services/action", `{"kind":"systemd","id":"redis.service","action":"restart","confirmed":true}`),
	} {
		var body struct {
			Code string `json:"code"`
		}
		if w.Code != http.StatusConflict || json.Unmarshal(w.Body.Bytes(), &body) != nil || body.Code != proto.CodeNodeOutdated {
			t.Errorf("%s: %d %s, want 409 %s", name, w.Code, w.Body.String(), proto.CodeNodeOutdated)
		}
	}
}
