package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/hubstore"
)

type clientOpsStore struct {
	sharedStore
	mu   sync.Mutex
	ops  map[string]hubstore.ClientOp
	read chan struct{}
}

func (s *clientOpsStore) BeginClientOp(_ context.Context, op hubstore.ClientOp) (*hubstore.ClientOp, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if old, ok := s.ops[op.ID]; ok {
		return &old, false, nil
	}
	op.State = "pending"
	s.ops[op.ID] = op
	return &op, true, nil
}

func (s *clientOpsStore) ClientOp(_ context.Context, id string) (*hubstore.ClientOp, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.read != nil {
		select {
		case s.read <- struct{}{}:
		default:
		}
	}
	op, ok := s.ops[id]
	if !ok {
		return nil, nil
	}
	return &op, nil
}

func (s *clientOpsStore) FinishClientOp(_ context.Context, id, state string, result json.RawMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	op := s.ops[id]
	op.State, op.Result = state, result
	s.ops[id] = op
	return nil
}

func (s *clientOpsStore) ForgetClientOp(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.ops, id)
	return nil
}

func TestClientOps(t *testing.T) {
	const id = "00000000-0000-4000-8000-000000000001"
	const body = "{ \"ok\": true }\n"
	store := &clientOpsStore{ops: map[string]hubstore.ClientOp{}, read: make(chan struct{}, 1)}
	h := &Hub{store: store}
	var calls atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	handler := h.withClientOp("message", func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var params map[string]any
		if err := json.NewDecoder(r.Body).Decode(&params); err != nil || params["client_msg_id"] != id {
			t.Error("message id was not forwarded")
		}
		close(started)
		<-release
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(body))
	})
	request := func(ctx context.Context, params string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/api/v1/sessions/m/s/messages", strings.NewReader(params)).WithContext(ctx)
		r.Header.Set("X-Persona-Op-Id", id)
		w := httptest.NewRecorder()
		handler(w, r)
		return w
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	first := make(chan *httptest.ResponseRecorder, 1)
	go func() { first <- request(ctx, `{"text":"hello","options":{"b":2,"a":1}}`) }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("handler did not start")
	}
	duplicate := make(chan *httptest.ResponseRecorder, 1)
	go func() { duplicate <- request(ctx, ` { "options": {"a":1,"b":2}, "text":"hello" } `) }()
	select {
	case <-store.read:
	case <-ctx.Done():
		t.Fatal("duplicate did not wait on the persisted operation")
	}
	select {
	case <-duplicate:
		t.Fatal("pending operation returned before completion")
	default:
	}
	close(release)
	for _, ch := range []chan *httptest.ResponseRecorder{first, duplicate} {
		select {
		case w := <-ch:
			if w.Code != http.StatusCreated || w.Body.String() != body {
				t.Fatalf("replay = %d %q", w.Code, w.Body.String())
			}
		case <-ctx.Done():
			t.Fatal("operation did not complete")
		}
	}
	// A new hub shares the receipt, without sharing any in-memory execution state.
	h = &Hub{store: store}
	replayed := h.withClientOp("message", func(http.ResponseWriter, *http.Request) { calls.Add(1) })
	r := httptest.NewRequest("POST", "/api/v1/sessions/m/s/messages", strings.NewReader(`{"text":"hello","options":{"a":1,"b":2},"client_msg_id":"`+id+`"}`))
	r.Header.Set("X-Persona-Op-Id", id) // receipts are only for clients that send the header
	w := httptest.NewRecorder()
	replayed(w, r)
	if w.Code != http.StatusCreated || w.Body.String() != body || calls.Load() != 1 {
		t.Fatalf("persisted replay = %d %q, executions = %d", w.Code, w.Body.String(), calls.Load())
	}
	w = request(ctx, `{"text":"changed"}`)
	if w.Code != http.StatusConflict || strings.TrimSpace(w.Body.String()) != `{"code":"op_id_reused"}` || calls.Load() != 1 {
		t.Fatalf("different digest = %d %s, executions = %d", w.Code, w.Body.String(), calls.Load())
	}
	for _, tc := range []struct {
		status int
		body   string
		state  string
	}{
		{400, `{"error":"invalid"}`, "failed"},
		{409, `{"code":"input_draft","delivered":"none"}`, "failed"},
		{502, `{"delivered":"unknown"}`, "unknown"},
		{409, `{"delivered":"unknown"}`, "unknown"},
		{503, `{}`, "unknown"},
	} {
		if got := clientOpState(tc.status, []byte(tc.body)); got != tc.state {
			t.Errorf("state(%d, %s) = %s", tc.status, tc.body, got)
		}
	}
}

