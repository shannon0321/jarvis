package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/hubstore"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/hubedge"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func TestManagerBuildWarningUsesSourceReceipt(t *testing.T) {
	hubBuild := strings.Repeat("a", 64)
	managerBuild := strings.Repeat("b", 64)
	otherBuild := strings.Repeat("c", 64)
	newHubBuild := strings.Repeat("d", 64)
	generation := func(hub, manager string) string {
		return `{"roles":{"hub":{"version":"` + hub + `"},"manager":{"version":"` + manager + `"}}}`
	}
	active := `"active":` + generation(hubBuild, managerBuild)
	pending := active + `,"pending":{"admit_managers":["` + managerBuild + `","` + otherBuild + `"]}`
	child := active + `,"pending":{"phase":"verifying","child":true,"candidate":` +
		generation(newHubBuild, otherBuild) + `,"admit_managers":["` + otherBuild + `"]}`
	reverting := strings.ReplaceAll(child, `"phase":"verifying"`, `"phase":"reverting"`)
	for _, tc := range []struct {
		name, receipt, hub, reported string
		wantWarning, wantReady       bool
	}{
		{"same generation", active, hubBuild, managerBuild, false, true},
		{"unexpected build", active, hubBuild, otherBuild, true, true},
		{"hub hash is not a Manager build", active, hubBuild, hubBuild, true, true},
		{"admitted service predecessor", pending, hubBuild, managerBuild, false, true},
		{"admitted service replacement", pending, hubBuild, otherBuild, false, true},
		{"outside service admission list", pending, hubBuild, hubBuild, true, false},
		{"child predecessor reconnects before switch", child, hubBuild, managerBuild, false, true},
		{"child predecessor only admits its own build", child, hubBuild, otherBuild, true, false},
		{"child successor joins matching slot", child, newHubBuild, otherBuild, false, true},
		{"child successor rejects stale Manager", child, newHubBuild, managerBuild, true, false},
		{"child reconnects while reversal is being prepared", reverting, hubBuild, managerBuild, false, true},
		{"missing handshake version", active, hubBuild, "", false, true},
		{"dev handshake version", active, hubBuild, "dev", false, true},
		{"missing receipt on split Hub", "", hubBuild, managerBuild, false, true},
		{"split Manager on legacy Hub without receipt", "", "v1-1", managerBuild, false, true},
		{"legacy common stamp", "", "v1-1", "v1-1", false, true},
		{"legacy drift", "", "v1-1", "v1-2", true, true},
		{"adopted single binary drift", `"active":{"roles":{"hub":{"version":"v1-1"}}}`, "v1-1", "v1-2", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var logs bytes.Buffer
				h := &Hub{cfg: &Config{dir: t.TempDir()}, version: tc.hub,
					slot: &hubedge.Slot{}, logger: log.New(&logs, "", 0)}
				if tc.receipt != "" {
					path := filepath.Join(h.cfg.dir, "releases", "hub", "source-state.json")
					if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(path, []byte("{"+tc.receipt+"}"), 0600); err != nil {
						t.Fatal(err)
					}
				}
				a, b := net.Pipe()
				defer a.Close()
				defer b.Close()
				peer, manager := rpc.New("hub", a), rpc.New("manager", b)
				manager.OnRequest = func(context.Context, string, json.RawMessage) (any, error) {
					return struct{}{}, nil
				}
				go peer.Serve(t.Context(), a)
				go manager.Serve(t.Context(), b)
				c := &busConn{peer: peer, presence: busPresence{Version: tc.reported}}
				h.bus.current = map[string]*busConn{busAssistant: c}

				h.assistantConnected(c)

				if warned := strings.Contains(logs.String(), "the Agents triage may run in both or in neither"); warned != tc.wantWarning {
					t.Errorf("warned = %v, want %v, log = %q", warned, tc.wantWarning, logs.String())
				}
				if ready := c.ready.Load(); ready != tc.wantReady {
					t.Errorf("ready = %v, want %v", ready, tc.wantReady)
				}
			})
		})
	}
}

