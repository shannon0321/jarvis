package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestNodeUpdateRelayThroughExistingManagerCall(t *testing.T) {
	h := newTestHub(t)
	h.bus.idents = &memIdents{}
	h.cfg.Machines = []MachineConfig{{ID: "ma", Name: "ma", Kind: "local"}}
	srv := httptest.NewServer(h.routes())
	t.Cleanup(srv.Close)
	stopBusAfter(t, h)
	var mu sync.Mutex
	info := proto.NodeInfo{MachineUID: "uid-a", Executable: "/opt/persona/bin/personad", OS: "darwin", Arch: "arm64", NodeUpdate: true, Capabilities: []string{nodeproto.NodeUpdate}}
	var methods []string
	a := connectGuardManager(t, h, srv.URL, assistantwire.AssistantID, func(method string, raw json.RawMessage) (any, error) {
		if method != devicewire.MethodCall {
			return map[string]any{}, nil
		}
		var call devicewire.NodeCall
		if err := json.Unmarshal(raw, &call); err != nil {
			return nil, err
		}
		if call.Method != "node.info" && !strings.HasPrefix(call.Method, "node.update.") {
			return map[string]any{}, nil
		}
		mu.Lock()
		defer mu.Unlock()
		methods = append(methods, call.Method)
		if call.Method == "node.info" {
			return info, nil
		}
		return map[string]any{"accepted": true}, nil
	})
	a.report(t, devicewire.State{Machine: proto.Machine{ID: "ma", Name: "ma"}, Connected: true})
	eventually(t, 5*time.Second, "ma", func() bool { return h.localMachine("ma") != nil && h.localMachine("ma").isOnline() })
	request := func(role, action, body string) int {
		r := httptest.NewRequest("POST", "/api/v1/machines/ma/node-update/"+action, strings.NewReader(body))
		r.SetPathValue("mid", "ma")
		r.SetPathValue("action", action)
		r = r.WithContext(context.WithValue(r.Context(), principalKey{}, principal{Role: role}))
		w := httptest.NewRecorder()
		h.nodeUpdateRelay(w, r)
		return w.Code
	}
	body := `{"manager_id":"assistant","machine_uid":"uid-a","executable":"/opt/persona/bin/personad","os":"darwin","arch":"arm64","params":{"id":"tx"}}`
	if got := request(roleFull, "terminal.exec", body); got != http.StatusNotFound {
		t.Fatal(got)
	}
	mu.Lock()
	if len(methods) != 0 {
		t.Fatalf("rejected requests reached node: %v", methods)
	}
	mu.Unlock()
	if got := request(roleFull, "commit", strings.Replace(body, "assistant", "m-b", 1)); got != http.StatusConflict {
		t.Fatalf("foreign owner %d", got)
	}
	if got := request(roleFull, "commit", strings.Replace(body, "uid-a", "uid-b", 1)); got != http.StatusConflict {
		t.Fatalf("foreign UID %d", got)
	}
	mu.Lock()
	if len(methods) != 1 || methods[0] != "node.info" {
		t.Fatalf("foreign UID reached installer %v", methods)
	}
	mu.Unlock()
	if got := request(roleFull, "commit", body); got != http.StatusOK {
		t.Fatalf("existing devices.call %d", got)
	}
	mu.Lock()
	if methods[len(methods)-1] != "node.update.commit" {
		t.Fatal(methods)
	}
	info.NodeUpdate = false
	mu.Unlock()
	if got := request(roleFull, "commit", body); got != http.StatusConflict {
		t.Fatalf("unsupported node %d", got)
	}
}

func TestNodeUpdateRelayInvalidRequestsNeverReachNode(t *testing.T) {
	tn := newTermNode(t)
	tests := []struct {
		body, action string
		status       int
	}{
		{`{}`, "commit", 400},
		{`null`, "commit", 400},
		{`{} {}`, "commit", 400},
		{`{"command":"exec"}`, "commit", 400},
		{`{"manager_id":"assistant","machine_uid":"uid","executable":"relative","os":"darwin","arch":"arm64"}`, "begin", 400},
	}
	for _, test := range tests {
		r := httptest.NewRequest("POST", "/api/v1/machines/m1/node-update/"+test.action, strings.NewReader(test.body))
		r.SetPathValue("mid", "m1")
		r.SetPathValue("action", test.action)
		r = r.WithContext(context.WithValue(r.Context(), principalKey{}, principal{Role: roleFull}))
		w := httptest.NewRecorder()
		tn.hub.nodeUpdateRelay(w, r)
		if w.Code != test.status {
			t.Fatalf("%s -> %d: %s", test.body, w.Code, w.Body.String())
		}
	}
	if got := tn.await(t, 0); len(got) != 0 {
		t.Fatalf("invalid request reached node: %v", got)
	}
}

