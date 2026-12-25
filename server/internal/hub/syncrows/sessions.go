package syncrows

import (
	"bytes"
	"encoding/json"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/sessionlist"
)

const (
	// settle is how long a change of a computer's rows waits for the rest of it.
	settle = 100 * time.Millisecond
	// quietEvery is how often rows go out that only moved on (their last line, their activity): a working agent
	// changes its row with every step. The first after a quiet stretch goes at once, and what a list files a row under
	// never waits.
	quietEvery = 2500 * time.Millisecond
	// detailEvery is how often the complete row of a followed session goes out.
	detailEvery = time.Second
	// holdFor bounds how long a computer's rows are held while its manager restarts.
	holdFor = 90 * time.Second
)

// feed is one computer's session rows on their way into the table.
type feed struct {
	due     time.Time // when the next look is planned; zero: none
	looking bool      // a look runs
	again   bool      // another is wanted after it
	held    time.Time // the rows stay as they are until then; zero: not held
	sent    map[string]sentRow
	sentAt  time.Time
	details map[string][]byte // the complete rows last sent of the followed sessions
	detail  time.Time         // when the last of them went
	follow  map[string]bool   // sessions an app began to follow since the last look: their rows go again
	rows    int               // how many rows the computer has now
}

// sentRow is what a row was made of, to tell an unchanged one without encoding it.
type sentRow struct {
	summary []byte
	facts   sessionlist.Facts
}

func (r *Relay) feedLocked(machine string) *feed {
	f := r.feeds[machine]
	if f == nil {
		f = &feed{}
		r.feeds[machine] = f
	}
	return f
}

// SessionsChanged: the index has other rows of machine's than it had. It never blocks on the stream.
func (r *Relay) SessionsChanged(machine string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.planLocked(machine, r.feedLocked(machine), settle)
}

// Follow: an app that gets rows began to follow session, so its complete row goes out as it is now.
func (r *Relay) Follow(machine, session string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	f := r.feedLocked(machine)
	if f.follow == nil {
		f.follow = map[string]bool{}
	}
	f.follow[session] = true
	r.planLocked(machine, f, 0)
}

func (r *Relay) planLocked(machine string, f *feed, wait time.Duration) {
	if f.looking {
		f.again = true
		return
	}
	at := r.deps.Clock.Now().Add(wait)
	if !f.due.IsZero() && !at.Before(f.due) {
		return // one is planned for then or sooner
	}
	f.due = at
	r.deps.Clock.AfterFunc(wait, func() { r.look(machine, at) })
}

// Hold keeps the computers' rows as they are until each has listed again (Listed), at most holdFor: their manager
// restarts, and what it says of them until then is that it does not know.
func (r *Relay) Hold(machines []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	until := r.deps.Clock.Now().Add(holdFor)
	for _, machine := range machines {
		if f := r.feedLocked(machine); f.held.IsZero() {
			f.held = until
			r.planLocked(machine, f, settle)
		}
	}
}

// Listed: the computer listed its sessions to its manager as it is now, so its rows are true again.
func (r *Relay) Listed(machine string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if f := r.feedLocked(machine); !f.held.IsZero() {
		f.held = time.Time{}
		r.planLocked(machine, f, settle)
	}
}

// look sends what changed of machine's rows, or plans the next look.
func (r *Relay) look(machine string, planned time.Time) {
	r.mu.Lock()
	f := r.feedLocked(machine)
	if f.looking || !f.due.Equal(planned) {
		r.mu.Unlock()
		return // another took its place
	}
	f.due, f.looking = time.Time{}, true
	now := r.deps.Clock.Now()
	held := f.held.Sub(now)
	if f.held.IsZero() || held <= 0 {
		held, f.held = 0, time.Time{}
	}
	follow := f.follow
	f.follow = nil
	r.mu.Unlock()

	wait := r.feedRows(machine, f, now, held, follow)

	r.mu.Lock()
	defer r.mu.Unlock()
	f.looking = false
	if f.again {
		f.again = false
		if wait == 0 || wait > settle {
			wait = settle
		}
	}
	if wait > 0 {
		r.planLocked(machine, f, wait)
	}
}

// feedRows sends what is due of machine's rows and says when to look again; zero: when they change. Only the look that
// runs for the computer uses f's sent rows, so they need no lock.
func (r *Relay) feedRows(machine string, f *feed, now time.Time, held time.Duration, follow map[string]bool) time.Duration {
	key := Key{proto.RowsSession, machine}
	r.write.Lock()
	defer r.write.Unlock()
	_, have := r.table.digest(key)
	if held > 0 && have && len(follow) == 0 {
		return held
	}
	items, listed := r.deps.Sessions.Inventory(machine)
	if held > 0 && have {
		r.sendDetails(machine, f, items, now, follow, true)
		return held
	}
	paged := r.countSessions(f, len(items))
	if !listed || paged {
		f.sent = nil
		r.dropLocked(key)
		if !paged {
			return 0
		}
		return r.sendDetails(machine, f, items, now, follow, false)
	}
	if !have {
		f.sent = nil
	}
	put, gone, refiled := f.changes(items)
	var wait time.Duration
	switch {
	case have && len(put) == 0 && len(gone) == 0:
	case have && !refiled && now.Sub(f.sentAt) < quietEvery:
		wait = quietEvery - now.Sub(f.sentAt)
	default:
		rows := make([]proto.Row, 0, len(put))
		for i := range put {
			rows = append(rows, proto.Row{ID: sessionID(put[i].ID), Row: sessionBody(put[i])})
		}
		steps, err := r.table.prepare(key, !have, rows, gone)
		if err != nil {
			r.refuseLocked(key)
			return 0
		}
		r.accepted(key)
		r.send(steps)
		f.took(items)
		f.sentAt = now
	}
	if next := r.sendDetails(machine, f, items, now, follow, false); wait == 0 || next > 0 && next < wait {
		wait = next
	}
	return wait
}

