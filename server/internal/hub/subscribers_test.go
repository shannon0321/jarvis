package hub

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/hub/liveframes"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type deltaPush struct {
	MachineID string `json:"machine_id"`
	SessionID string `json:"session_id"`
	Text      string `json:"text"`
	Type      string `json:"type"`
}

// The typed live pushes encode to the same bytes as the map[string]any they replaced.
func TestLivePushesEncodeAsTheirMaps(t *testing.T) {
	ts := time.Date(2026, 11, 5, 14, 30, 0, 123456789, time.UTC)
	text := "a <b> & \"c\"\n\u2028 中文 ↓"
	live := &proto.SessionLive{Verb: "Frosting", ElapsedS: 12, TokensDown: 22800, Thinking: true, At: "2026-11-05T14:30:00Z"}
	cases := []struct {
		name  string
		typed any
		old   map[string]any
	}{
		{"delta", deltaPush{Type: "delta", MachineID: "m1", SessionID: "s1", Text: text},
			map[string]any{"type": "delta", "machine_id": "m1", "session_id": "s1", "text": text}},
		{"delta empty", deltaPush{Type: "delta"},
			map[string]any{"type": "delta", "machine_id": "", "session_id": "", "text": ""}},
		{"screen", screenPush{Type: "screen", MachineID: "m1", SessionID: "s1", Text: text, Status: "working", TS: ts},
			map[string]any{"type": "screen", "machine_id": "m1", "session_id": "s1", "text": text, "status": "working", "ts": ts}},
		{"live", livePush{Type: "live", MachineID: "m1", SessionID: "s1", Live: live},
			map[string]any{"type": "live", "machine_id": "m1", "session_id": "s1", "live": live}},
		{"live cleared", livePush{Type: "live", MachineID: "m1", SessionID: "s1"},
			map[string]any{"type": "live", "machine_id": "m1", "session_id": "s1", "live": (*proto.SessionLive)(nil)}},
	}
	for _, tc := range cases {
		got, err := json.Marshal(tc.typed)
		if err != nil {
			t.Fatal(err)
		}
		want, err := json.Marshal(tc.old)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s:\n got  %s\n want %s", tc.name, got, want)
		}
	}
}

// unencodable fails the test if anything tries to encode it.
type unencodable struct{ t *testing.T }

func (u unencodable) MarshalJSON() ([]byte, error) {
	u.t.Error("encoded a push nobody follows")
	return []byte("null"), nil
}

// A delta for a session no app follows queues nothing and is never encoded; one that an app follows reaches only it.
func TestDeltaToUnsubscribedSessionQueuesNothing(t *testing.T) {
	follower := &client{out: make(chan []byte, 4), subs: map[[2]string]bool{{"m1", "s1"}: true}}
	other := &client{out: make(chan []byte, 4), subs: map[[2]string]bool{{"m1", "s2"}: true}}
	idle := &client{out: make(chan []byte, 4)}
	h := &Hub{clients: map[*client]struct{}{follower: {}, other: {}, idle: {}}}

	h.toSubscribers("m1", "s3", unencodable{t})
	h.toSubscribers("m2", "s1", unencodable{t})
	h.toSubscribersWith("m1", "s1", proto.FeatureSessionLive, unencodable{t}) // nobody asked for live
	for _, c := range []*client{follower, other, idle} {
		if n := len(c.out); n != 0 {
			t.Fatalf("queued %d messages for an unfollowed session", n)
		}
	}

	h.toSubscribers("m1", "s1", deltaPush{Type: "delta", MachineID: "m1", SessionID: "s1", Text: "hi"})
	if got, want := string(<-follower.out), `{"machine_id":"m1","session_id":"s1","text":"hi","type":"delta"}`; got != want {
		t.Errorf("follower got %s, want %s", got, want)
	}
	if len(other.out)+len(idle.out) != 0 {
		t.Error("a delta reached an app that does not follow the session")
	}
}

// benchSubscribersHub is a hub with five connected apps, the first subscribed of them following m1/s1.
func benchSubscribersHub(tb testing.TB, subscribed int) *Hub {
	tb.Helper()
	h := &Hub{clients: map[*client]struct{}{}}
	for i := 0; i < 5; i++ {
		c := &client{out: make(chan []byte, 1), subs: map[[2]string]bool{}}
		if i < subscribed {
			c.subs[[2]string{"m1", "s1"}] = true
		}
		addTestClient(h, c)
	}
	return h
}

