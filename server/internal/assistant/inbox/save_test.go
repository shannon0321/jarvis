package inbox

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

// inboxBatchMemStore is an inboxMemStore that also writes many items at once, as the database does (PutInboxItems).
type inboxBatchMemStore struct {
	*inboxMemStore
	batches   [][]string
	batchFail error // a batch of more than one row fails, storing none
}

func (s *inboxBatchMemStore) PutInboxItems(ctx context.Context, rows []managerstore.InboxRow) error {
	s.imu.Lock()
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	s.batches = append(s.batches, ids)
	fail := s.batchFail
	s.imu.Unlock()
	if fail != nil && len(rows) > 1 {
		return fail
	}
	for _, r := range rows {
		if err := s.PutInboxItem(ctx, r.ID, r.Data, r.UpdatedAt, r.DoneAt); err != nil {
			return err
		}
	}
	return nil
}

func newInboxBatchService(t *testing.T) (*Domain, *inboxBatchMemStore) {
	t.Helper()
	st := &inboxBatchMemStore{inboxMemStore: newInboxMemStore()}
	s := newTestInbox(testOptions{Hub: newFakeInbox(), Store: func() Store { return st }, Logf: testLogf(t)})
	if err := s.Ready(context.Background()); err != nil {
		t.Fatal(err)
	}
	return s, st
}

func inboxSaveItems(n int) []*InboxItem {
	items := make([]*InboxItem, n)
	for i := range items {
		items[i] = &InboxItem{ID: fmt.Sprintf("example:%d", i), Source: "example", Kind: "review_requested", Title: "示例", UpdatedAt: time.Now()}
	}
	return items
}

func registerInboxSaveItems(s *Domain, items []*InboxItem) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, it := range items {
		s.items[it.ID] = it
	}
}

// A round's changed items reach a store that writes many at once in one write, not one write each.
func TestSaveInboxWritesOnceForMany(t *testing.T) {
	s, st := newInboxBatchService(t)
	items := inboxSaveItems(300)
	registerInboxSaveItems(s, items)
	s.saveInbox(context.Background(), items)
	if len(st.batches) != 1 || len(st.batches[0]) != 300 {
		t.Fatalf("batches = %d, want one of 300", len(st.batches))
	}
	for i := range 300 {
		if id := fmt.Sprintf("example:%d", i); !st.saved(id) || st.ids[id] != 1 {
			t.Fatalf("%s written %d times", id, st.ids[id])
		}
	}
}

// When writing them at once fails, each is written on its own: one that fails does not keep the others out.
func TestSaveInboxFallsBackOneByOne(t *testing.T) {
	s, st := newInboxBatchService(t)
	st.batchFail = errors.New("batch refused")
	items := inboxSaveItems(3)
	registerInboxSaveItems(s, items)
	s.saveInbox(context.Background(), items)
	if len(st.batches) != 4 || len(st.batches[0]) != 3 {
		t.Fatalf("batches = %v, want the three at once, then each on its own", st.batches)
	}
	for i := range 3 {
		if id := fmt.Sprintf("example:%d", i); !st.saved(id) || st.ids[id] != 1 {
			t.Fatalf("%s written %d times after the batch failed", id, st.ids[id])
		}
	}
}

// BenchmarkSaveInbox is saveInbox writing a round's n changed items to SQLite.
func BenchmarkSaveInbox(b *testing.B) {
	url := dbtest.Path(b)
	ctx := context.Background()
	database, err := managerstore.Open(ctx, url)
	if err != nil {
		b.Fatal(err)
	}
	defer database.Close()
	s := newTestInbox(testOptions{Hub: newFakeInbox(), Store: func() Store { return database }, Logf: func(string, ...any) {}})
	if err := s.Ready(ctx); err != nil {
		b.Fatal(err)
	}
	for _, n := range []int{10, 300} {
		items := inboxSaveItems(n)
		registerInboxSaveItems(s, items)
		b.Run(fmt.Sprintf("n=%d", n), func(b *testing.B) {
			for b.Loop() {
				s.saveInbox(ctx, items)
			}
		})
	}
}