func TestSwapAdmissionAcrossSecondManagerJoin(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newTestHub(t)
		h.slot = &hubedge.Slot{Standby: true}
		h.cfg.dir = t.TempDir()
		state := filepath.Join(h.cfg.dir, "releases", "hub", "source-state.json")
		if err := os.MkdirAll(filepath.Dir(state), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(state, []byte(`{"epoch":7,"pending":{"phase":"verifying","admit_managers":["two"]}}`), 0600); err != nil {
			t.Fatal(err)
		}
		h.startDevices(t.Context())
		h.devicesConnected(devicesOwner)
		h.applyDeviceStatesFrom(devicesOwner, devicewire.States{})
		old := &busConn{ident: hubstore.BusIdentity{ID: busAssistant, Role: "manager"}, presence: busPresence{Deploy: "service", Version: "one", Since: time.Now()}}
		h.bus.current = map[string]*busConn{busAssistant: old}
		old.ready.Store(true)
		left, right := net.Pipe()
		defer left.Close()
		defer right.Close()
		old.peer = rpc.New("old", left)
		departing := rpc.New("departing", right)
		departing.OnRequest = func(context.Context, string, json.RawMessage) (any, error) {
			return nil, &rpc.Error{Code: assistantwire.CodeAssistantOffline, Message: "reloading"}
		}
		go old.peer.Serve(t.Context(), left)
		go departing.Serve(t.Context(), right)
		result := make(chan int, 7)
		go func() {
			w := httptest.NewRecorder()
			h.forwardHTTP(w, httptest.NewRequest("POST", relayedRoomSync, nil), busAssistant)
			result <- w.Code
		}()
		synctest.Wait()
		h.busEnded(old)
		synctest.Wait()

		for range 5 {
			go func() {
				r := httptest.NewRequest("GET", "https://example.com/api/v1/sessions/box/chat/items", nil)
				w := httptest.NewRecorder()
				h.gate(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					m := newMachine(h, MachineConfig{ID: "box"})
					m.peer = &busNode{h: h, id: "box"}
					r.SetPathValue("sid", "chat")
					h.sessionItems(w, r, m)
				})).ServeHTTP(w, r)
				result <- w.Code
			}()
		}
		go func() {
			if err := (&busNode{h: h, id: "box"}).Call(t.Context(), "session.send", map[string]string{"client_msg_id": "input"}, nil); err != nil {
				result <- 503
				return
			}
			result <- 200
		}()
		synctest.Sleep(686 * time.Millisecond)
		if len(result) != 0 {
			t.Errorf("%d requests failed in Manager gap", len(result))
		}
		a, b := net.Pipe()
		defer a.Close()
		defer b.Close()
		peer, manager := rpc.New("h", a), rpc.New("m", b)
		var inputs, reads, syncs atomic.Int32
		manager.OnRequest = func(_ context.Context, method string, raw json.RawMessage) (any, error) {
			switch method {
			case assistantwire.MethodTools:
				return map[string]any{"tools": []any{}}, nil
			case assistantwire.MethodHTTP:
				syncs.Add(1)
				return assistantwire.HTTPResponse{Status: 200}, nil
			case devicewire.MethodCall:
				var call devicewire.NodeCall
				_ = json.Unmarshal(raw, &call)
				switch call.Method {
				case "session.items":
					reads.Add(1)
				case "session.send":
					inputs.Add(1)
				}
			}
			return struct{}{}, nil
		}
		go peer.Serve(t.Context(), a)
		go manager.Serve(t.Context(), b)
		wrong := &busConn{ident: old.ident, peer: peer, helloed: make(chan struct{})}
		if err := h.busAccept(t.Context(), wrong, busPresence{Version: "unrelated", Deploy: "service"}); err != nil {
			t.Fatal(err)
		}
		h.busEvent(wrong, devicewire.EventState, json.RawMessage(`{}`))
		synctest.Wait()
		if len(result) != 0 || wrong.ready.Load() {
			t.Fatal("a different Manager version opened admission")
		}
		h.busEnded(wrong)
		synctest.Wait()
		c := &busConn{ident: old.ident, peer: peer, helloed: make(chan struct{})}
		if err := h.busAccept(t.Context(), c, busPresence{Version: "two", Deploy: "service"}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if len(result) != 0 || c.ready.Load() {
			t.Fatal("admitted before this hello's report")
		}
		h.busEvent(c, devicewire.EventState, json.RawMessage(`{}`))
		synctest.Wait()
		if receipt := h.sourceAdmission(t.Context(), uint64(7)); receipt["epoch"] != uint64(7) || receipt["version"] != "two" || receipt["since"] != c.presence.Since {
			t.Errorf("admission: %v", receipt)
		}
		for range 7 {
			if status := <-result; status != 200 {
				t.Errorf("HTTP %d", status)
			}
		}
		if reads.Load() != 5 || syncs.Load() != 1 || inputs.Load() != 1 {
			t.Errorf("reads=%d room=%d owner=%d", reads.Load(), syncs.Load(), inputs.Load())
		}
		h.stopBus()
		synctest.Sleep(time.Second)
	})
}

