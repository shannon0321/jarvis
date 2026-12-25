package hub

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// machines.name renames a computer through the route's own rename: hub.json and the running hub take it at once, a
// name the route refuses changes nothing, and settings.list tells describe its risk and schema.
func TestSelfSettingMachineName(t *testing.T) {
	h := renameHub(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	run := func(args string) (string, error) {
		return h.toolPersonaSettings(ctx, assistantwire.AssistantID, h.byID["ren-a"], "s1", json.RawMessage(args), nil)
	}
	if out, err := run(`{"action":"get","key":"machines.name"}`); err != nil || !strings.Contains(out, "- ren-a: A") || !strings.Contains(out, "- ren-b: ren-b") {
		t.Fatalf("get: %q %v", out, err)
	}
	for _, bad := range []string{`{"machine_id":"ren-b","name":"two\nlines"}`, `{"machine_id":"ren-b","name":"` + strings.Repeat("x", 41) + `"}`,
		`{"machine_id":"nope","name":"x"}`, `{"machine_id":"ren-b"}`} {
		if out, err := run(`{"action":"set","key":"machines.name","value":` + bad + `}`); err == nil {
			t.Errorf("%s: %q", bad, out)
		}
	}
	if e := diskEntry(t, h, "ren-b"); e["name"] != nil || listedName(h, "ren-b") != "ren-b" {
		t.Fatalf("a refused name was saved: %v", e)
	}
	out, err := run(`{"action":"set","key":"machines.name","value":{"machine_id":"ren-b","name":" Example box "}}`)
	if err != nil || !strings.Contains(out, "The computer ren-b is now named Example box.") || len(h.pendingInteractions()) != 0 {
		t.Fatalf("rename: %q %v", out, err)
	}
	if e := diskEntry(t, h, "ren-b"); e["name"] != "Example box" || listedName(h, "ren-b") != "Example box" {
		t.Fatalf("hub.json %v, listed %q", e, listedName(h, "ren-b"))
	}
	raw, ok, err := h.assistantAppCall(ctx, assistantwire.AssistantID, assistantwire.AppCall{AppID: assistantwire.AppSettings, Method: assistantwire.SettingsList})
	var list struct {
		Settings []assistantwire.Setting `json:"settings"`
	}
	if !ok || err != nil || json.Unmarshal(raw, &list) != nil {
		t.Fatalf("settings.list: %v %v", ok, err)
	}
	i := slices.IndexFunc(list.Settings, func(s assistantwire.Setting) bool { return s.Key == "machines.name" })
	if i < 0 || list.Settings[i].Risk != "normal" || !json.Valid(list.Settings[i].Schema) || list.Settings[i].Applies == "" {
		t.Fatalf("machines.name in settings.list: %+v", list.Settings)
	}
}

// machines.manager moves a computer only once the owner allows the card, through the move the Managers page makes; an
// unknown manager never reaches a card, and a declined card moves nothing.
func TestSelfSettingMachineManagerWaitsForTheOwner(t *testing.T) {
	h, _, _ := newBusHub(t)
	mc := MachineConfig{ID: "box", Name: "Box", Kind: "local"}
	m := newMachine(h, mc)
	h.machines, h.byID[mc.ID], h.cfg.Machines = append(h.machines, m), m, append(h.cfg.Machines, mc)
	h.devices.entries, h.devices.started = slices.Clone(h.cfg.Machines), true
	busToken(t, h, "m-0b0b0b", "Second")
	var asked []proto.Interaction
	allow := false
	h.askVia = func(_ context.Context, ix proto.Interaction) (proto.Resolution, error) {
		asked = append(asked, ix)
		a := allow
		return proto.Resolution{Allow: &a}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	run := func(args string) (string, error) {
		return h.toolPersonaSettings(ctx, assistantwire.AssistantID, m, "s1", json.RawMessage(args), nil)
	}
	if out, err := run(`{"action":"get","key":"machines.manager"}`); err != nil || !strings.Contains(out, "- box (Box): manager assistant") ||
		!strings.Contains(out, "- m-0b0b0b (Second)") {
		t.Fatalf("get: %q %v", out, err)
	}
	if _, err := run(`{"action":"set","key":"machines.manager","value":{"machine_id":"box","manager_id":"m-nope"}}`); err == nil || len(asked) != 0 {
		t.Fatalf("an unknown manager: %v, %d cards", err, len(asked))
	}
	set := `{"action":"set","key":"machines.manager","value":{"machine_id":"box","manager_id":"m-0b0b0b"}}`
	if out, err := run(set); err != nil || len(asked) != 1 || h.machineOwner("box") != "assistant" || !strings.Contains(out, "declined") {
		t.Fatalf("declined: %q %v, %d cards, owner %s", out, err, len(asked), h.machineOwner("box"))
	}
	if !strings.Contains(asked[0].Summary, "Box") || len(asked[0].Fields) != 0 {
		t.Fatalf("the card: %+v", asked[0])
	}
	allow = true
	if out, err := run(set); err != nil || len(asked) != 2 || h.machineOwner("box") != "m-0b0b0b" || !strings.Contains(out, "now carried by") {
		t.Fatalf("allowed: %q %v, owner %s", out, err, h.machineOwner("box"))
	}
}