func TestManagerDrainRelayAndRoster(t *testing.T) {
	h := newTestHub(t)
	h.cfg.Token = "test-publisher"
	h.bus.idents = &memIdents{}
	h.cfg.Machines = []MachineConfig{{ID: "ma", Name: "ma", Kind: "ssh"}}
	srv := httptest.NewServer(h.routes())
	t.Cleanup(srv.Close)
	stopBusAfter(t, h)
	at := time.Now().UTC()
	info := proto.NodeInfo{Program: "personad", Version: "candidate", MachineUID: "device", Executable: "/opt/test/personad", OS: "darwin", Arch: "arm64", NodeUpdate: true, Capabilities: []string{nodeproto.NodeUpdate, nodeproto.ManagerDrain}}
	calls := make(chan json.RawMessage, 3)
	a := connectGuardManager(t, h, srv.URL, assistantwire.AssistantID, func(method string, raw json.RawMessage) (any, error) {
		if method == devicewire.MethodCall {
			var call devicewire.NodeCall
			if err := json.Unmarshal(raw, &call); err != nil {
				return nil, err
			}
			switch call.Method {
			case "node.info":
				return info, nil
			case nodeproto.MethodManagerDrain:
				calls <- call.Params
				return map[string]any{"resident_generation": "current", "manager_connection": "first"}, nil
			}
		}
		return map[string]any{}, nil
	})
	report := func(at time.Time) {
		a.report(t, devicewire.State{Machine: proto.Machine{ID: "ma", Name: "ma"}, Info: info, Connected: true, ConnectedAt: at})
	}
	report(at)
	eventually(t, 5*time.Second, "fresh roster", func() bool { _, peers, _, ok := h.attachedPeers(); return ok && len(peers) == 1 })
	_, peers, rev, ok := h.attachedPeers()
	if !ok || peers["ma"].(map[string]any)["executable"] != info.Executable {
		t.Fatal(peers)
	}
	report(at.Add(time.Second))
	eventually(t, 5*time.Second, "same identity reconnected", func() bool { _, _, next, ok := h.attachedPeers(); return ok && next > rev })
	file := filepath.Join(h.cfg.dir, "releases", "hub", "source-state.json")
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(`{"pending":{"epoch":3,"phase":"verifying","local_node":"local","changed":["manager"],"manager_peers":{"ma":{"machine_uid":"device","manager_drain":{"resident_generation":"current","manager_connection":"first","version":"candidate"}}}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	request := func(token, params string) int {
		r := httptest.NewRequest("POST", "/api/v1/machines/ma/node-update/drain", strings.NewReader(`{"manager_id":"assistant","machine_uid":"device","os":"darwin","arch":"arm64","executable":"/opt/test/personad","params":`+params+"}"))
		r.RemoteAddr = "127.0.0.1:5555"
		r.Header.Set("Authorization", "Bearer "+token)
		r.SetPathValue("mid", "ma")
		r.SetPathValue("action", "drain")
		w := httptest.NewRecorder()
		h.nodeUpdateRelay(w, r)
		return w.Code
	}
	if request("wrong", "{}") != 403 || request(h.cfg.Token, `{"manager_release":{}}`) != 409 || len(calls) != 0 {
		t.Fatal("request supplied its own grant")
	}
	if code := request(h.cfg.Token, "{}"); code != 200 || len(calls) != 1 {
		t.Fatalf("relay status=%d calls=%d", code, len(calls))
	}
	message := <-calls
	rejoin := h.machineConnected(t.Context(), h.localMachine("ma"), at.Add(time.Second))
	if string(rejoin.Configure["manager_window"]) != string(message) || !strings.Contains(string(message), `"manager_connection":"first"`) {
		t.Fatalf("join drift: %s", message)
	}
}

func TestPublisherDigestBoundToNodeInfo(t *testing.T) {
	h := newTestHub(t)
	h.cfg.Token = "test-publisher"
	h.bus.idents = &memIdents{}
	h.cfg.Machines = []MachineConfig{{ID: "ma", Name: "ma", Kind: "ssh"}}
	srv := httptest.NewServer(h.routes())
	t.Cleanup(srv.Close)
	stopBusAfter(t, h)
	info := proto.NodeInfo{Program: "personad", Version: "old", MachineUID: "device", Executable: "/opt/test/personad", OS: "darwin", Arch: "arm64", NodeUpdate: true, Capabilities: []string{nodeproto.NodeUpdate}}
	var drift atomic.Bool
	var count atomic.Int32
	a := connectGuardManager(t, h, srv.URL, assistantwire.AssistantID, func(method string, raw json.RawMessage) (any, error) {
		if method == devicewire.MethodCall {
			var c devicewire.NodeCall
			if err := json.Unmarshal(raw, &c); err != nil {
				return nil, err
			}
			switch c.Method {
			case "node.info":
				return info, nil
			case "file.chunk":
				count.Add(1)
				var req proto.FileChunkRequest
				if json.Unmarshal(c.Params, &req) != nil || req.Path != info.Executable || req.Offset != 0 {
					t.Errorf("invalid path or offset")
				}
				out := proto.FileChunk{Path: info.Executable, Size: 3, Revision: "a"}
				if req.Length > 0 {
					out.Data = []byte("abc")
					if req.Revision != "a" {
						t.Error("unbound revision")
					}
				}
				if drift.Load() && req.Length == 0 && req.Revision != "" {
					out.Revision = "b"
				}
				return out, nil
			}
		}
		return map[string]any{}, nil
	})
	a.report(t, devicewire.State{Machine: proto.Machine{ID: "ma", Name: "ma"}, Info: info})
	eventually(t, 5*time.Second, "attached", func() bool { return len(h.sourceInventory()) == 1 })
	digest := func(path, params string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/api/v1/machines/ma/node-update/digest", strings.NewReader(`{"manager_id":"assistant","machine_uid":"device","os":"darwin","arch":"arm64","executable":"`+path+`","params":`+params+"}"))
		r.RemoteAddr = "127.0.0.1:5555"
		r.Header.Set("Authorization", "Bearer "+h.cfg.Token)
		r.SetPathValue("mid", "ma")
		r.SetPathValue("action", "digest")
		w := httptest.NewRecorder()
		h.nodeUpdateRelay(w, r)
		return w
	}
	if digest("/opt/other", "{}").Code != 409 || digest(info.Executable, `{"path":"/opt/other"}`).Code != 400 || count.Load() != 0 {
		t.Fatal("accepted arbitrary file")
	}
	got := digest(info.Executable, "{}")
	var result map[string]any
	if json.Unmarshal(got.Body.Bytes(), &result) != nil || got.Code != 200 || result["sha256"] != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" || result["size"] != float64(3) || result["data"] != nil || count.Load() != 3 {
		t.Fatalf("digest: %d %v", got.Code, result)
	}
	drift.Store(true)
	if digest(info.Executable, "{}").Code == 200 {
		t.Fatal("accepted changed executable")
	}
}

func TestUnregisteredJoinStaysOutsideManagerWindow(t *testing.T) {
	h := newTestHub(t)
	file := filepath.Join(h.cfg.dir, "releases", "hub", "source-state.json")
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	state := map[string]any{"epoch": 9, "phase": "verifying", "changed": []string{"manager"}, "manager_drain": map[string]string{"resident_generation": "local", "manager_connection": "first"}, "local_node": "local", "manager_peers": map[string]any{"pinned": map[string]any{"machine_uid": "original", "manager_drain": map[string]string{"resident_generation": "pinned", "manager_connection": "pconn", "version": "candidate"}}}}
	save := func() {
		data, _ := json.Marshal(map[string]any{"pending": state})
		if err := os.WriteFile(file, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	save()
	var late *Machine
	for mid, reason := range map[string]string{"pinned": "identity_changed", "late": "unapproved", "legacy": "legacy_unfenced"} {
		m := newMachine(h, MachineConfig{ID: mid, Name: mid})
		m.info = proto.NodeInfo{MachineUID: "unexpected", Version: "candidate"}
		if mid != "legacy" {
			m.info.Capabilities = []string{nodeproto.ManagerDrain}
		}
		m.connectedAt = time.Now()
		out := h.machineConnected(t.Context(), m, m.connectedAt)
		if _, ok := out.Configure["manager_window"]; ok {
			t.Fatal("unregistered join was armed")
		}
		if _, excluded := out.Configure["manager_excluded"]; excluded != (mid != "legacy") {
			t.Fatalf("untruthful fence for %s", mid)
		}
		if mid == "late" {
			late = m
		}
		response := map[string]any{}
		h.observeClientCut(response)
		if response["source_peer_epoch"] != uint64(9) || response["source_peer_violations"].(map[string]peerViolation)[mid].Reason != reason {
			t.Fatal(response)
		}
	}
	check := func(admitted bool) {
		reply, err := late.onRequest(t.Context(), nodeproto.MethodManagerAdmission, nil)
		if err != nil || reply.(map[string]bool)["admitted"] != admitted {
			t.Fatalf("admission=%v err=%v", reply, err)
		}
	}
	check(false)
	state["phase"] = "reverting"
	save()
	check(false)
	state["manager_release"] = map[string]string{"resident_generation": "local", "manager_connection": "restored"}
	save()
	check(true)
	response := map[string]any{}
	h.observeClientCut(response)
	if len(response["source_peer_violations"].(map[string]peerViolation)) != 3 {
		t.Fatal("lost a transient violation")
	}
	t.Log("unapproved=1 identity_changed=1 legacy_unfenced=1 new_pins=0 explicit_withdrawal=true")
}
