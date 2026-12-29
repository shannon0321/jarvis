package inbox

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

func filingItem(h *inboxHub, id string) *InboxItem {
	it := mailItem(id, "sender@example.com", "Example")
	it.Title = "Example"
	now := time.Now().UTC()
	it.Chain = make([]InboxChainEntry, 1, chainMax+1)
	it.Chain[0] = InboxChainEntry{ID: "c1", Kind: ChainReceived, Text: "Original message", At: now,
		Link:     &InboxChainLink{Type: LinkSource, URL: "https://example.com/message"},
		Messages: []InboxChainMessage{{Sender: "Example", Text: "Original message", At: &now}}}
	it.ChainSeq = 1
	h.items[id] = it
	return it
}

func filingRequest(h *inboxHub, id string) bool {
	_, err := h.SetDone(context.Background(), id, true, false)
	return err == ErrNotPersisted
}

func TestInboxFilingFailurePreservesRow(t *testing.T) {
	h, st := newBulkFailHub(t)
	it := filingItem(h, "item")
	before := stateOf(h, it)
	storedBefore, err := json.Marshal(it)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.inboxMemStore.PutInboxItem(context.Background(), it.ID, storedBefore, it.UpdatedAt, it.DoneAt); err != nil {
		t.Fatal(err)
	}
	st.failAll = true
	if !filingRequest(h, it.ID) {
		t.Fatal("filing did not report the failed row")
	}
	if got := stateOf(h, it); got != before {
		t.Fatalf("failed filing changed the item:\nbefore: %s\nafter:  %s", before, got)
	}
	st.imu.Lock()
	storedAfter := slices.Clone(st.rows[it.ID])
	st.imu.Unlock()
	if !bytes.Equal(storedBefore, storedAfter) || changedTo(h, it.ID) {
		t.Fatal("failed filing changed the persisted row or was announced")
	}
	st.failAll = false
	if filingRequest(h, it.ID) {
		t.Fatal("filing did not recover")
	}
	st.imu.Lock()
	var row InboxItem
	err = json.Unmarshal(st.rows[it.ID], &row)
	st.imu.Unlock()
	if err != nil || row.open() {
		t.Fatalf("successful retry did not persist the complete closure: %s, %v", stateOf(h, &row), err)
	}
}

func TestInboxFilingRollbackPrecedesQueuedSave(t *testing.T) {
	h, st := newBulkFailHub(t)
	it := filingItem(h, "item")
	st.failOnce = map[string]bool{it.ID: true}
	queued, saved := make(chan struct{}), make(chan struct{})
	st.failHook = func(string) {
		go func() {
			h.mu.Lock()
			it.Title = "Concurrent title"
			h.mu.Unlock()
			close(queued)
			h.saveInbox(context.Background(), []*InboxItem{it})
			close(saved)
		}()
		select {
		case <-queued:
		case <-time.After(5 * time.Second):
			t.Error("the concurrent update did not queue its save")
		}
	}
	if !filingRequest(h, it.ID) {
		t.Fatal("filing did not fail")
	}
	select {
	case <-saved:
	case <-time.After(5 * time.Second):
		t.Fatal("the queued save did not finish")
	}
	st.imu.Lock()
	var row InboxItem
	err := json.Unmarshal(st.rows[it.ID], &row)
	st.imu.Unlock()
	if err != nil || !row.open() || row.Title != "Concurrent title" || stateOf(h, &row) != stateOf(h, it) {
		t.Fatalf("the queued save kept a failed closure or lost a concurrent update: %s, %v", stateOf(h, &row), err)
	}
}

