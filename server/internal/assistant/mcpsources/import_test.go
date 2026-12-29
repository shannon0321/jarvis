package mcpsources

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

func TestStandardImportStripsSecretsBeforePreviewAndApproval(t *testing.T) {
	t.Parallel()
	r := newBroker(t)
	value := json.RawMessage(`{"mcpServers":{
		"Demo-Local":{"command":"/usr/bin/demo","args":["--stdio"],"env":{"API_TOKEN":"omitted-env-value","REGION":"test","MODE":"sk-omitted-by-value"}},
		"42 Demo.Remote":{"url":"https://demo.example/mcp","headers":{"Authorization":"Bearer omitted-header-value","X-Mode":"test"}}
	}}`)
	res := r.settings("import", value, map[string]any{"dry_run": true})
	var preview proposal
	if res.IsError || json.Unmarshal([]byte(res.Content[0].Text), &preview) != nil || preview.Validation == nil ||
		!preview.Validation.Valid || len(preview.Notices) != 3 || !preview.RequiresApproval || len(preview.Changes) != 2 || len(r.cards) != 0 {
		t.Fatal("invalid import preview or unexpected staging")
	}
	res = r.settings("import", value, nil)
	if res.IsError || len(r.cards) != 1 {
		t.Fatalf("import failed to stage: %+v", res)
	}
	ix := r.cards[0].ix
	rows, err := r.db.ExtensionBricks(t.Context(), managerstore.BrickSource)
	if err != nil || len(rows) != 2 {
		t.Fatalf("expected two staged sources, got %d: %v", len(rows), err)
	}
	var fields []string
	for _, field := range ix.Fields {
		if !field.Secret {
			t.Fatalf("unmasked credential field %q", field.Key)
		}
		fields = append(fields, field.Key)
	}
	if !slices.Equal(fields, []string{"m42demoremote.header.Authorization", "demolocal.env.API_TOKEN", "demolocal.env.MODE"}) {
		t.Fatalf("unexpected secret fields %v", fields)
	}
	for _, exposed := range []string{jsonString(preview), jsonString(res), ix.Summary, string(ix.ToolInput), jsonString(rows)} {
		if strings.Contains(exposed, "omitted-") {
			t.Fatal("pasted credential escaped import")
		}
	}
	for _, row := range rows {
		var src definition
		if row.Approved() || row.SealedEnv != "" || row.SealedHeaders != "" || json.Unmarshal([]byte(row.PendingBody), &src) != nil || len(src.ReadOnlyTools) != 0 {
			t.Fatalf("source %q was not staged with deny-by-default tool grants", row.ID)
		}
		if row.ID == "demolocal" && (!slices.Equal(src.Command, []string{"/usr/bin/demo", "--stdio"}) || src.Env["REGION"] != "test" || len(src.Env) != 1) {
			t.Fatal("stdio arguments or non-secret environment changed")
		}
		if row.ID == "m42demoremote" && (src.Headers["X-Mode"] != "test" || len(src.Headers) != 1 || src.URL != "https://demo.example/mcp") {
			t.Fatal("HTTP destination or non-secret headers changed")
		}
	}
}

func TestImportRefusesInvalidEntriesTogetherWithoutEchoingInput(t *testing.T) {
	t.Parallel()
	r := newBroker(t)
	value := json.RawMessage(`{"mcpServers":{
		"Alpha":{"command":"relative-demo","env":{"PASSWORD":"omitted-password"}},
		"Beta":{"url":"https://demo.example/mcp?access_token=omitted-query"},
		"Gamma":{"url":"https://demo.example/mcp","omitted-unsupported-field":true}
	}}`)
	res := r.settings("import", value, nil)
	var summary importSummary
	if !res.IsError || json.Unmarshal(res.StructuredContent, &summary) != nil || summary.Validation == nil || summary.Validation.Valid || len(summary.Validation.Issues) != 3 || len(r.cards) != 0 {
		t.Fatal("invalid import did not return three structured faults without staging a card")
	}
	if strings.Contains(jsonString(res), "omitted-") || strings.Contains(jsonString(res), "relative-demo") {
		t.Fatal("invalid input escaped the validation report")
	}
	rows, err := r.db.ExtensionBricks(t.Context(), managerstore.BrickSource)
	if err != nil || len(rows) != 0 {
		t.Fatalf("invalid import wrote %d rows: %v", len(rows), err)
	}
}

func TestBundleSourcePlannerAcceptsBothImportFormats(t *testing.T) {
	t.Parallel()
	r := newBroker(t)
	for _, value := range []json.RawMessage{
		json.RawMessage(`{"mcpServers":{"demo":{"url":"https://demo.example/mcp","headers":{"Authorization":"omitted-token"}}}}`),
		json.RawMessage(`{"version":1,"sources":[{"id":"demo","transport":"streamable-http","url":"https://demo.example/mcp","headers":{"Authorization":"omitted-token"}}]}`),
	} {
		raw, err := r.broker.BundleChange(t.Context(), assistantwire.ToolCall{}, "set", value, true)
		var preview proposal
		if err != nil || json.Unmarshal(raw, &preview) != nil || !preview.RequiresApproval || len(preview.Changes) != 1 ||
			preview.Validation == nil || len(preview.Notices) != 1 || strings.Contains(string(raw), "omitted-token") {
			t.Fatal("bundle preview did not require approval for the stripped source")
		}
	}
	rows, err := r.db.ExtensionBricks(t.Context(), managerstore.BrickSource)
	if err != nil || len(rows) != 0 || len(r.cards) != 0 {
		t.Fatalf("bundle dry run wrote %d rows and raised %d cards: %v", len(rows), len(r.cards), err)
	}
}
