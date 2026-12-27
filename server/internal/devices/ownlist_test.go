package devices

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/managerconf"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func linkEntryOf(id string) json.RawMessage {
	b, _ := json.Marshal(MachineConfig{ID: id, Name: "Name of " + id, Kind: kindLink})
	return b
}

// A manager the hub hands MachinesOwn keeps its own list: the first such hand-over is taken over as its own (over a
// list taken over before), later ones' machines are not the list; the hub's edits (put, remove) change it and its
// machines at once, get gives an entry back. Without MachinesOwn the edits are refused; a hub that hands the list again
// (an older build) has it run, but the own list is kept for when it hands MachinesOwn again; an own list that does not
// read is never written over.
func TestTheHubEditsTheOwnList(t *testing.T) {
	file := filepath.Join(t.TempDir(), managerconf.File)
	d := newTestDevices(t)
	d.opts.ConfigFile = file
	ctx := context.Background()
	if err := d.putMachine(ctx, linkEntryOf("x")); !isCode(err, devicewire.CodeNotOwnList) {
		t.Fatalf("put without MachinesOwn: %v", err)
	}
	// A list kept before the hub handed MachinesOwn (phase 2's copy) is not the list: the hand-over is taken over.
	d.Configure(devicewire.Config{HubID: "hub-test", Machines: []json.RawMessage{linkEntryOf("stale")}})
	d.Configure(devicewire.Config{HubID: "hub-test", MachinesOwn: true, Machines: []json.RawMessage{linkEntryOf("one"), linkEntryOf("two")}})
	if d.cfgMachine("one") == nil || d.cfgMachine("two") == nil || d.cfgMachine("stale") != nil {
		t.Fatal("the first MachinesOwn hand-over was not taken over")
	}
	d.Configure(devicewire.Config{HubID: "hub-test", MachinesOwn: true, Machines: []json.RawMessage{}})
	if d.cfgMachine("one") == nil || d.cfgMachine("two") == nil {
		t.Fatal("a later hand-over's machines were taken as the list")
	}
	if err := d.putMachine(ctx, linkEntryOf("three")); err != nil || d.cfgMachine("three") == nil {
		t.Fatalf("put: %v", err)
	}
	if removed, err := d.removeMachine(ctx, "one"); !removed || err != nil || d.cfgMachine("one") != nil {
		t.Fatalf("remove: %v %v", removed, err)
	}
	if e, err := d.machineEntry("two"); err != nil || !strings.Contains(string(e), `"Name of two"`) {
		t.Fatalf("get: %s %v", e, err)
	}
	if _, err := d.machineEntry("one"); !isCode(err, devicewire.CodeNoDevice) {
		t.Fatalf("get of one it does not have: %v", err)
	}

	// An older hub switched back to hands the list again: it runs, the own list is kept.
	d.Configure(devicewire.Config{HubID: "hub-test", Machines: []json.RawMessage{linkEntryOf("one")}})
	if d.cfgMachine("one") == nil || d.cfgMachine("two") != nil {
		t.Fatal("an older hub's hand-over is not what runs")
	}
	if err := d.putMachine(ctx, linkEntryOf("four")); !isCode(err, devicewire.CodeNotOwnList) {
		t.Fatalf("put while the hub hands the list: %v", err)
	}
	if list, from, _, _ := managerconf.OwnMachines(file); len(list) != 2 || !from.Own {
		t.Fatalf("the own list was written over: %s %+v", list, from)
	}
	d.Configure(devicewire.Config{HubID: "hub-test", MachinesOwn: true, Machines: []json.RawMessage{}})
	if d.cfgMachine("two") == nil || d.cfgMachine("three") == nil || d.cfgMachine("one") != nil {
		t.Fatal("the own list is not the list again")
	}

	// A list edited into something that does not read: the machines stay, the file is not written over.
	_ = managerconf.Edit(file, func(o *managerconf.Object) error {
		o.SetRaw(managerconf.MachinesKey, json.RawMessage(`"broken"`))
		return nil
	})
	d.Configure(devicewire.Config{HubID: "hub-test", MachinesOwn: true, Machines: []json.RawMessage{}})
	if d.cfgMachine("two") == nil || d.cfgMachine("three") == nil {
		t.Fatal("the machines went with a list that does not read")
	}
	if b, _ := os.ReadFile(file); !strings.Contains(string(b), `"broken"`) {
		t.Fatal("a list that does not read was written over")
	}

	// A hand-over with MachinesOwn and no machines at all is taken over as an empty list of its own.
	fresh := newTestDevices(t)
	fresh.opts.ConfigFile = filepath.Join(t.TempDir(), managerconf.File)
	fresh.Configure(devicewire.Config{HubID: "hub-test", MachinesOwn: true})
	if err := fresh.putMachine(ctx, linkEntryOf("one")); err != nil || fresh.cfgMachine("one") == nil {
		t.Fatalf("put after an empty hand-over: %v", err)
	}
}

