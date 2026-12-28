package syncrows

import (
	"encoding/json"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/sessionlist"
)

type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []fakeTimer
}

type fakeTimer struct {
	at time.Time
	f  func()
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) AfterFunc(d time.Duration, f func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.timers = append(c.timers, fakeTimer{c.now.Add(d), f})
}

// advance runs every timer due within d, in order.
func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	end := c.now.Add(d)
	for {
		next := -1
		for i, t := range c.timers {
			if !t.at.After(end) && (next < 0 || t.at.Before(c.timers[next].at)) {
				next = i
			}
		}
		if next < 0 {
			break
		}
		t := c.timers[next]
		c.timers = slices.Delete(c.timers, next, next+1)
		if t.at.After(c.now) {
			c.now = t.at
		}
		c.mu.Unlock()
		t.f()
		c.mu.Lock()
	}
	c.now = end
	c.mu.Unlock()
}

// app is what a web page does with the contract: its rows are right only if the hub's frames are.
type app struct {
	t       *testing.T
	relay   *Relay
	seq     int64
	online  bool
	sets    map[Key]map[string]string
	digests map[Key]string
	legacy  []string
	reads   int
}

func newApp(t *testing.T, r *Relay) *app {
	return &app{t: t, relay: r, sets: map[Key]map[string]string{}, digests: map[Key]string{}}
}

func (a *app) read(key Key) {
	a.reads++
	for _, s := range a.relay.Page([]Key{key}) {
		rows := map[string]string{}
		for _, r := range s.Rows {
			rows[r.ID] = string(r.Row)
		}
		a.sets[key], a.digests[key] = rows, s.Digest
	}
}

func (a *app) take(f proto.RowsFrame) {
	if f.EventSeq > 0 {
		a.seq = f.EventSeq
	}
	key := Key{f.Kind, f.Scope}
	switch {
	case f.Legacy != nil:
		a.legacy = *f.Legacy
	case f.Off:
		delete(a.sets, key)
		delete(a.digests, key)
	case f.Ready:
		if a.digests[key] != f.Digest {
			a.read(key)
		}
	default:
		if !f.Replay && a.digests[key] != f.Base {
			a.t.Fatalf("%v: a change from %s reached an app at %s", key, f.Base, a.digests[key])
		}
		if a.sets[key] == nil {
			a.sets[key] = map[string]string{}
		}
		for _, r := range f.Rows {
			a.sets[key][r.ID] = string(r.Row)
		}
		for _, id := range f.Gone {
			delete(a.sets[key], id)
		}
		a.digests[key] = f.Digest
	}
}

func (a *app) connect(seq int64) {
	a.online = true
	hello, replays := a.relay.Hello(a.seq)
	a.legacy = hello.Legacy
	for _, f := range replays {
		a.take(f)
	}
	for _, s := range hello.Sets {
		if key := (Key{s.Kind, s.Scope}); a.digests[key] != s.Digest {
			if s.Replay {
				a.t.Fatalf("%v: the replay left the app at another digest", key)
			}
			a.read(key)
		}
	}
	a.seq = seq
}

type hubSide struct {
	t        *testing.T
	mu       sync.Mutex
	seq      int64
	apps     []*app
	frames   []proto.RowsFrame
	sent     []string
	index    sessionlist.Index
	followed []string
}

func (h *hubSide) Publish(_ proto.RowsFrame, rest []byte, commit func(int64)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.seq++
	commit(h.seq)
	var f proto.RowsFrame
	if err := json.Unmarshal(append(fmt.Appendf(nil, `{"event_seq":%d,`, h.seq), rest...), &f); err != nil {
		h.t.Fatalf("frame: %v", err)
	}
	h.frames = append(h.frames, f)
	for _, a := range h.apps {
		if a.online {
			a.take(f)
		}
	}
}

func (h *hubSide) SendSession(machine, session string, row json.RawMessage) {
	h.sent = append(h.sent, machine+"/"+session+" "+string(row))
}
func (h *hubSide) Inventory(machine string) ([]sessionlist.Item, bool) {
	return h.index.Inventory(machine)
}
func (h *hubSide) Followed(string) []string { return h.followed }