func TestInboxFilingFailureKeepsConcurrentUpdates(t *testing.T) {
	h, st := newBulkFailHub(t)
	it := filingItem(h, "item")
	other := filingItem(h, "other")
	st.failAll = true
	st.failHook = func(string) {
		h.mu.Lock()
		defer h.mu.Unlock()
		it.Title, it.Summary = "Concurrent title", "Concurrent summary"
		it.Parent = &InboxParent{Kind: ParentInbox, ID: other.ID, By: ParentByUser}
		h.touched(it.ID) // a parent edit has its own ownership, separate from filing
		h.chainAdd(it, InboxChainEntry{Kind: ChainReceived, Text: "Concurrent message"})
		other.Title = "Unrelated update"
	}
	if !filingRequest(h, it.ID) {
		t.Fatal("filing did not report the failed row")
	}
	if !it.open() || it.Title != "Concurrent title" || it.Summary != "Concurrent summary" || other.Title != "Unrelated update" {
		t.Fatalf("failure lost a concurrent update or retained closure: %s", stateOf(h, it))
	}
	if len(it.Chain) != 2 || it.Chain[1].Text != "Concurrent message" || it.ChainSeq != 3 || it.Parent == nil || it.Parent.ID != other.ID {
		t.Fatalf("failure lost the concurrent chain/parent: %+v / %+v", it.Chain, it.Parent)
	}
}

// filingProbeStore observes the real per-row persistence boundary, including batch fallback.
type filingProbeStore struct {
	*inboxPutFailStore
	before        func(id string, data []byte)
	beforeContext func(context.Context)
}

func (s *filingProbeStore) PutInboxItem(ctx context.Context, id string, data []byte, updated time.Time, done *time.Time) error {
	if s.beforeContext != nil {
		s.beforeContext(ctx)
	}
	if s.before != nil {
		s.before(id, data)
	}
	return s.inboxPutFailStore.PutInboxItem(ctx, id, data, updated, done)
}

func (s *filingProbeStore) PutInboxItems(ctx context.Context, rows []managerstore.InboxRow) error {
	return writeLone(ctx, rows, s.batchFail, s.PutInboxItem)
}

type filingSecondSave struct{}

func TestInboxFilingFailureRestoresCappedChain(t *testing.T) {
	h, st := newBulkFailHub(t)
	it := filingItem(h, "item")
	for len(it.Chain) < chainMax {
		h.chainAdd(it, InboxChainEntry{Kind: ChainReceived, Text: "Existing message"})
	}
	before := stateOf(h, it)
	st.failAll = true
	if !filingRequest(h, it.ID) || stateOf(h, it) != before {
		t.Fatal("failed filing lost the head of a full chain")
	}
}

func TestInboxFilingSuccessPersistsOnce(t *testing.T) {
	for _, tc := range []struct {
		name    string
		dismiss bool
		why     string
	}{
		{"done", false, "user"},
		{"dismiss", true, "dismissed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, st := newBulkFailHub(t)
			it := filingItem(h, "item")
			ctx := context.Background()
			run := func() error {
				_, err := h.SetDone(ctx, "item", true, tc.dismiss)
				return err
			}
			if err := run(); err != nil {
				t.Fatalf("filing: %v", err)
			}
			if err := run(); err != nil {
				t.Fatalf("idempotent retry: %v", err)
			}
			st.imu.Lock()
			var row InboxItem
			err := json.Unmarshal(st.rows[it.ID], &row)
			st.imu.Unlock()
			if err != nil || row.open() || row.DoneBy != tc.why {
				t.Fatalf("filing did not persist: %s, %v", stateOf(h, &row), err)
			}
			if len(it.Chain) != 2 || it.Chain[1].Kind != ChainDone || it.ChainSeq != 2 || st.doneAt(it.ID) == nil {
				t.Fatalf("filing/retry changed the chain or lost the row: %+v", it.Chain)
			}
		})
	}
}

