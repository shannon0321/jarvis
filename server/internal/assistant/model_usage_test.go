package assistant

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/ai"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

// usageStore keeps the counted calls in memory, added up by purpose as db.DB does.
type usageStore struct {
	*downStore
	mu    sync.Mutex
	calls []managerstore.ModelCall
}

func (u *usageStore) AddModelCall(_ context.Context, _ time.Time, c managerstore.ModelCall) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.calls = append(u.calls, c)
	return nil
}

func (u *usageStore) ModelUsageByPurpose(context.Context, time.Time, int) (map[string]managerstore.ModelUsage, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	out := map[string]managerstore.ModelUsage{}
	for _, c := range u.calls {
		v := out[c.Purpose]
		v.Calls++
		if c.Failed {
			v.Failures++
		}
		v.InputTokens += c.InputTokens
		v.OutputTokens += c.OutputTokens
		v.CacheReadInputTokens += c.CacheReadInputTokens
		v.CacheCreationInputTokens += c.CacheCreationInputTokens
		out[c.Purpose] = v
	}
	return out, nil
}

// Each finished purpose call is counted, rolled into its category with a transparent per-purpose breakdown, and
// historical calls for retired purposes are excluded from active totals.
func TestModelUsageCountedAndListedByPurpose(t *testing.T) {
	f := newFakeHub().withMachine()
	f.ownModels = true
	st := &usageStore{downStore: &downStore{memStore: &memStore{}}}
	s := newServiceOn(t, f, st)
	usage := ai.Usage{InputTokens: 14, OutputTokens: 7, CacheReadInputTokens: 95, CacheCreationInputTokens: 83}
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"model": "relay-model", "usage": usage,
			"content": []map[string]string{{"type": "text", "text": "ok"}}})
	}))
	defer relay.Close()
	f.hello.Models.AI = ai.Config{BaseURL: relay.URL, APIKey: "test-key", Model: "relay-model"}

	ctx := context.Background()
	for _, c := range []*ai.Client{s.purposeModel("kb"), s.purposeModel(purposeConversationHandoff), s.purposeModel("kb")} {
		if _, err := c.Complete(ctx, "", "x", 16); err != nil {
			t.Fatal(err)
		}
	}
	// Historical rows for retired purposes must not inflate active background processing totals.
	st.mu.Lock()
	st.calls = append(st.calls,
		managerstore.ModelCall{Purpose: "agent.triage", Route: "api", Provider: "legacy.ai", Model: "old", InputTokens: 9999},
		managerstore.ModelCall{Purpose: "inbox.triage", Route: "api", Provider: "legacy.ai", Model: "old", InputTokens: 8888},
		managerstore.ModelCall{Purpose: "inbox.draft", Route: "api", Provider: "legacy.kb", Model: "old", InputTokens: 5555},
		managerstore.ModelCall{Purpose: "info.tag", Route: "api", Provider: "legacy.ai", Model: "old", InputTokens: 7777},
		managerstore.ModelCall{Purpose: "translate", Route: "api", Provider: "legacy.kb", Model: "old", InputTokens: 6666},
	)
	st.mu.Unlock()
	// a call its caller stopped is neither answered nor failed
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s.purposeModel("kb").Complete(stopped, "", "x", 16); err == nil {
		t.Fatal("a stopped call answered")
	}
	if len(st.calls) != 8 || st.calls[0] != (managerstore.ModelCall{Purpose: "kb", Route: "api", Provider: "legacy.kb",
		Model: "relay-model", InputTokens: 14, OutputTokens: 7, CacheReadInputTokens: 95, CacheCreationInputTokens: 83}) ||
		st.calls[1].Purpose != "conversation.handoff" {
		t.Fatalf("counted: %+v", st.calls)
	}

	r := modelRequest(s, "GET", "", "")
	var body struct{ Purposes []ModelPurpose }
	if err := json.Unmarshal(r.Body.Bytes(), &body); err != nil {
		t.Fatal(r.Body.String())
	}
	for _, p := range body.Purposes {
		switch {
		case p.ID == "kb":
			wantTotal := managerstore.ModelUsage{Calls: 3, InputTokens: 42, OutputTokens: 21, CacheReadInputTokens: 285, CacheCreationInputTokens: 249}
			if p.Usage == nil || *p.Usage != wantTotal {
				t.Fatalf("kb usage = %+v, want %+v", p.Usage, wantTotal)
			}
			if len(p.UsageBreakdown) != 2 || p.UsageBreakdown[0].ID != "kb" || p.UsageBreakdown[0].Calls != 2 ||
				p.UsageBreakdown[1].ID != "conversation.handoff" || p.UsageBreakdown[1].Calls != 1 {
				t.Fatalf("kb breakdown = %+v", p.UsageBreakdown)
			}
		case p.Usage != nil:
			t.Fatalf("%s has usage without calls: %+v", p.ID, p.Usage)
		}
	}
}