// countSessions keeps how many rows the computer has and says whether all of them are too many to push. write is held.
func (r *Relay) countSessions(f *feed, rows int) (paged bool) {
	r.mu.Lock()
	f.rows = rows
	total := 0
	for _, other := range r.feeds {
		total += other.rows
	}
	was := r.paged
	limit := r.deps.SessionRows
	if was {
		limit = limit * 9 / 10 // back only clearly under it
	}
	r.paged = total > limit
	paged = r.paged
	if was && !paged {
		for machine, other := range r.feeds { // each computer's rows go in again
			if other != f {
				r.planLocked(machine, other, settle)
			}
		}
	}
	r.mu.Unlock()
	if was != paged {
		r.deps.Logf("rows: %d sessions in all, %d are pushed at most: paged %v", total, r.deps.SessionRows, paged)
		r.tellLegacy()
		if paged {
			for _, key := range r.table.keys(proto.RowsSession) {
				r.dropLocked(key)
			}
		}
	}
	return paged
}

// changes are the rows of items that are not as they were sent, the ids that went, and whether a list files any row
// elsewhere now: only rows that moved on may wait.
func (f *feed) changes(items []sessionlist.Item) (put []sessionlist.Item, gone []string, refiled bool) {
	listed := make(map[string]bool, len(items))
	for _, v := range items {
		id := sessionID(v.ID)
		listed[id] = true
		was, had := f.sent[id]
		facts := v.Facts()
		if had && was.facts == facts && sameBytes(was.summary, summaryOf(v)) {
			continue
		}
		refiled = refiled || !had || was.facts != facts
		put = append(put, v)
	}
	for id := range f.sent {
		if !listed[id] {
			gone = append(gone, id)
		}
	}
	return put, gone, refiled || len(gone) > 0
}

func (f *feed) took(items []sessionlist.Item) {
	f.sent = make(map[string]sentRow, len(items))
	for _, v := range items {
		f.sent[sessionID(v.ID)] = sentRow{summary: summaryOf(v), facts: v.Facts()}
	}
}

// sendDetails sends the complete rows of the followed sessions that changed, at most every detailEvery, and those of
// follow at once; with only, no others.
func (r *Relay) sendDetails(machine string, f *feed, items []sessionlist.Item, now time.Time, follow map[string]bool, only bool) time.Duration {
	followed := r.deps.Sessions.Followed(machine)
	if len(followed) == 0 {
		f.details = nil
		return 0
	}
	next := make(map[string][]byte, len(followed))
	for _, id := range followed {
		next[id] = f.details[id]
	}
	f.details = next
	soon := detailEvery - now.Sub(f.detail)
	var wait time.Duration
	for _, v := range items {
		id := sessionID(v.ID)
		sent, wanted := next[id]
		if !wanted || only && !follow[id] {
			continue
		}
		body, err := json.Marshal(v.Full)
		if err != nil || bytes.Equal(sent, body) && !follow[id] {
			continue
		}
		if soon > 0 && !follow[id] {
			wait = soon
			continue
		}
		next[id], f.detail = body, now
		r.deps.Stream.SendSession(machine, id, body)
	}
	return wait
}

// sessionID is the session of an index id, the ["<machine>","<session>"] tuple.
func sessionID(id string) string {
	var pair [2]string
	if json.Unmarshal([]byte(id), &pair) != nil {
		return id
	}
	return pair[1]
}

func summaryOf(v sessionlist.Item) []byte {
	raw, _ := v.Summary.(json.RawMessage)
	return raw
}

// sessionBody is proto.SessionRow's JSON, its summary as the index encoded it.
func sessionBody(v sessionlist.Item) json.RawMessage {
	facts, _ := json.Marshal(v.Facts())
	summary := summaryOf(v)
	b := make([]byte, 0, len(summary)+len(facts)+len(`{"s":,"f":}`))
	b = append(append(b, `{"s":`...), summary...)
	b = append(append(b, `,"f":`...), facts...)
	return append(b, '}')
}

// sameBytes compares by identity first: the index keeps the very bytes of a row that did not change.
func sameBytes(a, b []byte) bool {
	return len(a) == len(b) && (len(a) == 0 || &a[0] == &b[0] || bytes.Equal(a, b))
}
