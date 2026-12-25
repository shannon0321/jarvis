package hub

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

// persona_settings notifications.low_distraction: settings.list names it, get answers the current switch state, and set
// toggles the switch and tells the managers (Hello.QuietPush).
func TestPushGradingSettingChangesTheSwitchOnlyOnApproval(t *testing.T) {
	h := newTestHub(t)
	h.push.store = newGradingStore()
	a := connectAssistant(t, h)
	m := &Machine{cfg: MachineConfig{ID: "box"}, hub: h}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	raw, ok, err := h.assistantAppCall(ctx, assistantwire.AssistantID, assistantwire.AppCall{AppID: assistantwire.AppSettings, Method: assistantwire.SettingsList})
	if !ok || err != nil {
		t.Fatalf("settings.list: %v %v", ok, err)
	}
	var list struct {
		Settings []assistantwire.Setting `json:"settings"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatal(err)
	}
	listed := false
	for _, s := range list.Settings {
		if s.Key == pushGradingSelfSettingKey {
			listed = strings.Join(s.Actions, ",") == "get,set" && s.Title != "" && s.About != ""
		}
	}
	if !listed {
		t.Fatalf("settings.list does not offer %s with get and set: %s", pushGradingSelfSettingKey, raw)
	}

	run := func(args string) string {
		t.Helper()
		out, err := h.toolPersonaSettings(ctx, assistantwire.AssistantID, m, "s1", json.RawMessage(args), nil)
		if err != nil {
			out = "error: " + err.Error()
		}
		if pending := h.pendingInteractions(); len(pending) != 0 {
			t.Fatalf("unexpected approval card for %s: %+v", args, pending)
		}
		return out
	}
	get := `{"action":"get","key":"notifications.low_distraction"}`
	set := `{"action":"set","key":"notifications.low_distraction","value":true}`

	if out := run(get); out != "false" || h.push.pushGradingOn() {
		t.Fatalf("get = %q, on = %v; want both off", out, h.push.pushGradingOn())
	}
	out := run(set)
	if !strings.Contains(out, "notifications.low_distraction: false → true") || !h.push.pushGradingOn() || !strings.Contains(out, "true") {
		t.Fatalf("direct set: %q, on %v", out, h.push.pushGradingOn())
	}
	if got := run(get); got != "true" {
		t.Fatalf("get after the change = %q, want true", got)
	}
	eventually(t, 5*time.Second, "the manager told the switch is on", func() bool {
		hello, _ := a.bh.Hello(context.Background())
		return hello.QuietPush
	})
	if out := run(set); !strings.Contains(out, "already") {
		t.Fatalf("setting what it already is: %q", out)
	}
	if out := run(`{"action":"set","key":"notifications.low_distraction","value":"yes"}`); !strings.HasPrefix(out, "error:") || !h.push.pushGradingOn() {
		t.Fatalf("a value that is not true or false: %q", out)
	}
}
