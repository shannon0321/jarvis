package lifecycle

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Mutations orders recovery, input and retirement by public session ID across Node connections. A new session's start
// holds up none of them. It is only noted, under the ID it was asked to have (Starting).
type Mutations struct {
	mu       sync.Mutex
	tail     map[string]chan struct{}
	starting map[string]int
}

func (m *Mutations) Admit(ctx context.Context, method string, raw json.RawMessage) (func(), error) {
	var target struct {
		Session string `json:"session_id"`
		Resume  string `json:"resume_session_id"`
	}
	switch method {
	case "session.send", proto.MethodSessionSendUnseen, proto.MethodSessionSteer, "session.close", "session.archive", "session.unarchive", "session.modes", assistantwire.DeviceAssistantSend:
		_ = json.Unmarshal(raw, &target)
	default:
		if !devicewire.IsSessionStart(method) {
			return nil, nil
		}
		_ = json.Unmarshal(raw, &target)
		if target.Resume == "" && target.Session != "" {
			return m.start(target.Session), nil
		}
		target.Session = target.Resume
	}
	if target.Session == "" {
		return nil, nil
	}
	return m.acquire(ctx, target.Session)
}

func (m *Mutations) start(id string) (done func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.starting == nil {
		m.starting = make(map[string]int)
	}
	m.starting[id]++
	return func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.starting[id]--; m.starting[id] == 0 {
			delete(m.starting, id)
		}
	}
}

// Starting reports whether a call that starts a new session as id has not been answered yet, whichever connection it
// came on.
func (m *Mutations) Starting(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.starting[id] > 0
}

func (m *Mutations) acquire(ctx context.Context, id string) (func(), error) {
	mine := make(chan struct{})
	m.mu.Lock()
	if m.tail == nil {
		m.tail = make(map[string]chan struct{})
	}
	ahead := m.tail[id]
	m.tail[id] = mine
	m.mu.Unlock()
	release := func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.tail[id] == mine {
			delete(m.tail, id)
		}
		close(mine)
	}
	if ahead != nil {
		select {
		case <-ahead:
		case <-ctx.Done():
			go func() { <-ahead; release() }()
			return nil, ctx.Err()
		}
	}
	if err := ctx.Err(); err != nil {
		release()
		return nil, err
	}
	return release, nil
}
