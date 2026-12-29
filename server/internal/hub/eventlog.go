package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/bus"
	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/hub/syncrows"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/sessionlist"
)

// The event log: every message broadcast sends every app carries event_seq, one
// more than the last, and the hub keeps the latest ones. An app that reconnects says which stream and seq it had
// (?event_stream=&event_seq= on /api/v1/ws) and gets what it missed instead of starting over; its hello says whether
// that worked (resumed). A stopping hub hands the log to the next one through Postgres (settings "hub.event_log",
// taken once), so a deploy keeps the stream and its numbers; after a crash a new stream starts and apps refresh.
//
// What an app gets per connection (snapshots on connect, sessions_delta, a session's items and delta, terminal frames)
// is not in it: the snapshots are complete state, items resume by since_seq, terminals by epoch and after_seq.

const (
	eventLogMax    = 6000             // events kept, the marks of rows frames among them
	eventLogBytes  = 8 << 20          // and at most this much of them
	eventLogAge    = 15 * time.Minute // and none older
	eventReplayMax = 400              // more events than this to catch up on (a client's queue holds 512): start over
	eventLogKey    = "hub.event_log"
	eventLogStale  = 10 * time.Minute // a log handed over longer ago than this is not continued
)

type loggedEvent struct {
	Seq         int64     `json:"seq"`
	At          time.Time `json:"at"`
	Elicitation bool      `json:"elicitation,omitempty"`
	Body        []byte    `json:"body"` // as sent, event_seq included
	// Mark: a rows frame had this number (Publish). The rows are in the table, so nothing of it is replayed. The entry
	// keeps the numbers without a gap, which a hub before the marks counts on when it takes the log over; the body it
	// would then replay says nothing.
	Mark bool `json:"mark,omitempty"`
}

// eventLog is guarded by Hub.mu (broadcast appends under it).
type eventLog struct {
	stream string
	seq    int64
	events []loggedEvent // oldest first
	bytes  int
}

type savedEventLog struct {
	Stream  string        `json:"stream"`
	Seq     int64         `json:"seq"`
	Events  []loggedEvent `json:"events"`
	SavedAt time.Time     `json:"saved_at"`
}

func newEventLog() *eventLog { return &eventLog{stream: randomHex(8)} }

// decodeEvent preserves opaque numbers in incoming events.
func decodeEvent(raw []byte) (map[string]any, error) {
	var event map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&event); err != nil {
		return nil, err
	}
	if len(bytes.Trim(raw[dec.InputOffset():], " \t\r\n")) != 0 {
		return nil, errors.New("trailing data after event")
	}
	return event, nil
}

// stampEvent owns the exact top-level cursor. A sender's nested fields are its own.
func stampEvent[T any](event map[string]T, seq int64) []byte {
	if _, exists := event["event_seq"]; exists {
		event = maps.Clone(event)
		delete(event, "event_seq")
	}
	body, _ := marshalItems(struct {
		Seq    int64        `json:"event_seq"`
		Fields map[string]T `json:",embed"`
	}{seq, event})
	return body
}

// add advances the cursor only when the numbered event can be encoded.
func (l *eventLog) add(event map[string]any, elicitation bool, now time.Time) []byte {
	body := stampEvent(event, l.seq+1)
	if body == nil {
		return nil
	}
	l.seq++
	l.events = append(l.events, loggedEvent{Seq: l.seq, At: now, Elicitation: elicitation, Body: body})
	l.bytes += len(body)
	l.trim(now)
	return body
}

// mark takes the next number for a rows frame.
func (l *eventLog) mark(now time.Time) int64 {
	l.seq++
	body := fmt.Appendf(nil, `{"event_seq":%d,"type":"rows"}`, l.seq)
	l.events = append(l.events, loggedEvent{Seq: l.seq, At: now, Body: body, Mark: true})
	l.bytes += len(body)
	l.trim(now)
	return l.seq
}

func (l *eventLog) trim(now time.Time) {
	drop := 0
	for drop < len(l.events) && (len(l.events)-drop > eventLogMax || l.bytes > eventLogBytes || now.Sub(l.events[drop].At) > eventLogAge) {
		l.bytes -= len(l.events[drop].Body)
		drop++
	}
	if drop > 0 {
		// Copying what is kept into a new array on every add cost a full log's worth (6000 events) per broadcast, under
		// Hub.mu. Slicing the front off lets append move the kept events only when the array is full, every few
		// hundred adds; clearing the dropped slots lets their bodies go now, not at that move.
		clear(l.events[:drop])
		l.events = l.events[drop:]
	}
}

