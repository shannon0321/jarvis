package extmgr

import (
	"context"
	"encoding/json"
	"net/http"
	"net/netip"
	"sync"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Shortcuts the tests use into the manager's own code paths, with the defaults a test wants.

// botStore keeps settings, sends and interactions in memory for manager tests.
type botStore struct {
	Store
	mu    sync.Mutex
	vals  map[string][]byte
	sends map[string]string
}

func newBotStore() *botStore {
	return &botStore{vals: map[string][]byte{}, sends: map[string]string{}}
}

func (s *botStore) Setting(_ context.Context, key string, out any) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.vals[key]
	if !ok {
		return false, nil
	}
	return true, json.Unmarshal(b, out)
}

func (s *botStore) PutSetting(_ context.Context, key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.vals[key] = b
	return nil
}

func (s *botStore) ClaimSend(_ context.Context, id, _, _ string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if st, ok := s.sends[id]; ok {
		return st, nil
	}
	s.sends[id] = sendSending
	return "", nil
}

func (s *botStore) SettleSend(_ context.Context, id, state string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if state == "" {
		delete(s.sends, id)
	} else {
		s.sends[id] = state
	}
	return nil
}

func (s *botStore) InsertInteraction(context.Context, proto.Interaction) error { return nil }
func (s *botStore) FinishInteraction(context.Context, string, string, *proto.Resolution) error {
	return nil
}
func (s *botStore) InteractionOutcome(context.Context, string) (string, *proto.Resolution, error) {
	return "", nil, nil
}

// kickLarkChats asks for a collection of the Feishu chats soon.
func (h *Manager) kickLarkChats() {
	h.inbox.init()
	h.inbox.signal()
}

// newMachine is a computer (tests put it in h.machines, h.byID).
func newMachine(_ *Manager, cfg MachineConfig) *Machine { return &Machine{cfg: cfg} }

// remoteIP is the caller's address the hub saw.
func remoteIP(r *http.Request) netip.Addr {
	if a := principalOf(r.Context()).Remote; a.IsValid() {
		return a
	}
	ap, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return netip.Addr{}
	}
	return ap.Addr()
}
