package uiprefs

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	roleHeader = "X-Example-Role"
	roleFull   = "full"
	roleAnswer = "answer"
)

// memStore is a settings table in memory, kept as JSON like the database keeps it.
type memStore struct {
	mu   sync.Mutex
	vals map[string][]byte
	puts int
}

func newMemStore() *memStore { return &memStore{vals: map[string][]byte{}} }

func (m *memStore) Setting(_ context.Context, key string, out any) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	raw, ok := m.vals[key]
	if !ok {
		return false, nil
	}
	return true, json.Unmarshal(raw, out)
}

func (m *memStore) PutSetting(_ context.Context, key string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.vals[key] = raw
	m.puts++
	return nil
}

// harness serves the domain's routes and keeps what it tells the apps, as they read it.
type harness struct {
	d   *Domain
	mux *http.ServeMux
	mu  sync.Mutex
	// sent are the events, each as the apps decode it
	sent []map[string]any
}

var fixedNow = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func newHarness(t *testing.T, st Store) *harness {
	t.Helper()
	h := &harness{mux: http.NewServeMux()}
	h.d = New(Dependencies{
		Store: func() Store { return st },
		Event: func(_ context.Context, ev map[string]any) {
			raw, _ := json.Marshal(ev)
			var m map[string]any
			_ = json.Unmarshal(raw, &m)
			h.mu.Lock()
			h.sent = append(h.sent, m)
			h.mu.Unlock()
		},
		Handle: func(pattern string, fn http.HandlerFunc) { h.mux.HandleFunc(pattern, fn) },
		Full: func(r *http.Request) bool {
			role := r.Header.Get(roleHeader)
			return role == "" || role == roleFull
		},
		Now: func() time.Time { return fixedNow },
	})
	return h
}

func (h *harness) call(method, path, body, role string) (int, map[string]any) {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set(roleHeader, role)
	w := httptest.NewRecorder()
	h.mux.ServeHTTP(w, r)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func (h *harness) take() []map[string]any {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := h.sent
	h.sent = nil
	return out
}