// since is what a client that last saw (stream, after) missed; ok is false when that cannot be told (another stream,
// fallen out of the log, too much of it): the client starts over from the snapshots.
func (l *eventLog) since(stream string, after int64) (missed []loggedEvent, ok bool) {
	if stream == "" || stream != l.stream || after < 0 || after > l.seq {
		return nil, false
	}
	if after == l.seq {
		return nil, true
	}
	if len(l.events) == 0 || l.events[0].Seq > after+1 {
		return nil, false
	}
	for _, e := range l.events[len(l.events)-int(l.seq-after):] {
		if !e.Mark {
			missed = append(missed, e)
		}
	}
	if len(missed) > eventReplayMax {
		return nil, false
	}
	return missed, true
}

// saveEventLog hands the log to the next hub process (a stopping hub, beginStop).
func (h *Hub) saveEventLog(ctx context.Context) {
	if h.store == nil {
		return
	}
	h.mu.Lock()
	l := h.events
	saved := savedEventLog{Stream: l.stream, Seq: l.seq, Events: append([]loggedEvent(nil), l.events...), SavedAt: time.Now()}
	h.mu.Unlock()
	if err := h.store.PutSetting(ctx, eventLogKey, saved); err != nil {
		h.logf("event log: hand over: %v", err)
	}
}

// loadEventLog continues the stream the last hub handed over, if it did so lately; otherwise a new stream starts.
func (h *Hub) loadEventLog(ctx context.Context) {
	l := newEventLog()
	if h.store != nil {
		var saved savedEventLog
		ok, err := h.store.TakeSetting(ctx, eventLogKey, &saved)
		switch {
		case err != nil:
			h.logf("event log: take over: %v (a new stream: apps refresh)", err)
		case ok && saved.Stream != "" && time.Since(saved.SavedAt) < eventLogStale:
			l.stream, l.seq, l.events = saved.Stream, saved.Seq, saved.Events
			for _, e := range l.events {
				l.bytes += len(e.Body)
			}
			l.trim(time.Now())
			h.logf("event log: continuing stream %s at %d (%d events kept)", l.stream, l.seq, len(l.events))
		}
	}
	h.mu.Lock()
	h.events = l
	h.mu.Unlock()
}

// resumeOf is the stream and last event a reconnecting client had (?event_stream=&event_seq=); resuming is false for
// a client that has none (a first connection, an older app).
func resumeOf(r *http.Request) (stream string, after int64, resuming bool) {
	q := r.URL.Query()
	stream = q.Get("event_stream")
	after, err := strconv.ParseInt(q.Get("event_seq"), 10, 64)
	return stream, after, stream != "" && err == nil
}

// helloLocked queues the hello, which says where the client's stream stands (event_stream, event_seq) and whether it
// resumes (resumed: what it missed follows at once, it need not refetch), then those events; h.mu is held.
func (h *Hub) helloLocked(c *client, hello map[string]any, stream string, after int64, resuming bool) {
	if h.events == nil {
		h.events = newEventLog()
	}
	var missed []loggedEvent
	ok := false
	if resuming {
		missed, ok = h.events.since(stream, after)
	}
	hello["event_stream"], hello["event_seq"], hello["resumed"] = h.events.stream, h.events.seq, ok
	var replays []proto.RowsFrame
	if c.rows {
		has := int64(-1)
		if resuming && stream == h.events.stream && after <= h.events.seq {
			has = after // its rows are the table's up to there, however many other events it missed
		}
		advertised, _ := hello["features"].([]string)
		c.todosRecentGranted = c.todosRecent && !h.rows.todosMixed && slices.Contains(advertised, assistantwire.CapabilityTodosRecent)
		view := c.rowProjection(h.rows.todosWindowed)
		hello["rows"], replays = view.hello(h.rowRelay().Hello(has))
	}
	b, err := json.Marshal(hello)
	if err != nil {
		return
	}
	c.queue(b)
	for _, f := range replays {
		c.sendJSON(f)
	}
	for _, e := range missed {
		if !e.Elicitation { // only for apps that said they answer forms: it has not said so yet; pending ones follow
			c.queue(e.forClient(c))
		}
	}
}

// rowRelay is the hub's relay of changed rows (syncrows), made at the first use.
func (h *Hub) rowRelay() *syncrows.Relay {
	h.rows.once.Do(func() {
		h.rows.relay = syncrows.New(syncrows.Dependencies{Stream: rowStream{h}, Sessions: rowStream{h}, Logf: h.logf})
	})
	return h.rows.relay
}