// The cleanup loop recovers pending operations first and keeps exactly 30 UTC days.
type clientOpsCleanupStore struct {
	sharedStore
	recovered bool
	cuts      chan time.Time
}

func (s *clientOpsCleanupStore) RecoverClientOps(context.Context) error {
	s.recovered = true
	return nil
}

func (s *clientOpsCleanupStore) CleanupClientOps(_ context.Context, before time.Time) error {
	s.cuts <- before
	return nil
}

func TestClientOpsCleanupRetention(t *testing.T) {
	store := &clientOpsCleanupStore{cuts: make(chan time.Time, 1)}
	h := &Hub{store: store}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	before := time.Now().Add(-30 * 24 * time.Hour)
	if err := h.startClientOps(ctx); err != nil {
		t.Fatal(err)
	}
	if !store.recovered {
		t.Fatal("pending operations were not recovered")
	}
	select {
	case cut := <-store.cuts:
		after := time.Now().Add(-30 * 24 * time.Hour)
		if cut.Location() != time.UTC {
			t.Errorf("cleanup cut location = %v, want UTC", cut.Location())
		}
		if cut.Before(before) || cut.After(after) {
			t.Errorf("cleanup cut = %v, want between %v and %v", cut, before, after)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("client operations were not cleaned up at startup")
	}
}

func TestClientOpsMessageAssistantOfflineRetry(t *testing.T) {
	const id = "00000000-0000-4000-8000-000000000099"
	store := &clientOpsStore{ops: map[string]hubstore.ClientOp{}}
	h := &Hub{store: store}
	var calls atomic.Int32
	handler := h.withClientOp("message", func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			writeErrorBody(w, http.StatusServiceUnavailable, map[string]any{
				"code":      "assistant_offline",
				"error":     "offline",
				"delivered": "none",
				"retryable": true,
			})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}` + "\n"))
	})
	post := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/api/v1/sessions/m/s/messages", strings.NewReader(`{"text":"hello"}`))
		r.Header.Set("X-Persona-Op-Id", id)
		w := httptest.NewRecorder()
		handler(w, r)
		return w
	}
	if w := post(); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("first attempt = %d %s, want 503", w.Code, w.Body.String())
	}
	if w := post(); w.Code != http.StatusOK || calls.Load() != 2 {
		t.Fatalf("retry after assistant_offline delivered=none = %d %s (calls=%d), want 200 with 2 calls", w.Code, w.Body.String(), calls.Load())
	}
	// Unknown delivery must keep its receipt and never be released for blind retry.
	for _, body := range []string{
		`{"code":"assistant_offline","delivered":"unknown"}`,
		`{"code":"assistant_offline"}`,
		`{"code":"internal","delivered":"none"}`,
	} {
		if clientOpRetry("message", []byte(body)) {
			t.Errorf("clientOpRetry(message, %s) = true, want false", body)
		}
	}
	if !clientOpRetry("message", []byte(`{"code":"assistant_offline","delivered":"none"}`)) {
		t.Error("clientOpRetry(message, assistant_offline+none) = false, want true")
	}
}

func TestClientOpsMessageDeferredRefusalReleasesReceipt(t *testing.T) {
	for _, code := range []string{"effort_change_pending", "ultracode_pending"} {
		t.Run(code, func(t *testing.T) {
			const id = "00000000-0000-4000-8000-00000000009a"
			store := &clientOpsStore{ops: map[string]hubstore.ClientOp{}}
			h := &Hub{store: store}
			var calls atomic.Int32
			handler := h.withClientOp("message", func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) == 1 {
					writeErrorBody(w, http.StatusConflict, map[string]any{
						"code":      code,
						"error":     "change pending",
						"delivered": "none",
					})
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"ok":true}` + "\n"))
			})
			post := func(body string) *httptest.ResponseRecorder {
				r := httptest.NewRequest("POST", "/api/v1/sessions/m/s/messages", strings.NewReader(body))
				r.Header.Set("X-Persona-Op-Id", id)
				w := httptest.NewRecorder()
				handler(w, r)
				return w
			}
			if w := post(`{"text":"follow-up","wait_for_effort":true}`); w.Code != http.StatusConflict {
				t.Fatalf("first attempt = %d %s, want 409", w.Code, w.Body.String())
			}
			if op, _ := store.ClientOp(context.Background(), id); op != nil {
				t.Fatalf("deferred refusal kept receipt: %+v", op)
			}
			// Retry with the same op id without wait_for_effort succeeds instead of returning 409 op_id_reused or stale 409.
			if w := post(`{"text":"follow-up"}`); w.Code != http.StatusOK || calls.Load() != 2 {
				t.Fatalf("retry after %s = %d %s (calls=%d), want 200 with 2 calls", code, w.Code, w.Body.String(), calls.Load())
			}
		})
	}
	for _, body := range []string{
		`{"code":"effort_change_pending","delivered":"unknown"}`,
		`{"code":"effort_change_pending"}`,
		`{"code":"ultracode_pending","delivered":"unknown"}`,
		`{"code":"input_draft","delivered":"none"}`,
		`{"code":"dialog_open","delivered":"none"}`,
	} {
		if clientOpRetry("message", []byte(body)) {
			t.Errorf("clientOpRetry(message, %s) = true, want false", body)
		}
	}
}

