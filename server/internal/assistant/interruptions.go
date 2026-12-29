package assistant

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/interruptbatch"
	"github.com/shannon0321/jarvis/server/internal/assistant/recovery"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

// Interrupted receipts after the fact: a receipt for a turn the
// model service cut off stays in the chat, but once its task was dealt with it says how (cancelled, rerouted,
// resumed, accepted, done) and the apps draw it grey. Receipts with the same cause in one conversation within
// interruptBatchWindow form one batch: the first is its head and carries the batch, the others name the head in
// `group` and are drawn only inside it. The hub works out both and sends them; the apps only draw.

// interruptBatchWindow is how long after a batch's first interruption another with the same cause still joins it.
const interruptBatchWindow = 10 * time.Minute

// interruptTrackFor is how long the hub keeps re-sending an interrupted receipt when its task changes.
const interruptTrackFor = 48 * time.Hour

// interruptRefreshDelay gathers a burst of changes (a plan's tasks cancelled together) into one refresh.
var interruptRefreshDelay = time.Second

// Resolution values of an interrupted receipt.
const (
	resolutionPending   = interruptbatch.Pending
	resolutionCancelled = "cancelled"
	resolutionRerouted  = "rerouted"
	resolutionResumed   = "resumed"
	resolutionAccepted  = "accepted"
	resolutionDone      = "done"
)

// interruptCause is the cause of a cut-off turn by its error text (silent: the turn had no output at all).
func interruptCause(errText string, silent bool) string {
	return recovery.Cause(turnErrorCode(errText), silent)
}

// interruptBook remembers the interrupted receipts the hub still re-sends when their tasks change, and what it last
// sent for each, so that only a change goes out.
type interruptBook struct {
	mu sync.Mutex
	// appendMu: one interrupted receipt at a time picks its batch, so that two cut off at once do not both start one.
	appendMu sync.Mutex
	// convs: conversation → the earliest interrupted receipt still followed there.
	convs map[string]time.Time
	sent  map[string]map[string]string // conversation → receipt id → the body last sent (let go with the conversation)
	armed bool
}

func (b *interruptBook) init() {
	if b.convs == nil {
		b.convs = map[string]time.Time{}
		b.sent = map[string]map[string]string{}
	}
}

// remember records body as what the apps last got of receipt id in conv, and returns what they had before ("" for nothing).
func (b *interruptBook) remember(conv, id, body string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.init()
	last := b.sent[conv][id]
	if body == "" {
		delete(b.sent[conv], id)
		return last
	}
	if b.sent[conv] == nil {
		b.sent[conv] = map[string]string{}
	}
	b.sent[conv][id] = body
	return last
}

// follow has the refreshes look at conversation conv's interrupted receipts from at on.
func (b *interruptBook) follow(conv string, at time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.init()
	if old, ok := b.convs[conv]; !ok || at.Before(old) {
		b.convs[conv] = at
	}
}

// appendInterrupted writes an interrupted receipt for task t's turn on run, which its body names (#10465): its cause
// (one the caller knows, such as recovery.CauseStopped, stands), and the batch it joins when another receipt in the
// same conversation with the same cause began one less than interruptBatchWindow ago.
func (s *Service) appendInterrupted(ctx context.Context, t Todo, run SessionRef, body receiptBody, silent bool) {
	body.MachineID, body.SessionID = run.MachineID, run.SessionID
	if body.Cause == "" { // one the caller knows (recovery.CauseStopped) stands
		body.Cause = interruptCause(body.Error, silent)
	}
	body.Resolution = resolutionPending
	b := &s.interrupts
	b.appendMu.Lock()
	defer b.appendMu.Unlock()
	now := time.Now().UTC()
	if head, ok := s.interruptHead(ctx, t.Origin, body.Cause, now); ok {
		body.Group = head.ID
	}
	item, err := s.appendFeed(ctx, t.Origin, feedReceipt, t.ID, body)
	if err != nil {
		s.logf("task %s: receipt: %v", t.ID, err)
		return
	}
	at := item.At
	if body.Group != "" {
		if head, err := s.feedItem(ctx, body.Group); err == nil && head != nil {
			at = head.At
		}
	}
	b.follow(t.Origin, at)
	s.interruptsSoon()
}

