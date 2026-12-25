package inbox

import (
	"context"
	"fmt"
	"maps"
	"sort"
	"sync"
	"time"
)

// ForwardUncertain marks a send that must be retried using its original client message ID.
const ForwardUncertain = "uncertain"

const inboxTodoForwardLedgerCap = 2000

// ForwardStore stores the Inbox's delivery receipts under its existing settings key.
type ForwardStore interface {
	LoadForwardReceipts(context.Context) (map[string]ForwardReceipt, error)
	SaveForwardReceipts(context.Context, map[string]ForwardReceipt) error
}

type forwardLedger struct {
	storeMu  sync.Mutex
	mu       sync.Mutex
	loaded   bool
	records  map[string]ForwardReceipt
	pending  map[string]ForwardReceipt
	inFlight map[string]bool
}

// ForwardReceipt is one persisted idempotency entry keyed by (inbox_item_id, todo_id).
type ForwardReceipt struct {
	InboxItemID  string    `json:"inbox_item_id"`
	TodoID       string    `json:"todo_id"`
	Last         string    `json:"last,omitempty"`
	CanonicalURL string    `json:"canonical_url,omitempty"`
	Status       string    `json:"status"`
	MachineID    string    `json:"machine_id,omitempty"`
	SessionID    string    `json:"session_id,omitempty"`
	ClientMsgID  string    `json:"client_msg_id,omitempty"`
	WasResume    bool      `json:"was_resume,omitempty"`
	Reason       string    `json:"reason,omitempty"`
	ForwardedAt  time.Time `json:"forwarded_at"`
}

func TerminalForward(status string) bool {
	switch status {
	case ForwardSent, ForwardQueued, ForwardResumed, ForwardFallback:
		return true
	default:
		return false
	}
}

func ForwardKey(itemID, todoID string) string {
	return itemID + "\n" + todoID
}

// LoadForwardLedger reads persisted (inbox_item_id, todo_id) forwarding records once per process.
// Serialized by storeMu so overlapping passes cannot race initial load against writes or publish an empty map on failure.
func (d *Domain) LoadForwardLedger(ctx context.Context) error {
	b := &d.forward
	b.mu.Lock()
	if b.loaded {
		b.mu.Unlock()
		return nil
	}
	b.mu.Unlock()

	b.storeMu.Lock()
	defer b.storeMu.Unlock()

	b.mu.Lock()
	if b.loaded {
		b.mu.Unlock()
		return nil
	}
	b.mu.Unlock()

	loaded, err := d.deps.ForwardStore.LoadForwardReceipts(ctx)
	if err != nil {
		return err
	}

	b.mu.Lock()
	b.records = loaded
	if b.pending == nil {
		b.pending = map[string]ForwardReceipt{}
	}
	for k, rec := range loaded {
		if rec.Status == ForwardUncertain {
			b.pending[k] = rec
		}
	}
	b.loaded = true
	b.mu.Unlock()
	return nil
}

func (d *Domain) ClaimForward(ctx context.Context, itemID, todoID, last string) (claimed bool, pending *ForwardReceipt, err error) {
	if err := d.LoadForwardLedger(ctx); err != nil {
		return false, nil, err
	}
	key := ForwardKey(itemID, todoID)
	b := &d.forward
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.inFlight == nil {
		b.inFlight = map[string]bool{}
	}
	if b.inFlight[key] {
		return false, nil, nil
	}
	if rec, exists := b.records[key]; exists && TerminalForward(rec.Status) {
		if last == "" || rec.Last == "" || rec.Last == last {
			return false, nil, nil
		}
	}
	if p, exists := b.pending[key]; exists && (last == "" || p.Last == "" || p.Last == last) {
		cp := p
		pending = &cp
	}
	b.inFlight[key] = true
	return true, pending, nil
}

// FinishForward releases the in-flight claim for (itemID, todoID). When persist is true, it durably persists
// the record under storeMu BEFORE publishing it into the authoritative in-memory ledger; on persistence error,
// the previous in-memory ledger state is preserved, the in-flight marker is cleared, and the error is returned so a later pass retries.
func (d *Domain) FinishForward(ctx context.Context, rec ForwardReceipt, persist bool) error {
	key := ForwardKey(rec.InboxItemID, rec.TodoID)
	b := &d.forward
	if !persist {
		b.mu.Lock()
		delete(b.inFlight, key)
		b.mu.Unlock()
		return nil
	}

	b.storeMu.Lock()
	defer b.storeMu.Unlock()

	b.mu.Lock()
	if !b.loaded {
		delete(b.inFlight, key)
		b.mu.Unlock()
		return fmt.Errorf("todo forward ledger not loaded")
	}
	next := maps.Clone(b.records)
	if next == nil {
		next = map[string]ForwardReceipt{}
	}
	next[key] = rec
	if len(next) > inboxTodoForwardLedgerCap {
		pruneForwardReceipts(next, inboxTodoForwardLedgerCap)
	}
	b.mu.Unlock()

	if err := d.deps.ForwardStore.SaveForwardReceipts(ctx, next); err != nil {
		b.mu.Lock()
		delete(b.inFlight, key)
		b.mu.Unlock()
		d.deps.Logf("inbox: save todo forward ledger: %v", err)
		return err
	}

	b.mu.Lock()
	b.records = next
	if TerminalForward(rec.Status) {
		delete(b.pending, key)
	} else if rec.Status == ForwardUncertain {
		if b.pending == nil {
			b.pending = map[string]ForwardReceipt{}
		}
		b.pending[key] = rec
	}
	delete(b.inFlight, key)
	b.mu.Unlock()
	return nil
}

// RecordUncertainForward saves a retryable uncertain-send marker so later passes retry only via the node's
// idempotent send/resume path with the same client_msg_id instead of emitting a duplicate supervisor fallback.
func (d *Domain) RecordUncertainForward(ctx context.Context, rec ForwardReceipt) {
	rec.Status = ForwardUncertain
	key := ForwardKey(rec.InboxItemID, rec.TodoID)
	b := &d.forward
	// Keep in-memory pending state even if durable persistence fails, so in-process retries still use the same client_msg_id.
	b.mu.Lock()
	if b.pending == nil {
		b.pending = map[string]ForwardReceipt{}
	}
	b.pending[key] = rec
	b.mu.Unlock()

	_ = d.FinishForward(ctx, rec, true)
}

func pruneForwardReceipts(m map[string]ForwardReceipt, keep int) {
	type entry struct {
		key string
		at  time.Time
	}
	list := make([]entry, 0, len(m))
	for k, v := range m {
		list = append(list, entry{key: k, at: v.ForwardedAt})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].at.After(list[j].at) })
	for i := keep; i < len(list); i++ {
		delete(m, list[i].key)
	}
}
