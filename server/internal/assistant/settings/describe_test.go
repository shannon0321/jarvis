package settings

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// intDomain is a domain with one typed field, assistant.idle_release_minutes, kept in *current.
func intDomain(current *int, writes *int, hub *toolHub) *Domain[struct{}] {
	f := Field{Key: "assistant.idle_release_minutes", Kind: Int, Min: 5, Max: 55, About: "how long the main chat stays loaded",
		Meta: Meta{Applies: "from the main chat's next message"},
		Get:  func(context.Context) (any, error) { return *current, nil },
		Write: func(_ context.Context, v any) error {
			*writes++
			*current = v.(int)
			return nil
		}}
	entry := Entry{Setting: f.Definition(), Title: f.Title, Meta: f.Described(),
		Get: func(ctx context.Context) (string, error) { return f.Read(ctx) },
		Prepare: func(ctx context.Context, _ string, raw json.RawMessage) (*Change, error) {
			return f.Prepare(ctx, raw)
		}}
	return New(Dependencies[struct{}]{
		Hub: hub, Registry: &toolRegistry{entry: entry}, Connections: toolConnections{},
		Language: func(context.Context) i18n.Lang { return i18n.En },
		Launchers: func(context.Context, assistantwire.ToolCall, json.RawMessage) proto.ToolResult {
			return proto.TextResult("launchers answered", false)
		},
	})
}

func text(t *testing.T, r proto.ToolResult, wantErr bool) string {
	t.Helper()
	if r.IsError != wantErr || len(r.Content) == 0 {
		t.Fatalf("result %+v, want error %v", r, wantErr)
	}
	return r.Content[0].Text
}

func TestDescribeTellsSchemaRiskAppliesAndRollback(t *testing.T) {
	t.Parallel()
	current, writes := 20, 0
	hub := &toolHub{}
	d := intDomain(&current, &writes, hub)
	call := assistantwire.ToolCall{}
	out := text(t, d.Tool(t.Context(), call, json.RawMessage(`{"action":"describe","key":"assistant.idle_release_minutes"}`)), false)
	for _, want := range []string{
		`Schema: {"maximum":55,"minimum":5,"type":"integer"}`, "Risk: normal", "Applies: from the main chat's next message.",
		"revert_token", "Now: 20",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("describe lacks %q:\n%s", want, out)
		}
	}
	out = text(t, d.Tool(t.Context(), call, json.RawMessage(`{"action":"describe","key":"hub.setting"}`)), false)
	if !strings.Contains(out, "Risk: normal") || !strings.Contains(out, "by the hub or the extension that owns it") || hub.request != nil {
		t.Fatalf("hub describe %q relayed %s", out, hub.request)
	}
	if out := text(t, d.Tool(t.Context(), call, json.RawMessage(`{"action":"describe","key":"nope"}`)), true); !strings.Contains(out, `no setting "nope"`) {
		t.Fatal(out)
	}
	if out := text(t, d.Tool(t.Context(), call, json.RawMessage(`{"action":"describe","key":"launchers"}`)), false); out != "launchers answered" {
		t.Fatalf("launchers describe went to %q", out)
	}
	if writes != 0 {
		t.Fatalf("describe wrote %d times", writes)
	}
}

func TestDryRunChecksWithoutSaving(t *testing.T) {
	t.Parallel()
	current, writes := 20, 0
	hub := &toolHub{}
	d := intDomain(&current, &writes, hub)
	call := assistantwire.ToolCall{}
	out := text(t, d.Tool(t.Context(), call, json.RawMessage(`{"action":"set","key":"assistant.idle_release_minutes","value":30,"dry_run":true}`)), false)
	if writes != 0 || current != 20 || !strings.Contains(out, "Dry run: nothing was saved.") ||
		!strings.Contains(out, `receipt: {"key":"assistant.idle_release_minutes","before":"20","after":"30","applies":"from the main chat's next message","dry_run":true,"requires_approval":false}`) {
		t.Fatalf("dry run %q wrote %d (now %d)", out, writes, current)
	}
	if out := text(t, d.Tool(t.Context(), call, json.RawMessage(`{"action":"set","key":"assistant.idle_release_minutes","value":99,"dry_run":true}`)), true); !strings.Contains(out, "from 5 to 55") {
		t.Fatalf("dry run of an invalid value: %q", out)
	}
	for _, args := range []string{
		`{"action":"set","key":"hub.setting","value":true,"dry_run":true}`,
		`{"action":"add","key":"connections","value":{"id":"x"},"dry_run":true}`,
	} {
		if out := text(t, d.Tool(t.Context(), call, json.RawMessage(args)), true); !strings.Contains(out, "takes no dry_run") {
			t.Errorf("%s: %q", args, out)
		}
	}
	if out := text(t, d.Tool(t.Context(), call, json.RawMessage(`{"action":"add","key":"launchers","value":{"name":"x"},"dry_run":true}`)), false); !strings.Contains(out, "launchers answered") {
		t.Errorf("launchers dry_run was not forwarded to launcher owner: %q", out)
	}
	if hub.request != nil {
		t.Fatalf("a dry run reached the hub: %s", hub.request)
	}
}

