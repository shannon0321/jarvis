package wiring

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type sourceOpsFixture struct {
	mcp, bundle json.RawMessage
	reloaded    []string
	probed      []string
}

func (o *sourceOpsFixture) AndroidStatuses(_ context.Context, machine string) ([]string, map[string]proto.AndroidStatus, error) {
	o.probed = append(o.probed, machine)
	return []string{}, map[string]proto.AndroidStatus{}, nil
}

func (o *sourceOpsFixture) ReloadMCPSource(_ context.Context, id string) (assistantwire.MCPSourceReloadResult, error) {
	o.reloaded = append(o.reloaded, id)
	return assistantwire.MCPSourceReloadResult{ID: id, Tools: []string{id + "_catalog"}}, nil
}

func (o *sourceOpsFixture) PreviewMCPImport(_ context.Context, raw json.RawMessage) (json.RawMessage, error) {
	o.mcp = raw
	return json.RawMessage(`{"requires_approval":true,"roles_on_discovery":{"demo":["worker"]}}`), nil
}

func (o *sourceOpsFixture) PreviewLegoBundle(_ context.Context, raw json.RawMessage) (assistantwire.ValidationReport, json.RawMessage, error) {
	o.bundle = raw
	return assistantwire.NewValidationReport("lego_bundle", []assistantwire.ValidationIssue{{Path: "$.mcp_sources", Issue: "expected a source"}}), nil, nil
}

func TestWiringPreflightIsFullRoleAndKeepsValidationAndImpact(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	ops := &sourceOpsFixture{}
	r.d.ops = ops
	const path = "/api/v1/assistant/wiring/dry-run"
	const draft = `{"mcp_import":{"mcpServers":{}}}`
	if w := r.do(t, http.MethodPost, path, draft, assistantwire.RoleHeader, "scoped"); w.Code != http.StatusForbidden || ops.mcp != nil {
		t.Fatal("a scoped token reached the preflight planner")
	}
	for _, tc := range []struct {
		body, key, want string
		valid           bool
	}{
		{draft, "mcp_sources", `"roles_on_discovery":{"demo":["worker"]}`, true},
		{`{"lego_bundle":{"mcp_sources":{}}}`, "lego_bundle", `"path":"$.mcp_sources"`, false},
	} {
		w := r.do(t, http.MethodPost, path, tc.body, assistantwire.RoleHeader, "full")
		var out assistantwire.WiringDryRun
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Executed || out.Validation == nil ||
			out.Validation.Key != tc.key || out.Validation.Valid != tc.valid || !strings.Contains(w.Body.String(), tc.want) {
			t.Fatalf("preflight returned %d: %s", w.Code, w.Body)
		}
	}
	for _, body := range []string{`{"mcp_import":{},"lego_bundle":{}}`, `{"event":"PreToolCall","mcp_import":{}}`} {
		if w := r.do(t, http.MethodPost, path, body); w.Code != http.StatusBadRequest {
			t.Fatalf("mixed preflight returned %d: %s", w.Code, w.Body)
		}
	}
	if string(ops.mcp) != `{"mcpServers":{}}` || string(ops.bundle) != `{"mcp_sources":{}}` || r.store.writes != 0 || r.changed != 0 {
		t.Fatal("preflight skipped the selected planner or changed wiring state")
	}
}

func TestWiringReloadOnlyDispatchesApprovedSourceOperationForFullRole(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	ops := &sourceOpsFixture{}
	r.d.ops = ops
	const path = "/api/v1/assistant/wiring/pause"
	const body = `{"target":"reload","id":"s_ZGVtbw"}`
	for _, role := range []string{"extension", "scoped", "answer"} {
		if w := r.do(t, http.MethodPost, path, body, assistantwire.RoleHeader, role); w.Code != http.StatusForbidden {
			t.Fatalf("role %s reload returned %d", role, w.Code)
		}
	}
	if w := r.do(t, http.MethodPost, path, `{"target":"reload","id":"s_ZGVtbw","paused":false}`); w.Code != http.StatusBadRequest {
		t.Fatalf("reload with a pause returned %d", w.Code)
	}
	if w := r.do(t, http.MethodPost, path, `{"target":"reload","id":"h_ZGVtbw"}`); w.Code != http.StatusNotFound {
		t.Fatalf("reload of a hook returned %d", w.Code)
	}
	if len(ops.reloaded) != 0 {
		t.Fatal("an invalid reload reached the broker")
	}
	w := r.do(t, http.MethodPost, path, body, assistantwire.RoleHeader, "full")
	if w.Code != http.StatusOK || len(ops.reloaded) != 1 || ops.reloaded[0] != "demo" || r.store.writes != 0 || r.changed != 0 {
		t.Fatalf("reload returned %d: %s", w.Code, w.Body)
	}
}

func TestAndroidWiringRejectsUnauthorizedAndInvalidFiltersBeforeProbing(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	ops := &sourceOpsFixture{}
	r.d.ops = ops
	const path = "/api/v1/assistant/wiring/android"
	for _, role := range []string{"extension", "scoped", "answer"} {
		w := r.do(t, http.MethodGet, path, "", assistantwire.RoleHeader, role)
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), `"code":"forbidden"`) {
			t.Fatalf("role %s: %d %s", role, w.Code, w.Body)
		}
	}
	for _, query := range []string{"box%00", "box%C2%85", "%ZZ", "box&machine_id=other", strings.Repeat("a", 129)} {
		w := r.do(t, http.MethodGet, path+"?machine_id="+query, "", assistantwire.RoleHeader, "full")
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), `"code":"wiring_invalid"`) {
			t.Fatalf("query %q: %d %s", query, w.Code, w.Body)
		}
	}
	if len(ops.probed) != 0 {
		t.Fatalf("invalid requests reached the probe: %q", ops.probed)
	}
	machine := strings.Repeat("a", 128)
	w := r.do(t, http.MethodGet, path+"?machine_id="+machine, "", assistantwire.RoleHeader, "full")
	if w.Code != http.StatusOK || len(ops.probed) != 1 || ops.probed[0] != machine {
		t.Fatalf("valid request returned %d with probes %q: %s", w.Code, ops.probed, w.Body)
	}
}
