package settings

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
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
	args := json.RawMessage(`{"action":"set","key":"assistant.main_tasks_quiet","value":true}`)
	call := assistantwire.ToolCall{}
	got := d.Tool(t.Context(), call, args)
	if !got.IsError || got.Content[0].Text != "scope denied" || reads != 0 || writes != 0 {
		t.Fatalf("denied result %+v after %d reads and %d writes", got, reads, writes)
	}
	registry.err = nil
	got = d.Tool(t.Context(), call, args)
	wantCard := i18n.T(i18n.En, "assistant-settings_registry.change", i18n.Args{
		"title": f.Title(i18n.En), "before": i18n.T(i18n.En, "assistant-settings_registry.off"), "after": i18n.T(i18n.En, "assistant-settings_registry.on"),
	})
	wantReceipt := `receipt: {"key":"assistant.main_tasks_quiet","applies":"once saved"}`
	if got.IsError || got.Content[0].Text != wantCard+"\nassistant.main_tasks_quiet is now true.\n"+wantReceipt || !current || reads != 1 || writes != 1 {
		t.Fatalf("change result %+v after %d reads and %d writes", got, reads, writes)
	}
	got = d.Tool(t.Context(), call, args)
	if got.IsError || got.Content[0].Text != "assistant.main_tasks_quiet is unchanged" || writes != 1 {
		t.Fatalf("no-op result %+v after %d writes", got, writes)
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
	got = d.Tool(t.Context(), call, json.RawMessage(`{"action":"list"}`))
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
