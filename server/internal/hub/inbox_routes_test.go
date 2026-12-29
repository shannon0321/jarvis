package hub

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/hubstore"
)

// The hub's part of the inbox, which is the manager's (the assistant's items, the extensions' sources): it relays the
// inbox's routes (the watch held to text replies, a reply's receipt, a reply cut off in doubt), answers the manager's
// model calls within the time it waits.

// The inbox routes while the manager is away: 503 assistant_offline.
func TestInboxRoutesWithoutTheManager(t *testing.T) {
	h := newTestHub(t)
	if code, out := call(t, h.routes(), "POST", "/api/v1/inbox/messages", h.cfg.Token, `{"text":"好的"}`); code != http.StatusServiceUnavailable || out["code"] != "assistant_offline" {
		t.Fatalf("without the manager: %d %v", code, out)
	}
}

// inboxFakeManager is the manager on the bus for the hub's tests: it answers the inbox's calls from what it keeps and
// records what it was asked.
type inboxFakeManager struct {
	mu        sync.Mutex
	http      func(ctx context.Context, r assistantwire.HTTPRequest) (any, error) // http.request, when set
	rounds    []assistantwire.InboxRound
	items     map[string]json.RawMessage
	forgotten []string
	repos     map[string][]string
	asked     []string
}

// connectInboxManager connects a fake manager to h's bus (identities in memory without a database).
func connectInboxManager(t *testing.T, h *Hub) (*inboxFakeManager, *rawBus) {
	t.Helper()
	if h.busStore() == nil {
		h.bus.idents = &memIdents{}
	}
	mux := http.NewServeMux()
	h.busRoutes(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	m := &inboxFakeManager{items: map[string]json.RawMessage{}, repos: map[string][]string{}}
	r := helloAssistant(t, h, srv, m.handle)
	eventually(t, 5*time.Second, "the manager connected", func() bool { return h.busConnOf(assistantwire.AssistantID) != nil })
	stopBusAfter(t, h)
	return m, r
}

func (m *inboxFakeManager) handle(ctx context.Context, method string, params json.RawMessage) (any, error) {
	m.mu.Lock()
	if serve := m.http; method == assistantwire.MethodHTTP && serve != nil {
		m.mu.Unlock()
		var r assistantwire.HTTPRequest
		if err := json.Unmarshal(params, &r); err != nil {
			return nil, err
		}
		return serve(ctx, r)
	}
	defer m.mu.Unlock()
	m.asked = append(m.asked, method)
	switch method {
	case assistantwire.MethodTools:
		return map[string]any{"tools": []any{}}, nil
	case assistantwire.MethodInboxCollected:
		var r assistantwire.InboxRound
		if err := json.Unmarshal(params, &r); err != nil {
			return nil, err
		}
		m.rounds = append(m.rounds, r)
		return map[string]any{}, nil
	case assistantwire.MethodInboxItem:
		var a struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(params, &a)
		raw, ok := m.items[a.ID]
		return assistantwire.InboxItemResult{Item: raw, OK: ok}, nil
	case assistantwire.MethodInboxForget:
		var a struct {
			Source string `json:"source"`
		}
		_ = json.Unmarshal(params, &a)
		m.forgotten = append(m.forgotten, a.Source)
		return map[string]any{"deleted": 1}, nil
	case assistantwire.MethodInboxRepoMutes:
		var a assistantwire.InboxRepoMutes
		_ = json.Unmarshal(params, &a)
		if a.Set {
			if slices.ContainsFunc(a.Repos, func(r string) bool { return !strings.Contains(r, "/") }) {
				return nil, errors.New("not owner/name")
			}
			if a.Add {
				m.repos[a.Source] = append(m.repos[a.Source], a.Repos...)
			} else {
				m.repos[a.Source] = a.Repos
			}
		}
		return map[string]any{"repos": m.repos[a.Source]}, nil
	}
	return map[string]any{}, nil
}

// receiptStore keeps the apps' operation receipts (client_ops) and drops one when asked (ForgetClientOp).
type receiptStore struct {
	*memStore
	ops *clientOpsStore
}

func (s *receiptStore) BeginClientOp(ctx context.Context, op hubstore.ClientOp) (*hubstore.ClientOp, bool, error) {
	return s.ops.BeginClientOp(ctx, op)
}
func (s *receiptStore) ClientOp(ctx context.Context, id string) (*hubstore.ClientOp, error) {
	return s.ops.ClientOp(ctx, id)
}
func (s *receiptStore) FinishClientOp(ctx context.Context, id, state string, result json.RawMessage) error {
	return s.ops.FinishClientOp(ctx, id, state, result)
}
func (s *receiptStore) ForgetClientOp(_ context.Context, id string) error {
	s.ops.mu.Lock()
	defer s.ops.mu.Unlock()
	delete(s.ops.ops, id)
	return nil
}