// The edge cases of a manager keeping its own list: no manager.json (nothing to keep: refused), another hub's own
// list (the hand-over is taken over), a list that does not read at the manager's start (the hand-over runs, the file
// stays), an entry with no lowercase id (refused as the hub's mistake).
func TestTheOwnListAtItsEdges(t *testing.T) {
	ctx := context.Background()
	none := newTestDevices(t)
	none.Configure(devicewire.Config{HubID: "hub-test", MachinesOwn: true, Machines: []json.RawMessage{linkEntryOf("one")}})
	if err := none.putMachine(ctx, linkEntryOf("two")); !isCode(err, devicewire.CodeNotOwnList) {
		t.Fatalf("put without a manager.json: %v", err)
	}

	file := filepath.Join(t.TempDir(), managerconf.File)
	if _, _, _, err := managerconf.KeepMachines(file, []json.RawMessage{linkEntryOf("theirs")}, managerconf.MachinesFromHub{HubID: "hub-a", Own: true}); err != nil {
		t.Fatal(err)
	}
	_ = managerconf.Edit(file, func(o *managerconf.Object) error { return o.Set("hub_id", "hub-b") })
	d := newTestDevices(t)
	d.opts.ConfigFile = file
	d.Configure(devicewire.Config{HubID: "hub-b", MachinesOwn: true, Machines: []json.RawMessage{linkEntryOf("mine")}})
	if d.cfgMachine("mine") == nil || d.cfgMachine("theirs") != nil {
		t.Fatal("another hub's own list was taken as this one's")
	}
	if copies, _ := filepath.Glob(file + ".machines-*"); len(copies) != 1 {
		t.Fatalf("another hub's own list not kept aside: %v", copies)
	} else if b, _ := os.ReadFile(copies[0]); !strings.Contains(string(b), "theirs") {
		t.Fatalf("the copy: %s", b)
	}
	for _, bad := range []string{`{"ID":"caps","kind":"link"}`, `{"id":"typed","kind":"link","herdr_autostart":"yes"}`} {
		if err := d.putMachine(ctx, json.RawMessage(bad)); !isCode(err, "invalid_params") {
			t.Fatalf("put %s: %v", bad, err)
		}
	}

	broken := filepath.Join(t.TempDir(), managerconf.File)
	if err := os.WriteFile(broken, []byte(`{"machines":"broken","machines_from_hub":{"at":"2026-01-01T00:00:00Z","own":true}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	fresh := New(Options{Hub: &fakeHost{}, Store: newMemStore(), Logf: func(string, ...any) {}, ConfigFile: broken})
	fctx, cancel := context.WithCancel(ctx)
	fresh.mu.Lock()
	fresh.ctx = fctx
	fresh.mu.Unlock()
	t.Cleanup(func() { cancel(); fresh.workers.Wait() })
	fresh.Configure(devicewire.Config{HubID: "hub-test", MachinesOwn: true, Machines: []json.RawMessage{linkEntryOf("handed")}})
	if fresh.cfgMachine("handed") == nil {
		t.Fatal("at the start, with a list that does not read, the hand-over does not run")
	}
	if b, _ := os.ReadFile(broken); !strings.Contains(string(b), `"broken"`) {
		t.Fatal("a list that does not read was written over")
	}
	// An older hub's hand-over over an own list that does not read does not write over it either.
	fresh.Configure(devicewire.Config{HubID: "hub-test", Machines: []json.RawMessage{linkEntryOf("older")}})
	if b, _ := os.ReadFile(broken); !strings.Contains(string(b), `"broken"`) || !strings.Contains(strings.ReplaceAll(string(b), " ", ""), `"own":true`) {
		t.Fatalf("an older hub's hand-over wrote over a list that does not read:\n%s", b)
	}
}

func isCode(err error, code string) bool {
	var re *rpc.Error
	return errors.As(err, &re) && re.Code == code
}
