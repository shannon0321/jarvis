package lifecycle

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Mutations orders recovery, input and retirement by public session ID across Node connections.
type Mutations struct {
	mu   sync.Mutex
	tail map[string]chan struct{}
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
		target.Session = target.Resume
	}
	if target.Session == "" {
		return nil, nil
	}
	return m.acquire(ctx, target.Session)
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