// rowStream gives the relay the hub's stream to the apps and its index of session rows.
type rowStream struct{ h *Hub }

// rowProjection tells a socket which kinds must still come from a full GET.
// Only hello can grant a window. A mixed roster can revoke it for this socket.
type rowProjection struct {
	legacyTodo bool
}

func (c *client) rowProjection(windowed bool) rowProjection {
	return rowProjection{legacyTodo: windowed && !c.todosRecentGranted}
}

func (p rowProjection) hides(kind string) bool {
	return p.legacyTodo && kind == proto.RowsTodo
}

// An off invalidates a set received before demotion. It carries no partial rows.
func (p rowProjection) hidesFrame(f proto.RowsFrame) bool {
	return !f.Off && p.hides(f.Kind)
}

func (p rowProjection) legacy(kinds []string) []string {
	if p.legacyTodo && !slices.Contains(kinds, proto.RowsTodo) {
		return append(slices.Clip(kinds), proto.RowsTodo)
	}
	return kinds
}

func (p rowProjection) hello(rows proto.HelloRows, replay []proto.RowsFrame) (proto.HelloRows, []proto.RowsFrame) {
	if p.legacyTodo {
		rows.Legacy = p.legacy(rows.Legacy)
		rows.Sets = slices.DeleteFunc(rows.Sets, func(s proto.RowSet) bool { return p.hides(s.Kind) })
		replay = slices.DeleteFunc(replay, p.hidesFrame)
	}
	return rows, replay
}

func (p rowProjection) legacyFrame(seq int64, kinds []string) []byte {
	kinds = p.legacy(kinds)
	frame, _ := json.Marshal(proto.RowsFrame{Type: "rows", EventSeq: seq, Legacy: &kinds})
	return frame
}

func (h *Hub) markRowsLocked() int64 {
	if h.events == nil {
		h.events = newEventLog()
	}
	return h.events.mark(time.Now())
}

func (s rowStream) Publish(f proto.RowsFrame, rest []byte, commit func(seq int64)) {
	h := s.h
	h.mu.Lock()
	defer h.mu.Unlock()
	seq := h.markRowsLocked()
	commit(seq)
	var frame, legacyFrame []byte
	for c := range h.clients {
		view := c.rowProjection(h.rows.todosWindowed)
		if !c.rows || view.hidesFrame(f) {
			continue
		}
		if f.Legacy != nil && view.legacyTodo {
			if legacyFrame == nil {
				legacyFrame = view.legacyFrame(seq, *f.Legacy)
			}
			c.queue(legacyFrame)
			continue
		}
		if frame == nil {
			frame = append(fmt.Appendf(make([]byte, 0, len(rest)+40), `{"event_seq":%d,`, seq), rest...)
		}
		c.queue(frame)
	}
}

func (s rowStream) SendSession(machine, session string, row json.RawMessage) {
	h, key := s.h, [2]string{machine, session}
	frame := append(append([]byte(`{"type":"session","session":`), row...), '}')
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.clients {
		if c.rows {
			c.mu.Lock()
			follows := c.subs[key]
			c.mu.Unlock()
			if follows {
				c.queue(frame)
			}
		}
	}
}

func (s rowStream) Followed(machine string) []string {
	h, seen := s.h, map[string]bool{}
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.clients {
		if !c.rows {
			continue
		}
		c.mu.Lock()
		for key := range c.subs {
			if key[0] == machine {
				seen[key[1]] = true
			}
		}
		c.mu.Unlock()
	}
	return slices.Collect(maps.Keys(seen))
}

func (s rowStream) Inventory(machine string) ([]sessionlist.Item, bool) {
	return s.h.listCache.index.Inventory(machine)
}

// rowsRoute is GET /api/v1/rows: whole sets of the pushed rows, for an app that has none of them or lost count.
func (h *Hub) rowsRoute(w http.ResponseWriter, r *http.Request) {
	var want []syncrows.Key
	for _, name := range r.URL.Query()["set"] {
		kind, scope, ok := strings.Cut(name, "/")
		if !ok || kind == "" || scope == "" || len(want) == maxRowSets {
			writeErrCode(w, http.StatusBadRequest, "invalid_query", errors.New("set is <kind>/<scope>, at most 256 of them"))
			return
		}
		want = append(want, syncrows.Key{Kind: kind, Scope: scope})
	}
	h.sessionListIndex() // the session sets start with the first reader of the lists
	relay := h.rowRelay()
	h.mu.Lock()
	if h.events == nil {
		h.events = newEventLog()
	}
	page := proto.RowsPage{EventStream: h.events.stream, EventSeq: h.events.seq, Sets: relay.Page(want)}
	h.mu.Unlock()
	writeJSON(w, page)
}