func BenchmarkToSubscribersDelta(b *testing.B) {
	for _, subscribed := range []int{0, 1} {
		b.Run(fmt.Sprintf("subscribed=%d", subscribed), func(b *testing.B) {
			h := benchSubscribersHub(b, subscribed)
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				h.toSubscribers("m1", "s1", deltaPush{Type: "delta", MachineID: "m1", SessionID: "s1", Text: "chunk of streamed text"})
			}
		})
	}
}

// A machine's session.delta reaches the session's follower as the delta push, in the bytes the apps parse, and
// nobody else.
func TestSessionDeltaEventGoesToTheFollower(t *testing.T) {
	h := benchSubscribersHub(t, 1)
	m := newMachine(h, MachineConfig{ID: "m1"})
	m.onEvent("session.delta", json.RawMessage(`{"session_id":"s1","text":"hi there"}`))
	var got []string
	for c := range h.clients {
		if len(c.out) > 0 {
			got = append(got, string(<-c.out))
		}
	}
	want := `{"machine_id":"m1","session_id":"s1","text":"hi there","type":"delta"}`
	if len(got) != 1 || got[0] != want {
		t.Errorf("pushed %q, want only %s", got, want)
	}
}

// BenchmarkSessionDeltaEvent drives a streamed text chunk through the machine's event entry point, so the encoding
// the delta path really uses is measured, not just toSubscribers.
func BenchmarkSessionDeltaEvent(b *testing.B) {
	params, err := json.Marshal(map[string]string{"session_id": "s1", "text": strings.Repeat("streamed text ", 40)})
	if err != nil {
		b.Fatal(err)
	}
	for _, subscribed := range []int{0, 1} {
		b.Run(fmt.Sprintf("subscribed=%d", subscribed), func(b *testing.B) {
			m := newMachine(benchSubscribersHub(b, subscribed), MachineConfig{ID: "m1"})
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				m.onEvent("session.delta", params)
			}
		})
	}
}

// A new subscription is followed by the session's live text as the same delta push the stream sends.
func TestSendLiveTextIsTheDeltaPush(t *testing.T) {
	h := &Hub{}
	c := &client{out: make(chan []byte, 1)}
	h.sendLiveText(c, "m1", "s1")
	if len(c.out) != 0 {
		t.Fatal("sent live text for a session generating nothing")
	}
	h.publishLiveText("m1", "s1", "so far")
	h.sendLiveText(c, "m1", "s1")
	if got, want := string(<-c.out), `{"machine_id":"m1","session_id":"s1","text":"so far","type":"delta"}`; got != want {
		t.Errorf("sent %s, want %s", got, want)
	}
}

// When a machine's live texts are forgotten (the node disconnected), each subscriber of those sessions
// gets an empty delta push to clear the streaming text, and other sessions/machines are not cleared.
func TestForgetLiveTextClearsSubscribers(t *testing.T) {
	follower1 := &client{out: make(chan []byte, 4), subs: map[[2]string]bool{{"m1", "s1"}: true}}
	followerOtherMachine := &client{out: make(chan []byte, 4), subs: map[[2]string]bool{{"m2", "s1"}: true}}
	followerOtherSession := &client{out: make(chan []byte, 4), subs: map[[2]string]bool{{"m1", "s2"}: true}}
	h := &Hub{
		clients: map[*client]struct{}{follower1: {}, followerOtherMachine: {}, followerOtherSession: {}},
		deltas: map[[2]string]proto.SessionTextDelta{
			{"m1", "s1"}: {Text: "in progress"},
			{"m2", "s1"}: {Text: "machine 2 in progress"},
			// m1/s2 has no active live text
		},
	}

	h.forgetLiveText("m1")

	// m1/s1 should have sent an empty delta to follower1
	if len(follower1.out) != 1 {
		t.Fatalf("expected 1 clear message for follower1, got %d", len(follower1.out))
	}
	want := `{"machine_id":"m1","session_id":"s1","text":"","type":"delta"}`
	if got := string(<-follower1.out); got != want {
		t.Errorf("follower1 got %s, want %s", got, want)
	}

	// m2/s1 is another machine, should not be forgotten or pushed
	if len(followerOtherMachine.out) != 0 {
		t.Fatalf("followerOtherMachine got unexpected message: %s", string(<-followerOtherMachine.out))
	}

	// m1/s2 had no delta in progress, should not receive anything
	if len(followerOtherSession.out) != 0 {
		t.Fatalf("followerOtherSession got unexpected message: %s", string(<-followerOtherSession.out))
	}

	// m1/s1 should be removed from h.deltas, m2/s1 should remain
	if _, ok := h.deltas[[2]string{"m1", "s1"}]; ok {
		t.Error("m1/s1 delta was not removed from h.deltas")
	}
	if text := h.deltas[[2]string{"m2", "s1"}].Text; text != "machine 2 in progress" {
		t.Errorf("m2/s1 delta changed: got %q, want %q", text, "machine 2 in progress")
	}
}

