package node

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func (f *fakeRuntime) drivenSessions() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.driven)
}

func TestInterruptRoutesOnlyControlAndPublishesIdle(t *testing.T) {
	for _, agent := range []string{"claude", "codex", "agy"} {
		t.Run(agent, func(t *testing.T) {
			n, hub := runtimeNode(t)
			const id = "01a1b2c3-0000-7000-8000-000000000004"
			r := dialRuntime(t, n, map[string]any{"runtime": agent + "-fixture", "agent": agent,
				"caps": map[string]any{"send": true, "interrupt": true}})
			publish := func(status string) {
				t.Helper()
				err := r.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{{"session_id": id, "status": status}}})
				if err != nil {
					t.Error(err)
				}
			}
			r.answer = func(method string, _ json.RawMessage) (any, error) {
				if method == "session.interrupt" {
					publish(proto.StatusIdle)
				}
				return map[string]bool{"settled": true}, nil
			}
			awaitStatus := func(status string) {
				t.Helper()
				waitFor(t, status, func() bool {
					return slices.ContainsFunc(hub.lastList(), func(row proto.Session) bool {
						return row.SessionID == id && row.Status == status
					})
				})
			}
			publish(proto.StatusWorking)
			awaitStatus(proto.StatusWorking)
			if _, err := nodeCall(t, n, "session.interrupt", map[string]any{"session_id": id}); err != nil {
				t.Fatal(err)
			}
			awaitStatus(proto.StatusIdle)
			calls := r.got("session.interrupt")
			if len(calls) != 1 || string(calls[0]) != `{"session_id":"`+id+`"}` || len(r.got("session.send")) != 0 || len(r.got("session.start")) != 0 {
				t.Fatalf("interrupt=%s, sends=%s, starts=%s", calls, r.got("session.send"), r.got("session.start"))
			}
		})
	}
}

// The hub starts a session through pi's companion, which starts it in pi-web: the runtime inside pi-web, already
// running it, is told the hub drove it (runtime.driven), so its questions go to the phone first (#8097). The starter
// is not told; a later list does not tell it again.
func TestRuntimeDrivenToldToTheRuntimeAlreadyRunningIt(t *testing.T) {
	n, _ := runtimeNode(t)
	const id = "01a1b2c3-0000-7000-8000-000000000001"
	web := dialRuntime(t, n, map[string]any{"runtime": "pi-web", "agent": "pi", "caps": map[string]any{"send": true}})
	files := dialRuntime(t, n, map[string]any{"runtime": "pi-files", "agent": "pi", "launcher": "pi-web", "caps": map[string]any{"start": true, "send": true}})
	files.answer = func(method string, params json.RawMessage) (any, error) {
		if method == "session.start" {
			_ = web.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{{"session_id": id, "status": "working"}}})
			waitFor(t, "listed by pi-web", func() bool { return n.runtimes.ownerOf(id) != nil })
			return map[string]any{"session": map[string]any{"session_id": id, "cwd": "/w", "status": "offline"}}, nil
		}
		return map[string]any{"ok": true}, nil
	}
	if _, err := nodeCall(t, n, "session.start", map[string]any{"cwd": "/w", "launcher": "pi-web", "async": true}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "pi-web told", func() bool { return len(web.drivenSessions()) == 1 })
	if got := web.drivenSessions(); got[0] != id {
		t.Fatalf("told %v", got)
	}
	_ = web.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{{"session_id": id, "status": "idle"}}})
	_ = web.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{{"session_id": id, "status": "working"}}})
	if _, err := nodeCall(t, n, "session.send", map[string]any{"session_id": id, "text": "x"}); err != nil { // after the lists above
		t.Fatal(err)
	}
	if got := web.drivenSessions(); len(got) != 1 {
		t.Fatalf("told again: %v", got)
	}
	if got := files.drivenSessions(); len(got) != 0 {
		t.Fatalf("the starter was told: %v", got)
	}
}

