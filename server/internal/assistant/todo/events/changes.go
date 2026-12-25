package events

import (
	"context"
	"slices"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

// Schedule coalesces Todo changes before comparing them with the last snapshot.
func (d *Domain) Schedule() {
	if !d.Enabled() {
		return
	}
	d.mu.Lock()
	if d.armed || d.marks == nil {
		d.mu.Unlock()
		return
	}
	d.armed = true
	d.mu.Unlock()
	d.after(settle, d.Flush)
}

func (d *Domain) Flush() {
	d.mu.Lock()
	d.armed = false // A concurrent write can schedule the next snapshot.
	d.mu.Unlock()
	d.flush()
}

func (d *Domain) flush() {
	d.flushing.Lock()
	defer d.flushing.Unlock()
	cur := d.source.Snapshot()
	d.mu.Lock()
	prev := d.marks
	d.marks = cur
	gone := map[string]*Evidence{}
	for id, evidence := range d.gone {
		if _, there := cur[id]; !there {
			gone[id] = evidence
			delete(d.gone, id)
		}
	}
	d.mu.Unlock()
	if prev == nil {
		return
	}
	ids := make([]string, 0, len(cur)+len(prev))
	for id := range cur {
		ids = append(ids, id)
	}
	for id := range prev {
		if _, there := cur[id]; !there {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	var tell []string
	for _, id := range ids {
		if now, there := cur[id]; !there || now != prev[id] {
			tell = append(tell, id)
		}
	}
	if len(tell) == 0 {
		d.retry(false)
		return
	}
	ctx, cancel := context.WithTimeout(d.context(), noticeTimeout)
	verdicts := d.verdicts(ctx, tell, gone)
	cancel()
	untold, dropped := 0, 0
	for _, id := range ids {
		now, there := cur[id]
		was, known := prev[id]
		switch verdicts[id] {
		case Hidden:
			continue
		case Untold:
			if untold++; untold > eventLimit {
				dropped++
				continue
			}
			d.deferChange(id, was, known, gone[id])
			continue
		}
		var change assistantwire.TodoChangedEvent
		switch {
		case there && !known:
			change = now.change(id, assistantwire.TodoCreated)
		case there && now != was:
			change = now.change(id, assistantwire.TodoUpdated)
		case !there:
			change = was.change(id, assistantwire.TodoDeleted)
		default:
			continue
		}
		d.enqueue(notice{change: &change})
	}
	if dropped > 0 {
		d.log("todos: %d todos wait for their verdict: what changed of %d more is dropped", eventLimit, dropped)
	}
	d.retry(untold > 0)
}

// deferChange retains the last known mark and the deletion evidence for retry.
func (d *Domain) deferChange(id string, was Mark, known bool, evidence *Evidence) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if known {
		d.marks[id] = was
	} else {
		delete(d.marks, id)
	}
	if evidence != nil {
		d.gone[id] = evidence
	}
}

func (d *Domain) retry(untold bool) {
	d.mu.Lock()
	if !untold {
		d.retries = 0
		d.mu.Unlock()
		return
	}
	if d.retryArmed {
		d.mu.Unlock()
		return
	}
	delay := retryDelay(d.retries)
	d.retries++
	d.retryArmed = true
	d.mu.Unlock()
	d.after(delay, func() {
		d.mu.Lock()
		d.retryArmed = false
		d.mu.Unlock()
		if d.context().Err() == nil {
			d.flush()
		}
	})
}