func TestGrowingLiveTextPaysOnlyForTheNewBytesOnAnOptedInSocket(t *testing.T) {
	key := [2]string{"m", "s"}
	legacy := &client{out: make(chan []byte, 1), subs: map[[2]string]bool{key: true}}
	patched := &client{out: make(chan []byte, 1), subs: map[[2]string]bool{key: true}, urlFeatures: map[string]bool{proto.FeatureSessionStream: true}}
	h := &Hub{clients: map[*client]struct{}{legacy: {}, patched: {}}}
	text, got := "", ""
	var fullBytes, patchBytes int
	for range 64 {
		text += strings.Repeat("a", 1024)
		h.publishLiveText(key[0], key[1], text)
		full, delta := <-legacy.out, <-patched.out
		fullBytes += len(full)
		patchBytes += len(delta)
		var patch proto.SessionTextPatch
		if json.Unmarshal(delta, &patch) != nil || patch.Offset != len(got) || patch.More {
			t.Fatal("invalid patch")
		}
		got += patch.Text
		if got != text {
			t.Fatal("incomplete live observation")
		}
	}
	t.Logf("64 updates of 1024 bytes, legacy=%d bytes, patched=%d bytes", fullBytes, patchBytes)
	if fullBytes < 20*patchBytes {
		t.Fatal("a growing reply repeated its old prefix")
	}
}

func TestToolInputDeltasNeverBecomeLiveText(t *testing.T) {
	h := &Hub{}
	m := newMachine(h, MachineConfig{ID: "m1"})
	m.onEvent("session.delta", json.RawMessage(`{"session_id":"s1","text":"I'll inspect the file."}`))
	m.onEvent("session.delta", json.RawMessage(`{"session_id":"s1","phase":"tool_input","text":"{\"command\":\"sed -n '1,20p'\""}`))
	c := &client{out: make(chan []byte, 1)}
	h.sendLiveText(c, "m1", "s1")
	if got := string(<-c.out); !strings.Contains(got, "inspect the file") {
		t.Fatalf("tool input replaced live answer: %s", got)
	}
}

func TestThinkingDeltaIsTypedForLiveAndReplaySubscribers(t *testing.T) {
	key := [2]string{"m", "s"}
	features := map[string]bool{proto.FeatureSessionStream: true, proto.FeatureSessionThinkingStream: true}
	current := &client{out: make(chan []byte, 4), subs: map[[2]string]bool{key: true}, urlFeatures: features}
	legacy := &client{out: make(chan []byte, 4), subs: map[[2]string]bool{key: true}, urlFeatures: map[string]bool{proto.FeatureSessionStream: true}}
	h := &Hub{clients: map[*client]struct{}{current: {}, legacy: {}}}
	m := newMachine(h, MachineConfig{ID: key[0]})
	m.onEvent("session.delta", json.RawMessage(`{"session_id":"s","phase":"thinking","text":"Reviewing","turn":5,"rev":1}`))
	replay := &client{out: make(chan []byte, 1), urlFeatures: features}
	h.sendLiveText(replay, key[0], key[1])
	for _, c := range []*client{current, replay} {
		var frame proto.SessionTextPatch
		if len(c.out) != 1 || json.Unmarshal(<-c.out, &frame) != nil ||
			frame.Text != "Reviewing" || frame.Phase != "thinking" || frame.Turn != 5 || frame.Rev != 1 {
			t.Fatalf("reasoning lost its phase or anchor: %+v", frame)
		}
	}
	if len(legacy.out) != 0 {
		t.Fatal("a legacy subscriber received reasoning as reply text")
	}
	m.onEvent("session.delta", json.RawMessage(`{"session_id":"s","phase":"answer","text":"Reviewing is done.","turn":5,"rev":2}`))
	for _, c := range []*client{current, legacy} {
		var frame proto.SessionTextPatch
		if len(c.out) != 1 || json.Unmarshal(<-c.out, &frame) != nil ||
			frame.Text != "Reviewing is done." || frame.Phase != "" || frame.Offset != 0 {
			t.Fatalf("answer reused a reasoning prefix: %+v", frame)
		}
	}
}