// When pi-web lists the session only after the start answered, its list is when it is told.
func TestRuntimeDrivenToldWhenTheRunningRuntimeListsItLater(t *testing.T) {
	n, _ := runtimeNode(t)
	const id = "01a1b2c3-0000-7000-8000-000000000002"
	web := dialRuntime(t, n, map[string]any{"runtime": "pi-web", "agent": "pi", "caps": map[string]any{"send": true}})
	files := dialRuntime(t, n, map[string]any{"runtime": "pi-files", "agent": "pi", "launcher": "pi-web", "caps": map[string]any{"start": true, "send": true}})
	files.answer = func(method string, params json.RawMessage) (any, error) {
		if method == "session.start" {
			return map[string]any{"session": map[string]any{"session_id": id, "cwd": "/w", "status": "offline"}}, nil
		}
		return map[string]any{"ok": true}, nil
	}
	if _, err := nodeCall(t, n, "session.start", map[string]any{"cwd": "/w", "launcher": "pi-web", "async": true}); err != nil {
		t.Fatal(err)
	}
	if got := web.drivenSessions(); len(got) != 0 {
		t.Fatalf("told before it ran it: %v", got)
	}
	_ = web.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{{"session_id": id, "status": "working"}}})
	waitFor(t, "pi-web told", func() bool { return slices.Equal(web.drivenSessions(), []string{id}) })
}

// A runtime's session.send that its sender may repeat under one once_id goes once too, without a client_msg_id
// (bound_todo's Inbox sends).
func TestRuntimeSessionSendHonoursOnceID(t *testing.T) {
	n, _ := runtimeNode(t)
	const id = "01a1b2c3-0000-7000-8000-000000000004"
	web := dialRuntime(t, n, map[string]any{"runtime": "pi-web", "agent": "pi", "caps": map[string]any{"send": true}})
	web.answer = func(string, json.RawMessage) (any, error) { return map[string]any{"ok": true}, nil }
	_ = web.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{{"session_id": id, "status": "idle"}}})
	waitFor(t, "listed", func() bool { return n.runtimes.ownerOf(id) != nil })
	for _, once := range []string{"inbox-run-1", "inbox-run-1", "inbox-run-2"} {
		if _, err := nodeCall(t, n, "session.send", map[string]any{"session_id": id, "text": "new review comment", "once_id": once}); err != nil {
			t.Fatalf("send %s: %v", once, err)
		}
	}
	if got := web.got("session.send"); len(got) != 2 {
		t.Fatalf("the runtime got %d sends, want 2: %s", len(got), got)
	}
}

// A runtime's send that only queued behind the running turn, and an interrupt it saw through to the end, say so
// through the node: the manager tells "queued" and "stopped" apart from plain success (#8097).
func TestRuntimeSendQueuedAndInterruptSettledPassThrough(t *testing.T) {
	n, _ := runtimeNode(t)
	const id = "01a1b2c3-0000-7000-8000-000000000003"
	web := dialRuntime(t, n, map[string]any{"runtime": "pi-web", "agent": "pi", "caps": map[string]any{"send": true, "interrupt": true, "interrupt_queue": true}})
	queued, settled := false, false
	web.answer = func(method string, params json.RawMessage) (any, error) {
		switch method {
		case "session.send":
			return map[string]any{"ok": true, "queued": queued}, nil
		case "session.interrupt":
			var request struct {
				Clear bool `json:"cancel_queued"`
			}
			if json.Unmarshal(params, &request) == nil && request.Clear {
				return map[string]any{"settled": true, "cancelled_queued": 2, "private": "hidden"}, nil
			}
			return map[string]any{"ok": true, "settled": settled}, nil
		}
		return map[string]any{"ok": true}, nil
	}
	_ = web.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{{"session_id": id, "status": "working"}}})
	waitFor(t, "listed", func() bool { return n.runtimes.ownerOf(id) != nil })
	result := func(method string, params map[string]any) map[string]any {
		t.Helper()
		raw, err := nodeCall(t, n, method, params)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		return m
	}
	if m := result("session.send", map[string]any{"session_id": id, "text": "a", "client_msg_id": "q-1"}); m["queued"] != nil {
		t.Fatalf("delivered send: %v", m)
	}
	queued = true
	if m := result("session.send", map[string]any{"session_id": id, "text": "b", "client_msg_id": "q-2"}); m["queued"] != true || m["ok"] != true {
		t.Fatalf("queued send: %v", m)
	}
	if m := result("session.interrupt", map[string]any{"session_id": id}); m["settled"] != nil || m["ok"] != true {
		t.Fatalf("unconfirmed stop: %v", m)
	}
	settled = true
	if m := result("session.interrupt", map[string]any{"session_id": id}); m["settled"] != true {
		t.Fatalf("settled stop: %v", m)
	}
	n.deferredInputs.Schedule(t.Context(), id, func(ctx context.Context) { <-ctx.Done() })
	if m := result("session.interrupt", map[string]any{"session_id": id, "cancel_queued": true}); m["cancelled_queued"] != float64(3) || m["private"] != nil {
		t.Fatalf("queue stop: %v", m)
	}
}
