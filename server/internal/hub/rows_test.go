package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/bus"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// rowsApp is an app that gets rows, connected as far as the hub's own sends go.
func rowsApp(h *Hub, rows bool) *client {
	c := &client{role: roleFull, rows: rows, listMode: true, out: make(chan []byte, 256), subs: map[[2]string]bool{}}
	c.canonicalContracts.Store(true)
	h.mu.Lock()
	h.clients[c] = struct{}{}
	h.mu.Unlock()
	return c
}

// rowsHello is the hello c gets for the stream and number it had, and what the hub queued after it.
func rowsHello(t *testing.T, h *Hub, c *client, stream string, after int64, features ...string) (hello struct {
	Resumed bool             `json:"resumed"`
	Rows    *proto.HelloRows `json:"rows"`
	Stream  string           `json:"event_stream"`
	Seq     int64            `json:"event_seq"`
}, then []string) {
	t.Helper()
	h.mu.Lock()
	h.helloLocked(c, map[string]any{"type": "hello", "features": features}, stream, after, stream != "")
	h.mu.Unlock()
	if err := json.Unmarshal(<-c.out, &hello); err != nil {
		t.Fatal(err)
	}
	for len(c.out) > 0 {
		then = append(then, string(<-c.out))
	}
	return hello, then
}

func rowsFrame(t *testing.T, raw []byte) proto.RowsFrame {
	t.Helper()
	var f proto.RowsFrame
	if err := json.Unmarshal(raw, &f); err != nil || f.Type != "rows" {
		t.Fatalf("no rows frame: %s (%v)", raw, err)
	}
	return f
}

