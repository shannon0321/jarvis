package assistantrt

import "testing"

func TestAssistantBypassHookTagMatching(t *testing.T) {
	for _, tag := range []string{"--persona-extension=agent-bypass-allow", "--persona-extension=claude-bypass-allow"} {
		if !isAssistantBypassHookCommand("extension hook --config-dir '/tmp/a b' " + tag) {
			t.Errorf("existing tag not recognized: %s", tag)
		}
		if isAssistantBypassHookCommand("extension hook " + tag + ".other") {
			t.Errorf("a suffix is not the ownership marker: %s.other", tag)
		}
	}
	for _, command := range []string{"", "extension hook", "extension hook --persona-extension=agent-bypass-allow extra"} {
		if isAssistantBypassHookCommand(command) {
			t.Errorf("unrelated command accepted: %q", command)
		}
	}
}

func TestTaggedAssistantBypassGroupsIgnoresMalformedSettings(t *testing.T) {
	for _, settings := range []map[string]any{
		{},
		{"hooks": "not an object"},
		{"hooks": map[string]any{"PermissionRequest": "not a list"}},
		{"hooks": map[string]any{"PermissionRequest": []any{nil, "not a group", map[string]any{"hooks": "not a list"}}}},
	} {
		if got := taggedAssistantBypassGroups(settings); len(got) != 0 {
			t.Errorf("malformed settings produced hooks: %+v", got)
		}
	}
}
