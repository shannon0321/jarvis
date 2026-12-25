package devices

import (
	"encoding/json"
	"encoding/json/jsontext"
	"time"

	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

type sessionSnapshot struct {
	peer     *rpc.Peer
	revision uint64
}

func (m *Machine) sessionsRevision() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessionRevision
}

// The reconnect read can finish after a newer sessions.changed notification.
// Only install its snapshot if neither the connection nor the list advanced.
func (m *Machine) setInitialSessions(peer *rpc.Peer, revision uint64, list []proto.Session) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.peer != peer || m.sessionRevision != revision {
		return false
	}
	m.prepareSessionRows(list)
	m.sessions = list
	m.sessionsListed = true
	m.lastSeen = time.Now().UTC()
	return true
}

// prepareSessionRows is called with the machine lock held.
func (m *Machine) prepareSessionRows(list []proto.Session) (forkChanged bool) {
	fork := nodeHas(m.info, nodeproto.SessionFork)
	for i := range list {
		list[i].MachineID = m.cfg.ID
		if !fork {
			forkChanged = list[i].SetForkSupport(false) || forkChanged
		}
	}
	return forkChanged
}

// sessionForkEvent removes unsupported fork advertisements from a legacy node's
// event. Only the machine ID and fork flags belong to this projection. Keep the
// rest of each object opaque, including fields unknown to this manager.
func sessionForkEvent(params json.RawMessage, machine string) (json.RawMessage, error) {
	var event struct {
		Sessions []struct {
			MachineID    string `json:"machine_id"`
			CanFork      bool   `json:"can_fork,omitempty"`
			Capabilities *struct {
				Fork    bool `json:"fork,omitempty"`
				Harness *struct {
					SupportsFork bool           `json:"supports_fork,omitempty"`
					Other        jsontext.Value `json:",embed"`
				} `json:"harness,omitempty"`
				Other jsontext.Value `json:",embed"`
			} `json:"capabilities,omitempty"`
			Other jsontext.Value `json:",embed"`
		} `json:"sessions"`
		Other jsontext.Value `json:",embed"`
	}
	if err := json.Unmarshal(params, &event); err != nil {
		return nil, err
	}
	for i := range event.Sessions {
		row := &event.Sessions[i]
		row.MachineID, row.CanFork = machine, false
		if caps := row.Capabilities; caps != nil {
			caps.Fork = false
			if caps.Harness != nil {
				caps.Harness.SupportsFork = false
			}
		}
	}
	return json.Marshal(event)
}

// acceptSessionsList installs and optionally forwards a response only while its attempt still owns the current list.
// It always returns the current accepted list so a caller can make its own decision without using rejected rows.
// sessionsEventMu makes accepting the response, reading the current list, and forwarding it one ordering unit.
func (m *Machine) acceptSessionsList(snapshot *sessionSnapshot, list []proto.Session, forward bool) ([]proto.Session, bool) {
	m.sessionsEventMu.Lock()
	defer m.sessionsEventMu.Unlock()
	if !m.setInitialSessions(snapshot.peer, snapshot.revision, list) {
		return m.sessionList(), false
	}
	m.d.heldWake(m.cfg.ID) // a message held for a session listed now goes (held.go)
	sessions := m.sessionList()
	if forward {
		m.d.forward(m.cfg.ID, "sessions.changed", map[string]any{"sessions": sessions})
	}
	return sessions, true
}
