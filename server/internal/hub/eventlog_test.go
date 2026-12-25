package hub

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestStampEventOwnsTheKey(t *testing.T) {
	for _, in := range []string{
		`{"event_seq":999999,"type":"task_plan"}`,
		`{"a":1,"event_seq":3,"type":"todos"}`,
		`{"event_seq":1,"event_seq":2,"type":"todos"}`,
		`{"event_seq":"x"}`,
		`{"\u0065vent_seq":1,"n":1.50,"big":12345678901234567890}`,
		`{"event_seq":1,"note":"<b>&</b>","type":"inbox"}`,
		`{"event_seq":1,"note":"\u003cb\u003e","type":"hook_event"}`,
		`{"type":"inbox","item":{"event_seq":5}}`,
		`{"z":1,"type":"todos","list":["event_seq"]}`,
		`{"type": "todos", "note": "event_seq"}`,
		`{"Event_seq":1,"type":"todos"}`,
	} {
		event, err := decodeEvent([]byte(in))
		if err != nil {
			t.Fatal(err)
		}
		got := stampEvent(event, 7)
		if seqs := topLevel(t, got, "event_seq"); len(seqs) != 1 || seqs[0] != "7" || !bytes.HasPrefix(got, []byte(`{"event_seq":7`)) {
			t.Fatalf("wrong cursor: %s", got)
		}
		after, err := decodeEvent(got)
		delete(event, "event_seq")
		delete(after, "event_seq")
		if err != nil || !reflect.DeepEqual(event, after) {
			t.Fatalf("event changed: %s => %s", in, got)
		}
	}
}

// What the log keeps for a resuming app is what the apps got: the sender's event_seq taken out there too.
func TestEventLogKeepsTheStampedBody(t *testing.T) {
	l := newEventLog()
	now := time.Now()
	l.add(map[string]any{"type": "todos"}, false, now)
	sent := l.add(map[string]any{"event_seq": 999999, "type": "task_plan"}, false, now)
	if want := `{"event_seq":2,"type":"task_plan"}`; string(sent) != want {
		t.Fatalf("sent %s, want %s", sent, want)
	}
	missed, ok := l.since(l.stream, 1)
	if !ok || len(missed) != 1 || missed[0].Seq != 2 || !bytes.Equal(missed[0].Body, sent) {
		t.Fatalf("replay after 1: %v %v, want %s", missed, ok, sent)
	}
	if l.bytes != len(`{"event_seq":1,"type":"todos"}`)+len(sent) {
		t.Fatalf("bytes = %d", l.bytes)
	}
}

// A manager's ws.broadcast with its own top-level event_seq reaches the apps with the key once, the hub's number, and
// a resuming app is replayed that same body.
func TestBusBroadcastCarriesOnlyTheHubsEventSeq(t *testing.T) {
	h, srv, _ := newBusHub(t)
	app := wsApp(t, h)
	r := helloAssistant(t, h, srv, echoService)
	msg := json.RawMessage(`{"event_seq":999999,"plan":{"event_seq":5,"id":"p1"},"type":"task_plan"}`)
	if err := r.peer.Notify("ws.broadcast", map[string]any{"message": msg}); err != nil {
		t.Fatal(err)
	}
	raw := nextTyped(t, app, "task_plan")
	if !jsonEqual(withoutSeq(raw), withoutSeq(msg)) {
		t.Fatalf("the apps got %s, want %s (with the hub's event_seq)", raw, msg)
	}
	h.mu.Lock()
	stream := h.events.stream
	var logged *loggedEvent
	for i := range h.events.events {
		if bytes.Equal(h.events.events[i].Body, raw) {
			logged = &h.events.events[i]
		}
	}
	h.mu.Unlock()
	if logged == nil {
		t.Fatalf("the log does not hold what the apps got: %s", raw)
	}
	if seqs := topLevel(t, raw, "event_seq"); len(seqs) != 1 || seqs[0] != strconv.FormatInt(logged.Seq, 10) {
		t.Fatalf("the apps got %s: event_seq %v, want only the hub's %d", raw, seqs, logged.Seq)
	}

	resumed := &client{out: make(chan []byte, 512)}
	h.mu.Lock()
	h.helloLocked(resumed, map[string]any{"type": "hello"}, stream, logged.Seq-1, true)
	h.mu.Unlock()
	var hello map[string]any
	if err := json.Unmarshal(<-resumed.out, &hello); err != nil || hello["resumed"] != true {
		t.Fatalf("hello: %v %v", hello, err)
	}
	if replayed := nextTyped(t, resumed, "task_plan"); !bytes.Equal(replayed, raw) {
		t.Fatalf("replayed %s, the apps got %s", replayed, raw)
	}
}

// nextTyped is the next message of type typ c gets, skipping others.
func nextTyped(t *testing.T, c *client, typ string) []byte {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case b := <-c.out:
			var head struct {
				Type string `json:"type"`
			}
			if json.Unmarshal(b, &head) == nil && head.Type == typ {
				return b
			}
		case <-deadline:
			t.Fatalf("no %s within 5s", typ)
		}
	}
}

