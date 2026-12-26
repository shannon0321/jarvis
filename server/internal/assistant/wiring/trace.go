package wiring

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strconv"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

const (
	// TraceCap is how many rows the manager keeps.
	TraceCap = 512
	// traceField bounds each string of a row, so that a full ring stays under 2 MiB and a page under 12 KB.
	traceField = 64
	// TracePageMax is the most rows one page of the trace has.
	TracePageMax = 10
)

// Trace is the manager's ring of what it saw happen since it started: metadata only. Publishing is a lock and a copy,
// done once by whoever owns the transition; reading copies the ring out and filters it outside the lock.
type Trace struct {
	clock   Clock
	epoch   string
	started time.Time

	mu   sync.Mutex
	rows [TraceCap]assistantwire.WiringTraceRow
	next int64 // the next row's seq, from 1
}

// NewTrace is an empty ring for a manager starting now.
func NewTrace(clock Clock) *Trace {
	now := clock.Now().UTC()
	return &Trace{clock: clock, started: now, epoch: strconv.FormatInt(now.UnixNano(), 36), next: 1}
}

// Publish adds a row; its seq and time are the ring's. A nil ring keeps nothing.
func (t *Trace) Publish(r assistantwire.WiringTraceRow) {
	if t == nil {
		return
	}
	for _, s := range []*string{&r.Domain, &r.SourceID, &r.Event, &r.Plane, &r.Stage, &r.RuleID, &r.BrickID, &r.Session,
		&r.CausationID, &r.InvocationID, &r.ReceiptID, &r.Outcome} {
		*s = clip(*s, traceField)
	}
	at := t.clock.Now().UTC()
	t.mu.Lock()
	defer t.mu.Unlock()
	r.Seq, r.At = t.next, at
	t.rows[(r.Seq-1)%TraceCap] = r
	t.next++
}

// startedAt is when the ring, and so this manager, started.
func (t *Trace) startedAt() time.Time {
	if t == nil {
		return time.Time{}
	}
	return t.started
}

// snapshot copies the rows out, newest first, with the oldest and newest seq kept and whether rows were lost.
func (t *Trace) snapshot() (rows []assistantwire.WiringTraceRow, earliest, newest int64, wrapped bool) {
	if t == nil {
		return nil, 0, 0, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	newest = t.next - 1
	if newest == 0 {
		return nil, 0, 0, false
	}
	earliest, wrapped = max(1, newest-TraceCap+1), newest > TraceCap
	rows = make([]assistantwire.WiringTraceRow, 0, newest-earliest+1)
	for seq := newest; seq >= earliest; seq-- {
		rows = append(rows, t.rows[(seq-1)%TraceCap])
	}
	return rows, earliest, newest, wrapped
}

// TraceQuery asks for a page, newest first. Outcomes and Domains match any of theirs.
type TraceQuery struct {
	Limit             int
	Event, RuleID     string
	BrickID, Session  string
	CausationID       string
	Domains, Outcomes []string
	Cursor            string
}

func (q TraceQuery) filter() string {
	raw, _ := json.Marshal([]any{q.Event, q.RuleID, q.BrickID, q.Session, q.CausationID, q.Domains, q.Outcomes})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:6])
}

func (q TraceQuery) matches(r assistantwire.WiringTraceRow) bool {
	for _, f := range [][2]string{{q.Event, r.Event}, {q.RuleID, r.RuleID}, {q.BrickID, r.BrickID}, {q.Session, r.Session},
		{q.CausationID, r.CausationID}} {
		if f[0] != "" && f[0] != f[1] {
			return false
		}
	}
	return (len(q.Domains) == 0 || slices.Contains(q.Domains, r.Domain)) &&
		(len(q.Outcomes) == 0 || slices.Contains(q.Outcomes, r.Outcome))
}

// traceCursor continues below Below, in the ring of Epoch and under the filter it was made for.
type traceCursor struct {
	Epoch  string `json:"e"`
	Below  int64  `json:"s"`
	Filter string `json:"f"`
}

// page is q's page of the ring, with what the ring still holds. A cursor of another manager's, or older than what is
// kept, ends its continuation: no rows, no cursor, resnapshot_required.
func (t *Trace) page(q TraceQuery) (assistantwire.WiringTrace, error) {
	rows, earliest, newest, wrapped := t.snapshot()
	out := assistantwire.WiringTrace{Items: []assistantwire.WiringTraceRow{}, Coverage: assistantwire.WiringCoverage{
		RingWrapped: wrapped, EarliestSeq: earliest, NewestSeq: newest}}
	if t != nil {
		out.Coverage.StartedAt = t.started
	}
	limit := q.Limit
	if limit <= 0 || limit > TracePageMax {
		limit = TracePageMax
	}
	below := newest + 1
	if q.Cursor != "" {
		c, ok := decodeCursor[traceCursor](q.Cursor)
		if !ok || c.Filter != q.filter() || c.Below < 1 {
			return out, ErrInvalid
		}
		switch {
		case t == nil || c.Epoch != t.epoch:
			out.Coverage.Restarted, out.Coverage.ResnapshotRequired = true, true
			return out, nil
		case c.Below <= earliest && wrapped: // the rows below it are gone
			out.Coverage.ResnapshotRequired = true
			return out, nil
		}
		below = c.Below
	}
	last := int64(0)
	for _, r := range rows {
		if r.Seq >= below || !q.matches(r) {
			continue
		}
		if len(out.Items) == limit { // one more matches: there is a next page
			out.NextCursor = encodeCursor(traceCursor{Epoch: t.epoch, Below: last, Filter: q.filter()})
			break
		}
		out.Items, last = append(out.Items, r), r.Seq
	}
	return out, nil
}

func encodeCursor(v any) string {
	raw, _ := json.Marshal(v)
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeCursor[T any](s string) (T, bool) {
	var out T
	if len(s) > 512 {
		return out, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(s)
	return out, err == nil && json.Unmarshal(raw, &out) == nil
}

// clip cuts s to at most n bytes on a rune boundary.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
