package hub

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/bus"
	"github.com/shannon0321/jarvis/server/internal/db/hubstore"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/extwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// fakeManager is a manager on the bus that answers every http.request with who it is and a list of one item of its
// own under each list key, and every devices.call with who it is.
type fakeManager struct {
	id  string
	bus *rawBus
	got chan string // "METHOD path" of each http.request
}

func connectFakeManager(t *testing.T, h *Hub, srv *httptest.Server, id string) *fakeManager {
	t.Helper()
	f := &fakeManager{id: id, got: make(chan string, 64)}
	token := busToken(t, h, id, id)
	x := &relayingExt{serve: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		item := []map[string]any{{"id": "extension-" + id}}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"who": id, "extensions": item})
	}), dial: func(ctx context.Context, query string) (*websocket.Conn, error) {
		return bus.DialAt(ctx, srv.URL, token, srv.Client(), devicewire.RelayPath, query)
	}}
	f.bus = dialRawBusWith(t, srv, token, func(ctx context.Context, method string, params json.RawMessage) (any, error) {
		switch method {
		case extwire.MethodAccept:
			out, _, err := x.Request(ctx, method, params)
			return out, err
		case assistantwire.MethodHTTP:
			var req assistantwire.HTTPRequest
			if err := json.Unmarshal(params, &req); err != nil {
				return nil, err
			}
			select {
			case f.got <- req.Method + " " + req.Path:
			default:
			}
			item := []map[string]any{{"id": "item-" + id}}
			body, _ := json.Marshal(map[string]any{"who": id, "items": item, "todos": item, "as_of": "t"})
			return assistantwire.HTTPResponse{Status: http.StatusOK, Header: map[string][]string{"Content-Type": {"application/json"}}, Body: body}, nil
		case devicewire.MethodCall:
			return map[string]any{"who": id}, nil
		}
		return nil, &rpc.Error{Code: "no_such_thing", Message: "the fake manager has no " + method}
	})
	if err := f.bus.call("manager.hello", map[string]any{"id": id}, nil); err != nil {
		t.Fatal(err)
	}
	return f
}

// report says the manager carries machine mid (devices.state), connected.
func (f *fakeManager) report(t *testing.T, mids ...string) {
	t.Helper()
	st := devicewire.States{}
	for _, mid := range mids {
		st.Machines = append(st.Machines, devicewire.State{Machine: proto.Machine{ID: mid, Name: mid, Online: true}, Connected: true,
			ConnectedAt: time.Now().UTC()})
	}
	if err := f.bus.peer.Notify(devicewire.EventState, st); err != nil {
		t.Fatal(err)
	}
}

func ownershipGet(t *testing.T, h *Hub, srv *httptest.Server, method, path string, header map[string]string) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer "+h.cfg.Token)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return resp.StatusCode, out
}

// One manager: a list's answer is the manager's own with each item stamped, nothing else changed.
func TestMergeListOneManager(t *testing.T) {
	rec := httptest.NewRecorder()
	writeMerged(rec, "items", []listAnswer{{id: "assistant", status: 200, header: http.Header{"X-Kept": {"1"}},
		body: []byte(`{"items":[{"id":"a","n":1},{}],"as_of":"t"}`)}})
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	items := out["items"].([]any)
	if rec.Header().Get("X-Kept") != "1" || out["as_of"] != "t" || len(items) != 2 ||
		items[0].(map[string]any)["manager"] != "assistant" || items[0].(map[string]any)["n"] != 1.0 || items[1].(map[string]any)["manager"] != "assistant" {
		t.Fatalf("merged: %s", rec.Body.String())
	}
	// Nobody answered: the default's answer as it is.
	rec = httptest.NewRecorder()
	writeMerged(rec, "items", []listAnswer{{id: "assistant", status: 503, body: []byte(`{"code":"assistant_offline"}`)}})
	if rec.Code != 503 || !strings.Contains(rec.Body.String(), "assistant_offline") {
		t.Fatalf("offline: %d %s", rec.Code, rec.Body.String())
	}
}

