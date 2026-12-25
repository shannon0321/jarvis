package node

import (
	"path/filepath"
	"strings"
	"testing"
)

// A supervision message the manager lets into a running turn reaches an Antigravity assistant without wait_for_idle, so
// its runtime takes it into the turn as a concurrent prompt. Without that permission, or on an agent that does not take
// input mid-turn, it carries wait_for_idle as before, and a runtime that is busy refuses it.
func TestASupervisionMessageGoesIntoAnAgyTurnOnlyWhenTheManagerLetsIt(t *testing.T) {
	for _, c := range []struct {
		name, agent  string
		allow, waits bool
	}{
		{name: "agy, let in", agent: "agy", allow: true},
		{name: "agy, not let in", agent: "agy", waits: true},
		{name: "another agent, let in", agent: "dsh", allow: true, waits: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			n, hub := runtimeNode(t)
			assistantHub(hub)
			hello := assistantRuntimeHello()
			hello["agent"] = c.agent
			host := dialRuntime(t, n, hello)
			id := startedAssistant(t, n, host)
			params := map[string]any{"session_id": id, "launcher": "dsh", "cwd": filepath.Join(n.home, ".persona", "assistant"),
				"text": "A to-do was accepted.", "message_source": map[string]any{"kind": "supervision"}}
			if c.allow {
				params["supervision_mid_turn"] = true
			}
			if _, err := nodeCall(t, n, "assistant.send", params); err != nil {
				t.Fatal(err)
			}
			sends := host.got("session.send")
			last := string(sends[len(sends)-1])
			if !strings.Contains(last, "A to-do was accepted.") || strings.Contains(last, `"wait_for_idle":true`) != c.waits {
				t.Fatalf("session.send params = %s; want wait_for_idle %v", last, c.waits)
			}
		})
	}
}
