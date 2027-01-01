package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/hubstore"
	"github.com/shannon0321/jarvis/server/internal/hub/overlap"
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

func TestSourceClientCutAtOriginalReceipts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newTestHub(t)
		sends := newSentStore()
		h.store = sends
		var typed atomic.Int32
		pipeNode(t, h, "box", func(context.Context) error { typed.Add(1); return nil })
		mux := h.routes()
		probe := func(phase, conn string) overlap.ClientSnapshot {
			p := map[string]any{"epoch": 7, "phase": phase, "manager_watch": "first", "manager_drain": map[string]string{"resident_generation": "resident", "manager_connection": "first"}}
			if conn != "" {
				p["manager_release"] = map[string]string{"resident_generation": "resident", "manager_connection": conn}
			}
			data, _ := json.Marshal(map[string]any{"epoch": 7, "pending": p})
			path := filepath.Join(h.cfg.dir, "releases", "hub", "source-state.json")
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			response := map[string]any{}
			h.observeClientCut(response)
			return response["source_clients"].(overlap.ClientSnapshot)
		}
		if !probe("verifying", "").Held {
			t.Fatal("missing client cut")
		}
		var done sync.WaitGroup
		for _, id := range []string{"first", "second"} {
			done.Go(func() {
				status, _ := call(t, mux, "POST", sendPath, h.cfg.Token, `{"client_msg_id":"`+id+`","text":"owner"}`)
				if status != 200 {
					t.Errorf("owner status=%d", status)
				}
			})
			synctest.Wait()
		}
		if x := probe("verifying", "first"); len(x.Waiting) != 2 || typed.Load() != 0 || !x.Held {
			t.Fatalf("stale grant advanced owner: %+v", x)
		}
		if err := h.sendOnce(t.Context(), h.localMachine("box"), "session.send", map[string]any{"session_id": "ch", "client_msg_id": "channel", "text": "reply"}); err != nil {
			t.Fatal(err)
		}
		if x := probe("verifying", "next"); x.Held || len(x.Receipts) != 1 || x.Receipts[0].ID != "channel" {
			t.Fatalf("channel not joined: %+v", x)
		}
		done.Wait()
		if x := probe("verifying", "next"); len(x.Waiting) != 0 || len(x.Receipts) != 3 || x.InFlight != 0 || !x.Complete || typed.Load() != 3 {
			t.Fatalf("owner receipt: %+v typed=%d", x, typed.Load())
		}
		for _, id := range []string{"first", "second", "channel"} {
			if sends.rows[id] != sendDelivered {
				t.Fatalf("missing sent_messages for %s", id)
			}
		}
		ctrl := &receiptStore{memStore: newMemStore(), ops: &clientOpsStore{ops: map[string]hubstore.ClientOp{}}}
		h.store = ctrl
		if !probe("reverting", "").Held {
			t.Fatal("did not rearm")
		}
		const id = "11111111-2222-4444-8888-111111111111"
		edit := func() int {
			r := httptest.NewRequest(http.MethodPost, "/api/v1/sessions/box/s1/queue", strings.NewReader(`{"keep":[1]}`))
			r.RemoteAddr = "127.0.0.1:12345"
			r.Header.Set("Authorization", "Bearer "+h.cfg.Token)
			r.Header.Set("X-Persona-Op-Id", id)
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, r)
			return w.Code
		}
		done.Go(func() {
			if status := edit(); status != 200 {
				t.Errorf("queue edit %d", status)
			}
		})
		synctest.Wait()
		if x := probe("reverting", ""); len(x.Waiting) != 1 || x.Waiting[0] != id {
			t.Fatalf("queue identity lost: %+v", x)
		}
		probe("reverting", "restored")
		done.Wait()
		saved, err := ctrl.ClientOp(t.Context(), id)
		if err != nil || saved == nil || saved.State != "done" || saved.Kind != "queue_edit" || edit() != 200 {
			t.Fatalf("control receipt=%+v err=%v", saved, err)
		}
		end := probe("reverting", "restored")
		if !end.Complete || end.Held || len(end.Receipts) != 4 || end.InFlight != 0 {
			t.Fatal(end)
		}
		for _, r := range end.Receipts {
			if r.State != "completed" {
				t.Fatal(r)
			}
		}
		t.Log("original owner IDs=2 channel=1 queue edits=1 rollback cohort=4")
	})
}

// Legacy controls have no replay identity. Keep them on their original
// transport through the reply without making release depend on a future ID.
func TestAnonymousControlThroughWithdrawal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newTestHub(t)
		replies := make(chan chan struct{}, 2)
		handler := h.withClientOp("interrupt", func(w http.ResponseWriter, r *http.Request) {
			gate := make(chan struct{})
			replies <- gate
			<-gate
			w.WriteHeader(http.StatusOK)
		})
		do := func() { handler(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", nil)) }
		go do()
		old := <-replies
		if s := h.sourceClients.Observe(5, true); s.InFlight != 1 {
			t.Fatal(s)
		}
		go do()
		synctest.Wait()
		close(old)
		synctest.Wait()
		if s := h.sourceClients.Observe(5, true); s.InFlight != 0 || !s.Complete || s.AnonymousWaiting != 1 || len(s.Receipts) != 0 {
			t.Fatal(s)
		}
		h.sourceClients.Observe(5, false)
		second := <-replies
		if s := h.sourceClients.Observe(5, false); s.InFlight != 1 || s.AnonymousWaiting != 0 {
			t.Fatal(s)
		}
		close(second)
		synctest.Wait()
		if s := h.sourceClients.Observe(5, false); s.InFlight != 0 || !s.Complete || len(s.Receipts) != 0 {
			t.Fatal(s)
		}
		if s := h.sourceClients.Observe(6, true); !s.Complete || !s.Held || s.Epoch != 6 {
			t.Fatal(s)
		}
		admitted := make(chan string, 3)
		release := make(chan struct{})
		run := func(ctx context.Context, id string) {
			op, ok := h.sourceClients.Enter(ctx, id, "session")
			if !ok {
				op.Finish("failed")
				return
			}
			admitted <- id
			if id == "first" {
				<-release
			}
			op.Finish("done")
		}
		middle, cancel := context.WithCancel(t.Context())
		go run(t.Context(), "first")
		synctest.Wait()
		go run(middle, "cancel")
		synctest.Wait()
		go run(t.Context(), "last")
		synctest.Wait()
		cancel()
		synctest.Wait()
		if s := h.sourceClients.Observe(6, false); len(s.Waiting) != 2 || len(s.Receipts) != 1 || s.Receipts[0].State != "failed" {
			t.Fatalf("cancel: %+v", s)
		}
		synctest.Wait()
		if len(admitted) != 1 || <-admitted != "first" {
			t.Fatal("owner order lost")
		}
		close(release)
		synctest.Wait()
		if <-admitted != "last" {
			t.Fatal("lost last input")
		}
		if s := h.sourceClients.Observe(6, false); s.InFlight != 0 || s.AnonymousWaiting != 0 || len(s.Receipts) != 3 {
			t.Fatal(s)
		}
	})
}
