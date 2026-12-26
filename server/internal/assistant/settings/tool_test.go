package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type toolRegistry struct {
	entry Entry
	err   error
}

func (r *toolRegistry) Entries() []Entry { return []Entry{r.entry} }
func (r *toolRegistry) Authorize(context.Context, assistantwire.ToolCall, string, string) error {
	return r.err
}

type toolHub struct {
	request json.RawMessage
}

func (*toolHub) List(context.Context) ([]assistantwire.Setting, error) {
	return []assistantwire.Setting{{Key: "hub.setting"}}, nil
}
func (h *toolHub) Tool(_ context.Context, _ assistantwire.ToolCall, args json.RawMessage) proto.ToolResult {
	h.request = args
	return proto.TextResult("hub response", false)
}

type toolOwner struct {
	toolHub
	key string
}

func (o *toolOwner) Key() string                    { return o.key }
func (o *toolOwner) Setting() assistantwire.Setting { return assistantwire.Setting{Key: o.key} }
func (*toolOwner) Owns(json.RawMessage) bool        { return false }

type toolConnections struct{}

func (toolConnections) Key() string { return "connections" }
func (toolConnections) Manage(context.Context, string, string, json.RawMessage) proto.ToolResult {
	return proto.TextResult("connections", false)
}
func (toolConnections) ListHint(context.Context, assistantwire.ToolCall, json.RawMessage) string {
	return " connection hint"
}

type toolDirectory struct {
	rows []assistantwire.Setting
	now  time.Time
}

func (d *toolDirectory) Render(_ context.Context, _ assistantwire.ToolCall, _ Query, entries []assistantwire.Setting, now time.Time) (string, error) {
	d.rows, d.now = entries, now
	return "available settings", nil
}

func TestToolAuthorizesBeforePreparingChange(t *testing.T) {
	t.Parallel()
	current, reads, writes := false, 0, 0
	f := Field{
		Key: "assistant.main_tasks_quiet", Kind: Bool,
		Decode: func(raw json.RawMessage) (any, error) {
			var val bool
			err := json.Unmarshal(raw, &val)
			return val, err
		},
		Get: func(context.Context) (any, error) {
			reads++
			return current, nil
		},
		Write: func(_ context.Context, val any) error {
			writes++
			current = val.(bool)
			return nil
		},
	}
	registry := &toolRegistry{err: errors.New("scope denied"), entry: Entry{
		Setting: f.Definition(), Title: f.Title,
		Prepare: func(ctx context.Context, _ string, raw json.RawMessage) (*Change, error) {
			return f.Prepare(ctx, raw)
		},
	}}
	d := New(Dependencies[struct{}]{
		Registry: registry, Connections: toolConnections{}, Language: func(context.Context) i18n.Lang { return i18n.En },
	})
	const set = `{"action":"set","key":"assistant.main_tasks_quiet","value":true,"id":"","prefix":"","cursor":"","view":"","max_bytes":0`
	args := json.RawMessage(set + `}`)
	call := assistantwire.ToolCall{}
	got := d.Tool(t.Context(), call, args)
	if !got.IsError || got.Content[0].Text != "scope denied" || reads != 0 || writes != 0 {
		t.Fatalf("denied result %+v after %d reads and %d writes", got, reads, writes)
	}
	registry.err = nil
	got = d.Tool(t.Context(), call, json.RawMessage(set+`,"dry_run":true}`))
	if got.IsError || !strings.Contains(got.Content[0].Text, `"dry_run":true`) || current || reads != 1 || writes != 0 {
		t.Fatalf("dry run result %+v after %d reads and %d writes", got, reads, writes)
	}
	got = d.Tool(t.Context(), call, args)
	wantCard := i18n.T(i18n.En, "assistant-settings_registry.change", i18n.Args{
		"title": f.Title(i18n.En), "before": i18n.T(i18n.En, "assistant-settings_registry.off"), "after": i18n.T(i18n.En, "assistant-settings_registry.on"),
	})
	wantReceipt := `receipt: {"key":"assistant.main_tasks_quiet","applies":"once saved"}`
	if got.IsError || got.Content[0].Text != wantCard+"\nassistant.main_tasks_quiet is now true.\n"+wantReceipt || !current || reads != 2 || writes != 1 {
		t.Fatalf("change result %+v after %d reads and %d writes", got, reads, writes)
	}
	got = d.Tool(t.Context(), call, args)
	if got.IsError || got.Content[0].Text != "assistant.main_tasks_quiet is unchanged" || writes != 1 {
		t.Fatalf("no-op result %+v after %d writes", got, writes)
	}
}