// ownersStore keeps settings for the moves' tests: the first readFails reads fail, and each write takes a while.
type ownersStore struct {
	managerStore // only Setting, PutSetting and BusIdentityByID are used
	mu           sync.Mutex
	kept         map[string]json.RawMessage
	readFails    int
}

// BusIdentityByID: every "m-…" id is a manager of the roster (a move checks its target is: ownership.go).
func (s *ownersStore) BusIdentityByID(_ context.Context, id string) (*hubstore.BusIdentity, error) {
	if !strings.HasPrefix(id, "m-") {
		return nil, nil
	}
	return &hubstore.BusIdentity{ID: id, Name: id, Role: bus.RoleManager}, nil
}

func (s *ownersStore) Setting(_ context.Context, key string, out any) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readFails > 0 {
		s.readFails--
		return false, errors.New("database restarting")
	}
	raw, ok := s.kept[key]
	if !ok {
		return false, nil
	}
	return true, json.Unmarshal(raw, out)
}

func (s *ownersStore) PutSetting(_ context.Context, key string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	time.Sleep(30 * time.Millisecond) // a write in flight while another move starts
	s.mu.Lock()
	defer s.mu.Unlock()
	s.kept[key] = raw
	return nil
}

func (s *ownersStore) owners(t *testing.T) map[string]string {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	var m map[string]string
	if err := json.Unmarshal(s.kept[machineOwnersKey], &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// Moves keep every machine's owner: two moves at once each keep the other's, and a move after the hub could not read
// the owners when it started does not write over the ones it did not read.
func TestMovesKeepTheOtherMachinesOwners(t *testing.T) {
	newHub := func(st *ownersStore) *Hub {
		h := newTestHub(t)
		h.cfg.Machines = []MachineConfig{{ID: "ma", Name: "ma", Kind: "local"}, {ID: "mb", Name: "mb", Kind: "local"},
			{ID: "mc", Name: "mc", Kind: "local"}}
		h.bus.idents = st
		return h
	}
	ctx := context.Background()

	st := &ownersStore{kept: map[string]json.RawMessage{}}
	h := newHub(st)
	_ = h.loadMachineOwners(ctx)
	var wg sync.WaitGroup
	for _, mv := range [][2]string{{"ma", "m-0a0a0a"}, {"mc", "m-0c0c0c"}} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := h.moveMachine(ctx, mv[0], mv[1]); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if got := st.owners(t); got["ma"] != "m-0a0a0a" || got["mc"] != "m-0c0c0c" {
		t.Fatalf("two moves at once: kept %v", got)
	}
	if h.entryOwner("ma") != "m-0a0a0a" || h.entryOwner("mc") != "m-0c0c0c" {
		t.Fatalf("two moves at once: owners now %s %s", h.entryOwner("ma"), h.entryOwner("mc"))
	}

	// mb was moved before the hub restarted; the database could not be read as it started.
	st = &ownersStore{kept: map[string]json.RawMessage{machineOwnersKey: json.RawMessage(`{"mb":"m-0b0b0b"}`)}, readFails: 1}
	h = newHub(st)
	_ = h.loadMachineOwners(ctx)
	if _, err := h.moveMachine(ctx, "ma", "m-0a0a0a"); err != nil {
		t.Fatal(err)
	}
	if got := st.owners(t); got["mb"] != "m-0b0b0b" || got["ma"] != "m-0a0a0a" {
		t.Fatalf("a move after an unread start: kept %v", got)
	}
	if h.entryOwner("mb") != "m-0b0b0b" {
		t.Fatalf("mb is %s's now", h.entryOwner("mb"))
	}

	// Still unreadable: the move is refused, nothing is written.
	st = &ownersStore{kept: map[string]json.RawMessage{machineOwnersKey: json.RawMessage(`{"mb":"m-0b0b0b"}`)}, readFails: 2}
	h = newHub(st)
	_ = h.loadMachineOwners(ctx)
	if _, err := h.moveMachine(ctx, "ma", "m-0a0a0a"); err == nil {
		t.Fatal("a move over owners that cannot be read went through")
	}
	if got := st.owners(t); len(got) != 1 || got["mb"] != "m-0b0b0b" {
		t.Fatalf("kept %v", got)
	}
}

// Releasing a removed manager's machines while another machine moves to it: the release takes back every machine it
// carried, and the other move is kept or undone whole, never half.
func TestReleaseKeepsMovesWhole(t *testing.T) {
	h := newTestHub(t)
	h.cfg.Machines = []MachineConfig{{ID: "ma", Name: "ma", Kind: "local"}, {ID: "mb", Name: "mb", Kind: "local"}}
	st := &ownersStore{kept: map[string]json.RawMessage{machineOwnersKey: json.RawMessage(`{"ma":"m-0a0a0a"}`)}}
	h.bus.idents = st
	ctx := context.Background()
	if err := h.loadMachineOwners(ctx); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); h.releaseMachines(ctx, "m-0a0a0a") }()
	go func() {
		defer wg.Done()
		if _, err := h.moveMachine(ctx, "mb", "m-0b0b0b"); err != nil {
			t.Error(err)
		}
	}()
	wg.Wait()
	if got := st.owners(t); got["ma"] != "" || got["mb"] != "m-0b0b0b" {
		t.Fatalf("kept %v", got)
	}
	if h.entryOwner("ma") != devicesOwner || h.entryOwner("mb") != "m-0b0b0b" {
		t.Fatalf("owners now %s %s", h.entryOwner("ma"), h.entryOwner("mb"))
	}
}

