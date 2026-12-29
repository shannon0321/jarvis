package viewmemo

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

type stubKeyStore struct {
	rows  map[string]managerstore.AssistantViewRow
	reads int
}

func (s *stubKeyStore) AssistantView(context.Context, string, string) (*managerstore.AssistantViewRow, error) {
	return nil, nil
}

func (s *stubKeyStore) AssistantViews(_ context.Context, conv string) ([]managerstore.AssistantViewRow, error) {
	var out []managerstore.AssistantViewRow
	for _, r := range s.rows {
		if r.Conversation == conv {
			out = append(out, r)
		}
	}
	return out, nil
}

func (s *stubKeyStore) AssistantViewKeys(_ context.Context, conv string) ([]managerstore.AssistantViewKey, error) {
	var out []managerstore.AssistantViewKey
	for _, r := range s.rows {
		if r.Conversation == conv {
			out = append(out, managerstore.AssistantViewKey{ID: r.ID, Version: r.Version, Xmin: uint32(r.Version)})
		}
	}
	return out, nil
}

func (s *stubKeyStore) AssistantViewsByID(_ context.Context, _ string, ids []string) ([]managerstore.AssistantViewKeyed, error) {
	var out []managerstore.AssistantViewKeyed
	for _, id := range ids {
		if r, ok := s.rows[id]; ok {
			s.reads++
			out = append(out, managerstore.AssistantViewKeyed{AssistantViewRow: r, Xmin: uint32(r.Version)})
		}
	}
	return out, nil
}

func TestZeroDependenciesReturnsEmptySnapshot(t *testing.T) {
	t.Parallel()
	d := New(Dependencies{})
	got, err := d.ConversationViews(t.Context(), "c1")
	if err != nil || len(got) != 0 {
		t.Fatalf("got = %v, err = %v", got, err)
	}
}

func TestKeyedMemoCachesAndEvicts(t *testing.T) {
	t.Parallel()
	now := time.Unix(1000, 0).UTC()
	st := &stubKeyStore{rows: map[string]managerstore.AssistantViewRow{
		"v1": {ID: "v1", Conversation: "c1", Version: 1, View: json.RawMessage(`{"fallback":"one","sections":[]}`), CreatedAt: now, UpdatedAt: now},
		"v2": {ID: "v2", Conversation: "c2", Version: 1, View: json.RawMessage(`{"fallback":"two","sections":[]}`), CreatedAt: now, UpdatedAt: now},
	}}
	d := New(Dependencies{Store: func() Store { return st }})
	one, err := d.ConversationViews(t.Context(), "c1")
	if err != nil || len(one) != 1 || st.reads != 1 {
		t.Fatalf("first read = %v, reads = %d, err = %v", one, st.reads, err)
	}
	if _, err := d.ConversationViews(t.Context(), "c1"); err != nil || st.reads != 1 {
		t.Fatalf("cache hit re-read store: reads = %d, err = %v", st.reads, err)
	}
	d.SetMaxBytes(len("v1") + len(one["v1"]))
	if _, err := d.ConversationViews(t.Context(), "c2"); err != nil {
		t.Fatal(err)
	}
	if _, kept := d.CachedCardCount("c1"); kept {
		t.Fatal("c1 should have been evicted under byte cap")
	}
}
