package node

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// From a launcher to the owner's next message, over the node's own connection. The old main conversation is put away
// and the first message of the next one goes to a launcher that cannot run it. When no Agent was given the message, the
// node says so and the owner starts on another launcher, with what the old conversation left. When one may have it,
// nothing is sent again.
func TestAMainChatStartsOnAnotherLauncherOnlyWhenTheFirstWasGivenNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		start, send func(*fakeRuntime) error // how the first launcher fails (nil: it does not)
		delivered   string
	}{
		"it cannot start, in words alone": {
			start:     func(*fakeRuntime) error { return errors.New("the program did not start") },
			delivered: deliveredNone,
		},
		"it cannot start, with a code of its own": {
			start: func(*fakeRuntime) error {
				return &rpc.Error{Code: "start_timeout", Message: "no answer", Data: json.RawMessage(`{"seconds":30}`)}
			},
			delivered: deliveredNone,
		},
		"it ended with the message in its hands": {
			send: func(r *fakeRuntime) error {
				r.peer.Close(errors.New("the runtime ended"))
				return r.conn.Close()
			},
			delivered: deliveredUnknown,
		},
	} {
		t.Run(name, func(t *testing.T) {
			n, hub := runtimeNode(t)
			n.machineID = "box"
			assistantHub(hub)
			runs := func(launcher string, fail func(method string, r *fakeRuntime) (error, bool)) *fakeRuntime {
				hello := assistantRuntimeHello()
				hello["runtime"], hello["name"], hello["launcher"] = launcher, launcher, launcher
				r := dialRuntime(t, n, hello)
				r.mu.Lock()
				defer r.mu.Unlock()
				r.answer = func(method string, _ json.RawMessage) (any, error) {
					if err, failed := fail(method, r); failed {
						return nil, err
					}
					if method == "session.start" {
						return map[string]any{"session": map[string]any{"session_id": launcher + "-session", "cwd": filepath.Join(n.home, ".persona", "assistant"), "status": "idle"}}, nil
					}
					return map[string]any{"ok": true}, nil
				}
				return r
			}
			never := func(string, *fakeRuntime) (error, bool) { return nil, false }
			old := runs("old", never)
			broken := runs("broken", func(method string, r *fakeRuntime) (error, bool) {
				switch {
				case method == "session.start" && tc.start != nil:
					return tc.start(r), true
				case method == "session.send" && tc.send != nil:
					return tc.send(r), true
				}
				return nil, false
			})
			works := runs("works", never)

			service := assistant.New(assistant.Options{Hub: schedulePromptHub{node: n, wire: hub.nodePeer}})
			post := func(route, body string) (int, map[string]any) {
				t.Helper()
				rec := httptest.NewRecorder()
				service.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/assistant/"+route, strings.NewReader(body)).WithContext(t.Context()))
				var out map[string]any
				_ = json.Unmarshal(rec.Body.Bytes(), &out)
				return rec.Code, out
			}
			start := func(launcher, text string) (int, map[string]any) {
				t.Helper()
				return post("conversations", `{"main":true,"launcher":"`+launcher+`","prompt":"`+text+`"}`)
			}
			if code, out := start("old", "Earlier work"); code != http.StatusOK {
				t.Fatalf("the main conversation before: %d %v", code, out)
			}
			_ = old.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{
				{"session_id": "old-session", "cwd": filepath.Join(n.home, ".persona", "assistant"), "started_by_persona": true, "status": proto.StatusIdle}}})
			waitFor(t, "the main conversation at rest", func() bool {
				row, _, ok := n.runtimes.rowOf("old-session")
				return ok && row.Status == proto.StatusIdle
			})
			if code, out := post("main/new", `{"carry":"summary","expect":"old-session"}`); code != http.StatusOK {
				t.Fatalf("put it away: %d %v", code, out)
			}

			code, out := start("broken", "Next question")
			if code < 400 || out["delivered"] != tc.delivered {
				t.Fatalf("the launcher that failed: %d %v, want delivered %q", code, out, tc.delivered)
			}
			asked := len(broken.got("session.send"))
			if (asked == 0) != (tc.delivered == deliveredNone) {
				t.Fatalf("the launcher that failed was given %d messages, reported as delivered %q", asked, tc.delivered)
			}

			code, out = start("works", "Next question")
			sent := works.got("session.send")
			if tc.delivered == deliveredUnknown {
				if code != http.StatusConflict || out["code"] != "delivery_unknown" || len(sent) != 0 || len(broken.got("session.send")) != asked {
					t.Fatalf("a message that may have arrived went again: %d %v, %d sent", code, out, len(sent))
				}
				// Only the owner ends that, by dropping what the old conversation left: the next start carries none of it.
				if code, out = post("main/clear", `{}`); code != http.StatusOK {
					t.Fatalf("drop the old context: %d %v", code, out)
				}
				if code, out = start("works", "Something else"); code != http.StatusOK {
					t.Fatalf("a start after that: %d %v", code, out)
				}
				if sent = works.got("session.send"); len(sent) != 1 || strings.Contains(string(sent[0]), "old-session") || strings.Contains(string(sent[0]), "Next question") {
					t.Fatalf("it repeated something: %s", sent)
				}
				return
			}
			if code != http.StatusOK || len(sent) != 1 || len(broken.got("session.start")) != 1 {
				t.Fatalf("the other launcher: %d %v, %d sent, the first asked to start %d times", code, out, len(sent), len(broken.got("session.start")))
			}
			if session, _ := out["session"].(map[string]any); session["session_id"] != "works-session" || session["launcher"] != "works" {
				t.Fatalf("the main conversation runs on %v", out["session"])
			}
			var message struct {
				Text string `json:"text"`
			}
			if err := json.Unmarshal(sent[0], &message); err != nil || !strings.Contains(message.Text, "Next question") || !strings.Contains(message.Text, "old-session") {
				t.Fatalf("the message lost its words or what the old conversation left (%v): %q", err, message.Text)
			}
		})
	}
}