func TestInboxFilingConcurrentOutcomes(t *testing.T) {
	for _, firstFail := range []bool{false, true} {
		for _, secondFail := range []bool{false, true} {
			for _, reopen := range []bool{false, true} {
				name := fmt.Sprintf("firstFail=%v/secondFail=%v/reopen=%v", firstFail, secondFail, reopen)
				t.Run(name, func(t *testing.T) {
					h, st := newBulkFailHub(t)
					it := filingItem(h, "item")
					before := stateOf(h, it)
					second := make(chan error, 1)
					var once sync.Once
					probe := &filingProbeStore{inboxPutFailStore: st, beforeContext: func(ctx context.Context) {
						if ctx.Value(filingSecondSave{}) != nil {
							st.failAll = secondFail
							return
						}
						st.failAll = false
						once.Do(func() {
							st.failAll = firstFail
							go func() {
								ctx := context.WithValue(context.Background(), filingSecondSave{}, true)
								_, err := h.SetDone(ctx, it.ID, !reopen, true)
								second <- err
							}()
							waitForItem(t, h, it.ID, nil)
						})
					}}
					h.deps.Store = func() Store { return probe }
					if failed := filingRequest(h, it.ID); failed != firstFail {
						t.Fatalf("first failure = %v, want %v", failed, firstFail)
					}
					select {
					case err := <-second:
						if (err == ErrNotPersisted) != secondFail {
							t.Fatalf("second error = %v, secondFail = %v", err, secondFail)
						}
					case <-time.After(5 * time.Second):
						t.Fatal("the second filing did not finish")
					}
					wantDone := !reopen
					if secondFail {
						wantDone = !firstFail
					}
					if it.open() == wantDone {
						t.Fatalf("final done = %v, want %v: %s", !it.open(), wantDone, stateOf(h, it))
					}
					if firstFail && secondFail && stateOf(h, it) != before {
						t.Fatalf("uncommitted filings changed the row: %s", stateOf(h, it))
					}
					if !firstFail || !secondFail {
						st.imu.Lock()
						var row InboxItem
						err := json.Unmarshal(st.rows[it.ID], &row)
						st.imu.Unlock()
						if err != nil || stateOf(h, &row) != stateOf(h, it) {
							t.Fatalf("stored and live outcomes differ: %s / %s, %v", stateOf(h, &row), stateOf(h, it), err)
						}
					}
				})
			}
		}
	}
}

func TestInboxUnrelatedSaveExcludesPendingFilings(t *testing.T) {
	for _, count := range []int{1, 2} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			h, st := newBulkFailHub(t)
			it := filingItem(h, "item")
			var writes []*inboxFiling
			// Hold the requests just before their save turn, without relying on mutex waiter scheduling.
			h.mu.Lock()
			for range count {
				w := h.beginFiling(it)
				h.file(it, time.Now(), "user")
				h.settleFiling(w)
				writes = append(writes, w)
			}
			it.Title = "Unrelated saved title"
			h.mu.Unlock()
			h.saveInbox(context.Background(), []*InboxItem{it})
			st.imu.Lock()
			var row InboxItem
			err := json.Unmarshal(st.rows[it.ID], &row)
			st.imu.Unlock()
			if err != nil || !row.open() || row.Title != "Unrelated saved title" || len(row.Chain) != 1 || row.ChainSeq != 1 {
				t.Fatalf("unrelated save made a pending filing durable: %s, %v", stateOf(h, &row), err)
			}
			st.failAll = true
			for _, w := range writes {
				if failed := h.saveInboxFilings(context.Background(), []*inboxFiling{w}); !failed[it.ID] {
					t.Fatal("the pending filing did not fail")
				}
			}
			if stateOf(h, &row) != stateOf(h, it) {
				t.Fatalf("rollback lost the unrelated save: %s / %s", stateOf(h, &row), stateOf(h, it))
			}
		})
	}
}

func TestInboxNewerFilingCommitSupersedesOlderPendingWrite(t *testing.T) {
	h, st := newBulkFailHub(t)
	it := filingItem(h, "item")
	var writes []*inboxFiling
	h.mu.Lock()
	for _, why := range []string{"user", "dismissed"} {
		w := h.beginFiling(it)
		h.file(it, time.Now(), why)
		h.settleFiling(w)
		writes = append(writes, w)
	}
	h.mu.Unlock()
	if failed := h.saveInboxFilings(context.Background(), writes[1:]); len(failed) != 0 {
		t.Fatal("the newer filing failed")
	}
	st.failAll = true
	if failed := h.saveInboxFilings(context.Background(), writes[:1]); !failed[it.ID] {
		t.Fatal("the superseded filing did not report its failed row")
	}
	st.imu.Lock()
	var row InboxItem
	err := json.Unmarshal(st.rows[it.ID], &row)
	st.imu.Unlock()
	if err != nil || it.open() || it.DoneBy != "dismissed" || len(it.Chain) != 2 || it.Chain[1].ID != "c3" ||
		stateOf(h, &row) != stateOf(h, it) {
		t.Fatalf("the older failed row rewound the committed filing: %s / %s, %v", stateOf(h, &row), stateOf(h, it), err)
	}
}
