package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/settings"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/devices"
)

// machines.botmux is offered while the manager's own devices switch botmux (Entries asserts it on them).
var _ settings.BotmuxSwitch = (*devices.Devices)(nil)

// The keys other parts of the manager own are wired to their routes' own writes: a change made with persona_settings is
// what the app's route reads back, and a value the route refuses is refused by both.
func TestOwnedSettingsShareTheRoutesWrites(t *testing.T) {
	s := newTestService(t, newFakeHub().withMachine())
	r := &registryTool{t: t, s: s}
	for prefix, want := range map[string]string{"machines.": "machines.resources get,set,add,remove", "agents.display": "agents.display get,set",
		"knowledge.": "knowledge.store get,set"} {
		if out, isErr := r.call(`{"action":"list","prefix":"` + prefix + `"}`); isErr || !strings.Contains(out, want) {
			t.Errorf("list %s: %s", prefix, out)
		}
	}

	if out, isErr := r.call(`{"action":"set","key":"agents.display","value":{"use_herdr_tab_name":true}}`); isErr || !strings.Contains(out, "receipt: ") {
		t.Fatalf("agents.display: %s", out)
	}
	w := boardCall(s, "GET", "/api/v1/agents/display-settings", "", roleAnswer)
	var display assistantwire.AgentsDisplay
	if err := json.Unmarshal(w.Body.Bytes(), &display); err != nil || w.Code != 200 || !display.UseHerdrTabName || !display.ShowBotmux {
		t.Fatalf("the route reads %d %s", w.Code, w.Body)
	}

	good := `{"id":"example-runner","capacity":2,"mirror":{"machine":"server","target":"runner@example.test"}}`
	if out, isErr := r.call(`{"action":"add","key":"machines.resources","value":` + good + `}`); isErr {
		t.Fatalf("machines.resources: %s", out)
	}
	bad := `{"resources":[{"id":"example-runner","capacity":2,"mirror":{"machine":"server","target":"-oProxyCommand=x"}}]}`
	if w := boardCall(s, "PUT", "/api/v1/resources", bad, roleFull); w.Code != 400 {
		t.Fatalf("the route took a target that is an option: %d %s", w.Code, w.Body)
	}
	defs, err := s.resourceDefinitions(context.Background())
	if err != nil || len(defs) != 1 || defs[0].Mirror.Target != "runner@example.test" {
		t.Fatalf("saved registry: %+v %v", defs, err)
	}
	if w := boardCall(s, "PUT", "/api/v1/resources", `{"resources":[]}`, roleFull); w.Code != 200 {
		t.Fatalf("the route clears it: %d %s", w.Code, w.Body)
	}
	if out := r.get("machines.resources"); out != "[]" {
		t.Fatalf("get after the route cleared it: %s", out)
	}
}