func newRelay(t *testing.T, change func(*Dependencies)) (*Relay, *hubSide, *fakeClock) {
	h := &hubSide{t: t}
	c := &fakeClock{now: time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)}
	d := Dependencies{Stream: h, Sessions: h, Clock: c}
	if change != nil {
		change(&d)
	}
	return New(d), h, c
}

func todoRow(id, body string) proto.Row {
	return proto.Row{ID: id, Row: json.RawMessage(fmt.Sprintf(`{"id":%q,"t":%q}`, id, body))}
}

func put(t *testing.T, r *Relay, p assistantwire.RowsPut) assistantwire.RowsPutResult {
	t.Helper()
	p.Kind = proto.RowsTodo
	out, err := r.Put("assistant", p)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func sameRows(t *testing.T, a *app, key Key, truth map[string]string, when string) {
	t.Helper()
	if !maps.Equal(a.sets[key], truth) {
		t.Fatalf("%s: the app has %v, the manager %v", when, a.sets[key], truth)
	}
}

func TestEveryAppEndsWithTheManagersRowsWhateverItMissed(t *testing.T) {
	t.Parallel()
	for seed := range uint64(12) {
		rnd := rand.New(rand.NewPCG(seed, 7))
		r, h, _ := newRelay(t, func(d *Dependencies) {
			d.Limits = Limits{SetRows: 1000, SetBytes: 1 << 20, TableBytes: 1 << 20, Gone: 6, FrameBytes: 120, PushBytes: 400}
		})
		h.apps = []*app{newApp(t, r), newApp(t, r)}
		key := Key{proto.RowsTodo, "assistant"}
		truth, digest := map[string]string{}, ""
		for step := range 160 {
			before := maps.Clone(truth)
			for range rnd.IntN(5) {
				id := fmt.Sprintf("t%d", rnd.IntN(14))
				if rnd.IntN(4) == 0 {
					delete(truth, id)
				} else {
					row := todoRow(id, fmt.Sprint(rnd.IntN(3)))
					truth[id] = string(row.Row)
				}
			}
			full := digest == "" || rnd.IntN(12) == 0
			var p assistantwire.RowsPut
			for id, body := range truth {
				if full || before[id] != body {
					p.Rows = append(p.Rows, proto.Row{ID: id, Row: json.RawMessage(body)})
				}
			}
			if p.Full = full; !full {
				p.Base = digest
				for id := range before {
					if _, kept := truth[id]; !kept {
						p.Gone = append(p.Gone, id)
					}
				}
			}
			out := put(t, r, p)
			if out.NeedFull || out.Refused {
				t.Fatalf("seed %d step %d: %+v", seed, step, out)
			}
			digest = out.Digest
			for _, a := range h.apps {
				if a.online && rnd.IntN(6) == 0 {
					a.online = false
				} else if !a.online && rnd.IntN(3) == 0 {
					a.connect(h.seq)
				}
				if a.online {
					sameRows(t, a, key, truth, fmt.Sprintf("seed %d step %d", seed, step))
				}
			}
		}
	}
}

func TestAShortGapIsReplayedWithoutARead(t *testing.T) {
	t.Parallel()
	r, h, _ := newRelay(t, nil)
	a := newApp(t, r)
	h.apps = []*app{a}
	first := put(t, r, assistantwire.RowsPut{Full: true, Rows: []proto.Row{todoRow("a", "1"), todoRow("b", "1")}})
	a.connect(h.seq)
	a.online = false
	second := put(t, r, assistantwire.RowsPut{Base: first.Digest, Rows: []proto.Row{todoRow("a", "2")}, Gone: []string{"b"}})
	reads := a.reads
	a.connect(h.seq)
	if a.reads != reads {
		t.Fatalf("the app read %d times for a change the hub remembers", a.reads-reads)
	}
	sameRows(t, a, Key{proto.RowsTodo, "assistant"}, map[string]string{"a": string(todoRow("a", "2").Row)}, "after the replay")
	if a.digests[Key{proto.RowsTodo, "assistant"}] != second.Digest {
		t.Fatal("the replay did not end at the set's digest")
	}
}

func TestAnUnchangedSetIsNotSentAgain(t *testing.T) {
	t.Parallel()
	r, h, _ := newRelay(t, nil)
	rows := []proto.Row{todoRow("a", "1"), todoRow("b", "1")}
	put(t, r, assistantwire.RowsPut{Full: true, Rows: rows})
	sent := len(h.frames)
	put(t, r, assistantwire.RowsPut{Full: true, Rows: rows}) // the manager reconnected
	if len(h.frames) != sent {
		t.Fatalf("%d frames for a set that did not change", len(h.frames)-sent)
	}
	put(t, r, assistantwire.RowsPut{Full: true, Rows: rows[:1]})
	if f := h.frames[len(h.frames)-1]; len(h.frames) != sent+1 || !slices.Equal(f.Gone, []string{"b"}) || len(f.Rows) != 0 {
		t.Fatalf("a whole set with one row less sent %+v", h.frames[sent:])
	}
}

func TestASetInPartsAppearsOnlyWhole(t *testing.T) {
	t.Parallel()
	r, h, _ := newRelay(t, nil)
	put(t, r, assistantwire.RowsPut{Full: true, More: true, Rows: []proto.Row{todoRow("a", "1")}})
	if len(h.frames) != 0 {
		t.Fatal("a part was sent to the apps")
	}
	if out := put(t, r, assistantwire.RowsPut{Full: true, Part: 2, Rows: []proto.Row{todoRow("c", "1")}}); !out.NeedFull {
		t.Fatalf("a set with a missing part: %+v", out)
	}
	put(t, r, assistantwire.RowsPut{Full: true, More: true, Rows: []proto.Row{todoRow("a", "1")}})
	if out := put(t, r, assistantwire.RowsPut{Full: true, Part: 1, Rows: []proto.Row{todoRow("b", "1")}}); out.Digest == "" {
		t.Fatalf("the last part: %+v", out)
	}
	if page := r.Page(nil); len(page) != 1 || len(page[0].Rows) != 2 {
		t.Fatalf("page: %+v", page)
	}
}

func TestAChangeOnAnotherBaseAsksForTheWholeSet(t *testing.T) {
	t.Parallel()
	r, h, _ := newRelay(t, nil)
	if out := put(t, r, assistantwire.RowsPut{Base: "x", Rows: []proto.Row{todoRow("a", "1")}}); !out.NeedFull {
		t.Fatalf("a change of a set the hub does not hold: %+v", out)
	}
	put(t, r, assistantwire.RowsPut{Full: true, Rows: []proto.Row{todoRow("a", "1")}})
	sent := len(h.frames)
	if out := put(t, r, assistantwire.RowsPut{Base: "x", Gone: []string{"a"}}); !out.NeedFull || len(h.frames) != sent {
		t.Fatalf("a change on another base: %+v, %d frames", out, len(h.frames)-sent)
	}
}

func TestAnOlderManagerAndAnOversizedSetSendTheAppsBack(t *testing.T) {
	t.Parallel()
	r, h, _ := newRelay(t, func(d *Dependencies) {
		d.Limits = DefaultLimits
		d.Limits.SetRows = 2
	})
	a := newApp(t, r)
	h.apps = []*app{a}
	a.connect(0)
	put(t, r, assistantwire.RowsPut{Full: true, Rows: []proto.Row{todoRow("a", "1")}})
	r.Managers([]string{"old"})
	if !slices.Equal(a.legacy, assistantwire.RowsKinds) {
		t.Fatalf("with an older manager: legacy %v", a.legacy)
	}
	r.Managers(nil)
	if len(a.legacy) != 0 {
		t.Fatalf("once it is gone: legacy %v", a.legacy)
	}
	many := []proto.Row{todoRow("a", "1"), todoRow("b", "1"), todoRow("c", "1")}
	if out := put(t, r, assistantwire.RowsPut{Full: true, Rows: many}); !out.Refused || !slices.Equal(a.legacy, []string{proto.RowsTodo}) || len(a.sets) != 0 {
		t.Fatalf("over the limit: %+v, legacy %v, sets %v", out, a.legacy, a.sets)
	}
	put(t, r, assistantwire.RowsPut{Full: true, Rows: many[:2]})
	if len(a.legacy) != 0 || len(a.sets[Key{proto.RowsTodo, "assistant"}]) != 2 {
		t.Fatalf("within it again: legacy %v, sets %v", a.legacy, a.sets)
	}
	r.Forget("assistant")
	if len(a.sets) != 0 {
		t.Fatalf("the manager is gone, its rows are not: %v", a.sets)
	}
}

func TestMalformedRowsAreRefused(t *testing.T) {
	t.Parallel()
	r, _, _ := newRelay(t, nil)
	for _, p := range []assistantwire.RowsPut{
		{Kind: proto.RowsSession, Full: true}, {Kind: "machine", Full: true},
		{Kind: proto.RowsTodo, Rows: []proto.Row{{ID: "", Row: json.RawMessage(`{}`)}}},
		{Kind: proto.RowsTodo, Rows: []proto.Row{{ID: "a", Row: json.RawMessage(`[]`)}}},
	} {
		if _, err := r.Put("assistant", p); err == nil {
			t.Errorf("%+v was taken", p)
		}
	}
}

func sessionItem(machine, id, state, line string) sessionlist.Item {
	raw, _ := json.Marshal([2]string{machine, id})
	summary, _ := json.Marshal(map[string]string{"session_id": id, "last_text": line})
	return sessionlist.Item{ID: string(raw), Machine: machine, State: state, Summary: json.RawMessage(summary), Full: json.RawMessage(summary)}
}

func TestSessionRowsGoOutOnceTheComputerListed(t *testing.T) {
	t.Parallel()
	r, h, c := newRelay(t, nil)
	a := newApp(t, r)
	h.apps = []*app{a}
	a.connect(0)
	r.SessionsChanged("m1")
	c.advance(time.Second)
	if len(h.frames) != 0 {
		t.Fatal("a computer that has not listed yet was given an empty set")
	}
	h.index.ReplaceInventory("m1", "assistant", []sessionlist.Item{sessionItem("m1", "s1", "idle", "one")}, true)
	r.SessionsChanged("m1")
	c.advance(settle)
	key := Key{proto.RowsSession, "m1"}
	if len(a.sets[key]) != 1 {
		t.Fatalf("after the list: %v", a.sets)
	}
	h.index.RemoveSource("m1")
	r.SessionsChanged("m1")
	c.advance(settle)
	if _, kept := a.sets[key]; kept {
		t.Fatal("a removed computer's rows stayed")
	}
}

func TestAStateChangeGoesAtOnceAndAMovedLineWaits(t *testing.T) {
	t.Parallel()
	r, h, c := newRelay(t, nil)
	set := func(state, line string) {
		h.index.ReplaceInventory("m1", "", []sessionlist.Item{sessionItem("m1", "s1", state, line)}, true)
		r.SessionsChanged("m1")
	}
	set("working", "one")
	c.advance(settle)
	sent := len(h.frames)
	for n := range 10 {
		set("working", fmt.Sprint(n))
		c.advance(200 * time.Millisecond)
	}
	if got := len(h.frames) - sent; got != 0 {
		t.Fatalf("%d frames for a working row's lines within %v", got, quietEvery)
	}
	set("idle", "done")
	c.advance(settle)
	if len(h.frames) != sent+1 {
		t.Fatalf("a new state sent %d frames at once, want 1", len(h.frames)-sent)
	}
	set("idle", "later")
	c.advance(quietEvery)
	if len(h.frames) != sent+2 {
		t.Fatalf("a moved line went out %d times, want once by the window's end", len(h.frames)-sent-1)
	}
}

func TestARestartingManagersRowsAreHeld(t *testing.T) {
	t.Parallel()
	r, h, c := newRelay(t, nil)
	a := newApp(t, r)
	h.apps = []*app{a}
	a.connect(0)
	list := func(state string) {
		h.index.ReplaceInventory("m1", "", []sessionlist.Item{sessionItem("m1", "s1", state, "")}, true)
		r.SessionsChanged("m1")
	}
	list("working")
	c.advance(settle)
	sent := len(h.frames)
	r.Hold([]string{"m1"})
	list("unknown")
	c.advance(20 * time.Second)
	if len(h.frames) != sent {
		t.Fatalf("a restart sent %+v", h.frames[sent:])
	}
	list("working")
	r.Listed("m1")
	c.advance(time.Second)
	if len(h.frames) != sent {
		t.Fatalf("a restart that changed nothing sent %+v", h.frames[sent:])
	}
	r.Hold([]string{"m1"})
	list("unknown")
	c.advance(holdFor + time.Second)
	if len(h.frames) != sent+1 {
		t.Fatalf("a computer that did not come back within %v sent %d frames, want its rows as they are", holdFor, len(h.frames)-sent)
	}
}

func TestTooManySessionsGoBackToPages(t *testing.T) {
	t.Parallel()
	r, h, c := newRelay(t, func(d *Dependencies) { d.SessionRows = 10 })
	a := newApp(t, r)
	h.apps = []*app{a}
	a.connect(0)
	list := func(machine string, n int) {
		var items []sessionlist.Item
		for i := range n {
			items = append(items, sessionItem(machine, fmt.Sprint(i), "idle", ""))
		}
		h.index.ReplaceInventory(machine, "", items, true)
		r.SessionsChanged(machine)
		c.advance(time.Second)
	}
	list("m1", 6)
	list("m2", 6)
	if !r.Paged() || !slices.Equal(a.legacy, []string{proto.RowsSession}) || len(a.sets) != 0 {
		t.Fatalf("12 sessions of at most 10: paged %v, legacy %v, sets %v", r.Paged(), a.legacy, a.sets)
	}
	list("m2", 4)
	if !r.Paged() {
		t.Fatal("back at the limit itself: the lists would flip with every session")
	}
	list("m2", 2)
	if r.Paged() || len(a.legacy) != 0 || len(a.sets[Key{proto.RowsSession, "m1"}]) != 6 || len(a.sets[Key{proto.RowsSession, "m2"}]) != 2 {
		t.Fatalf("under it again: legacy %v, sets %v", a.legacy, a.sets)
	}
}

func TestAFollowedSessionsCompleteRowIsSent(t *testing.T) {
	t.Parallel()
	r, h, c := newRelay(t, nil)
	h.index.ReplaceInventory("m1", "", []sessionlist.Item{sessionItem("m1", "s1", "working", "0"), sessionItem("m1", "s2", "idle", "")}, true)
	r.SessionsChanged("m1")
	c.advance(settle)
	h.followed = []string{"s1"}
	r.Follow("m1", "s1")
	c.advance(settle)
	if len(h.sent) != 1 {
		t.Fatalf("after the subscription: %q", h.sent)
	}
	for n := range 8 {
		h.index.ReplaceInventory("m1", "", []sessionlist.Item{sessionItem("m1", "s1", "working", fmt.Sprint(n)), sessionItem("m1", "s2", "idle", fmt.Sprint(n))}, true)
		r.SessionsChanged("m1")
		c.advance(250 * time.Millisecond)
	}
	c.advance(2 * time.Second)
	if got := len(h.sent); got < 3 || got > 5 {
		t.Fatalf("%d complete rows in 4 s of changes every 250 ms, want about one a second", got)
	}
	if last := h.sent[len(h.sent)-1]; last != `m1/s1 {"last_text":"7","session_id":"s1"}` {
		t.Fatalf("the last one is %s", last)
	}
}

func TestConcurrentReportsKeepTheChain(t *testing.T) {
	t.Parallel()
	r, h, c := newRelay(t, nil)
	a := newApp(t, r)
	h.apps = []*app{a}
	a.connect(0)
	var wg sync.WaitGroup
	for n := range 4 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for i := range 30 {
				rows := []proto.Row{todoRow(fmt.Sprint(i%7), fmt.Sprint(n, i))}
				_, _ = r.Put(fmt.Sprint("manager", n%2), assistantwire.RowsPut{Kind: proto.RowsTodo, Full: true, Rows: rows})
			}
		}()
		go func() {
			defer wg.Done()
			machine := fmt.Sprint("m", n)
			for i := range 30 {
				h.index.ReplaceInventory(machine, "", []sessionlist.Item{sessionItem(machine, "s", fmt.Sprint(i%3), "")}, true)
				r.SessionsChanged(machine)
				c.advance(settle)
			}
		}()
	}
	wg.Wait()
	c.advance(5 * time.Second)
	for _, s := range r.Page(nil) { // the app stopped the test already if a frame did not chain
		if key := (Key{s.Kind, s.Scope}); a.digests[key] != s.Digest {
			t.Errorf("%v: the app is at %s, the hub at %s", key, a.digests[key], s.Digest)
		}
	}
}