const maxRowSets = 256

// rowsManagers classifies one roster under syncMu. A true entry means the
// manager sends windowed rows, a false one that only its cached set is windowed.
func (h *Hub) rowsManagers() {
	h.rows.syncMu.Lock()
	defer h.rows.syncMu.Unlock()
	windowed := make(map[string]bool)
	var older []string
	withoutRecent := false
	for _, p := range h.busRoster() {
		if p.Role != bus.RoleManager {
			continue
		}
		if !slices.Contains(p.Capabilities, assistantwire.CapabilityRows) {
			older = append(older, p.ID)
		}
		if slices.Contains(p.Capabilities, assistantwire.CapabilityTodosRecent) {
			windowed[p.ID] = true
		} else {
			withoutRecent = true
		}
	}
	relay := h.rowRelay()
	// Drop unsupported sets before inspecting the cache. When the last such
	// manager leaves, install the socket projection before clearing legacy.
	if len(older) > 0 {
		relay.Managers(older)
	} else {
		defer relay.Managers(nil)
	}
	// Neither disconnect nor a replacement's hello changes a cached set's coverage.
	for id := range h.rows.windowedManagers {
		if !windowed[id] && relay.HasSet(syncrows.Key{Kind: proto.RowsTodo, Scope: id}) {
			windowed[id] = false
		}
	}
	h.rows.windowedManagers = windowed
	h.applyTodoWindowStateLocked(withoutRecent)
}

// rowsForget discards a permanently removed manager. Connection changes are
// accounted for by rowsManagers, independently of when the bus finishes closing.
func (h *Hub) rowsForget(owner string) {
	h.rows.syncMu.Lock()
	defer h.rows.syncMu.Unlock()
	h.rowRelay().Forget(owner)
	h.releaseTodoWindowLocked(owner)
}

// releaseTodoWindowLocked cannot create a mixed roster. Only the last window
// going away changes what any socket can receive. syncMu is held.
func (h *Hub) releaseTodoWindowLocked(owner string) {
	delete(h.rows.windowedManagers, owner)
	if len(h.rows.windowedManagers) == 0 {
		h.applyTodoWindowStateLocked(false)
	}
}

// applyTodoWindowStateLocked changes the socket grants and queues the resulting
// view under the same lock as hello and Publish. syncMu is held.
func (h *Hub) applyTodoWindowStateLocked(withoutRecent bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	prev := h.rows.todosWindowed
	h.rows.todosWindowed = len(h.rows.windowedManagers) > 0
	h.rows.todosMixed = h.rows.todosWindowed && withoutRecent
	var frames [][]byte
	for c := range h.clients {
		if !c.rows {
			continue
		}
		before := c.rowProjection(prev)
		if h.rows.todosMixed {
			c.todosRecentGranted = false
		}
		after := c.rowProjection(h.rows.todosWindowed)
		if before == after {
			continue
		}
		// All affected sockets switch in the same direction, sharing one sequence.
		if frames == nil {
			frames = h.rowTransitionLocked(after)
		}
		for _, frame := range frames {
			c.queue(frame)
		}
	}
}

// rowTransitionLocked announces the mode before any ready frames. A socket
// coming off full GET missed even the digests of sets that did not change.
func (h *Hub) rowTransitionLocked(view rowProjection) [][]byte {
	relay := h.rowRelay()
	var rows proto.HelloRows
	if view.legacyTodo {
		rows.Legacy = relay.Legacy()
		if slices.Contains(rows.Legacy, proto.RowsTodo) {
			return [][]byte{} // The relay already requires the full GET.
		}
	} else {
		rows, _ = relay.Hello(-1)
	}
	frames := [][]byte{view.legacyFrame(h.markRowsLocked(), rows.Legacy)}
	for _, set := range rows.Sets {
		if set.Kind == proto.RowsTodo {
			ready, _ := json.Marshal(proto.RowsFrame{
				Type: "rows", EventSeq: h.markRowsLocked(), Kind: set.Kind, Scope: set.Scope, Ready: true, Digest: set.Digest,
			})
			frames = append(frames, ready)
		}
	}
	return frames
}

