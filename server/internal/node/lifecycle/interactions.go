package lifecycle

import (
	"encoding/json"
	"sync"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Interactions tracks live requests for the duration of the native response.
type Interactions struct {
	mu   sync.Mutex
	held map[string]map[*interactionWait]struct{}
}

type interactionWait struct {
	withdraw func()
}

// Hold registers the duration of a native wait. A nil withdrawal protects it from an automated interrupt.
func (i *Interactions) Hold(session string, withdraw func()) func() {
	wait := &interactionWait{withdraw: withdraw}
	i.mu.Lock()
	if i.held == nil {
		i.held = make(map[string]map[*interactionWait]struct{})
	}
	if i.held[session] == nil {
		i.held[session] = make(map[*interactionWait]struct{})
	}
	i.held[session][wait] = struct{}{}
	i.mu.Unlock()
	return func() {
		i.mu.Lock()
		defer i.mu.Unlock()
		delete(i.held[session], wait)
		if len(i.held[session]) == 0 {
			delete(i.held, session)
		}
	}
}

func (i *Interactions) Pending(session string) bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	return len(i.held[session]) != 0
}

// Interrupt snapshots the cancellable waits owned by the turn being interrupted, so a subsequent turn's waits survive.
func (i *Interactions) Interrupt(session string) (func(), bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	var withdrawals []func()
	for wait := range i.held[session] {
		if wait.withdraw == nil {
			return nil, false
		}
		withdrawals = append(withdrawals, wait.withdraw)
	}
	if len(withdrawals) == 0 {
		return nil, true
	}
	return func() {
		for _, withdraw := range withdrawals {
			withdraw()
		}
	}, true
}

// InteractionInput identifies operations capable of submitting text or ending
// a turn. The caller checks owner provenance before applying the gate.
func InteractionInput(method string, raw json.RawMessage) string {
	var target struct {
		Session string `json:"session_id"`
		Resume  string `json:"resume_session_id"`
	}
	switch method {
	case "session.send", proto.MethodSessionSendUnseen, proto.MethodSessionSteer, "session.interrupt", assistantwire.DeviceAssistantSend:
		_ = json.Unmarshal(raw, &target)
		return target.Session
	}
	if devicewire.IsSessionStart(method) {
		_ = json.Unmarshal(raw, &target)
	}
	return target.Resume
}
