package mcpsources

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestProbeBoundsEscapedCatalogAndKeepsExactNames(t *testing.T) {
	tools := make([]declaredTool, 200)
	for i := range tools {
		raw := fmt.Sprintf("Demo.%d-%s", i, strings.Repeat("item", 24))
		wire, err := wireName("demo", raw)
		if err != nil {
			t.Fatal(err)
		}
		hint := i%2 == 0
		tools[i] = declaredTool{Tool: proto.Tool{Name: wire, Description: strings.Repeat("<&", 100)}, Raw: raw, ReadOnlyHint: &hint}
	}
	out := describeDiscovery("demo", tools)
	if body := jsonString(out); len(body) > probeBytes || !out.Truncated || out.ToolCount != len(tools) || len(out.Tools) < 2 {
		t.Fatalf("probe size=%d, returned=%d of %d, truncated=%t", len(body), len(out.Tools), out.ToolCount, out.Truncated)
	}
	for i, tool := range out.Tools {
		if tool.Raw != tools[i].Raw || tool.WireName != tools[i].Name || *tool.ReadOnlyHint != *tools[i].ReadOnlyHint {
			t.Fatalf("incorrect catalog projection for %d: %+v", i, tool)
		}
	}
}

func TestSourceSecretsUseApprovedVaultPointer(t *testing.T) {
	r := newBroker(t)
	def := definition{ID: "demo", Transport: stdio, Command: []string{"/demo"},
		SecretRefs: map[string]string{"DEMO_TOKEN": "op://demo/item/field"}}
	if err := def.check(r.broker.deps.Connector); err != nil {
		t.Fatal(err)
	}
	env, headers := def.references()
	sealed, err := r.broker.seal(nil, env, def.ID, "env", "", nil)
	if err != nil || len(headers) != 0 || strings.Contains(sealed, env["DEMO_TOKEN"]) {
		t.Fatalf("pointer was not sealed: %v", err)
	}
	values, err := r.broker.grant(t.Context(), def.ID, secretNames(nil, env), sealed)
	if err != nil || values["DEMO_TOKEN"] != "demo-value-with-\u2603" {
		t.Fatalf("pointer resolution: %v", err)
	}
	def.SecretEnv = []string{"demo_token"}
	if err := def.check(r.broker.deps.Connector); len(assistantwire.ValidationIssues(err)) == 0 {
		t.Fatal("case-folded duplicate field was accepted")
	}
}

func TestProbeRejectsNonlocalAndUnapprovedProcesses(t *testing.T) {
	r := newBroker(t)
	for _, def := range []definition{
		{ID: "demo", Transport: streamableHTTP, URL: "https://example.com/mcp"},
		{ID: "demo", Transport: stdio, Command: []string{"/demo"}},
		{ID: "demo", Transport: streamableHTTP, MachineID: "example-node", URL: "http://127.0.0.1:4000", WorkComputers: true},
	} {
		r.broker.deps.Canonical = func(id string) string { return id }
		out := r.settings("probe", def, nil)
		if !out.IsError || out.Content[0].Text != "probe_scope_denied" || r.changes.Load() != 0 {
			t.Fatalf("invalid probe admission: %+v", out)
		}
	}
	const id = "demo"
	probeByID := func() proto.ToolResult { return r.settings("probe", nil, map[string]any{"id": id}) }
	assertRefusal := func(key string) {
		t.Helper()
		if out := probeByID(); !out.IsError || out.Content[0].Text != i18n.T(i18n.En, key) {
			t.Fatalf("expected %s: %+v", key, out)
		}
	}
	assertRefusal("assistant-wiring.err_not_found")
	source := managerstore.SourceChange{ID: id, Body: `{"id":"demo","transport":"streamable-http","url":"https://example.com/mcp"}`}
	if err := r.db.StageExtensionSources(t.Context(), []managerstore.SourceChange{source}, "card"); err != nil {
		t.Fatal(err)
	}
	assertRefusal("assistant-wiring.err_not_found")
	if err := r.db.SaveExtensionSources(t.Context(), []managerstore.SourceChange{source}, "card"); err != nil {
		t.Fatal(err)
	}
	out := probeByID()
	if !out.IsError || out.Content[0].Text != "probe_scope_denied" {
		t.Fatalf("approved external probe: %+v", out)
	}
	row, _, err := r.db.ExtensionBrick(t.Context(), managerstore.BrickSource, id)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := r.db.PauseExtensionBrick(t.Context(), managerstore.BrickSource, id, "owner", "demo", row.Revision); err != nil || !ok {
		t.Fatalf("pause approved source: %t (%v)", ok, err)
	}
	assertRefusal("assistant-mcp_sources.paused")
	out = r.settings("probe", json.RawMessage(`{"id":123,"transport":"stdio"}`), nil)
	var validation assistantwire.ValidationReport
	if !out.IsError || json.Unmarshal(out.StructuredContent, &validation) != nil || len(validation.Issues) != 1 || validation.Issues[0].Path != "$.id" {
		t.Fatalf("missing safe field diagnostics: %+v", out)
	}
}
