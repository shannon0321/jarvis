package external

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/appserver"
)

func TestCodexSettingsReconcileAndPersistOnlyVerifiedChoices(t *testing.T) {
	t.Parallel()
	catalog := map[string]codex.ModelEfforts{
		"small": {Levels: []string{"minimal", "low"}, Default: "low"},
		"fixed": {},
	}
	current := func() (string, func() string) {
		return "previous", func() string { return "high" }
	}
	pick, err := SelectSettings(catalog, "small", "", current)
	if err != nil || pick.Model != "small" || pick.Effort != "low" || pick.ClearEffort {
		t.Fatalf("model-only change = %+v, %v", pick, err)
	}
	cleared, err := SelectSettings(catalog, "fixed", "", current)
	if err != nil || !cleared.ClearEffort {
		t.Fatalf("model with no effort = %+v, %v", cleared, err)
	}
	if _, err := SelectSettings(catalog, "fixed", "high", current); err == nil {
		t.Fatal("accepted an unsupported explicit effort")
	}

	pending := PendingSettings{}.Merge("previous", "thread", pick)
	pending = pending.Merge("current", "thread", Settings{Model: "fixed", ClearEffort: true})
	if pending.Matches("previous", "thread") || !pending.Matches("current", "thread") || pending.Model != "fixed" || pending.Effort != "" {
		t.Fatalf("pending choice retained an earlier generation: %+v", pending)
	}

	reader := inventoryTestReader{"thread": {Thread: appserver.Thread{ID: "different", Model: "fixed"}}}
	if _, ok := ReadBackSettings(t.Context(), reader, "thread", "fixed", "", true); ok {
		t.Fatal("another thread verified persistence")
	}
	reader["thread"] = ThreadRead{Thread: appserver.Thread{ID: "thread", Model: "fixed"}}
	if actual, ok := ReadBackSettings(t.Context(), reader, "thread", "fixed", "", true); !ok || actual.Model != "fixed" {
		t.Fatalf("matching native readback = %+v, %v", actual, ok)
	}
}