// A send refused before any Agent has the message says so, whatever it was refused with: its caller, on another
// machine, takes silence for an answer that was lost. A failure's own code, details and identity stay.
func TestASendThatGaveNoAgentItsMessageSaysSo(t *testing.T) {
	bare := errors.New("cannot read the launcher")
	for name, tc := range map[string]struct {
		err       error
		code      string
		delivered string
		detail    string
	}{
		"in words alone":        {err: bare, delivered: deliveredNone},
		"coded, saying nothing": {err: &rpc.Error{Code: "start_timeout", Message: "no answer", Data: json.RawMessage(`{"reason":"30"}`)}, code: "start_timeout", delivered: deliveredNone, detail: "30"},
		"with null for data":    {err: &rpc.Error{Code: "start_timeout", Message: "no answer", Data: json.RawMessage("null")}, code: "start_timeout", delivered: deliveredNone},
		"a typed refusal":       {err: contextpolicy.Refuse(contextpolicy.StaleBinding), code: contextpolicy.StaleBinding, delivered: deliveredNone},
		"it says so itself":     {err: refusal("busy", "at work", nil), code: "busy", delivered: deliveredNone},
		"it may have arrived":   {err: uncertain(bare), delivered: deliveredUnknown},
	} {
		t.Run(name, func(t *testing.T) {
			got := undelivered(tc.err)
			wire := rpc.ErrorFrom(got)
			if wire == nil || wire.Code != tc.code || deliveredOf(wire) != tc.delivered || wire.Message != tc.err.Error() {
				t.Fatalf("on the wire: %+v", wire)
			}
			var data struct {
				Reason string `json:"reason"`
			}
			if _ = json.Unmarshal(wire.Data, &data); data.Reason != tc.detail {
				t.Fatalf("its details: %s", wire.Data)
			}
			if !errors.Is(got, tc.err) || got.Error() != tc.err.Error() {
				t.Fatalf("no longer the failure it was: %v", got)
			}
		})
	}
	if undelivered(nil) != nil {
		t.Fatal("a send that worked became a failure")
	}
	// The path itself, where nothing is spawned: the launcher's name is refused.
	n := codexTestNode(t)
	_, err := nodeCall(t, n, "assistant.send", map[string]any{"launcher": "no such launcher", "cwd": t.TempDir(), "text": "hello"})
	if wire := rpc.ErrorFrom(err); wire == nil || deliveredOf(wire) != deliveredNone {
		t.Fatalf("a refused launcher name: %v", err)
	}
}
