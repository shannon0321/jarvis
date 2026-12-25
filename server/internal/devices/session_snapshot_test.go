package devices

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func TestLegacyNodeForkAdvertisementIsIgnored(t *testing.T) {
	peer := new(rpc.Peer)
	m := &Machine{cfg: MachineConfig{ID: "computer"}, peer: peer, info: proto.NodeInfo{Protocol: nodeproto.Version, Capabilities: slices.Clone(nodeproto.Required)}}
	caps := &proto.SessionCapabilities{Fork: true, Harness: &proto.HarnessCapabilities{SupportsFork: true}}
	row := proto.Session{SessionID: "agent", CanFork: true, Capabilities: caps}
	m.setInitialSessions(peer, m.sessionsRevision(), []proto.Session{row})
	assertDisabled := func(got proto.Session) {
		t.Helper()
		if got.CanFork || got.Capabilities.Fork || got.Capabilities.Harness.SupportsFork {
			t.Fatalf("legacy fork capability was exposed: %+v", got.Capabilities)
		}
	}
	assertDisabled(m.sessionList()[0])
	list := []proto.Session{row}
	if !m.setSessions(list) {
		t.Fatal("legacy event needs its fork fields removed")
	}
	var event struct{ Sessions []proto.Session }
	params, err := json.Marshal(map[string]any{"sessions": []proto.Session{row}})
	if err != nil {
		t.Fatal(err)
	}
	filtered, err := sessionForkEvent(params, m.cfg.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(filtered, &event); err != nil {
		t.Fatal(err)
	}
	assertDisabled(event.Sessions[0])
	if !caps.Fork || !caps.Harness.SupportsFork {
		t.Fatal("original capability descriptor mutated")
	}
	var refusal *rpc.Error
	if err := m.callOnce(t.Context(), nodeproto.MethodSessionFork, nil, nil, nil); !errors.As(err, &refusal) || refusal.Code != proto.CodeNodeOutdated {
		t.Fatalf("legacy fork refusal: %v", err)
	}
	m.info.Capabilities = append(m.info.Capabilities, nodeproto.SessionFork)
	if m.setSessions([]proto.Session{row}) {
		t.Fatal("upgraded node's event should pass through byte for byte")
	}
	if got := m.sessionList()[0]; !got.CanFork || !got.Capabilities.Fork || !got.Capabilities.Harness.SupportsFork {
		t.Fatalf("upgraded node lost advertised fork: %+v", got.Capabilities)
	}
}

func TestLegacyForkFilterPreservesUnrelatedSessionFields(t *testing.T) {
	t.Parallel()
	d := New(Options{Hub: &fakeHost{}, Store: newMemStore()})
	var sent json.RawMessage
	d.opts.OnEvent = func(_, _ string, params json.RawMessage) bool {
		sent = params
		return true
	}
	m := newMachine(d, MachineConfig{ID: "machine"})
	m.onEvent("sessions.changed", json.RawMessage(`{"extra":true,"sessions":[
		{"session_id":"first","can_fork":true,"machine_id":"other","future":9007199254740993,
		 "capabilities":{"fork":true,"future":"keep","harness":{"supports_fork":true,"future":{"fork":true}}}},
		{"session_id":"second","future":[null,false]}
	]}`))
	var event struct {
		Extra    bool
		Sessions []struct {
			Machine      string `json:"machine_id"`
			CanFork      bool   `json:"can_fork"`
			Future       json.RawMessage
			Capabilities struct {
				Fork    bool
				Future  string
				Harness struct {
					SupportsFork bool `json:"supports_fork"`
					Future       struct{ Fork bool }
				}
			}
		}
	}
	if err := json.Unmarshal(sent, &event); err != nil || !event.Extra || len(event.Sessions) != 2 {
		t.Fatalf("forwarded event = %s (%v)", sent, err)
	}
	first, second := event.Sessions[0], event.Sessions[1]
	caps := first.Capabilities
	if first.Machine != "machine" || first.CanFork || caps.Fork || caps.Harness.SupportsFork ||
		string(first.Future) != "9007199254740993" || caps.Future != "keep" || !caps.Harness.Future.Fork ||
		string(second.Future) != "[null,false]" {
		t.Fatalf("forwarded sessions = %s", sent)
	}
}

func TestReconnectSnapshotCannotOverwriteLiveSessions(t *testing.T) {
	for _, status := range []string{proto.StatusWorking, proto.StatusDone} {
		t.Run(status, func(t *testing.T) {
			peer := new(rpc.Peer)
			m := &Machine{cfg: MachineConfig{ID: "computer"}, peer: peer}
			revision := m.sessionsRevision()
			m.setSessions([]proto.Session{{SessionID: "agent", Status: status}})
			if m.setInitialSessions(peer, revision, []proto.Session{{SessionID: "agent", Status: proto.StatusIdle}}) {
				t.Fatal("a reconnect snapshot replaced a live notification")
			}
			if got := m.sessionList(); len(got) != 1 || got[0].Status != status {
				t.Fatalf("sessions = %+v", got)
			}
		})
	}
}

func TestReconnectSnapshotRequiresCurrentConnection(t *testing.T) {
	peer := new(rpc.Peer)
	m := &Machine{cfg: MachineConfig{ID: "computer"}, peer: peer}
	if m.setInitialSessions(new(rpc.Peer), m.sessionsRevision(), nil) {
		t.Fatal("accepted a disconnected owner's snapshot")
	}
	if !m.setInitialSessions(peer, m.sessionsRevision(), []proto.Session{{SessionID: "agent", Status: proto.StatusWorking}}) {
		t.Fatal("rejected the current connection's initial list")
	}
	if got := m.sessionList()[0]; got.MachineID != "computer" || got.Status != proto.StatusWorking {
		t.Fatalf("session = %+v", got)
	}
}
