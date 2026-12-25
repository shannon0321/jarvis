package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/settings"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// registryTool runs persona_settings the way the main chat does.
type registryTool struct {
	t *testing.T
	s *Service
}

// call runs one call directly and asserts no approval card is raised.
func (r *registryTool) call(args string) (string, bool) {
	r.t.Helper()
	res := r.s.Tool(context.Background(), ToolCall{Name: "persona_settings", Arguments: json.RawMessage(args), MachineID: "server", SessionID: "c1"})
	if len(r.s.pendingQuestions()) != 0 {
		r.t.Errorf("unexpected approval card for %s", args)
	}
	return res.Content[0].Text, res.IsError
}

func (r *registryTool) get(key string) string {
	r.t.Helper()
	out, isErr := r.call(fmt.Sprintf(`{"action":"get","key":%q}`, key))
	if isErr {
		r.t.Fatalf("get %s: %s", key, out)
	}
	return out
}

// Progressive disclosure: list names the domains, list with a prefix the keys, describe one key with its description,
// schema, rollback and value.
func TestRegistrySettingsDescribeEveryKeyWithItsValue(t *testing.T) {
	s := newTestService(t, newFakeHub().withMachine())
	r := &registryTool{t: t, s: s}
	out, isErr := r.call(`{"action":"list"}`)
	if isErr || !strings.Contains(out, "- assistant: ") || !strings.Contains(out, "- agents: ") {
		t.Fatalf("index: %s", out)
	}
	for _, f := range append(s.profileFields(), s.triageFields()...) {
		if listed, isErr := r.call(fmt.Sprintf(`{"action":"list","prefix":%q}`, f.Key)); isErr || !strings.Contains(listed, f.Key+" get,set") {
			t.Errorf("list with prefix %s: %s", f.Key, listed)
		}
		described, isErr := r.call(fmt.Sprintf(`{"action":"describe","key":%q}`, f.Key))
		if isErr || !strings.Contains(described, f.About) || !strings.Contains(described, "revert_token") ||
			f.Kind != settings.JSON && !strings.Contains(described, "Schema: ") {
			t.Errorf("describe %s: %s", f.Key, described)
		}
		if !f.Slow && !strings.Contains(described, "\nNow: ") {
			t.Errorf("describe shows no current value for %s: %s", f.Key, described)
		}
	}
	for _, key := range []string{"assistant.saved_prompts", "assistant.delivery_gate"} {
		if described, isErr := r.call(fmt.Sprintf(`{"action":"describe","key":%q}`, key)); isErr || !strings.HasPrefix(described, key+" (") {
			t.Errorf("describe %s: %s", key, described)
		}
	}
}

func TestRegistrySettingsSet(t *testing.T) {
	cases := []struct {
		key     string
		value   string // a valid change
		want    string // get after it
		before  string // get before it
		invalid []string
	}{
		{"assistant.closed_todo_idle_close_minutes", "3", "3", "null", []string{"-1", "10081"}},
		{"assistant.idle_close_hours", "0", "0", "12", []string{"-1", "8761"}},
		{"assistant.archive_closed_days", "7", "7", "3", []string{"3651", "true"}},
		{"assistant.inbox_post", "false", "false", "true", []string{"null"}},

		{"agents.triage.reply_reminder_minutes", "45", "45", "30", []string{"-1", "10081"}},
	}
	for _, c := range cases {
		t.Run(c.key, func(t *testing.T) {
			s := newTestService(t, newFakeHub().withMachine())
			r := &registryTool{t: t, s: s}
			if c.before != "" {
				if got := r.get(c.key); got != c.before {
					t.Fatalf("before: %q want %q", got, c.before)
				}
			}
			for _, bad := range c.invalid {
				if out, isErr := r.call(fmt.Sprintf(`{"action":"set","key":%q,"value":%s}`, c.key, bad)); !isErr {
					t.Fatalf("invalid value %s accepted: %q", bad, out)
				}
			}
			out, isErr := r.call(fmt.Sprintf(`{"action":"set","key":%q,"value":%s}`, c.key, c.value))
			if isErr {
				t.Fatalf("direct change: %q", out)
			}
			if !strings.Contains(out, i18n.T(i18n.En, "assistant-settings_registry.title_"+settings.Slug(c.key))) || !strings.Contains(out, "→") {
				t.Fatalf("direct change output lacks before→after: %q", out)
			}
			if got := r.get(c.key); got != c.want {
				t.Fatalf("after: %q want %q", got, c.want)
			}
			// the value in effect again is no change
			if out, isErr := r.call(fmt.Sprintf(`{"action":"set","key":%q,"value":%s}`, c.key, c.value)); isErr || !strings.Contains(out, "unchanged") {
				t.Fatalf("same value: %q error=%v", out, isErr)
			}
		})
	}
}

func TestRegistrySettingsMachineRefusesUnknown(t *testing.T) {
	s := newTestService(t, newFakeHub().withMachine())
	r := &registryTool{t: t, s: s}
	if out, isErr := r.call(`{"action":"set","key":"assistant.machine","value":"nowhere"}`); !isErr {
		t.Fatalf("an unknown machine was accepted: %q", out)
	}
}

func TestRegistrySavedPrompts(t *testing.T) {
	s := newTestService(t, newFakeHub().withMachine())
	r := &registryTool{t: t, s: s}
	if got := r.get("assistant.saved_prompts"); got != "(none)" {
		t.Fatalf("empty list: %q", got)
	}
	for _, bad := range []string{`{"name":"two words","text":"x"}`, `{"name":"ok","text":""}`, `{"text":"x"}`, `"x"`} {
		if out, isErr := r.call(`{"action":"add","key":"assistant.saved_prompts","value":` + bad + `}`); !isErr {
			t.Fatalf("invalid prompt %s accepted: %q", bad, out)
		}
	}
	if out, isErr := r.call(`{"action":"add","key":"assistant.saved_prompts","value":{"name":"/review","text":"Review my diff"}}`); isErr {
		t.Fatalf("add: %q", out)
	}
	got := r.get("assistant.saved_prompts")
	if !strings.Contains(got, "/review: Review my diff") {
		t.Fatalf("list: %q", got)
	}
	if out, isErr := r.call(`{"action":"add","key":"assistant.saved_prompts","value":{"name":"REVIEW","text":"again"}}`); !isErr {
		t.Fatalf("a duplicate name was accepted: %q", out)
	}
	id := strings.Fields(strings.TrimPrefix(got, "- "))[0]
	if out, isErr := r.call(fmt.Sprintf(`{"action":"set","key":"assistant.saved_prompts","value":{"id":%q,"name":"review","text":"Review the diff and the tests"}}`, id)); isErr {
		t.Fatalf("set: %q", out)
	}
	if got := r.get("assistant.saved_prompts"); !strings.Contains(got, "Review the diff and the tests") {
		t.Fatalf("after set: %q", got)
	}
	if out, isErr := r.call(fmt.Sprintf(`{"action":"remove","key":"assistant.saved_prompts","id":%q}`, id)); isErr {
		t.Fatalf("remove: %q", out)
	}
	if got := r.get("assistant.saved_prompts"); got != "(none)" {
		t.Fatalf("after remove: %q", got)
	}
}