func TestClientOpsMessageDigestIgnoresDispatchGuards(t *testing.T) {
	const id = "00000000-0000-4000-8000-00000000009b"
	store := &clientOpsStore{ops: map[string]hubstore.ClientOp{}}
	h := &Hub{store: store}
	var calls atomic.Int32
	var seen map[string]any
	handler := h.withClientOp("message", func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_ = json.NewDecoder(r.Body).Decode(&seen)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}` + "\n"))
	})
	post := func(body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/api/v1/sessions/m/s/messages", strings.NewReader(body))
		r.Header.Set("X-Persona-Op-Id", id)
		w := httptest.NewRecorder()
		handler(w, r)
		return w
	}
	if w := post(`{"text":"follow-up","wait_for_effort":true,"apply_switch":true}`); w.Code != http.StatusOK {
		t.Fatalf("first attempt = %d %s, want 200", w.Code, w.Body.String())
	}
	// Dispatch guards are still forwarded to sendMessage on the wire.
	if seen["wait_for_effort"] != true || seen["apply_switch"] != true {
		t.Fatalf("forwarded body lost dispatch guards: %+v", seen)
	}
	// Reload retry omitting volatile guards replays the original 200 receipt instead of 409 op_id_reused.
	if w := post(`{"text":"follow-up"}`); w.Code != http.StatusOK || calls.Load() != 1 {
		t.Fatalf("same-id retry without guards = %d %s (calls=%d), want 200 replay", w.Code, w.Body.String(), calls.Load())
	}
	// Changing actual message text still conflicts with 409 op_id_reused.
	if w := post(`{"text":"different message"}`); w.Code != http.StatusConflict || strings.TrimSpace(w.Body.String()) != `{"code":"op_id_reused"}` {
		t.Fatalf("changed text = %d %s, want 409 op_id_reused", w.Code, w.Body.String())
	}
}