func TestToolRejectsUnknownArgumentsBeforeDispatch(t *testing.T) {
	policy, sources, hub := &toolOwner{key: "tool_policy"}, &toolOwner{key: "mcp_sources"}, &toolHub{}
	writes := 0
	d := New(Dependencies[struct{}]{
		Owners: []Owner{policy, sources}, Hub: hub, Connections: toolConnections{},
		Registry: &toolRegistry{entry: Entry{
			Setting: assistantwire.Setting{Key: "assistant.setting"},
			Prepare: func(context.Context, string, json.RawMessage) (*Change, error) {
				return &Change{Summary: "change", Apply: func(context.Context) (string, error) {
					writes++
					return "saved", nil
				}}, nil
			},
		}},
	})
	for _, key := range []string{"tool_policy", "mcp_sources", "hooks", "assistant.setting"} {
		t.Run(key, func(t *testing.T) {
			args := fmt.Appendf(nil, `{"action":"set","key":%q,"value":true,"dryRun":true}`, key)
			got := d.Tool(t.Context(), assistantwire.ToolCall{}, args)
			if !got.IsError || !strings.Contains(got.Content[0].Text, `["dryRun"]`) || !strings.Contains(got.Content[0].Text, "dry_run") {
				t.Fatalf("expected an error guiding the caller to dry_run, got %+v", got)
			}
			if writes != 0 || policy.request != nil || sources.request != nil || hub.request != nil {
				t.Fatal("invalid call dispatched a write")
			}
		})
	}
	got := d.Tool(t.Context(), assistantwire.ToolCall{}, json.RawMessage(`{"dry-run":true,"Dry_Run":true,"toolSummary":"unexpected"}`))
	want := `unknown persona_settings arguments ["Dry_Run" "dry-run" "toolSummary"]. Use only action, dry_run, id, key, value, cursor, max_bytes, prefix, view.`
	if !got.IsError || got.Content[0].Text != want {
		t.Fatalf("unknown argument result %+v, want %q", got, want)
	}
}

func TestToolArgumentNamesMatchDeclaredSchemas(t *testing.T) {
	want := strings.Fields(settingsFields)
	slices.Sort(want)
	for _, name := range []string{"main_persona_settings", "persona_settings"} {
		var schema struct {
			Properties map[string]json.RawMessage `json:"properties"`
		}
		if err := json.Unmarshal(prompts.Tool(name).InputSchema, &schema); err != nil {
			t.Fatal(err)
		}
		if got := slices.Sorted(maps.Keys(schema.Properties)); !slices.Equal(got, want) {
			t.Errorf("%s declares arguments %v, validator accepts %v", name, got, want)
		}
	}
}

func TestToolAcceptsEmptyArgumentStubs(t *testing.T) {
	policy, sources, hub := &toolOwner{key: "tool_policy"}, &toolOwner{key: "mcp_sources"}, &toolHub{}
	d := New(Dependencies[struct{}]{
		Owners: []Owner{policy, sources}, Hub: hub, Connections: toolConnections{}, Registry: &toolRegistry{},
	})
	for _, tt := range []struct {
		key     string
		request *json.RawMessage
	}{
		{"tool_policy", &policy.request}, {"mcp_sources", &sources.request}, {"hooks", &hub.request},
	} {
		t.Run(tt.key, func(t *testing.T) {
			base := fmt.Sprintf(`{"action":"get","dry_run":false,"id":"","key":%q,"value":null`, tt.key)
			args := json.RawMessage(base + `,"prefix":"","cursor":"","view":"","max_bytes":0}`)
			want := base + `}`
			if tt.key == "hooks" {
				want = string(args)
			}
			got := d.Tool(t.Context(), assistantwire.ToolCall{}, args)
			if got.IsError || string(*tt.request) != want {
				t.Fatalf("got %+v with dispatched args %s, want %s", got, *tt.request, want)
			}
		})
	}
}

func TestToolPagesWithoutReadingValuesAndRelaysHubKeys(t *testing.T) {
	t.Parallel()
	hub, directory := &toolHub{}, &toolDirectory{}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	reads := 0
	d := New(Dependencies[struct{}]{
		Hub: hub, Directory: directory, Now: func() time.Time { return now }, Connections: toolConnections{},
		Registry: &toolRegistry{entry: Entry{
			Setting: assistantwire.Setting{Key: "assistant.setting"},
			Get: func(context.Context) (string, error) {
				reads++
				return "saved value", nil
			},
		}},
	})
	call := assistantwire.ToolCall{}
	got := d.Tool(t.Context(), call, json.RawMessage(`{"action":"list","prefix":"assistant."}`))
	if got.IsError || got.Content[0].Text != "available settings" || reads != 0 || directory.now != now {
		t.Fatalf("paged list %+v with reads %d and time %v", got, reads, directory.now)
	}
	got = d.Tool(t.Context(), call, json.RawMessage(`{"action":"","key":"","value":null,"id":"","prefix":"","cursor":"","view":"","max_bytes":0,"dry_run":false}`))
	if got.IsError || got.Content[0].Text != "available settings connection hint" || reads != 0 ||
		len(directory.rows) != 2 || directory.rows[0].Key != "hub.setting" || directory.rows[1].Current != "" {
		t.Fatalf("unpaged list %+v with reads %d and rows %+v", got, reads, directory.rows)
	}
	args := json.RawMessage(`{"action":"get","key":"hub.setting"}`)
	got = d.Tool(t.Context(), call, args)
	if got.IsError || got.Content[0].Text != "hub response" || string(hub.request) != string(args) {
		t.Fatalf("hub request %s returned %+v", hub.request, got)
	}
}