// Retained extension lists include installed managers while their bus is offline; ordinary lists still ask only
// live managers. Warm the cache over the real relay before dropping the synthetic managers' bus connections.
func TestMergedExtensionsKeepOfflineManagers(t *testing.T) {
	h, srv, store := newBusHub(t)
	t.Cleanup(func() {
		if err := store.PutSetting(context.Background(), managerDefaultKey, ""); err != nil {
			t.Error(err)
		}
	})
	if err := store.PutSetting(context.Background(), managerDefaultKey, assistantwire.AssistantID); err != nil {
		t.Fatal(err)
	}
	reads := &rosterReads{Store: store}
	h.bus.idents = reads
	const a, b, c, missing = assistantwire.AssistantID, "m-0b0b0b", "m-0c0c0c", "m-0d0d0d"
	connectFakeManager(t, h, srv, a)
	cm := connectFakeManager(t, h, srv, c) // reverse connection order must not change list ordering
	bm := connectFakeManager(t, h, srv, b)
	busToken(t, h, missing, missing) // installed, but has never supplied a retained answer
	check := func(path string, header map[string]string, want ...string) {
		t.Helper()
		code, out := ownershipGet(t, h, srv, http.MethodGet, path, header)
		items, _ := out["extensions"].([]any)
		if code != http.StatusOK || len(items) != len(want) || out["who"] != want[0] {
			t.Fatalf("%s: %d %v, want managers %v", path, code, out, want)
		}
		for i, id := range want {
			item := items[i].(map[string]any)
			if item["manager"] != id || item["id"] != "extension-"+id {
				t.Fatalf("%s item %d: %v, want %s", path, i, item, id)
			}
		}
	}
	check("/api/v1/extensions", nil, a, b, c)
	check("/api/v1/extensions?manager="+b, nil, b)
	for _, m := range []*fakeManager{bm, cm} {
		_ = m.bus.ws.Close(websocket.StatusNormalClosure, "test")
		eventually(t, 5*time.Second, "manager offline", func() bool { return h.busConnOf(m.id) == nil })
	}
	check("/api/v1/extensions", nil, a, b, c)
	check("/api/v1/extensions", map[string]string{ManagerHeader: b}, b)
	check("/api/v1/extensions?manager="+b, nil, b)
	for path, key := range map[string]string{"/api/v1/todos": "todos"} {
		code, out := ownershipGet(t, h, srv, http.MethodGet, path, nil)
		items, _ := out[key].([]any)
		if code != http.StatusOK || len(items) != 1 || items[0].(map[string]any)["manager"] != a {
			t.Fatalf("online-only %s: %d %v", path, code, out)
		}
	}
	if code, _ := ownershipGet(t, h, srv, http.MethodGet, "/api/v1/extensions", map[string]string{ManagerHeader: missing}); code != http.StatusServiceUnavailable {
		t.Fatalf("installed manager without cache: %d", code)
	}
	if err := store.PutSetting(context.Background(), managerDefaultKey, b); err != nil {
		t.Fatal(err)
	}
	h.ownersChanged()
	check("/api/v1/extensions", nil, b, a, c) // an offline default still comes first
	if ok, err := h.revokeBusToken(context.Background(), b); err != nil || !ok {
		t.Fatalf("revoke manager: %v %v", ok, err)
	}
	check("/api/v1/extensions", nil, a, c)
	if code, _ := ownershipGet(t, h, srv, http.MethodGet, "/api/v1/extensions", map[string]string{ManagerHeader: b}); code != http.StatusNotFound {
		t.Fatalf("revoked manager with cached answer: %d", code)
	}
	reads.away.Store(true)
	h.expireOwners() // the roster read a moment ago is not kept any more
	if code, _ := ownershipGet(t, h, srv, http.MethodGet, "/api/v1/extensions", nil); code != http.StatusServiceUnavailable {
		t.Fatalf("unreadable installed identities: %d", code)
	}
	reads.away.Store(false)
	check("/api/v1/extensions", nil, a, c)
}

