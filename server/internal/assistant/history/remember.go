package history

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/shannon0321/jarvis/server/internal/conversationlog"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const rememberBatchDelay = 24 * time.Millisecond

type rememberWork struct {
	ctx      context.Context
	previous *conversationlog.ConversationHistory
	params   Params
	page     Page
	revision int64
	onStored func()
}

// RememberSoon queues source coverage after an interactive read. A source has
// one ordered writer, and compatible overlapping pages share a batch upsert.
func (d *Domain) RememberSoon(ctx context.Context, st Store, machine, sid string, previous *conversationlog.ConversationHistory, p Params, page Page, revision int64, report func(error), onStored ...func()) {
	key := [2]string{machine, sid}
	var stored func()
	if len(onStored) > 0 {
		stored = onStored[0]
	}
	d.rememberMu.Lock()
	queue, active := d.writes[key]
	if len(queue) >= 4 || !active && len(d.writes) >= 8 {
		d.rememberMu.Unlock()
		return // the revision-driven sweep recovers uncached coverage
	}
	d.writes[key] = append(queue, rememberWork{context.WithoutCancel(ctx), previous, p, page, revision, stored})
	d.rememberMu.Unlock()
	if !active {
		go d.drainWrites(st, key, report)
	}
}

func (d *Domain) drainWrites(st Store, key [2]string, report func(error)) {
	for {
		<-d.after(rememberBatchDelay)
		d.rememberMu.Lock()
		queue := d.writes[key]
		if len(queue) == 0 {
			delete(d.writes, key)
			d.rememberMu.Unlock()
			return
		}
		d.writes[key] = nil
		d.rememberMu.Unlock()
		ctx, cancel := context.WithTimeout(queue[0].ctx, 12*time.Second)
		d.writeQueued(ctx, st, key, queue, report)
		cancel()
	}
}

func (d *Domain) writeQueued(ctx context.Context, st Store, key [2]string, queue []rememberWork, report func(error)) {
	var ready *conversationlog.ConversationPage
	var notify []func()
	flush := func() {
		if ready != nil {
			if err := d.storePage(ctx, st, *ready); err != nil {
				report(err)
			} else {
				for _, fn := range notify {
					fn()
				}
			}
			notify = nil
		}
	}
	for _, w := range queue {
		batch, err := d.preparePage(ctx, key[0], key[1], w.previous, w.params, w.page, w.revision)
		if err != nil {
			if !errors.Is(err, ErrGenerationUnavailable) {
				report(err)
			}
			continue
		}
		if ready != nil && mergePages(ready, batch) {
			if w.onStored != nil {
				notify = append(notify, w.onStored)
			}
			continue
		}
		flush()
		ready = &batch
		if w.onStored != nil {
			notify = append(notify, w.onStored)
		}
	}
	flush()
}

func mergePages(ready *conversationlog.ConversationPage, next conversationlog.ConversationPage) bool {
	if ready.History != next.History || ready.ExpectedHistory != next.ExpectedHistory || ready.Revision != next.Revision ||
		ready.ThroughSeq < next.FromSeq || next.ThroughSeq < ready.FromSeq || len(ready.Items)+len(next.Items) > 1024 {
		return false
	}
	items := make([]proto.Item, 0, len(ready.Items)+len(next.Items))
	previous := make(map[string]proto.Item)
	for _, item := range ready.Items {
		if item.Seq <= next.FromSeq || item.Seq > next.ThroughSeq {
			items = append(items, item)
		} else if conversationlog.PayloadComplete(item) {
			previous[item.ID] = item
		}
	}
	for _, item := range next.Items {
		if full, ok := previous[item.ID]; ok && !conversationlog.PayloadComplete(item) {
			item = full
		}
		items = append(items, item)
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].Seq < items[j].Seq })
	ready.Tail = ready.Tail && ready.ThroughSeq >= next.ThroughSeq || next.Tail && next.ThroughSeq >= ready.ThroughSeq
	ready.FromSeq = min(ready.FromSeq, next.FromSeq)
	ready.ThroughSeq = max(ready.ThroughSeq, next.ThroughSeq)
	ready.Items = items
	return true
}
