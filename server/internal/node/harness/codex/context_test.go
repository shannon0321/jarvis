package codex

import (
	"maps"
	"testing"
)

func TestContextPolicyCodexThreadsAndEventOrder(t *testing.T) {
	var events ContextEvents
	if !events.Accept("turn", "turn", 450000, 300000) || !events.Boundary("turn", "turn", "compact-1") {
		t.Fatal("first native checkpoint did not advance")
	}
	if events.Boundary("turn", "turn", "") || events.Accept("turn", "turn", 450000, 300000) {
		t.Fatal("duplicate boundary or late token usage advanced the cycle")
	}
	if !events.Accept("turn", "turn", 470000, 20000) || !events.Boundary("turn", "turn", "") ||
		events.Boundary("turn", "turn", "compact-2") || events.Accept("turn", "old", 480000, 350000) ||
		!events.Accept("turn", "turn", 490000, 20000) {
		t.Fatal("second native checkpoint lost its ordering")
	}
	config, err := ThreadContextConfig(nil, "xhigh")
	next, nextErr := ThreadContextConfig(nil, "")
	if err != nil || nextErr != nil || !maps.Equal(config, map[string]any{"model_reasoning_effort": "xhigh"}) || len(next) != 0 {
		t.Fatalf("thread-local config leaked: %v, %v, %v, %v", config, next, err, nextErr)
	}
}