func TestSwapDrainsAdmittedReadAndClosesBeforeLateDispatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newTestHub(t)
		h.slot = &hubedge.Slot{Standby: true}
		h.shutdown = newShutdownBudget(h.cfg)
		defer h.shutdown.close()
		h.bus.current = map[string]*busConn{busAssistant: {}}
		start, finish, drained := make(chan struct{}), make(chan struct{}), make(chan struct{})
		handler := h.gate(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			close(start)
			<-finish
			w.WriteHeader(http.StatusOK)
		}))
		w := httptest.NewRecorder()
		go handler.ServeHTTP(w, httptest.NewRequest("GET", "https://example.com/api/v1/sessions/box/chat/items", nil))
		<-start
		go func() { h.beginStop(); close(drained) }()
		synctest.Wait()
		select {
		case <-drained:
			t.Fatal("bus released before admitted read")
		default:
		}
		synctest.Sleep(5 * time.Second)
		select {
		case <-drained:
			t.Fatal("bus released during resident handover")
		default:
		}
		func() {
			defer func() {
				if got := recover(); got != http.ErrAbortHandler {
					t.Fatalf("late dispatch: %v", got)
				}
			}()
			handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "https://example.com"+sendPath, nil))
		}()
		close(finish)
		<-drained
		if w.Code != http.StatusOK {
			t.Errorf("in-flight read: %d", w.Code)
		}
	})
}

func TestManagerAdmissionRequiresAnUnsentRequestOrReloadRefusal(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{rpc.ErrDropped, false},
		{rpc.ErrClosed, false},
		{rpc.NotSent(rpc.ErrClosed), true},
		{&rpc.Error{Code: assistantwire.CodeAssistantOffline}, false},
		{&rpc.Error{Code: assistantwire.CodeAssistantOffline, Data: json.RawMessage(`{"manager_reloading":true}`)}, true},
	} {
		if managerNotAdmitted(devicewire.MethodCall, tc.err) != tc.want {
			t.Errorf("unexpected retry decision for %v", tc.err)
		}
	}
}

func TestClaimedFirstInputSurvivesChildReservation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const id = "00000000-0000-4000-8000-000000000025"
		h := newTestHub(t)
		h.store = &clientOpsStore{ops: map[string]hubstore.ClientOp{}}
		h.slot = &hubedge.Slot{Standby: true}
		a, b := net.Pipe()
		defer a.Close()
		defer b.Close()
		peer, manager := rpc.New("h", a), rpc.New("m", b)
		h.bus.current = map[string]*busConn{busAssistant: {peer: peer, presence: busPresence{Deploy: "child"}}}
		var attempts atomic.Int32
		manager.OnRequest = func(_ context.Context, method string, raw json.RawMessage) (any, error) {
			if attempts.Add(1) == 1 {
				return nil, &rpc.Error{Code: assistantwire.CodeAssistantOffline, Message: "reloading"}
			}
			return assistantwire.HTTPResponse{Status: 200, Body: []byte(`{"started":true}`)}, nil
		}
		go peer.Serve(t.Context(), a)
		go manager.Serve(t.Context(), b)
		handler := h.withClientOp("assistant_start", func(w http.ResponseWriter, r *http.Request) { h.forwardSend(w, r, busAssistant) })
		post := func() int {
			w := httptest.NewRecorder()
			r := httptest.NewRequest("POST", "/api/v1/assistant/conversations", strings.NewReader(`{"text":"first"}`))
			r.Header.Set("X-Persona-Op-Id", id)
			handler(w, r)
			return w.Code
		}
		func() {
			defer func() {
				if got := recover(); got != http.ErrAbortHandler {
					t.Fatalf("late child refusal: %v", got)
				}
			}()
			post()
		}()
		for range 2 {
			if status := post(); status != 200 {
				t.Errorf("retry HTTP %d", status)
			}
		}
		if attempts.Load() != 2 {
			t.Errorf("manager received %d attempts, want one refusal and one start", attempts.Load())
		}
	})
}

func TestManagerAdmissionWindowStartsAfterDrain(t *testing.T) {
	var state sourceState
	if err := json.Unmarshal([]byte(`{"pending":{"handover_by":18000}}`), &state); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ drain, want int64 }{{1, 10}, {10, 18}, {17, 18}} {
		if got := state.admissionDeadline(time.Unix(tc.drain, 0)); !got.Equal(time.Unix(tc.want, 0)) {
			t.Errorf("drain %d: deadline %v", tc.drain, got)
		}
	}
}