// interruptHead is the head of the batch an interruption with cause in conv at now joins: the latest receipt there
// with that cause that heads a batch (names none) and began at most interruptBatchWindow before now.
func (s *Service) interruptHead(ctx context.Context, conv, cause string, now time.Time) (FeedItem, bool) {
	items, err := s.rawFeed(ctx, conv, now.Add(-interruptBatchWindow))
	if err != nil {
		return FeedItem{}, false
	}
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		rb, ok := interruptedBody(it)
		if !ok || rb.Group != "" || rb.Cause != cause || now.Sub(it.At) > interruptBatchWindow {
			continue
		}
		return it, true
	}
	return FeedItem{}, false
}

// interruptedBody is item's receipt body when it is an interrupted receipt.
func interruptedBody(it FeedItem) (interruptbatch.Receipt, bool) {
	if it.Kind != feedReceipt {
		return interruptbatch.Receipt{}, false
	}
	return interruptbatch.Read(it.Body)
}

// resolveInterruptions writes into the interrupted receipts among items how each was dealt with (resolution) and, on
// each batch's head, the batch. A member whose head is not among items brings the head along (its body changed), so
// a page read after the head still updates it. The page's other receipts tell what went on after an interruption.
func (s *Service) resolveInterruptions(ctx context.Context, conversation string, items []FeedItem) []FeedItem {
	var feed interruptbatch.Feed
	have := make(map[string]bool, len(items))
	add := func(it FeedItem) {
		if it.Kind == feedReceipt && !have[it.ID] {
			feed.Add(it.ID, it.Ref, it.At, it.Body)
		}
		have[it.ID] = true
	}
	for _, it := range items {
		add(it)
	}
	if len(feed.Cuts) == 0 {
		return items
	}
	from := feed.Cuts[0].At
	for _, cut := range feed.Cuts {
		if cut.At.Before(from) {
			from = cut.At
		}
		if cut.Group == "" || have[cut.Group] {
			continue
		}
		if head, err := s.feedItem(ctx, cut.Group); err == nil && head != nil && head.Conversation == conversation {
			add(*head)
			items = append(items, *head)
			if head.At.Before(from) {
				from = head.At
			}
		}
	}
	// Include off-page members and later receipts in the counts only.
	if all, err := s.feedFrom(ctx, conversation, from); err == nil {
		for _, it := range all {
			add(it)
		}
	}
	derived := s.deriveInterruptions(&feed)
	for i, it := range items {
		if body, ok := derived[it.ID]; ok {
			items[i].Body = body
		}
	}
	slices.SortStableFunc(items, func(a, b FeedItem) int {
		if c := a.At.Compare(b.At); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	s.interrupts.follow(conversation, from)
	return items
}

// interruptReadPages caps how many feed pages feedFrom reads after an interruption.
const interruptReadPages = 20

// feedFrom is conversation conv's feed from at on, page after page (one page is feedPage items): the receipts that
// show a task went on after it was cut off can come long after it in a busy chat. At most interruptReadPages pages.
func (s *Service) feedFrom(ctx context.Context, conv string, at time.Time) ([]FeedItem, error) {
	var out []FeedItem
	since := at.Add(-time.Microsecond)
	for range interruptReadPages {
		page, err := s.rawFeed(ctx, conv, since)
		if err != nil {
			return out, err
		}
		out = append(out, page...)
		if len(page) < feedPage {
			break
		}
		since = page[len(page)-1].At
	}
	return out, nil
}

func (s *Service) deriveInterruptions(feed *interruptbatch.Feed) map[string]json.RawMessage {
	loaded := s.todosLoaded()
	return feed.Project(func(c interruptbatch.Cut, wentOn bool) string {
		return s.receiptResolution(FeedItem{Ref: c.TodoID, At: c.At}, loaded, wentOn)
	}, func(message string) string { return interruptCause(message, false) })
}

// receiptResolution is how the task of interrupted receipt it was dealt with since; pending while it was not. wentOn:
// a later receipt of the same task exists (its agent went on after the interruption). Without the todos read, every
// one is pending.
func (s *Service) receiptResolution(it FeedItem, loaded, wentOn bool) string {
	if !loaded || it.Ref == "" {
		return resolutionPending
	}
	t, ok := s.todoNow(it.Ref)
	if !ok {
		return resolutionCancelled // the task is gone: removed by hand
	}
	at := it.At
	if s.successorOf(t.ID) != "" {
		return resolutionRerouted // another to-do took its work over: a supersede or a take-over links it
	}
	if t.Cancelled() {
		if s.rerouted(t, at) { // a cancellation from before supersede links: a new task with its title
			return resolutionRerouted
		}
		return resolutionCancelled
	}
	if t.DoneAt != nil {
		if t.DoneBy == managerstore.DoneByReview || t.Supervision != nil && t.ReviewState() == reviewAccepted {
			return resolutionAccepted
		}
		return resolutionDone
	}
	for _, a := range t.Agents {
		if a.LinkedAt.After(at) && a.ReleasedAt == nil && a.DismissedAt == nil {
			return resolutionRerouted // another agent took the task over
		}
	}
	if wentOn {
		return resolutionResumed
	}
	s.tasks.mu.Lock()
	working := s.tasks.working[t.ID]
	s.tasks.mu.Unlock()
	if working.After(at) {
		return resolutionResumed
	}
	return resolutionPending
}

// rerouted: cancelled task t was dispatched again after at, as a new task with the same title from the same
// conversation (the old one cancelled, a new one started), as receipts written before supersede links read.
func (s *Service) rerouted(t Todo, at time.Time) bool {
	title := strings.TrimSpace(t.Title)
	if title == "" || t.Origin == "" {
		return false
	}
	todoRead := s.todos.Read()
	defer todoRead.Close()
	for _, o := range todoRead.Entries() {
		if o.ID != t.ID && o.Origin == t.Origin && strings.TrimSpace(o.Title) == title && o.CreatedAt.After(at) {
			return true
		}
	}
	return false
}

// interruptsSoon has the followed interrupted receipts looked at again shortly: a task changed (cancelled, closed,
// reopened, an agent linked), one of its agents started a turn, or a receipt was written.
func (s *Service) interruptsSoon() {
	b := &s.interrupts
	b.mu.Lock()
	b.init()
	if b.armed || len(b.convs) == 0 {
		b.mu.Unlock()
		return
	}
	b.armed = true
	b.mu.Unlock()
	time.AfterFunc(interruptRefreshDelay, func() {
		b.mu.Lock()
		b.armed = false
		b.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		s.refreshInterruptions(ctx)
	})
}

// refreshInterruptions sends the apps every followed interrupted receipt whose body changed since it was last sent
// (an assistant_feed event with the same id: the apps take the new body). Conversations whose receipts are all older
// than interruptTrackFor are let go.
func (s *Service) refreshInterruptions(ctx context.Context) {
	b := &s.interrupts
	b.mu.Lock()
	b.init()
	convs := make(map[string]time.Time, len(b.convs))
	for c, at := range b.convs {
		if time.Since(at) > interruptTrackFor {
			delete(b.convs, c)
			delete(b.sent, c)
			continue
		}
		convs[c] = at
	}
	b.mu.Unlock()
	for conv, from := range convs {
		items, err := s.feedFrom(ctx, conv, from)
		if err != nil {
			continue
		}
		var feed interruptbatch.Feed
		for _, it := range items {
			if it.Kind == feedReceipt {
				feed.Add(it.ID, it.Ref, it.At, it.Body)
			}
		}
		derived := s.deriveInterruptions(&feed)
		for _, it := range items {
			if it.Kind != feedReceipt {
				continue
			}
			// An empty projection restores the stored body after a change.
			body := derived[it.ID]
			if b.remember(conv, it.ID, string(body)) == string(body) {
				continue
			}
			if body != nil {
				it.Body = body
			}
			s.event(ctx, map[string]any{"type": "assistant_feed", "conversation": conv, "item": it})
		}
	}
}