func (h *Hub) publishLiveText(machineID, sessionID, text string) {
	h.publishLiveDelta(machineID, proto.SessionTextDelta{SessionID: sessionID, Text: text})
}

func TestNewOwnerInputFencesRetainedAndDelayedLiveText(t *testing.T) {
	const machine, session = "fixture-device", "fixture-session"
	key := [2]string{machine, session}
	h := &Hub{}
	h.publishLiveDelta(machine, proto.SessionTextDelta{SessionID: session, Text: "previous", LiveAnchor: proto.LiveAnchor{Turn: 5, Rev: 7}})
	h.itemsToSubscribers(machine, session, []proto.Item{
		{Seq: 6, Role: "assistant", Kind: proto.KindText, Text: "previous"},
		{Seq: 7, Role: "user", Kind: proto.KindText},
	}, itemSpan{}, false)
	h.publishLiveDelta(machine, proto.SessionTextDelta{SessionID: session, Text: "delayed", LiveAnchor: proto.LiveAnchor{Turn: 5, Rev: 8}})
	if got := h.deltas[key]; got.Text != "" || got.Turn != 7 {
		t.Fatalf("old text survived input fence: %+v", got)
	}
	h.publishLiveDelta(machine, proto.SessionTextDelta{SessionID: session, Text: "current", LiveAnchor: proto.LiveAnchor{Turn: 7, Rev: 1}})
	if got := h.deltas[key].Text; got != "current" {
		t.Fatalf("new exchange failed to stream: %q", got)
	}
}

func TestNativeInputFenceUsesCanonicalSequenceFromSeparatePush(t *testing.T) {
	const machine, session = "fixture-device", "fixture-session"
	h := &Hub{}
	// The local runtime's fourth item is the file transcript's forty-first.
	h.itemsToSubscribers(machine, session, []proto.Item{{ID: "native-id#0", Seq: 41, Role: "user", Kind: proto.KindText}}, itemSpan{}, false)
	anchor := proto.LiveAnchor{Turn: 4, Rev: 1, NativeInputID: "native-id"}
	h.publishLiveDelta(machine, proto.SessionTextDelta{SessionID: session, Text: "previous", LiveAnchor: anchor})
	h.itemsToSubscribers(machine, session, []proto.Item{
		{Seq: 94, Role: "assistant", Kind: proto.KindText, Text: "previous"},
		{ID: "new-id#0", Seq: 95, Role: "user", Kind: proto.KindText},
	}, itemSpan{}, false)
	anchor.Rev++
	h.publishLiveDelta(machine, proto.SessionTextDelta{SessionID: session, Text: "delayed", LiveAnchor: anchor})
	if got := h.deltas[[2]string{machine, session}]; got.Text != "" || got.InputSeq != 41 {
		t.Fatalf("canonical input did not clear the old reply: %+v", got)
	}
}

func TestBacklogFencesRetainedReplyWhileTheNewTurnOnlyRunsTools(t *testing.T) {
	const machine, session = "fixture-device", "fixture-session"
	key := [2]string{machine, session}
	h := &Hub{liveBatches: make(liveframes.Batches)}
	previous := proto.LiveAnchor{Turn: 5, InputSeq: 5, Rev: 3}
	h.publishLiveDelta(machine, proto.SessionTextDelta{SessionID: session, Text: "Old answer\n\n```persona-view\n{}\n```", LiveAnchor: previous})
	queued := h.deltas[key]
	queued.Text += "\nLate suffix"
	queued.Rev++
	_, ticket := h.liveBatches.Offer(key, h.deltas[key], queued)
	h.retireBeforeInput(key, []proto.Item{
		{Seq: 5, Role: "user", Kind: proto.KindText},
		{Seq: 6, Role: "assistant", Kind: proto.KindText, Text: "Old answer"},
		{Seq: 6, Role: "assistant", Kind: proto.KindText, Text: "```persona-view\n{}\n```"},
		{Seq: 7, Role: "user", Kind: proto.KindText},
		{Seq: 8, Role: "assistant", Kind: proto.KindToolUse},
	}, nil)
	h.retireBeforeInput(key, []proto.Item{{Seq: 5, Role: "user", Kind: proto.KindText}}, nil)
	h.flushLiveDelta(key, ticket)
	previous.Rev++
	h.publishLiveDelta(machine, proto.SessionTextDelta{SessionID: session, Text: "Delayed old answer", LiveAnchor: previous})
	c := &client{out: make(chan []byte, 2), urlFeatures: map[string]bool{proto.FeatureSessionStream: true}}
	h.sendLiveText(c, machine, session)
	if len(c.out) != 0 || h.deltas[key].Text != "" {
		t.Fatal("the refreshed subscriber received the previous answer")
	}
	h.publishLiveDelta(machine, proto.SessionTextDelta{SessionID: session, Text: "Current answer", LiveAnchor: proto.LiveAnchor{Turn: 7, InputSeq: 7, Rev: 1}})
	h.sendLiveText(c, machine, session)
	if len(c.out) != 1 || !strings.Contains(string(<-c.out), "Current answer") {
		t.Fatal("the refreshed subscriber missed the current answer")
	}
}

