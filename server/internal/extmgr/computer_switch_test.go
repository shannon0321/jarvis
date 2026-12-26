package extmgr

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A Mac's switch turns a per-Mac plugin on by itself, for that Mac alone: one the plugin kept from before it was
// switched off is not turned on with it. A second Mac's switch adds itself.
func TestMacSwitchTurnsThePluginOnForThatMacAlone(t *testing.T) {
	for _, plugin := range []struct {
		id, path string
		mac      func(*testing.T, *Manager, string)
	}{
		{cuaExtensionID, "/computer", func(t *testing.T, h *Manager, id string) { computerMac(t, h, id) }},
		{egoExtensionID, "/browser", func(t *testing.T, h *Manager, id string) { egoMac(t, h, id) }},
	} {
		t.Run(plugin.id, func(t *testing.T) {
			h, _ := extensionTestHub(t)
			ctx := context.Background()
			mux := h.routes()
			plugin.mac(t, h, "mac")
			plugin.mac(t, h, "studio")
			if err := h.extensions.reg.SetConfig(ctx, plugin.id, json.RawMessage(`{"machines": ["studio"]}`), "test"); err != nil {
				t.Fatal(err)
			}

			code, out := call(t, mux, "PUT", "/api/v1/machines/mac"+plugin.path, h.cfg.Token, `{"enabled": true}`)
			if code != 200 || out["enabled"] != true || out["ready"] != true || out["plugin_off"] == true {
				t.Fatalf("%d %v", code, out)
			}
			if s := h.machineExtension(plugin.id); !s.On || !slices.Equal(s.Machines, []string{"mac"}) {
				t.Fatalf("on, for the Mac switched and no other: %+v", s)
			}
			if code, out := call(t, mux, "PUT", "/api/v1/machines/studio"+plugin.path, h.cfg.Token, `{"enabled": true}`); code != 200 || out["enabled"] != true {
				t.Fatalf("%d %v", code, out)
			}
			if s := h.machineExtension(plugin.id); !slices.Equal(s.Machines, []string{"mac", "studio"}) {
				t.Fatalf("the second Mac adds itself: %+v", s)
			}
			if code, out := call(t, mux, "PUT", "/api/v1/machines/mac"+plugin.path, h.cfg.Token, `{"enabled": false}`); code != 200 || out["enabled"] != false {
				t.Fatalf("%d %v", code, out)
			}
			if s := h.machineExtension(plugin.id); !s.On || !slices.Equal(s.Machines, []string{"studio"}) {
				t.Fatalf("a Mac switched off leaves the plugin on: %+v", s)
			}
		})
	}
}

// A call refused for a Mac that is off says how to turn it on, keeping the Macs already on, and the persona_settings
// call it names does that; a computer that cannot be driven is offered no call.
func TestARefusedMacSaysHowToTurnItOn(t *testing.T) {
	h, _ := extensionTestHub(t)
	ctx := context.Background()
	computerMac(t, h, "mac")
	computerMac(t, h, "studio")
	box := newMachine(h, MachineConfig{ID: "box", Name: "box"})
	box.online, box.info = true, proto.NodeInfo{OS: "linux"}
	h.machines, h.byID["box"] = append(h.machines, box), box

	for id, refused := range map[string]func(string) (*Machine, error){cuaExtensionID: h.computerMachine, egoExtensionID: h.browserMachine} {
		if err := h.extensions.reg.SetConfig(ctx, id, json.RawMessage(`{"machines": ["studio"]}`), "test"); err != nil {
			t.Fatal(err)
		}
		if err := h.extensions.reg.SetEnabled(ctx, id, true, "test"); err != nil {
			t.Fatal(err)
		}
		args := `{"action":"set","key":"extension.` + id + `","value":{"enabled":true,"machines":["studio","mac"]}}`
		_, err := refused("mac")
		if err == nil || !strings.Contains(err.Error(), "on that computer's page") || !strings.Contains(err.Error(), "persona_settings "+args) {
			t.Fatalf("%s: %v", id, err)
		}
		if _, err := refused("box"); err == nil || strings.Contains(err.Error(), "persona_settings") {
			t.Fatalf("%s: a Linux box: %v", id, err)
		}
		if _, err := h.toolPersonaSettings(ctx, "server", "s1", json.RawMessage(args)); err != nil {
			t.Fatal(err)
		}
		if s := h.machineExtension(id); !slices.Equal(s.Machines, []string{"studio", "mac"}) {
			t.Fatalf("%s: the named call turns it on: %+v", id, s)
		}
	}
}
