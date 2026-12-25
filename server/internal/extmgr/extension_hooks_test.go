package extmgr

import (
	"encoding/json"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/extension"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
)

// The manager judges Persona's tool calls, so an extension's tool hooks run there too; other events keep their plane.
func TestExtensionToolHooksRunOnTheManagerToo(t *testing.T) {
	p := &extension.Extension{Record: extension.Record{ID: "demo", Enabled: true}, Manifest: &extension.Manifest{
		Contributes: map[string]json.RawMessage{"hooks": json.RawMessage(
			`[{"id":"gate","event":"PreToolCall","plane":"node"},{"id":"idle","event":"SessionIdle"}]`)}}}
	for _, tc := range []struct {
		event hookwire.Event
		plane hookwire.Plane
		want  int
	}{
		{hookwire.PreToolCall, hookwire.Node, 1},
		{hookwire.PreToolCall, hookwire.Manager, 1},
		{hookwire.SessionIdle, hookwire.Node, 1},
		{hookwire.SessionIdle, hookwire.Manager, 0},
	} {
		in := hookwire.Invocation{Event: tc.event, Plane: tc.plane}
		got := 0
		if servesHook(in) {
			got = len(extensionHooks(p, in))
		}
		if got != tc.want {
			t.Errorf("%s on %s: %d hooks", tc.event, tc.plane, got)
		}
	}
}
