package manager

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/devices"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/extmgr"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/streams"
)

// BenchmarkExtensionsPortStreamEvent: one stream.data event of the extensions manager's own port streams on one of
// 20 computers of 200 sessions each, over real devices. The extensions manager looks the computer up for each one
// (NodeEvent -> machineByID -> machinesNow -> Devices.Views); before #3197 that copied every computer's sessions
// into its mirror. Use the device manager's normal warm handover to populate the inventory.
func BenchmarkExtensionsPortStreamEvent(b *testing.B) {
	database, err := db.Open(b.Context(), filepath.Join(b.TempDir(), "manager.sqlite"), db.ManagerSet)
	if err != nil {
		b.Fatal(err)
	}
	defer database.Close()
	type machine struct {
		Info     proto.NodeInfo  `json:"info"`
		Sessions []proto.Session `json:"sessions"`
	}
	snapshot := struct {
		Machines map[string]machine `json:"machines"`
		SavedAt  time.Time          `json:"saved_at"`
	}{Machines: make(map[string]machine), SavedAt: time.Now()}
	var cfg devicewire.Config
	for i := range 20 {
		id := fmt.Sprintf("soak%02d", i+1)
		cfg.Machines = append(cfg.Machines, json.RawMessage(fmt.Sprintf(`{"id":%q,"kind":"link"}`, id)))
		m := machine{Info: proto.NodeInfo{Home: "/home/soak", DataDir: "/home/soak/.persona"}}
		for j := range 200 {
			m.Sessions = append(m.Sessions, proto.Session{MachineID: id, SessionID: fmt.Sprintf("%s-s%03d", id, j),
				Cwd: "/code/app", Agent: "claude", Status: proto.StatusDone, Title: "a session", LastText: "the last words of the turn"})
		}
		snapshot.Machines[id] = m
	}
	if err := database.PutSetting(b.Context(), "hub.warm_machines", snapshot); err != nil {
		b.Fatal(err)
	}
	host := &readinessDevicesHost{reported: make(chan struct{})}
	d := devices.New(devices.Options{Hub: host, Store: database})
	d.Configure(cfg)
	ctx, cancel := context.WithCancel(b.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = d.Run(ctx)
	}()
	defer func() { cancel(); <-done }()
	select {
	case <-host.reported:
	case <-time.After(5 * time.Second):
		b.Fatal("device manager did not publish its inventory")
	}
	if sessions, _ := d.Sessions("soak08"); len(sessions) != 200 {
		b.Fatalf("warm inventory has %d sessions", len(sessions))
	}
	h := extmgr.New(extmgr.Options{Dir: b.TempDir(), Config: &extmgr.Config{}, Devices: d})
	params := json.RawMessage(`{"id":"mx1","data":"aGVsbG8="}`)
	b.ReportAllocs()
	for b.Loop() {
		if !h.NodeEvent("soak08", streams.EventData, params) {
			b.Fatal("not taken")
		}
	}
}