func TestRevertTokenSetsTheOldValueAgain(t *testing.T) {
	t.Parallel()
	tokenRe := regexp.MustCompile(`"revert_token":"([^"]+)"`)
	current, writes := 20, 0
	d := intDomain(&current, &writes, &toolHub{})
	call := assistantwire.ToolCall{}
	out := text(t, d.Tool(t.Context(), call, json.RawMessage(`{"action":"set","key":"assistant.idle_release_minutes","value":45}`)), false)
	m := tokenRe.FindStringSubmatch(out)
	if current != 45 || m == nil || !strings.Contains(out, `"before":"20","after":"45"`) {
		t.Fatalf("set answered %q (now %d)", out, current)
	}
	if out := text(t, d.Tool(t.Context(), call, json.RawMessage(`{"action":"revert","key":"assistant.other","value":"`+m[1]+`"}`)), true); !strings.Contains(out, "revert takes") || current != 45 {
		t.Fatalf("a token for another key: %q (now %d)", out, current)
	}
	out = text(t, d.Tool(t.Context(), call, json.RawMessage(`{"action":"revert","value":"`+m[1]+`"}`)), false)
	if current != 20 || writes != 2 || !strings.Contains(out, `"before":"45","after":"20"`) || tokenRe.FindStringSubmatch(out) == nil {
		t.Fatalf("revert answered %q (now %d after %d writes)", out, current, writes)
	}
	if out := text(t, d.Tool(t.Context(), call, json.RawMessage(`{"action":"revert","value":"rv1.not-base64!"}`)), true); !strings.Contains(out, "revert takes") {
		t.Fatal(out)
	}
}

func TestRevertTokenIsLeftOutForLongValues(t *testing.T) {
	t.Parallel()
	if revertToken("k", json.RawMessage(`"`+strings.Repeat("x", revertMax)+`"`)) != "" || revertToken("k", nil) != "" {
		t.Fatal("a token for a value too long to send back or for none")
	}
	key, value, err := RevertOf(json.RawMessage(`"` + revertToken("ui.theme", json.RawMessage(`"dark"`)) + `"`))
	if err != nil || key != "ui.theme" || string(value) != `"dark"` {
		t.Fatalf("round trip: %q %s %v", key, value, err)
	}
}

func TestDiscoverySeparatesListPagingFromLocalAndCardChanges(t *testing.T) {
	t.Parallel()
	current, writes := 20, 0
	d := intDomain(&current, &writes, &toolHub{})
	d.deps.Directory = &toolDirectory{}
	d.deps.Now = time.Now
	for _, tc := range []struct {
		args, want string
		refused    bool
	}{
		{`{"action":"list","prefix":"assistant.","max_bytes":1024}`, "available settings", false},
		{`{"action":"describe","key":"assistant.idle_release_minutes"}`, "dry_run: true", false},
		{`{"action":"get","key":"assistant.idle_release_minutes"}`, "20", false},
		{`{"action":"get","key":"assistant.idle_release_minutes","max_bytes":1024}`, "paging is available only for list", true},
		{`{"action":"set","key":"assistant.idle_release_minutes","value":30,"dry_run":true}`, "nothing was saved", false},
		{`{"action":"describe","key":"launchers"}`, "launchers answered", false},
		{`{"action":"get","key":"launchers"}`, "launchers answered", false},
		{`{"action":"set","key":"launchers","dry_run":true}`, "launchers answered", false},
		{`{"action":"add","key":"connections","dry_run":true}`, "owner's card", true},
	} {
		got := text(t, d.Tool(t.Context(), assistantwire.ToolCall{}, json.RawMessage(tc.args)), tc.refused)
		if !strings.Contains(got, tc.want) {
			t.Errorf("%s returned %s", tc.args, got)
		}
	}
	if writes != 0 {
		t.Fatal("preview saved a change")
	}
}