// rowsHold keeps the session rows of manager owner's computers as they are while it restarts.
func (h *Hub) rowsHold(owner string) {
	var ids []string
	for _, m := range h.machinesNow() {
		if m.ownerOrCarrier() == owner {
			ids = append(ids, m.cfg.ID)
		}
	}
	h.rowRelay().Hold(ids)
}

func init() {
	handleBus(assistantwire.MethodRowsPut, func(h *Hub, _ context.Context, c *busConn, params json.RawMessage) (any, error) {
		var p assistantwire.RowsPut
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &rpc.Error{Code: bus.CodeInvalidParams, Message: assistantwire.MethodRowsPut + ": " + err.Error()}
		}
		owner := c.managerID()
		if p.Kind == proto.RowsTodo {
			// A call admitted by busRequest may have waited behind a replacement.
			// Fence every part and delta before it can change the relay.
			h.rows.syncMu.Lock()
			defer h.rows.syncMu.Unlock()
			if !h.busCurrent(c) {
				return nil, &rpc.Error{Code: bus.CodeStaleConnection, Message: "a newer connection took over"}
			}
		}
		out, err := h.rowRelay().Put(owner, p)
		if err != nil {
			return nil, &rpc.Error{Code: bus.CodeInvalidParams, Message: err.Error()}
		}
		if p.Kind == proto.RowsTodo {
			// Only a committed whole set can retire a cached window, even
			// when its digest is unchanged and the relay sent no delta.
			if active, held := h.rows.windowedManagers[owner]; held && !active && p.Full && out.Digest != "" {
				h.releaseTodoWindowLocked(owner)
			}
			for _, row := range p.Rows {
				h.noteTodoOwner(row.ID, owner)
			}
		}
		return out, nil
	})
}

// forClient reads a canonical persisted event only at replay. Fields from a
// different version of the hub stay in the envelope and in interaction cards.
func (e loggedEvent) forClient(c *client) []byte {
	var header struct {
		Type string `json:"type,case:strict"`
	}
	if json.Unmarshal(e.Body, &header) != nil {
		return e.Body
	}
	switch header.Type {
	case "machines":
		return localizedMachineEvent(c.lang(), e.Body)
	case "extension_auth", "extension_operation":
		return i18n.ExtensionEvent(c.lang(), e.Body)
	}
	if c.canonical() {
		return e.Body
	}
	var projected any
	switch header.Type {
	case "look":
		var look struct {
			Seq       int64          `json:"event_seq,case:strict"`
			ID        *string        `json:"id,omitempty,case:strict"`
			Effective *string        `json:"effective,omitempty,case:strict"`
			Fields    jsontext.Value `json:",embed"`
		}
		if json.Unmarshal(e.Body, &look) != nil {
			return e.Body
		}
		for _, id := range []*string{look.ID, look.Effective} {
			if id != nil {
				*id = compat.LegacyLook(*id)
			}
		}
		look.Seq = e.Seq
		projected = look
	case "interaction":
		var event struct {
			Seq         int64 `json:"event_seq,case:strict"`
			Interaction struct {
				ToolName string         `json:"tool_name,case:strict"`
				Fields   jsontext.Value `json:",embed"`
			} `json:"interaction,case:strict"`
			Fields jsontext.Value `json:",embed"`
		}
		if json.Unmarshal(e.Body, &event) != nil {
			return e.Body
		}
		tool := compat.LegacyTool(event.Interaction.ToolName)
		if tool == event.Interaction.ToolName {
			return e.Body
		}
		event.Seq, event.Interaction.ToolName = e.Seq, tool
		projected = event
	default:
		return e.Body
	}
	body, err := marshalItems(projected)
	if err != nil {
		return e.Body
	}
	return body
}

func clientEvent(event map[string]any, body []byte, seq int64, lang i18n.Lang, canonical bool) []byte {
	switch event["type"] {
	case "extension_auth", "extension_operation":
		return i18n.ExtensionEvent(lang, body)
	case "machines":
		if list, ok := event["machines"].([]proto.Machine); ok {
			event = maps.Clone(event)
			event["machines"] = localizedMachines(lang, list)
			return stampEvent(event, seq)
		}
	case "look":
		if !canonical {
			event = maps.Clone(event)
			for _, key := range []string{"id", "effective"} {
				if id, ok := event[key].(string); ok {
					event[key] = compat.LegacyLook(id)
				}
			}
			return stampEvent(event, seq)
		}
	case "interaction":
		if ix, ok := event["interaction"].(proto.Interaction); ok && !canonical {
			event = maps.Clone(event)
			event["interaction"] = interactionFor(ix, canonical)
			return stampEvent(event, seq)
		}
	}
	return body
}
