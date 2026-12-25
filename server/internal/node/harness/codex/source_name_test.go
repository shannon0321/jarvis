package codex

import "testing"

func TestSourceNameOfDatabaseRowsAndRollouts(t *testing.T) {
	for raw, want := range map[string]string{
		"cli":                      "cli",
		" exec ":                   "exec",
		`"vscode"`:                 "vscode", // a rollout's session_meta holds a JSON string
		`{"custom":"sidecar-x"}`:   "custom:sidecar-x",
		`{"subagent":{"other":1}}`: "subagent",
		`{"a":1,"b":2}`:            "",
		`{not json`:                "",
		"":                         "",
	} {
		if got := SourceName(raw); got != want {
			t.Errorf("SourceName(%q) = %q, want %q", raw, got, want)
		}
	}
}

// A subagent's thread is never a conversation of its own, whatever shape its source has.
func TestAppThreadOriginRecognizesSubagentsOfEveryShape(t *testing.T) {
	for _, source := range []string{"subagent", `{"subagent":"review"}`, `{"subagent":"compact"}`,
		`{"subagent":"memory_consolidation"}`, `{"subagent":{"thread_spawn":{"parent_thread_id":"parent"}}}`} {
		if !(AppThread{Source: source}).Origin().Subagent {
			t.Errorf("source %s is not taken as a subagent", source)
		}
	}
	for _, source := range []string{"cli", "vscode", "exec", `{"custom":"sidecar"}`} {
		if (AppThread{Source: source}).Origin().Subagent {
			t.Errorf("source %s is taken as a subagent", source)
		}
	}
}
