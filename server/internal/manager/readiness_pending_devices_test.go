package manager

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant"
	"github.com/shannon0321/jarvis/server/internal/devices"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// readinessDevicesHost waits for the real device layer to report its initial machine list.
type readinessDevicesHost struct {
	reported chan struct{}
	once     sync.Once
}

func (*readinessDevicesHost) Call(context.Context, string, any, any) error {
	return errors.New("the test hub has no node connection")
}

func (h *readinessDevicesHost) Notify(event string, _ any) error {
	if event == devicewire.EventState {
		h.once.Do(func() { close(h.reported) })
	}
	return nil
}

// The hub hands every pending ID to a manager, including computers another manager owns. Readiness must take
// names only from its own device layer, and follow a new handover immediately after confirmation.
func TestReadinessPendingDeviceHandover(t *testing.T) {
	host := &readinessDevicesHost{reported: make(chan struct{})}
	d := devices.New(devices.Options{Hub: host})
	cfg := devicewire.Config{HubID: "test-hub", Machines: []json.RawMessage{
		json.RawMessage(`{"id":"own-laptop","name":"Example Laptop","kind":"link"}`),
	}, Pending: []string{"another-manager", "own-laptop"}}
	d.Configure(cfg)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = d.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("device layer did not stop")
		}
	})
	select {
	case <-host.reported:
	case <-time.After(5 * time.Second):
		t.Fatal("device layer did not report its machines")
	}

	hub := &readinessHub{}
	s := assistant.New(assistant.Options{Hub: hub, Devices: d, Trust: d, Logf: t.Logf})
	check := func(wantCode, wantMachine string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/assistant/readiness?probe=1", nil)
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		var r assistant.Readiness
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &r) != nil {
			t.Fatalf("readiness: %d %s", rec.Code, rec.Body)
		}
		step := r.Steps[0]
		if step.ID != assistant.StepComputer {
			t.Fatalf("unexpected first readiness step: %+v", step)
		}
		if r.Ready || r.Mode != assistant.ReadinessSetup || step.Code != wantCode || step.Machine != wantMachine || r.Probe != nil {
			t.Fatalf("readiness after handover: %+v", r)
		}
		if wantMachine != "" && (r.Machine == nil || r.Machine.ID != wantMachine || r.Machine.Name != "Example Laptop") {
			t.Fatalf("readiness lost the owned computer's identity: %+v", r.Machine)
		}
		if wantCode == proto.CodeMachinePending && (step.Action == nil || step.Action.ID != "confirm_computer") {
			t.Fatalf("pending action: %+v", step)
		}
	}
	check(proto.CodeMachinePending, "own-laptop")
	req := httptest.NewRequest(http.MethodPost, "/api/v1/assistant/conversations", strings.NewReader(`{"prompt":"Hello","main":true}`))
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	var problem struct {
		Code string `json:"code"`
	}
	if rec.Code != http.StatusConflict || json.Unmarshal(rec.Body.Bytes(), &problem) != nil || problem.Code != proto.CodeMachinePending {
		t.Fatalf("starting before confirmation: %d %s", rec.Code, rec.Body)
	}

	// A failed trust read must not keep offering the previous confirmation target.
	cfg.PendingUnknown = true
	d.Configure(cfg)
	check(proto.CodeNoMachine, "")
	// Another manager's pending computer does not become this manager's confirmation target.
	cfg.PendingUnknown, cfg.Pending = false, []string{"another-manager"}
	d.Configure(cfg)
	check(proto.CodeNoMachine, "")

	cfg.Pending = []string{"another-manager", "own-laptop"}
	d.Configure(cfg)
	check(proto.CodeMachinePending, "own-laptop")
	// Confirmation changes the handover and the hub's filtered list. The same computer may still be offline.
	cfg.Pending = []string{"another-manager"}
	d.Configure(cfg)
	hub.hello.Assistant.MachineID = "own-laptop"
	hub.devices = []assistant.Device{{ID: "own-laptop", Name: "Example Laptop", Kind: "link"}}
	check("node_unreachable", "own-laptop")
}

type readinessHub struct {
	assistant.Hub
	hello   assistant.Hello
	devices []assistant.Device
}

func (h *readinessHub) Hello(context.Context) (assistant.Hello, error) { return h.hello, nil }

func (h *readinessHub) DeviceCall(_ context.Context, p assistant.DeviceCall) (json.RawMessage, error) {
	if p.Method == assistant.DeviceDevicesList {
		return json.Marshal(map[string]any{"devices": h.devices})
	}
	return nil, errors.New("no node connection")
}