func TestFollowUpInputKeepsThePriorLiveSuffixUntilNativeCloseout(t *testing.T) {
	const machine, session = "fixture-device", "fixture-session"
	key := [2]string{machine, session}
	h := &Hub{liveBatches: make(liveframes.Batches)}
	c := &client{out: make(chan []byte, 8), subs: map[[2]string]bool{key: true},
		urlFeatures: map[string]bool{proto.FeatureSessionStream: true}}
	h.clients = map[*client]struct{}{c: {}}
	h.publishLiveDelta(machine, proto.SessionTextDelta{SessionID: session, Text: "First reply, ",
		LiveAnchor: proto.LiveAnchor{Turn: 5, InputSeq: 5, Rev: 1}})
	<-c.out
	h.retireBeforeInput(key, []proto.Item{{Seq: 7, Role: "user", Kind: proto.KindText}}, []*client{c})
	if len(c.out) != 0 || h.deltas[key].Text != "First reply, " {
		t.Fatal("the follow-up input retired the prior live reply")
	}
	h.publishLiveDelta(machine, proto.SessionTextDelta{SessionID: session, Text: "First reply, with its final words.",
		LiveAnchor: proto.LiveAnchor{Turn: 5, InputSeq: 5, Rev: 2}})
	h.publishLiveDelta(machine, proto.SessionTextDelta{SessionID: session, LiveAnchor: proto.LiveAnchor{Turn: 5, InputSeq: 5, Rev: 3}})
	if len(c.out) != 2 {
		t.Fatalf("expected suffix then closeout, got %d frames", len(c.out))
	}
	if got := string(<-c.out); !strings.Contains(got, "with its final words.") {
		t.Fatalf("native closeout dropped the coalesced suffix: %s", got)
	}
	<-c.out
	h.publishLiveDelta(machine, proto.SessionTextDelta{SessionID: session, Text: "Full follow-up reply.",
		LiveAnchor: proto.LiveAnchor{Turn: 7, InputSeq: 7, Rev: 1}})
	if got := h.deltas[key].Text; got != "Full follow-up reply." {
		t.Fatalf("new reply = %q", got)
	}
}

func TestReplayedTerminalPublicationReachesSubscriberOnce(t *testing.T) {
	key := [2]string{"machine", "session"}
	c := &client{out: make(chan []byte, 5), subs: map[[2]string]bool{key: true}, urlFeatures: map[string]bool{proto.FeatureSessionTurns: true}}
	h := &Hub{clients: map[*client]struct{}{c: {}}}
	relay := func(native string, epoch int64) {
		m := newMachine(h, MachineConfig{ID: key[0]})
		m.info = proto.NodeInfo{Protocol: 1, Capabilities: []string{nodeproto.SessionTurns}}
		frame := proto.TurnPublication{Epoch: epoch, TerminalTurn: proto.TerminalTurn{TurnBoundary: proto.TurnBoundary{SessionID: key[1], Turn: 1}, Cursor: 1, NativeID: native}}
		raw, err := json.Marshal(frame)
		if err != nil {
			t.Fatal(err)
		}
		m.onEvent(proto.EventTurnEnded, raw)
	}
	relay("first", 1)
	relay("first", 1) // Manager restarted before marking the publication.
	if len(c.out) != 1 {
		t.Fatalf("duplicate terminal deliveries: %d", len(c.out))
	}
	relay("next", 1) // history restored at the same cursor
	relay("next", 2)
	if len(c.out) != 3 {
		t.Fatalf("suppressed distinct native identity or epoch: %d", len(c.out))
	}
}