// In external mode even the identity named assistant can be removed. Its retained answer cannot put it back.
func TestMergedExtensionsExcludeRemovedExternalAssistant(t *testing.T) {
	h, srv, store := newBusHub(t)
	t.Cleanup(func() {
		if err := store.PutSetting(context.Background(), managerDefaultKey, ""); err != nil {
			t.Error(err)
		}
	})
	h.cfg.Assistant.External = true
	settings := &slowSetting{managerStore: store}
	h.bus.idents = settings
	const a, b = assistantwire.AssistantID, "m-0b0b0b"
	connectFakeManager(t, h, srv, a)
	connectFakeManager(t, h, srv, b)
	if err := store.PutSetting(context.Background(), managerDefaultKey, b); err != nil {
		t.Fatal(err)
	}
	h.ownersChanged()
	code, out := ownershipGet(t, h, srv, http.MethodGet, "/api/v1/extensions", nil)
	if code != http.StatusOK || len(out["extensions"].([]any)) != 2 || out["who"] != b {
		t.Fatalf("warm external managers: %d %v", code, out)
	}
	if ok, err := h.revokeBusToken(context.Background(), a); err != nil || !ok {
		t.Fatalf("revoke external assistant: %v %v", ok, err)
	}
	eventually(t, 5*time.Second, "external assistant disconnected", func() bool { return h.busConnOf(a) == nil })
	code, out = ownershipGet(t, h, srv, http.MethodGet, "/api/v1/extensions", nil)
	items, _ := out["extensions"].([]any)
	if code != http.StatusOK || len(items) != 1 || items[0].(map[string]any)["manager"] != b {
		t.Fatalf("removed external assistant still cached: %d %v", code, out)
	}
	settings.fail.Store(true)
	h.expireOwners() // the default read a moment ago is not kept any more
	if code, _ := ownershipGet(t, h, srv, http.MethodGet, "/api/v1/extensions", nil); code != http.StatusServiceUnavailable {
		t.Fatalf("unreadable default setting: %d", code)
	}
	settings.fail.Store(false)
	if ok, err := h.revokeBusToken(context.Background(), b); err != nil || !ok {
		t.Fatalf("revoke last external manager: %v %v", ok, err)
	}
	eventually(t, 5*time.Second, "last external manager disconnected", func() bool { return h.busConnOf(b) == nil })
	if code, out := ownershipGet(t, h, srv, http.MethodGet, "/api/v1/extensions", nil); code != http.StatusServiceUnavailable {
		t.Fatalf("empty roster with cached answers: %d %v", code, out)
	}
}