// topLevel is every value key has at the top level of the JSON object b, as written and in order: a key sent twice is
// there twice (a map would keep one).
func topLevel(t *testing.T, b []byte, key string) []string {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(b))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		t.Fatalf("not a JSON object: %s", b)
	}
	var out []string
	for dec.More() {
		k, err := dec.Token()
		if err != nil {
			t.Fatalf("%s: %v", b, err)
		}
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			t.Fatalf("%s: %v", b, err)
		}
		if k == key {
			out = append(out, string(v))
		}
	}
	return out
}

func TestExtensionPayloadIsOpaqueAcrossClientContracts(t *testing.T) {
	legacy, v1 := &client{out: make(chan []byte, 1)}, &client{out: make(chan []byte, 1)}
	v1.canonicalContracts.Store(true)
	h := &Hub{clients: map[*client]struct{}{legacy: {}, v1: {}}, events: newEventLog()}
	const raw = `{"type":"extension_ui","\u0065vent_seq":51,"tool_name":"persona_settings","data":{"type":"look","id":"persona-visor","text":"<persona-file/>","target_kind":"persona","event_seq":8,"url":"persona://x","big":9007199254740993}}`
	if err := h.relayBroadcastFrom(assistantwire.AssistantID, json.RawMessage(raw+" {}")); err == nil || h.events.seq != 0 {
		t.Fatal("trailing value admitted")
	}
	if err := h.relayBroadcastFrom(assistantwire.AssistantID, json.RawMessage(raw)); err != nil {
		t.Fatal(err)
	}
	want, _ := decodeEvent([]byte(raw))
	want["event_seq"] = json.Number("1")
	for c := range h.clients {
		if len(c.out) != 1 {
			t.Fatal("missing broadcast")
		}
		live := <-c.out
		got, err := decodeEvent(live)
		if err != nil || !reflect.DeepEqual(got, want) || !bytes.Equal(live, h.events.events[0].forClient(c)) {
			t.Fatalf("extension changed: %s", live)
		}
	}
}

func TestOwnedAliasesOnBroadcastAndReplay(t *testing.T) {
	const input = `{"url":"persona://x","tool_name":"persona_settings"}`
	ix := proto.Interaction{ToolName: "persona_settings", ToolInput: json.RawMessage(input)}
	for _, canonical := range []bool{false, true} {
		c := &client{out: make(chan []byte, 2), urlFeatures: map[string]bool{compat.Feature: canonical}}
		h := &Hub{clients: map[*client]struct{}{c: {}}}
		h.broadcast(map[string]any{"type": "interaction", "interaction": ix})
		h.broadcast(map[string]any{"type": "look", "id": "persona-visor", "effective": "persona-custom"})
		tool, id := compat.SettingsTool, "jarvis"
		if canonical {
			tool, id = ix.ToolName, "persona-visor"
		}
		if len(c.out) != 2 {
			t.Fatal("broadcast missing")
		}
		for i, e := range h.events.events {
			for _, body := range [][]byte{<-c.out, e.forClient(c)} {
				var msg struct {
					Interaction   proto.Interaction
					ID, Effective string
				}
				if err := json.Unmarshal(body, &msg); err != nil {
					t.Fatal(err)
				}
				if i == 0 && (msg.Interaction.ToolName != tool || string(msg.Interaction.ToolInput) != input) || i == 1 && (msg.ID != id || msg.Effective != "persona-custom") {
					t.Fatalf("bad projection: %s", body)
				}
			}
		}
	}
}

func TestReplayViewsPreserveFutureFields(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{`{"type":"look","event_seq":7,"\u0069d":"persona-visor","effective":"persona-\u0070ixel","ID":"persona-visor","future":{"id":"persona-visor","n":9007199254740993}}`,
			`{"type":"look","event_seq":7,"id":"jarvis","effective":"jarvis-pixel","ID":"persona-visor","future":{"id":"persona-visor","n":9007199254740993}}`},
		{`{"type":"interaction","event_seq":7,"interaction":{"tool_\u006eame":"persona_settings","Tool_Name":"custom","future":{"tool_name":"persona_settings","n":1.50}},"x":true}`,
			`{"type":"interaction","event_seq":7,"interaction":{"tool_name":"` + compat.SettingsTool + `","Tool_Name":"custom","future":{"tool_name":"persona_settings","n":1.50}},"x":true}`},
	} {
		e := loggedEvent{Seq: 7, Body: []byte(tc.body)}
		got, err := decodeEvent(e.forClient(&client{}))
		want, wantErr := decodeEvent([]byte(tc.want))
		if err != nil || wantErr != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("legacy replay: got %v, want %v (%v, %v)", got, want, err, wantErr)
		}
		c := &client{urlFeatures: map[string]bool{compat.Feature: true}}
		if string(e.forClient(c)) != tc.body {
			t.Fatal("canonical replay changed")
		}
	}
}