func putRows(t *testing.T, h *Hub, p assistantwire.RowsPut) assistantwire.RowsPutResult {
	t.Helper()
	out, err := h.rowRelay().Put(assistantwire.AssistantID, p)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func todoRows(bodies ...string) (rows []proto.Row) {
	for i, body := range bodies {
		rows = append(rows, proto.Row{ID: fmt.Sprint("t", i), Row: json.RawMessage(body)})
	}
	return rows
}

func TestAReconnectingAppGetsTheRowsAndEventsItMissedAndNoMore(t *testing.T) {
	h := newTestHub(t)
	c := rowsApp(h, true)
	first := putRows(t, h, assistantwire.RowsPut{Kind: proto.RowsTodo, Full: true, Rows: todoRows(`{"v":1}`, `{"v":1}`)})
	if f := rowsFrame(t, <-c.out); !f.Ready || f.Digest != first.Digest || f.EventSeq != 1 || f.Rows != nil {
		t.Fatalf("the first whole set: %+v", f)
	}
	h.broadcast(map[string]any{"type": "todos"})
	<-c.out
	hello, _ := rowsHello(t, h, c, "", 0)
	if hello.Rows == nil || len(hello.Rows.Sets) != 1 || hello.Rows.Sets[0].Digest != first.Digest || hello.Rows.Sets[0].Replay {
		t.Fatalf("a first hello: %+v", hello.Rows)
	}
	second := putRows(t, h, assistantwire.RowsPut{Kind: proto.RowsTodo, Base: first.Digest, Rows: todoRows(`{"v":2}`), Gone: []string{"t1"}})
	h.broadcast(map[string]any{"type": "inbox"})
	if f := rowsFrame(t, <-c.out); f.Base != first.Digest || f.Digest != second.Digest || len(f.Rows) != 1 || !slices.Equal(f.Gone, []string{"t1"}) {
		t.Fatalf("a change: %+v", f)
	}

	back := rowsApp(h, true)
	hello, then := rowsHello(t, h, back, hello.Stream, hello.Seq)
	if !hello.Resumed || !hello.Rows.Sets[0].Replay || len(then) != 2 {
		t.Fatalf("a resumed hello: %+v, then %q", hello, then)
	}
	if f := rowsFrame(t, []byte(then[0])); !f.Replay || f.EventSeq != 0 || f.Digest != second.Digest || len(f.Rows) != 1 || len(f.Gone) != 1 {
		t.Fatalf("the replay: %s", then[0])
	}
	if !strings.Contains(then[1], `"inbox"`) {
		t.Fatalf("the missed event: %s", then[1])
	}
	if _, then := rowsHello(t, h, back, hello.Stream, hello.Seq); len(then) != 0 {
		t.Fatalf("an app that missed nothing got %q", then)
	}
}

func TestAnAppWithoutRowsNoticesNothingOfThem(t *testing.T) {
	h := newTestHub(t)
	c := rowsApp(h, false)
	hello, _ := rowsHello(t, h, c, "", 0)
	if hello.Rows != nil {
		t.Fatal("the hello offers rows to an app that did not ask")
	}
	for range eventReplayMax + 50 { // marks are no events: they must not push an app past what is replayed
		d := putRows(t, h, assistantwire.RowsPut{Kind: proto.RowsTodo, Full: true, Rows: todoRows(fmt.Sprintf(`{"v":%d}`, h.events.seq))})
		if d.Digest == "" {
			t.Fatal("not taken")
		}
	}
	h.broadcast(map[string]any{"type": "inbox"})
	if raw := string(<-c.out); !strings.Contains(raw, `"inbox"`) || len(c.out) != 0 {
		t.Fatalf("it was sent %s and %d more", raw, len(c.out))
	}
	if hello, then := rowsHello(t, h, c, hello.Stream, hello.Seq); !hello.Resumed || len(then) != 1 {
		t.Fatalf("resumed %v with %q, want the one event", hello.Resumed, then)
	}
}

// A hub from before the marks finds what was missed by counting back from the last event, and replays each body. After
// a rollback it takes over a log with marks in it.
func TestTheLogStaysReadableForAnOlderHub(t *testing.T) {
	l := newEventLog()
	now := time.Now()
	for i := range 40 {
		if i%3 == 0 {
			l.add(map[string]any{"type": "inbox"}, false, now)
		} else {
			l.mark(now)
		}
	}
	raw, err := json.Marshal(savedEventLog{Stream: l.stream, Seq: l.seq, Events: l.events, SavedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	var saved struct {
		Seq    int64 `json:"seq"`
		Events []struct {
			Seq  int64  `json:"seq"`
			Body []byte `json:"body"`
		} `json:"events"`
	}
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	for after := range saved.Seq {
		missed := saved.Events[len(saved.Events)-int(saved.Seq-after):]
		for i, e := range missed {
			var m struct {
				Seq  int64  `json:"event_seq"`
				Type string `json:"type"`
			}
			if json.Unmarshal(e.Body, &m) != nil || m.Seq != after+1+int64(i) || m.Seq != e.Seq || m.Type == "" {
				t.Fatalf("after %d: entry %d is %s", after, e.Seq, e.Body)
			}
		}
	}
	if missed, ok := l.since(l.stream, 0); !ok || slices.ContainsFunc(missed, func(e loggedEvent) bool { return e.Mark }) || len(missed) != 14 {
		t.Fatalf("this hub replays %d events, ok %v; want the 14 that are no marks", len(missed), ok)
	}
}

func rowsMachine(h *Hub, list ...proto.Session) *Machine {
	m := newMachine(h, MachineConfig{ID: "demo", Kind: "local"})
	h.machines, h.byID["demo"] = []*Machine{m}, m
	m.setSessionList(list)
	h.sessionListIndex()
	return m
}

func demoSession(id, state, line string) proto.Session {
	return proto.Session{MachineID: "demo", SessionID: id, Title: "Demo task", State: state, Status: proto.StatusIdle, LastText: line, UpdatedAt: time.Unix(100, 0).UTC(),
		Subagents: []proto.Subagent{{ID: "sub", Running: true}}}
}

func TestSessionRowsReplaceTheHintsAndAnOpenChatGetsItsCompleteRow(t *testing.T) {
	h := newTestHub(t)
	m := rowsMachine(h, demoSession("s1", "working", "one"), demoSession("s2", "idle", ""))
	app, older := rowsApp(h, true), rowsApp(h, false)
	ready := rowsFrame(t, nextTyped(t, app, "rows"))
	if !ready.Ready || ready.Kind != proto.RowsSession || ready.Scope != "demo" {
		t.Fatalf("the computer's set: %+v", ready)
	}
	h.onClientMessage(context.Background(), app, []byte(`{"type":"subscribe","machine_id":"demo","session_id":"s1"}`))
	whole := nextTyped(t, app, "session")
	if !bytes.Contains(whole, []byte(`"subagents"`)) || !bytes.Contains(whole, []byte(`"session_id":"s1"`)) {
		t.Fatalf("the followed session's complete row: %s", whole)
	}
	m.setSessionList([]proto.Session{demoSession("s1", "needs_you", "two"), demoSession("s2", "idle", "")})
	h.sessionsChanged(m)
	f := rowsFrame(t, nextTyped(t, app, "rows"))
	var body struct {
		S proto.Session `json:"s"`
		F struct {
			State string `json:"state"`
		} `json:"f"`
	}
	if f.Base != ready.Digest || len(f.Rows) != 1 || f.Rows[0].ID != "s1" || json.Unmarshal(f.Rows[0].Row, &body) != nil {
		t.Fatalf("one changed session: %+v", f)
	}
	if body.S.LastText != "two" || body.F.State != "needs_you" || bytes.Contains(f.Rows[0].Row, []byte(`"subagents"`)) {
		t.Fatalf("its row: %s", f.Rows[0].Row)
	}
	nextTyped(t, older, "sessions_list")
	h.mu.Lock()
	defer h.mu.Unlock()
	for len(app.out) > 0 {
		if raw := <-app.out; bytes.Contains(raw, []byte(`"sessions_list"`)) {
			t.Fatalf("an app that gets rows was told to read the lists: %s", raw)
		}
	}
}

// An archived session has no pushed row. A page that has its computer's rows and none of a session it knows takes that one to be
// out of reach (web/src/lib/todo-owner-needs.ts), so a to-do's Agent that Main archived is not drawn at work.
func TestSessionRowsLeaveOutAnArchivedSession(t *testing.T) {
	h := newTestHub(t)
	lead, helper := demoSession("lead", "working", ""), demoSession("helper", "idle", "")
	m := rowsMachine(h, lead, helper)
	app := rowsApp(h, true)
	ready := rowsFrame(t, nextTyped(t, app, "rows"))
	held := func() (ids []string) {
		t.Helper()
		w := httptest.NewRecorder()
		h.rowsRoute(w, httptest.NewRequest("GET", "/api/v1/rows?set=session/demo", nil))
		var page proto.RowsPage
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || len(page.Sets) != 1 {
			t.Fatalf("the computer's set: %d %s (%v)", w.Code, w.Body, err)
		}
		for _, row := range page.Sets[0].Rows {
			ids = append(ids, row.ID)
		}
		slices.Sort(ids)
		return ids
	}
	if ids := held(); !slices.Equal(ids, []string{"helper", "lead"}) {
		t.Fatalf("before: %v", ids)
	}
	// what the computer still lists of an archived one is its row, not running
	helper.Status, helper.State, helper.Archived = proto.StatusOffline, proto.StateOffline, true
	m.setSessionList([]proto.Session{lead, helper})
	h.sessionsChanged(m)
	if f := rowsFrame(t, nextTyped(t, app, "rows")); f.Base != ready.Digest || len(f.Rows) != 0 || !slices.Equal(f.Gone, []string{"helper"}) {
		t.Fatalf("the change that archives it: %+v", f)
	}
	if ids := held(); !slices.Equal(ids, []string{"lead"}) {
		t.Fatalf("after: %v", ids)
	}
}

func TestTheRowsRouteAnswersWholeSets(t *testing.T) {
	h := newTestHub(t)
	putRows(t, h, assistantwire.RowsPut{Kind: proto.RowsTodo, Full: true, Rows: todoRows(`{"v":1}`)})
	putRows(t, h, assistantwire.RowsPut{Kind: proto.RowsPairing, Full: true})
	read := func(query string) (*httptest.ResponseRecorder, proto.RowsPage) {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/api/v1/rows"+query, nil)
		h.rowsRoute(w, r)
		var page proto.RowsPage
		_ = json.Unmarshal(w.Body.Bytes(), &page)
		return w, page
	}
	if w, page := read(""); w.Code != http.StatusOK || len(page.Sets) != 2 || page.EventSeq != 2 || page.EventStream == "" {
		t.Fatalf("every set: %d %s", w.Code, w.Body)
	}
	if _, page := read("?set=todo/assistant&set=todo/other"); len(page.Sets) != 1 || len(page.Sets[0].Rows) != 1 {
		t.Fatalf("one set, one that is not complete: %+v", page)
	}
	for _, bad := range []string{"?set=todo", "?set=/x", "?set=todo/"} {
		if w, _ := read(bad); w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", bad, w.Code)
		}
	}
}

func TestAManagersRowsReachAnAppOverTheBus(t *testing.T) {
	h, srv, _ := newBusHub(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tok := busToken(t, h, busAssistant, "Assistant")
	r := dialRawBusWith(t, srv, tok, echoService)
	if err := r.call("manager.hello", map[string]any{"id": busAssistant, "capabilities": []string{assistantwire.CapabilityRows}}, nil); err != nil {
		t.Fatal(err)
	}
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/api/v1/ws?features=rows_v1,sessions_list,persona_contracts_v1",
		&websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + h.cfg.Token}}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	next := func(typ string) []byte {
		for {
			_, raw, err := conn.Read(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var head struct{ Type string }
			if json.Unmarshal(raw, &head) == nil && head.Type == typ {
				return raw
			}
		}
	}
	var hello struct {
		Features []string
		Rows     *proto.HelloRows
	}
	if err := json.Unmarshal(next("hello"), &hello); err != nil || hello.Rows == nil || len(hello.Rows.Legacy) != 0 || !slices.Contains(hello.Features, proto.FeatureRows) {
		t.Fatalf("hello: %+v (%v)", hello.Rows, err)
	}
	var out assistantwire.RowsPutResult
	if err := r.call(assistantwire.MethodRowsPut, assistantwire.RowsPut{Kind: proto.RowsTodo, Full: true, Rows: todoRows(`{"v":1}`)}, &out); err != nil || out.Digest == "" {
		t.Fatalf("rows.put: %+v, %v", out, err)
	}
	if f := rowsFrame(t, next("rows")); !f.Ready || f.Scope != assistantwire.AssistantID || f.Digest != out.Digest {
		t.Fatalf("frame: %+v", f)
	}
	if owner := h.todoOwner("t0"); owner != assistantwire.AssistantID {
		t.Fatalf("a request about the to-do would go to %q", owner)
	}
	if err := r.call(assistantwire.MethodRowsPut, assistantwire.RowsPut{Kind: proto.RowsSession, Full: true}, &out); err == nil {
		t.Fatal("a manager wrote session rows")
	}
	// An older one in its place: the apps go back to reading, and hear it on the open socket.
	old := dialRawBusWith(t, srv, tok, echoService)
	if err := old.call("manager.hello", map[string]any{"id": busAssistant}, nil); err != nil {
		t.Fatal(err)
	}
	if f := rowsFrame(t, next("rows")); f.Legacy == nil || !slices.Equal(*f.Legacy, assistantwire.RowsKinds) {
		t.Fatalf("frame: %+v", f)
	}
}

func TestRowsTodosRecentCapabilityGatesOlderClients(t *testing.T) {
	h, srv, _ := newBusHub(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tok := busToken(t, h, busAssistant, "Assistant")
	r := dialRawBusWith(t, srv, tok, echoService)
	if err := r.call("manager.hello", map[string]any{"id": busAssistant,
		"capabilities": []string{assistantwire.CapabilityRows, assistantwire.CapabilityTodosRecent, assistantwire.CapabilityFeedWindow}}, nil); err != nil {
		t.Fatal(err)
	}
	var out assistantwire.RowsPutResult
	if err := r.call(assistantwire.MethodRowsPut, assistantwire.RowsPut{Kind: proto.RowsTodo, Full: true, Rows: todoRows(`{"v":1}`)}, &out); err != nil || out.Digest == "" {
		t.Fatalf("rows.put: %+v, %v", out, err)
	}
	dial := func(features string) (*websocket.Conn, struct {
		Features []string
		Rows     *proto.HelloRows
	}) {
		t.Helper()
		conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/api/v1/ws?features="+features,
			&websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + h.cfg.Token}}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.CloseNow() })
		for {
			_, raw, err := conn.Read(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var head struct{ Type string }
			if json.Unmarshal(raw, &head) == nil && head.Type == "hello" {
				var hello struct {
					Features []string
					Rows     *proto.HelloRows
				}
				if err := json.Unmarshal(raw, &hello); err != nil {
					t.Fatal(err)
				}
				return conn, hello
			}
		}
	}
	// An older client (rows_v1 without todos_recent_v1) keeps todo in legacy so it reads the full GET /api/v1/todos list.
	oldConn, oldHello := dial("rows_v1,sessions_list,persona_contracts_v1")
	if oldHello.Rows == nil || !slices.Contains(oldHello.Rows.Legacy, proto.RowsTodo) {
		t.Fatalf("old client hello rows = %+v, want todo in legacy", oldHello.Rows)
	}
	for _, set := range oldHello.Rows.Sets {
		if set.Kind == proto.RowsTodo {
			t.Fatalf("old client received windowed todo set: %+v", set)
		}
	}
	// A newer client (rows_v1 + todos_recent_v1) receives windowed todo sets and live updates.
	newConn, newHello := dial("rows_v1,todos_recent_v1,sessions_list,persona_contracts_v1")
	if newHello.Rows == nil || slices.Contains(newHello.Rows.Legacy, proto.RowsTodo) {
		t.Fatalf("new client hello rows = %+v, unexpected todo legacy", newHello.Rows)
	}
	if !slices.Contains(newHello.Features, assistantwire.CapabilityTodosRecent) || !slices.Contains(newHello.Features, assistantwire.CapabilityFeedWindow) {
		t.Fatalf("new client features = %v", newHello.Features)
	}
	if !slices.ContainsFunc(newHello.Rows.Sets, func(s proto.RowSet) bool { return s.Kind == proto.RowsTodo && s.Digest == out.Digest }) {
		t.Fatalf("new client missing todo set: %+v", newHello.Rows.Sets)
	}
	// Live todo change goes to newConn and is skipped for oldConn; decision update still reaches oldConn.
	if err := r.call(assistantwire.MethodRowsPut, assistantwire.RowsPut{Kind: proto.RowsTodo, Base: out.Digest, Rows: todoRows(`{"v":2}`)}, &out); err != nil {
		t.Fatal(err)
	}
	var decOut assistantwire.RowsPutResult
	if err := r.call(assistantwire.MethodRowsPut, assistantwire.RowsPut{Kind: proto.RowsDecision, Full: true, Rows: []proto.Row{{ID: "d1", Row: json.RawMessage(`{"v":1}`)}}}, &decOut); err != nil {
		t.Fatal(err)
	}
	readRows := func(conn *websocket.Conn) proto.RowsFrame {
		for {
			_, raw, err := conn.Read(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var head struct{ Type string }
			if json.Unmarshal(raw, &head) == nil && head.Type == "rows" {
				return rowsFrame(t, raw)
			}
		}
	}
	if f := readRows(newConn); f.Kind != proto.RowsTodo || f.Digest != out.Digest {
		t.Fatalf("new client got %+v, want todo change", f)
	}
	if f := readRows(newConn); f.Kind != proto.RowsDecision {
		t.Fatalf("new client got %+v, want decision ready", f)
	}
	if f := readRows(oldConn); f.Kind != proto.RowsDecision {
		t.Fatalf("old client got %+v, want decision frame (todo frame must be suppressed)", f)
	}

	// Transient disconnect of the windowed manager keeps its windowed todo set hidden from both old and newly-connecting
	// clients (whose hello omits todos_recent_v1 while the manager is offline).
	_ = r.ws.CloseNow()
	eventually(t, 5*time.Second, "assistant disconnected", func() bool { return h.busConnOf(busAssistant) == nil })
	_, oldDuringRestart := dial("rows_v1,sessions_list,persona_contracts_v1")
	if oldDuringRestart.Rows == nil || !slices.Contains(oldDuringRestart.Rows.Legacy, proto.RowsTodo) {
		t.Fatalf("old client during restart got %+v, want todo in legacy", oldDuringRestart.Rows)
	}
	_, newDuringRestart := dial("rows_v1,todos_recent_v1,sessions_list,persona_contracts_v1")
	if newDuringRestart.Rows == nil || !slices.Contains(newDuringRestart.Rows.Legacy, proto.RowsTodo) {
		t.Fatalf("new client during restart (without advertised todos_recent_v1) got %+v, want todo in legacy", newDuringRestart.Rows)
	}

	// Reconnect windowed manager, then add a second manager lacking todos_recent_v1 (mixed roster): granted newConn is
	// demoted to legacy for todo, and newly connecting clients also receive todo in legacy.
	r2 := dialRawBusWith(t, srv, tok, echoService)
	if err := r2.call("manager.hello", map[string]any{"id": busAssistant,
		"capabilities": []string{assistantwire.CapabilityRows, assistantwire.CapabilityTodosRecent, assistantwire.CapabilityFeedWindow}}, nil); err != nil {
		t.Fatal(err)
	}
	tokB := busToken(t, h, "m-legacy", "Legacy")
	rB := dialRawBusWith(t, srv, tokB, echoService)
	if err := rB.call("manager.hello", map[string]any{"id": "m-legacy",
		"capabilities": []string{assistantwire.CapabilityRows}}, nil); err != nil {
		t.Fatal(err)
	}
	if f := readRows(newConn); f.Legacy == nil || !slices.Contains(*f.Legacy, proto.RowsTodo) {
		t.Fatalf("newConn on mixed roster got %+v, want legacy containing todo", f)
	}
	_, mixedHello := dial("rows_v1,todos_recent_v1,sessions_list,persona_contracts_v1")
	if slices.Contains(mixedHello.Features, assistantwire.CapabilityTodosRecent) {
		t.Fatalf("mixed roster unexpectedly advertised todos_recent_v1: %v", mixedHello.Features)
	}
	if mixedHello.Rows == nil || !slices.Contains(mixedHello.Rows.Legacy, proto.RowsTodo) {
		t.Fatalf("mixed roster new client got %+v, want todo in legacy", mixedHello.Rows)
	}
}

func rowsRoster(h *Hub, managers ...busPresence) {
	h.bus.mu.Lock()
	h.bus.current = make(map[string]*busConn, len(managers))
	for _, p := range managers {
		c := &busConn{presence: p}
		c.ident.ID = p.ID
		h.bus.current[p.ID] = c
	}
	h.bus.mu.Unlock()
	h.rowsManagers()
}

func TestRowsTodoCoverageAcrossRosterChanges(t *testing.T) {
	h := newTestHub(t)
	const recent = assistantwire.CapabilityTodosRecent
	manager := busPresence{ID: "m-window", Role: bus.RoleManager, Capabilities: []string{assistantwire.CapabilityRows, recent}}
	other := busPresence{ID: "m-other", Role: bus.RoleManager, Capabilities: []string{assistantwire.CapabilityRows}}
	rowsRoster(h, manager)
	put := func(kind, body string) string {
		t.Helper()
		out, err := h.rowRelay().Put(manager.ID, assistantwire.RowsPut{Kind: kind, Full: true, Rows: todoRows(body)})
		if err != nil || out.Digest == "" {
			t.Fatalf("put %s: %+v, %v", kind, out, err)
		}
		return out.Digest
	}
	put(proto.RowsTodo, `{"v":1}`)
	put(proto.RowsDecision, `{"v":1}`)
	connect := func() *client {
		c := rowsApp(h, true)
		c.todosRecent = true
		return c
	}
	granted := connect()
	base, _ := rowsHello(t, h, granted, "", 0, recent)
	changed := put(proto.RowsTodo, `{"v":2}`)
	decision := put(proto.RowsDecision, `{"v":3}`)
	if len(granted.out) != 2 || rowsFrame(t, <-granted.out).Digest != changed || rowsFrame(t, <-granted.out).Digest != decision {
		t.Fatal("missing live updates before disconnect")
	}

	rowsRoster(h)
	offline := connect()
	hello, then := rowsHello(t, h, offline, base.Stream, base.Seq)
	if !hello.Resumed || !slices.Equal(hello.Rows.Legacy, []string{proto.RowsTodo}) ||
		len(hello.Rows.Sets) != 1 || hello.Rows.Sets[0].Digest != decision || !hello.Rows.Sets[0].Replay ||
		len(then) != 1 || rowsFrame(t, []byte(then[0])).Digest != decision {
		t.Fatalf("cached hello: %+v, replay %q", hello.Rows, then)
	}
	rowsRoster(h, manager)
	back := connect()
	hello, then = rowsHello(t, h, back, base.Stream, base.Seq, recent)
	if len(hello.Rows.Legacy) != 0 || len(hello.Rows.Sets) != 2 || len(then) != 2 ||
		rowsFrame(t, []byte(then[0])).Digest != decision || rowsFrame(t, []byte(then[1])).Digest != changed {
		t.Fatalf("reconnected hello: %+v, replay %q", hello.Rows, then)
	}

	rowsRoster(h, manager, other)
	if len(granted.out) != 1 || len(back.out) != 1 || len(offline.out) != 0 {
		t.Fatal("only granted sockets should be demoted")
	}
	demotion := rowsFrame(t, <-granted.out)
	if demotion.Legacy == nil || !slices.Equal(*demotion.Legacy, []string{proto.RowsTodo}) || rowsFrame(t, <-back.out).EventSeq != demotion.EventSeq {
		t.Fatalf("demotion: %+v", demotion)
	}
	// The advertised list may have been built before the roster changed.
	mixed := connect()
	hello, then = rowsHello(t, h, mixed, base.Stream, base.Seq, recent)
	if !slices.Equal(hello.Rows.Legacy, []string{proto.RowsTodo}) || len(hello.Rows.Sets) != 1 || len(then) != 1 {
		t.Fatalf("mixed hello: %+v, replay %q", hello.Rows, then)
	}
	// A relay-wide legacy update replaces the list. Keep the socket's full
	// GET requirement exactly once, including when the relay clears its list.
	rowsRoster(h, manager, other, busPresence{ID: "m-no-rows", Role: bus.RoleManager})
	rowsRoster(h, manager, other)
	for _, c := range []*client{granted, back, offline, mixed} {
		if len(c.out) != 2 {
			t.Fatalf("got %d legacy updates, want two", len(c.out))
		}
		all, onlyTodo := rowsFrame(t, <-c.out), rowsFrame(t, <-c.out)
		if all.Legacy == nil || !slices.Equal(*all.Legacy, assistantwire.RowsKinds) ||
			onlyTodo.Legacy == nil || !slices.Equal(*onlyTodo.Legacy, []string{proto.RowsTodo}) {
			t.Fatalf("live legacy updates: %+v, %+v", all, onlyTodo)
		}
	}
	rowsRoster(h, manager)
	h.rowsForget(other.ID)
	fresh := connect()
	hello, _ = rowsHello(t, h, fresh, "", 0, recent)
	updated := put(proto.RowsTodo, `{"v":4}`)
	if len(hello.Rows.Legacy) != 0 || len(fresh.out) != 1 || rowsFrame(t, <-fresh.out).Digest != updated ||
		len(granted.out)+len(back.out)+len(offline.out)+len(mixed.out) != 0 {
		t.Fatal("only a fresh hello can grant windowed rows again")
	}

	rowsRoster(h)
	h.rowsForget(manager.ID)
	// Demoted sockets still hold the set they received before demotion. Only
	// an explicit off discards it before the socket leaves full GET.
	if len(fresh.out) != 2 || len(granted.out) != 3 {
		t.Fatalf("forgotten manager: fresh got %d frames, demoted got %d", len(fresh.out), len(granted.out))
	}
	todo, otherSet := rowsFrame(t, <-fresh.out), rowsFrame(t, <-fresh.out)
	dropped, off, restored := rowsFrame(t, <-granted.out), rowsFrame(t, <-granted.out), rowsFrame(t, <-granted.out)
	if !todo.Off || todo.Kind != proto.RowsTodo || !otherSet.Off || otherSet.Kind != proto.RowsDecision ||
		!dropped.Off || dropped.Scope != manager.ID || dropped.EventSeq != todo.EventSeq ||
		off.EventSeq != otherSet.EventSeq || todo.EventSeq+1 != off.EventSeq || restored.EventSeq != off.EventSeq+1 ||
		restored.Legacy == nil || *restored.Legacy == nil || len(*restored.Legacy) != 0 {
		t.Fatalf("forget order: %+v %+v / %+v %+v %+v", todo, otherSet, dropped, off, restored)
	}
	hello, then = rowsHello(t, h, connect(), base.Stream, base.Seq)
	if len(hello.Rows.Sets)+len(hello.Rows.Legacy)+len(then) != 0 {
		t.Fatalf("forgotten sets returned: %+v, replay %q", hello.Rows, then)
	}
}

func TestRowsKeepCachedWindowHiddenUntilTheReplacementReportsItsWholeSet(t *testing.T) {
	h := newTestHub(t)
	manager := busPresence{ID: busAssistant, Role: bus.RoleManager, Capabilities: []string{assistantwire.CapabilityRows, assistantwire.CapabilityTodosRecent}}
	rowsRoster(h, manager)
	putRows(t, h, assistantwire.RowsPut{Kind: proto.RowsTodo, Full: true, Rows: todoRows(`{"v":1}`)})
	old := rowsApp(h, true)
	before, _ := rowsHello(t, h, old, "", 0)
	putRows(t, h, assistantwire.RowsPut{Kind: proto.RowsTodo, Full: true, Rows: todoRows(`{"v":2}`)})
	rowsRoster(h)
	manager.Capabilities = []string{assistantwire.CapabilityRows}
	rowsRoster(h, manager)

	// A different capability in manager.hello says nothing about the cached rows.
	back := rowsApp(h, true)
	hello, then := rowsHello(t, h, back, before.Stream, before.Seq)
	if len(old.out) != 0 || !slices.Equal(hello.Rows.Legacy, []string{proto.RowsTodo}) || len(hello.Rows.Sets) != 0 || len(then) != 0 {
		t.Fatalf("before replacement: existing socket got %d frames, resumed rows = %+v, replay = %q", len(old.out), hello.Rows, then)
	}
	put := func(raw string) assistantwire.RowsPutResult {
		t.Helper()
		out, err := busMethods[assistantwire.MethodRowsPut](h, t.Context(), h.busConnOf(manager.ID), json.RawMessage(raw))
		if err != nil {
			t.Fatal(err)
		}
		return out.(assistantwire.RowsPutResult)
	}
	put(`{"kind":"todo","full":true,"more":true,"rows":[{"id":"t0","row":{"v":2}}]}`)
	if len(old.out)+len(back.out) != 0 {
		t.Fatal("a partial upload restored cached rows")
	}
	// Even when the full set has the same digest, neither socket has seen it.
	out := put(`{"kind":"todo","full":true,"part":1}`)
	for _, c := range []*client{old, back} {
		checkRestoredTodos(t, c, manager.ID, out.Digest)
	}
}

func TestRowsForgetRevealsTheRemainingFullSet(t *testing.T) {
	h := newTestHub(t)
	window := busPresence{ID: "m-window", Role: bus.RoleManager, Capabilities: []string{assistantwire.CapabilityRows, assistantwire.CapabilityTodosRecent}}
	full := busPresence{ID: busAssistant, Role: bus.RoleManager, Capabilities: []string{assistantwire.CapabilityRows}}
	rowsRoster(h, window, full)
	if _, err := h.rowRelay().Put(window.ID, assistantwire.RowsPut{Kind: proto.RowsTodo, Full: true}); err != nil {
		t.Fatal(err)
	}
	out := putRows(t, h, assistantwire.RowsPut{Kind: proto.RowsTodo, Full: true, Rows: todoRows(`{"v":1}`)})
	c := rowsApp(h, true)
	hello, _ := rowsHello(t, h, c, "", 0)
	if !slices.Equal(hello.Rows.Legacy, []string{proto.RowsTodo}) || len(hello.Rows.Sets) != 0 {
		t.Fatalf("mixed hello: %+v", hello.Rows)
	}
	rowsRoster(h, full)
	h.rowsForget(window.ID)
	if len(c.out) == 0 {
		t.Fatal("no forget frame")
	}
	if off := rowsFrame(t, <-c.out); !off.Off || off.Scope != window.ID || off.Kind != proto.RowsTodo {
		t.Fatalf("forget: %+v", off)
	}
	checkRestoredTodos(t, c, full.ID, out.Digest)
}

func checkRestoredTodos(t *testing.T, c *client, owner, digest string) {
	t.Helper()
	if len(c.out) != 2 {
		t.Fatalf("got %d frames, want the legacy list and the full set's digest", len(c.out))
	}
	mode, ready := rowsFrame(t, <-c.out), rowsFrame(t, <-c.out)
	if mode.Legacy == nil || *mode.Legacy == nil || len(*mode.Legacy) != 0 || ready.EventSeq != mode.EventSeq+1 ||
		!ready.Ready || ready.Kind != proto.RowsTodo || ready.Scope != owner || ready.Digest != digest || digest == "" {
		t.Fatalf("restored rows: %+v %+v", mode, ready)
	}
}

func TestRowsRejectAReplacedWriterBeforeItCanOverwriteFullCoverage(t *testing.T) {
	h := newTestHub(t)
	manager := busPresence{ID: busAssistant, Role: bus.RoleManager, Capabilities: []string{assistantwire.CapabilityRows, assistantwire.CapabilityTodosRecent}}
	rowsRoster(h, manager)
	previous := h.busConnOf(manager.ID)
	put := func(c *busConn, raw string) error {
		_, err := busMethods[assistantwire.MethodRowsPut](h, t.Context(), c, json.RawMessage(raw))
		return err
	}
	const window = `{"kind":"todo","full":true,"rows":[{"id":"a","row":{}}]}`
	if err := put(previous, window); err != nil {
		t.Fatal(err)
	}
	manager.Capabilities = []string{assistantwire.CapabilityRows}
	rowsRoster(h, manager)
	if err := put(h.busConnOf(manager.ID), `{"kind":"todo","full":true,"rows":[{"id":"a","row":{}},{"id":"b","row":{}}]}`); err != nil {
		t.Fatal(err)
	}
	c := rowsApp(h, true)
	hello, _ := rowsHello(t, h, c, "", 0)
	// The earlier call passed busRequest's identity check before replacement.
	err := put(previous, window)
	page := h.rowRelay().Page(nil)
	if rpcCode(err) != bus.CodeStaleConnection || len(c.out) != 0 || len(page) != 1 || len(page[0].Rows) != 2 ||
		len(hello.Rows.Sets) != 1 || hello.Rows.Sets[0].Digest != page[0].Digest {
		t.Fatalf("late upload: %v, %d frames, sets %+v", err, len(c.out), page)
	}
}

func TestRowsUpgradeKeepsFullGetUntilTheSocketNegotiatesAWindow(t *testing.T) {
	h := newTestHub(t)
	manager := busPresence{ID: busAssistant, Role: bus.RoleManager}
	rowsRoster(h, manager)
	c := rowsApp(h, true)
	rowsHello(t, h, c, "", 0)
	manager.Capabilities = []string{assistantwire.CapabilityRows, assistantwire.CapabilityTodosRecent}
	rowsRoster(h, manager)
	if len(c.out) != 1 {
		t.Fatalf("got %d frames, want one legacy update", len(c.out))
	}
	if f := rowsFrame(t, <-c.out); f.Legacy == nil || !slices.Equal(*f.Legacy, []string{proto.RowsTodo}) {
		t.Fatalf("full GET interrupted by %+v, legacy %v", f, f.Legacy)
	}
}
