package extmgr

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/extwire"
)

// persona_settings agents.blocked_sources is the user's own agent filter, without an extension: it goes to the online
// nodes when it changes and with every new connection, also before the extensions are loaded.
func TestBlockedSourcesSetting(t *testing.T) {
	h := newTestManager(t)
	h.store = newMemStore()
	_, node := connectFiltersNode(t, h, "box")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tool := func(args string) (string, error) {
		t.Helper()
		return h.toolPersonaSettings(ctx, "server", "s1", json.RawMessage(args))
	}
	own := func() (string, bool) {
		raw, ok := h.Own(ctx, "box")["agent_filters"]
		return string(raw), ok
	}

	out, err := h.hubCall(ctx, extwire.HubSettingsList, nil)
	if raw, _ := json.Marshal(out); err != nil || !strings.Contains(string(raw), `"key":"agents.blocked_sources"`) {
		t.Fatalf("list: %v %s", err, raw)
	}
	if got, _ := own(); got != "[]" {
		t.Fatalf("a new connection is told %s before any block", got)
	}
	for _, bad := range []string{`"*"`, `"**"`, `"custom:["`, `" "`, `{"source":"x"}`} {
		if _, err := tool(`{"action":"add","key":"agents.blocked_sources","value":` + bad + `}`); err == nil {
			t.Errorf("pattern %s was taken", bad)
		}
	}

	if got, err := tool(`{"action":"add","key":"agents.blocked_sources","value":" custom:sidecar-* "}`); err != nil || !strings.Contains(got, "Blocked source custom:sidecar-*.") {
		t.Fatalf("add: %q %v", got, err)
	}
	if sent := waitSent(t, node, 1); len(sent[0]) != 1 || sent[0][0].ID != ownAgentFilterID || len(sent[0][0].Agents) != 0 ||
		len(sent[0][0].Sources) != 1 || sent[0][0].Sources[0] != "custom:sidecar-*" {
		t.Fatalf("the online node was handed %+v", sent)
	}
	want := `[{"extension":"","id":"blocked_sources","sources":["custom:sidecar-*"]}]`
	if got, _ := own(); got != want {
		t.Fatalf("a new connection is told %s, want %s", got, want)
	}
	h.started = make(chan struct{}) // the extensions loading again: the user's own filter goes all the same
	if got, ok := own(); !ok || got != want {
		t.Fatalf("while the extensions load a new connection is told %s (%v)", got, ok)
	}
	if got, err := tool(`{"action":"get","key":"agents.blocked_sources"}`); err != nil || got != "custom:sidecar-*" {
		t.Fatalf("get: %q %v", got, err)
	}

	if got, err := tool(`{"action":"remove","key":"agents.blocked_sources","id":"custom:sidecar-*"}`); err != nil || !strings.Contains(got, "Unblocked") {
		t.Fatalf("remove: %q %v", got, err)
	}
	if sent := waitSent(t, node, 2); len(sent[1]) != 0 {
		t.Fatalf("the online node was not handed [] after the last pattern went: %+v", sent[1])
	}
	if got, ok := own(); ok {
		t.Fatalf("with none and the extensions loading a new connection is told %s: it would drop the node's filters", got)
	}
}
