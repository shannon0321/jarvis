package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/bus"
	"github.com/shannon0321/jarvis/server/internal/db/hubstore"
)

// managersHub creates a Hub with a private, empty managers roster.
func managersHub(t *testing.T) (*Hub, *httptest.Server, *hubstore.Store) {
	t.Helper()
	return newBusHub(t)
}

// managersDo sends an app's request with the master token (loopback) and decodes the answer into out.
func managersDo(t *testing.T, h *Hub, srv *httptest.Server, method, path string, body, out any) int {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, srv.URL+path, rd)
	if path != bus.JoinPath {
		req.Header.Set("Authorization", "Bearer "+h.cfg.Token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if out != nil && len(raw) > 0 {
		if l, ok := out.(*managersReply); ok {
			*l = managersReply{} // json reuses the slice's elements, keeping fields the answer leaves out
		}
		if err := json.Unmarshal(raw, out); err != nil {
			t.Fatalf("%s %s: %v: %s", method, path, err, raw)
		}
	}
	return resp.StatusCode
}

type managersReply struct {
	Managers []managerInfo `json:"managers"`
	Default  string        `json:"default"`
}

func (r managersReply) find(id string) (managerInfo, bool) {
	for _, m := range r.Managers {
		if m.ID == id {
			return m, true
		}
	}
	return managerInfo{}, false
}

// The assistant the hub starts is the first manager and the default; a new one is made with a name, waits as
// installing, trades its code once for a token, connects, and the roster keeps where it ran after it drops.
func TestManagersRosterAndInstall(t *testing.T) {
	h, srv, _ := managersHub(t)
	assistantTok := busToken(t, h, assistantwire.AssistantID, "助手")
	_ = dialRawBus(t, srv, assistantTok)

	var list managersReply
	if code := managersDo(t, h, srv, "GET", "/api/v1/managers", nil, &list); code != 200 {
		t.Fatalf("list: %d", code)
	}
	if list.Default != assistantwire.AssistantID || len(list.Managers) != 1 || !list.Managers[0].Default || !list.Managers[0].Builtin {
		t.Fatalf("first roster: %+v", list)
	}

	var made struct {
		Manager   managerInfo `json:"manager"`
		Code      string      `json:"code"`
		ExpiresAt time.Time   `json:"expires_at"`
	}
	if code := managersDo(t, h, srv, "POST", "/api/v1/managers", map[string]any{"name": " "}, nil); code != 400 {
		t.Fatalf("empty name: %d", code)
	}
	if code := managersDo(t, h, srv, "POST", "/api/v1/managers", map[string]any{"name": "工作"}, &made); code != 201 {
		t.Fatalf("make: %d", code)
	}
	id := made.Manager.ID
	if !installCodeShape.MatchString(made.Code) || time.Until(made.ExpiresAt) > installCodeTTL+time.Minute || time.Until(made.ExpiresAt) < 9*time.Minute {
		t.Fatalf("code %q until %v", made.Code, made.ExpiresAt)
	}
	managersDo(t, h, srv, "GET", "/api/v1/managers", nil, &list)
	if m, ok := list.find(id); !ok || m.Installing == nil || m.Online || m.Name != "工作" {
		t.Fatalf("installing: %+v", list)
	}

	var joined struct {
		ID, Name, Token string
	}
	if code := managersDo(t, h, srv, "POST", bus.JoinPath, map[string]any{"code": "mi_" + "0123456789abcdef0123456789abcdef"}, nil); code != 401 {
		t.Fatalf("unknown code: %d", code)
	}
	if code := managersDo(t, h, srv, "POST", bus.JoinPath, map[string]any{"code": made.Code}, &joined); code != 200 {
		t.Fatalf("join: %d", code)
	}
	if joined.ID != id || joined.Name != "工作" || joined.Token == "" {
		t.Fatalf("joined: %+v", joined)
	}
	if code := managersDo(t, h, srv, "POST", bus.JoinPath, map[string]any{"code": made.Code}, nil); code != 401 {
		t.Fatalf("a code works once, got %d", code)
	}

	r := dialRawBus(t, srv, joined.Token)
	if err := r.call("manager.hello", map[string]any{"id": id, "host": "box", "os": "linux", "arch": "amd64", "deploy": "service", "version": "v1"}, nil); err != nil {
		t.Fatal(err)
	}
	managersDo(t, h, srv, "GET", "/api/v1/managers", nil, &list)
	m, _ := list.find(id)
	if !m.Online || m.Installing != nil || m.Host != "box" || m.Deploy != "service" || m.Default || m.Builtin {
		t.Fatalf("connected: %+v", m)
	}

	_ = r.ws.Close(websocket.StatusNormalClosure, "bye")
	deadline := time.Now().Add(5 * time.Second)
	for {
		managersDo(t, h, srv, "GET", "/api/v1/managers", nil, &list)
		if m, _ = list.find(id); !m.Online || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if m.Online || m.LastSeen == nil || m.Host != "box" {
		t.Fatalf("offline: %+v", m)
	}
}

// The built-in assistant is kept out of the switcher while it is not used (#9055): hidden only while the choice is
// on, it is not the default and it owns no machine; a machine that falls back to it shows it again by itself.
func TestManagersHideTheBuiltinWhileUnused(t *testing.T) {
	h, srv, store := managersHub(t)
	t.Cleanup(func() { _ = store.PutSetting(context.Background(), managerBuiltinHideKey, nil) })
	busToken(t, h, assistantwire.AssistantID, "助手")
	busToken(t, h, "m-abc123", "家")
	builtin := func() managerInfo {
		t.Helper()
		var list managersReply
		managersDo(t, h, srv, "GET", "/api/v1/managers", nil, &list)
		m, ok := list.find(assistantwire.AssistantID)
		if !ok || !m.Builtin {
			t.Fatalf("no built-in manager: %+v", list)
		}
		return m
	}
	hide := func(id string, on bool) int {
		t.Helper()
		return managersDo(t, h, srv, "PATCH", "/api/v1/managers/"+id, map[string]any{"hide": on}, nil)
	}
	machine := func(on bool) { // a hub.json computer no manager was given: the carrier's, the built-in one's
		t.Helper()
		d := &h.devices
		d.mu.Lock()
		defer d.mu.Unlock()
		list := &h.cfg.Machines
		if d.started {
			list = &d.entries
		}
		if on {
			*list = append(*list, MachineConfig{ID: "box9055", Kind: "local"})
		} else {
			*list = slices.DeleteFunc(*list, func(mc MachineConfig) bool { return mc.ID == "box9055" })
		}
	}

	if code := hide(assistantwire.AssistantID, true); code != 409 {
		t.Fatalf("hiding the default: %d", code)
	}
	if code := hide("m-abc123", true); code != 400 {
		t.Fatalf("hiding another manager: %d", code)
	}
	managersDo(t, h, srv, "PATCH", "/api/v1/managers/m-abc123", map[string]any{"default": true}, nil)
	if m := builtin(); m.Hide || m.Hidden {
		t.Fatalf("not asked yet: %+v", m)
	}
	if code := hide(assistantwire.AssistantID, true); code != 200 {
		t.Fatalf("hide: %d", code)
	}
	if m := builtin(); !m.Hide || !m.Hidden {
		t.Fatalf("hidden: %+v", m)
	}

	// A machine falls back to it: shown, the choice kept; hiding is refused while it has one.
	machine(true)
	if m := builtin(); !m.Hide || m.Hidden {
		t.Fatalf("with a machine: %+v", m)
	}
	if code := hide(assistantwire.AssistantID, true); code != 409 {
		t.Fatalf("hiding it with a machine: %d", code)
	}
	machine(false)
	if m := builtin(); !m.Hidden {
		t.Fatalf("the machine gone: %+v", m)
	}

	// Something in its inbox needs the user: shown until it is handled (the apps would mark it waiting otherwise).
	r := dialRawBus(t, srv, busToken(t, h, assistantwire.AssistantID, "助手"))
	if err := r.call(assistantwire.MethodHello, map[string]any{"id": assistantwire.AssistantID}, nil); err != nil {
		t.Fatal(err)
	}
	say := func(n int) {
		t.Helper()
		if err := r.peer.Notify(assistantwire.EventInboxNeedsYou, assistantwire.InboxNeedsYou{Count: n}); err != nil {
			t.Fatal(err)
		}
	}
	say(2)
	eventually(t, 5*time.Second, "shown while its inbox needs the user", func() bool { m := builtin(); return m.Hide && !m.Hidden })
	say(0)
	eventually(t, 5*time.Second, "hidden again once nothing waits", func() bool { return builtin().Hidden })

	// Made the default: shown; asking for both at once is refused.
	if code := managersDo(t, h, srv, "PATCH", "/api/v1/managers/"+assistantwire.AssistantID, map[string]any{"default": true, "hide": true}, nil); code != 409 {
		t.Fatalf("default and hide at once: %d", code)
	}
	managersDo(t, h, srv, "PATCH", "/api/v1/managers/"+assistantwire.AssistantID, map[string]any{"default": true}, nil)
	if m := builtin(); !m.Hide || m.Hidden {
		t.Fatalf("the default: %+v", m)
	}

	// Shown again on request, whatever it is.
	if code := hide(assistantwire.AssistantID, false); code != 200 {
		t.Fatalf("show: %d", code)
	}
	if m := builtin(); m.Hide || m.Hidden {
		t.Fatalf("shown: %+v", m)
	}
}

// Rename, make default, revoke: the default and the hub's own cannot be removed; a revoked token is hung up and
// opens nothing.
func TestManagersPatchAndRevoke(t *testing.T) {
	h, srv, store := managersHub(t)
	busToken(t, h, assistantwire.AssistantID, "助手")
	tok := busToken(t, h, "m-abc123", "家")
	r := dialRawBus(t, srv, tok)
	if err := r.call("manager.hello", map[string]any{"id": "m-abc123"}, nil); err != nil {
		t.Fatal(err)
	}

	if code := managersDo(t, h, srv, "PATCH", "/api/v1/managers/m-abc123", map[string]any{"name": "家里", "default": true}, nil); code != 200 {
		t.Fatalf("patch: %d", code)
	}
	var list managersReply
	managersDo(t, h, srv, "GET", "/api/v1/managers", nil, &list)
	if list.Default != "m-abc123" || list.Managers[0].ID != "m-abc123" || list.Managers[0].Name != "家里" {
		t.Fatalf("after patch: %+v", list)
	}
	// The hub making the assistant a new token on start keeps the name the user gave it.
	managersDo(t, h, srv, "PATCH", "/api/v1/managers/"+assistantwire.AssistantID, map[string]any{"name": "工作助手"}, nil)
	busToken(t, h, assistantwire.AssistantID, "助手")
	if b, _ := store.BusIdentityByID(context.Background(), assistantwire.AssistantID); b == nil || b.Name != "工作助手" {
		t.Fatalf("assistant renamed: %+v", b)
	}

	if code := managersDo(t, h, srv, "DELETE", "/api/v1/managers/m-abc123", nil, nil); code != 409 {
		t.Fatalf("delete the default: %d", code)
	}
	if code := managersDo(t, h, srv, "DELETE", "/api/v1/managers/"+assistantwire.AssistantID, nil, nil); code != 409 {
		t.Fatalf("delete the builtin: %d", code)
	}
	managersDo(t, h, srv, "PATCH", "/api/v1/managers/"+assistantwire.AssistantID, map[string]any{"default": true}, nil)
	if code := managersDo(t, h, srv, "DELETE", "/api/v1/managers/m-abc123", nil, nil); code != 200 {
		t.Fatalf("delete: %d", code)
	}
	r.closedWith(t, bus.CloseRevoked)
	if _, ok, _ := h.busIdentity(context.Background(), tok); ok {
		t.Fatal("a revoked token still names its manager")
	}
	if code := managersDo(t, h, srv, "DELETE", "/api/v1/managers/m-abc123", nil, nil); code != 404 {
		t.Fatalf("delete again: %d", code)
	}

	// A pending install is called off: its code no longer trades.
	var made struct {
		Manager managerInfo `json:"manager"`
		Code    string      `json:"code"`
	}
	managersDo(t, h, srv, "POST", "/api/v1/managers", map[string]any{"name": "临时"}, &made)
	if code := managersDo(t, h, srv, "DELETE", "/api/v1/managers/"+made.Manager.ID, nil, nil); code != 200 {
		t.Fatalf("call off: %d", code)
	}
	if code := managersDo(t, h, srv, "POST", bus.JoinPath, map[string]any{"code": made.Code}, nil); code != 401 {
		t.Fatalf("a called-off code traded: %d", code)
	}
}

// Only the apps that asked for "managers" hear that the roster changed (a manager connected).
func TestManagersEventIsOptIn(t *testing.T) {
	h, srv, _ := managersHub(t)
	plain := wsApp(t, h)
	asked := &client{device: "test-device-2", out: make(chan []byte, 64)}
	h.mu.Lock()
	h.clients[asked] = struct{}{}
	h.mu.Unlock()
	h.onClientMessage(context.Background(), asked, []byte(`{"type":"client_hello","features":["managers"]}`))
	<-asked.out // client_hello_ack
	r := dialRawBus(t, srv, busToken(t, h, "m-abc123", "家"))
	if err := r.call("manager.hello", map[string]any{"id": "m-abc123"}, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case raw := <-asked.out:
		if string(raw) != `{"type":"managers"}` {
			t.Fatalf("got %s", raw)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the app that asked heard nothing")
	}
	select {
	case raw := <-plain.out:
		t.Fatalf("an app that did not ask got %s", raw)
	case <-time.After(100 * time.Millisecond):
	}
}

// A join whose token cannot be saved does not use up its code: once the store works again the same code joins.
func TestManagersInstallCodeSurvivesAFailedSave(t *testing.T) {
	h, srv, store := managersHub(t)
	var made struct {
		Manager managerInfo `json:"manager"`
		Code    string      `json:"code"`
	}
	if code := managersDo(t, h, srv, "POST", "/api/v1/managers", map[string]any{"name": "工作"}, &made); code != 201 {
		t.Fatalf("make: %d", code)
	}

	ctx := t.Context()
	if _, err := store.Exec(ctx, `CREATE TRIGGER test_refuse_bus_identity BEFORE INSERT ON bus_identities
		BEGIN SELECT RAISE(ABORT, 'bus_identities write refused by the test'); END`); err != nil {
		t.Fatal(err)
	}

	if code := managersDo(t, h, srv, "POST", bus.JoinPath, map[string]any{"code": made.Code}, nil); code != http.StatusServiceUnavailable {
		t.Fatalf("join while the token cannot be saved: %d", code)
	}
	if _, err := store.Exec(ctx, `DROP TRIGGER test_refuse_bus_identity`); err != nil {
		t.Fatal(err)
	}

	var joined struct {
		ID, Name, Token string
	}
	if code := managersDo(t, h, srv, "POST", bus.JoinPath, map[string]any{"code": made.Code}, &joined); code != 200 {
		t.Fatalf("the same code after the store recovered: %d", code)
	}
	if joined.ID != made.Manager.ID || joined.Name != "工作" || joined.Token == "" {
		t.Fatalf("joined: %+v", joined)
	}
	_ = dialRawBus(t, srv, joined.Token)
}

// A manager made and not installed stays in the roster after its code expires, as installing with the expired time
// (the apps say Code expired): the expired code no longer joins, …/code gives it a new one that does, and a pending one can
// be called off. Expired more than hubstore.ManagerInstallKept ago, it leaves the roster and is cleaned up.
func TestManagersExpiredInstallIsRenewed(t *testing.T) {
	h, srv, store := managersHub(t)
	ctx := t.Context()
	expire := func(id string, ago time.Duration) {
		t.Helper()
		if _, err := store.Exec(ctx, `UPDATE manager_install_codes SET expires_at=$2 WHERE manager_id=$1`,
			id, time.Now().UTC().Add(-ago)); err != nil {
			t.Fatal(err)
		}
	}
	type madeReply struct {
		Manager managerInfo `json:"manager"`
		Code    string      `json:"code"`
	}
	var made madeReply
	if code := managersDo(t, h, srv, "POST", "/api/v1/managers", map[string]any{"name": "工作"}, &made); code != 201 {
		t.Fatalf("make: %d", code)
	}
	id := made.Manager.ID
	expire(id, time.Minute)

	var list managersReply
	managersDo(t, h, srv, "GET", "/api/v1/managers", nil, &list)
	m, ok := list.find(id)
	if !ok || m.Installing == nil || !m.Installing.Before(time.Now()) || m.Name != "工作" || m.Online {
		t.Fatalf("expired, not installed: %+v (%v)", m, ok)
	}
	if code := managersDo(t, h, srv, "POST", bus.JoinPath, map[string]any{"code": made.Code}, nil); code != 401 {
		t.Fatalf("the expired code joined: %d", code)
	}
	if code := managersDo(t, h, srv, "PATCH", "/api/v1/managers/"+id, map[string]any{"name": "x"}, nil); code != 409 {
		t.Fatalf("rename while installing: %d", code)
	}

	// A new code for it: installing again until the new expiry; the new code joins.
	var renewed struct {
		Code      string    `json:"code"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if code := managersDo(t, h, srv, "POST", "/api/v1/managers/"+id+"/code", nil, &renewed); code != 200 || !installCodeShape.MatchString(renewed.Code) {
		t.Fatalf("a new code for the expired install: %d %+v", code, renewed)
	}
	managersDo(t, h, srv, "GET", "/api/v1/managers", nil, &list)
	if m, _ := list.find(id); m.Installing == nil || !m.Installing.After(time.Now()) {
		t.Fatalf("after the new code: %+v", m)
	}
	var joined struct{ ID, Name, Token string }
	if code := managersDo(t, h, srv, "POST", bus.JoinPath, map[string]any{"code": renewed.Code}, &joined); code != 200 || joined.ID != id || joined.Name != "工作" {
		t.Fatalf("join with the new code: %d %+v", code, joined)
	}
	managersDo(t, h, srv, "GET", "/api/v1/managers", nil, &list)
	if m, _ := list.find(id); m.Installing != nil {
		t.Fatalf("still installing after the join: %+v", m)
	}

	// Another, expired and called off: gone, its code with it.
	var other madeReply
	managersDo(t, h, srv, "POST", "/api/v1/managers", map[string]any{"name": "临时"}, &other)
	expire(other.Manager.ID, time.Hour)
	if code := managersDo(t, h, srv, "DELETE", "/api/v1/managers/"+other.Manager.ID, nil, nil); code != 200 {
		t.Fatalf("call off an expired install: %d", code)
	}
	managersDo(t, h, srv, "GET", "/api/v1/managers", nil, &list)
	if _, ok := list.find(other.Manager.ID); ok {
		t.Fatalf("called off, still listed: %+v", list)
	}

	// A third, expired longer than it is kept: not in the roster, no new code, and its rows go with the next code made.
	var old madeReply
	managersDo(t, h, srv, "POST", "/api/v1/managers", map[string]any{"name": "旧的"}, &old)
	expire(old.Manager.ID, hubstore.ManagerInstallKept+time.Hour)
	managersDo(t, h, srv, "GET", "/api/v1/managers", nil, &list)
	if _, ok := list.find(old.Manager.ID); ok {
		t.Fatalf("kept past %s: %+v", hubstore.ManagerInstallKept, list)
	}
	if code := managersDo(t, h, srv, "POST", "/api/v1/managers/"+old.Manager.ID+"/code", nil, nil); code != 404 {
		t.Fatalf("a new code for one dropped: %d", code)
	}
	managersDo(t, h, srv, "POST", "/api/v1/managers", map[string]any{"name": "再一个"}, nil)
	var left int
	if err := store.QueryRow(ctx, `SELECT count(*) FROM manager_install_codes WHERE manager_id = $1`, old.Manager.ID).Scan(&left); err != nil || left != 0 {
		t.Fatalf("its codes left behind: %d %v", left, err)
	}
}

// A manager names config.own in its hello when it reads its own manager.json. One that doesn't (a build from before)
// is said once in the log, however often it connects, and the roster marks it needs_update while it is online.
func TestManagerWithoutConfigOwnNeedsUpdate(t *testing.T) {
	h, srv, _ := managersHub(t)
	var mu sync.Mutex
	var logs bytes.Buffer
	h.logger = log.New(lockedWriter{&mu, &logs}, "", 0)
	tok := busToken(t, h, assistantwire.AssistantID, "助手")
	hello := func(caps []string) {
		r := dialRawBus(t, srv, tok)
		params := map[string]any{"id": assistantwire.AssistantID, "host": "box", "version": "v"}
		if caps != nil {
			params["capabilities"] = caps
		}
		if err := r.call(assistantwire.MethodHello, params, nil); err != nil {
			t.Fatal(err)
		}
	}
	builtin := func() managerInfo {
		var list managersReply
		if code := managersDo(t, h, srv, "GET", "/api/v1/managers", nil, &list); code != 200 {
			t.Fatalf("list: %d", code)
		}
		m, _ := list.find(assistantwire.AssistantID)
		return m
	}
	// The hub's hello-era sections go to a built-in manager it did not start, raw, and not to its own child.
	if err := os.WriteFile(filepath.Join(h.cfg.dir, "hub.json"), []byte(`{"token":"t","agents":{"enabled":false}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for deploy, want := range map[string]string{"child": "", "external": `{"agents":{"enabled":false}}`} {
		r := dialRawBus(t, srv, tok)
		var res struct {
			LegacyConfig json.RawMessage `json:"legacy_config"`
		}
		params := map[string]any{"id": assistantwire.AssistantID, "deploy": deploy, "capabilities": []string{assistantwire.CapabilityConfigOwn}}
		if err := r.call(assistantwire.MethodHello, params, &res); err != nil || string(res.LegacyConfig) != want {
			t.Fatalf("%s: legacy %s %v", deploy, res.LegacyConfig, err)
		}
	}
	hello(nil)
	if m := builtin(); !m.Online || !m.NeedsUpdate {
		t.Fatalf("an older manager: %+v", m)
	}
	hello(nil)
	mu.Lock()
	said := strings.Count(logs.String(), "is from before manager.json")
	mu.Unlock()
	if said != 1 {
		t.Fatalf("said %d times:\n%s", said, logs.String())
	}
	hello([]string{assistantwire.CapabilityConfigOwn, " ", "other"})
	if m := builtin(); !m.Online || m.NeedsUpdate {
		t.Fatalf("a manager with config.own: %+v", m)
	}
	for _, p := range h.busRoster() {
		if p.ID == assistantwire.AssistantID && !slices.Equal(p.Capabilities, []string{assistantwire.CapabilityConfigOwn, "other"}) {
			t.Fatalf("capabilities %q", p.Capabilities)
		}
	}
}

// The hub says once as it starts which of the manager's sections hub.json still has, and where they are read now.
func TestHubSaysWhichSectionsAreTheManagers(t *testing.T) {
	h := newTestHub(t)
	var mu sync.Mutex
	var logs bytes.Buffer
	h.logger = log.New(lockedWriter{&mu, &logs}, "", 0)
	if err := os.WriteFile(filepath.Join(h.cfg.dir, "hub.json"),
		[]byte(`{"token":"t","assistant":{"owner":"o","external":false},"agents":{},"lark":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	h.sayMovedSections()
	mu.Lock()
	got := logs.String()
	mu.Unlock()
	if !strings.Contains(got, "hub.json's lark, agents, assistant.owner are the manager's") ||
		!strings.Contains(got, filepath.Join("managers", "assistant", "manager.json")) {
		t.Fatalf("said %q", got)
	}
	logs.Reset()
	if err := os.WriteFile(filepath.Join(h.cfg.dir, "hub.json"), []byte(`{"token":"t","assistant":{"external":true}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if h.sayMovedSections(); logs.Len() != 0 {
		t.Fatalf("said %q for a hub.json without them", logs.String())
	}
}
