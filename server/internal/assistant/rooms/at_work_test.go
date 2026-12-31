package rooms_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/rooms"
	"github.com/shannon0321/jarvis/server/internal/assistant/rooms/roomagent"
	"github.com/shannon0321/jarvis/server/internal/assistant/rooms/roomstest"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/roomstore"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// read is what a page has read of a room: its row and its lines.
type read struct {
	Row   assistantwire.RoomRow        `json:"row"`
	Lines []assistantwire.RoomLineView `json:"lines"`
}

// page is a room as a page of one side shows it: it reads the row again at every change, one change after the other, and
// the lines when the row says so.
type page struct {
	t     *testing.T
	s     *roomstest.Side
	room  string
	side  string // whose assistant was called
	now   read
	shows []string // of the call, one after the other,
	reads []read   // and what it had read then

	reading, again bool
}

// opened is a page of s, from its next start on.
func opened(t *testing.T, s *roomstest.Side) *page {
	p, configure := &page{t: t, s: s}, s.Configure
	s.Configure = func(d *rooms.Dependencies) {
		if configure != nil {
			configure(d)
		}
		changed := d.Changed
		d.Changed = func() {
			changed()
			p.look()
		}
	}
	return p
}

// on turns the page to room, where side's assistant is called next.
func (p *page) on(room, side string) { *p = page{t: p.t, s: p.s, room: room, side: side} }

func (p *page) look() {
	p.t.Helper()
	if p.again = p.room != ""; !p.again || p.reading {
		return
	}
	p.reading = true
	defer func() { p.reading = false }()
	for p.again {
		p.again = false
		r, shows := row(p.t, p.s, p.room), "nothing"
		if r.Rev != p.now.Row.Rev {
			p.now.Lines = p.s.Lines(p.room)
		}
		p.now.Row = r
		works := slices.ContainsFunc(r.Now, func(at assistantwire.RoomNow) bool { return at.Side == p.side })
		last := len(p.now.Lines) - 1
		replied := last >= 0 && p.now.Lines[last].Assistant && p.now.Lines[last].Side == p.side
		switch {
		case works && replied:
			shows = "both"
		case works:
			shows = "at work"
		case replied:
			shows = "the reply"
		}
		if n := len(p.shows); n == 0 || p.shows[n-1] != shows {
			p.shows, p.reads = append(p.shows, shows), append(p.reads, p.now)
		}
	}
}

// showed holds what the page has shown to want.
func (p *page) showed(step string, want ...string) {
	p.t.Helper()
	if !slices.Equal(p.shows, want) {
		p.t.Errorf("%s: %s's page showed %q, want %q", step, p.s.Name, p.shows, want)
	}
}

// replies is a Finish that finds the reply of a turn, as rooms/roomagent does.
func replies(s *roomstest.Side) func(ctx context.Context, session, room, line, answers string, owner, posted bool) error {
	return func(ctx context.Context, _, room, line, answers string, _, _ bool) error {
		_, err := s.Domain.Send(ctx, rooms.Say{Room: room, Text: "At noon.", OnceID: rooms.DeliveryID(room, line, answers), Answers: answers})
		return err
	}
}

// The end of a turn and its reply are two events on the assistant's computer. Every page reads them as one: at no
// change is there neither the assistant at work nor its reply, nor both. The web replays what two of the pages read.
func TestAReplyTakesThePlaceOfTheAssistantAtWork(t *testing.T) {
	p := five(t)
	watched, pages := []*roomstest.Side{p.alice, p.dan, p.eve}, map[*roomstest.Side]*page{}
	for _, s := range watched {
		s.Configure = func(d *rooms.Dependencies) { d.Finish = replies(s) }
		pages[s] = opened(t, s)
		s.Start()
	}
	p.n.Sync()
	for _, works := range []*roomstest.Side{p.alice, p.dan} { // the group's host, and a member the others hear through her
		works.Told = nil
		for _, s := range watched {
			pages[s].on(p.group, row(t, works, p.group).Me)
		}
		p.say(p.carol, "@"+works.Profile.Assistant+" what time?")
		if len(works.Told) != 1 {
			t.Fatalf("%s was called %d times", works.Profile.Assistant, len(works.Told))
		}
		session := works.Told[0].Session
		works.Domain.Doing(session, assistantwire.RoomThinking+":"+works.Told[0].Call.ID)
		p.n.Sync()
		works.Domain.Doing(session, "") // its computer lists it at rest,
		p.n.Sync()
		works.Domain.Free(session) // and then its reply is read there
		p.n.Sync()
		for _, s := range watched {
			pages[s].showed(works.Profile.Assistant+" works", "nothing", "at work", "the reply")
		}
		if works == p.alice {
			recorded(t, "../../../../spec/fixtures/cockpit/room_work.json", map[string][]read{"ours": pages[p.alice].reads, "theirs": pages[p.eve].reads})
		}
	}
}

// A turn can be over before Tell has answered that it began, before its receipt can be stored, and its transcript be
// without its end for a moment more. Its assistant is at work until the reply is out all the same.
func TestAQuickTurnIsAtWorkUntilItsReply(t *testing.T) {
	ended := func(d *rooms.Domain, _, session string) { d.Free(session) }
	listed := func(d *rooms.Domain, room, session string) {
		d.Doing(session, "")
		d.Idle(room, session, rooms.Terminal{Status: "idle"})
	}
	for name, tc := range map[string]struct {
		over   func(d *rooms.Domain, room, session string)
		stored bool
	}{
		"its turn ended":                {ended, true},
		"its computer lists it at rest": {listed, true},
		"its receipt is stored later":   {listed, false},
	} {
		t.Run(name, func(t *testing.T) {
			n, alice, bob, room := pair(t)
			behind, stored := true, tc.stored
			alice.Configure = func(d *rooms.Dependencies) {
				d.Store = func() rooms.Store {
					if !stored {
						return failedAdmission{alice.Store}
					}
					return alice.Store
				}
				reply := replies(alice)
				d.Finish = func(ctx context.Context, session, room, line, answers string, owner, posted bool) error {
					if behind {
						return rooms.ErrIncomplete
					}
					return reply(ctx, session, room, line, answers, owner, posted)
				}
			}
			ours := opened(t, alice)
			alice.Start()
			alice.Tell = func(turn rooms.Turn) (string, error) {
				if err := turn.Bind(turn.Session, turn.OnceID); err != nil {
					t.Fatal(err)
				}
				alice.Domain.Doing(turn.Session, assistantwire.RoomThinking+":"+turn.Call.ID)
				tc.over(alice.Domain, room, turn.Session)
				ours.showed("before Tell has answered", "nothing", "at work")
				return turn.Session, nil
			}
			ours.on(room, row(t, alice, room).Me)
			say(t, n, bob, bob, room, "@Friday what time?")
			if !stored {
				ours.showed("before its receipt is stored", "nothing", "at work")
				stored = true
				n.Advance(10 * time.Second)
			}
			ours.showed("with its transcript behind", "nothing", "at work")
			behind = false
			alice.Domain.Idle(room, alice.Told[len(alice.Told)-1].Session, rooms.Terminal{Status: "idle", Updated: n.Clock.Now()})
			ours.showed("in the end", "nothing", "at work", "the reply")
		})
	}
}

// between is a store in which something else can happen just before and just after the rooms are read, or for a frame how
// far a room goes and its lines, and just before the lines of a frame are kept.
type between struct {
	rooms.Store
	step func(what, room string)
}

func (b between) Rooms(ctx context.Context) ([]roomstore.Room, error) {
	b.step("rooms", "")
	defer b.step("rooms", "")
	return b.Store.Rooms(ctx)
}

func (b between) Last(ctx context.Context, room string) (int64, error) {
	b.step("lines", room)
	defer b.step("lines", room)
	return b.Store.Last(ctx, room)
}

func (b between) Outgoing(ctx context.Context, room, member string, after int64, tasks bool, anchors []string) ([]roomstore.Line, error) {
	b.step("lines", room)
	defer b.step("lines", room)
	return b.Store.Outgoing(ctx, room, member, after, tasks, anchors)
}

func (b between) Receive(ctx context.Context, room string, lines []roomstore.Line) ([]roomstore.Line, error) {
	b.step("kept", room)
	return b.Store.Receive(ctx, room, lines)
}

func (b between) Follow(ctx context.Context, room, side string, lines []roomstore.Line) ([]roomstore.Line, error) {
	b.step("kept", room)
	return b.Store.Follow(ctx, room, side, lines)
}

// scene is a chat of Alice with Bob, who calls her, or a group that she hosts with Dan in it too, whom she calls.
type scene struct {
	t               *testing.T
	n               *roomstest.Net
	alice, bob, dan *roomstest.Side
	links           map[*roomstest.Side]string // by who calls
	room            string
	pages           []*page
	step            func(at *roomstest.Side, what, room string) // runs at every step of a store, nil for nothing
}

func newScene(t *testing.T, group bool) *scene {
	t.Helper()
	t.Parallel()
	n := roomstest.New(t)
	c := &scene{t: t, n: n, alice: n.Side("Alice", "Friday"), bob: n.Side("Bob", "Kira")}
	sides := []*roomstest.Side{c.alice, c.bob}
	c.room = n.Connect(c.alice, c.bob)
	c.links = map[*roomstest.Side]string{c.bob: c.room}
	if group {
		c.dan = n.Side("Dan", "Echo")
		sides = append(sides, c.dan)
		c.links[c.alice] = n.Connect(c.dan, c.alice)
		c.room = c.alice.Group("Rollout tonight", c.bob, c.dan)
	}
	n.Sync()
	for _, s := range sides {
		s.Configure = func(d *rooms.Dependencies) {
			d.Finish = replies(s)
			d.Notify = func(context.Context, rooms.Room, assistantwire.RoomLine) { c.look() } // who is told of a line opens it
			d.Store = func() rooms.Store {
				return between{s.Store, func(what, room string) {
					if c.step != nil {
						c.step(s, what, room)
					}
				}}
			}
		}
		c.pages = append(c.pages, opened(t, s))
		s.Start()
	}
	n.Sync()
	return c
}

func (c *scene) calls(s *roomstest.Side) {
	c.t.Helper()
	exchange(c.t, s, c.links[s])
}

func (c *scene) look() {
	c.t.Helper()
	for _, p := range c.pages {
		p.look()
	}
}

// settle brings everything everywhere.
func (c *scene) settle() {
	c.t.Helper()
	for range 2 {
		if c.dan != nil {
			c.calls(c.alice)
		}
		c.calls(c.bob)
	}
}

// asked has the assistant of works called and at work on it for everybody, listed at rest by now. It answers what lets the
// reply go out.
func (c *scene) asked(works *roomstest.Side) (reply func()) {
	c.t.Helper()
	works.Say(c.room, "@"+works.Profile.Assistant+" what time?")
	c.n.Advance(6 * time.Second)
	c.settle()
	turns := works.Turns(c.room)
	turn := turns[len(turns)-1]
	works.Domain.Doing(turn.Session, assistantwire.RoomThinking+":"+turn.Call.ID)
	c.settle()
	for _, p := range c.pages {
		p.on(c.room, row(c.t, works, c.room).Me)
		p.look()
		p.showed("called", "at work")
	}
	works.Domain.Doing(turn.Session, "")
	return func() { works.Domain.Idle(c.room, turn.Session, rooms.Terminal{Completed: c.n.Clock.Now()}) }
}

// showed holds what every page has shown to the assistant at work and then its reply.
func (c *scene) showed(step string) {
	c.t.Helper()
	for _, p := range c.pages {
		p.showed(step, "at work", "the reply")
	}
}

// writes has the owner of a side write so many lines of such a size.
func writes(count, size int) func(c *scene, s *roomstest.Side) {
	return func(c *scene, s *roomstest.Side) {
		body, _ := json.Marshal(assistantwire.RoomSaidBody{Text: strings.Repeat("x", size)})
		r := row(c.t, s, c.room)
		for range count {
			if _, _, err := s.Store.Write(c.t.Context(), roomstore.Line{ID: roomstest.ID("line_"), Room: c.room, Kind: assistantwire.RoomKindSaid,
				Side: r.Me, Body: body, At: c.n.Clock.Now()}, r.Me == r.Host); err != nil {
				c.t.Fatal(err)
			}
		}
	}
}

// who are the sides of a scene in one crossing: works answers, sends has the frame made that brings it on, and calls.
type who func(c *scene) (works, sends, calls *roomstest.Side)

func theHost(c *scene) (works, sends, calls *roomstest.Side)         { return c.alice, c.alice, c.bob }
func bobsOwn(c *scene) (works, sends, calls *roomstest.Side)         { return c.bob, c.bob, c.bob }
func dansOwn(c *scene) (works, sends, calls *roomstest.Side)         { return c.dan, c.dan, c.alice }
func dansFromTheHost(c *scene) (works, sends, calls *roomstest.Side) { return c.dan, c.alice, c.bob }

// The reply can go out, and reach a group's host, while a frame is written or a page reads the rooms, and a page can read
// them while a frame is kept. No page reads that the work is over before it has the reply, nor both.
func TestTheEndOfTheWorkNeverComesWithoutTheReply(t *testing.T) {
	for _, tc := range []struct {
		name  string
		group bool
		who   who
		lines int  // that wait to be brought before
		reads bool // something happens while the pages read the rooms, too
	}{
		{"the host's reply", false, theHost, 0, true},
		{"the member's reply", false, bobsOwn, 0, false},
		{"the reply of a group's host", true, theHost, 0, false},
		{"the reply of a group's host behind a line", true, theHost, 1, false},
		{"the reply of a group's member", true, dansOwn, 0, false},
		{"the reply of a group's member at its host", true, dansFromTheHost, 0, false},
		{"the reply of a group's member at its host behind a line", true, dansFromTheHost, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newScene(t, tc.group)
			works, sends, calls := tc.who(c)
			for at, steps := 1, 2; at <= steps; at++ {
				comes := c.asked(works)
				writes(tc.lines, 1)(c, sends)
				if sends != works { // it is out, and its frame comes to the host in between
					comes()
					comes = func() { c.calls(c.alice) }
				}
				steps = 0
				c.step = func(s *roomstest.Side, what, room string) {
					step := c.step
					c.step = nil
					defer func() { c.step = step }()
					reading := slices.ContainsFunc(c.pages, func(p *page) bool { return p.reading })
					if reading && what == "rooms" && tc.reads || !reading && what == "lines" && s == sends && room == c.room {
						if steps++; steps == at {
							comes()
						}
					}
					if what == "kept" {
						c.look()
					}
				}
				c.calls(calls)
				if tc.reads {
					c.look()
				}
				c.step = nil
				if steps < 2 {
					t.Fatal("no frame was written")
				}
				if steps < at {
					comes()
				}
				c.settle()
				c.showed(fmt.Sprintf("at step %d of %d", at, steps))
			}
		})
	}
}

// A call brings so many lines and bytes, and one line with files. A reply that waits for the next one keeps its assistant
// at work. The web replays what a colleague's page reads meanwhile.
func TestAReplyLeftForTheNextCallKeepsItsAssistantAtWork(t *testing.T) {
	files := func(c *scene, s *roomstest.Side) {
		for range 2 {
			postFiles(c.t, s, c.room, "", []byte("the plan"))
		}
		c.n.Advance(6 * time.Second)
	}
	for _, tc := range []struct {
		name   string
		group  bool
		before func(c *scene, s *roomstest.Side) // what the side that sends the reply on has for the others before it
		who    who
	}{
		{"many lines", false, writes(assistantwire.RoomCallLines+1, 1), theHost},
		{"long lines", false, writes(assistantwire.RoomCallBytes/assistantwire.RoomTextMax+1, assistantwire.RoomTextMax), bobsOwn},
		{"files", false, files, theHost},
		{"files of a group's member", true, files, dansOwn},
		{"files before a reply through the host", true, files, dansFromTheHost},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newScene(t, tc.group)
			works, sends, calls := tc.who(c)
			comes := c.asked(works)
			tc.before(c, sends)
			comes()
			if sends != works {
				c.calls(c.alice)
			}
			reader := c.pages[1] // Bob's
			if calls != c.bob || works == c.bob {
				reader = c.pages[0]
			}
			behind := []read{reader.now}
			for reader.shows[len(reader.shows)-1] == "at work" && len(behind) < 9 {
				c.calls(calls)
				behind = append(behind, reader.now)
			}
			if len(behind) < 3 {
				t.Error("the reply came with the first call")
			}
			c.settle()
			c.showed("in the end")
			if tc.name == "files" {
				recorded(t, "../../../../spec/fixtures/cockpit/room_work_behind.json", map[string][]read{"theirs": behind})
			}
		})
	}
}

// A command that a turn left running is work of its own. Its assistant is at work until the command brought the reply or
// ended without one, whatever a look at the transcript meets meanwhile.
func TestAnAssistantIsAtWorkWhileItsCommandRuns(t *testing.T) {
	task := func(status string, wakes bool) proto.Item {
		return proto.Item{Role: "system", Kind: proto.KindNotice, Wake: wakes, Facets: &proto.ItemFacets{
			Task: &proto.TaskFacet{ID: "job", Kind: proto.TaskKindShell, Status: status}}}
	}
	starts := task(proto.TaskStatusRunning, false)
	starts.Role, starts.Kind = "assistant", proto.KindToolUse
	words := func(text string) proto.Item { return proto.Item{Role: "assistant", Kind: proto.KindText, Text: text} }
	restart := proto.Item{Role: "system", Kind: proto.KindNotice, Facets: &proto.ItemFacets{Notice: &proto.NoticeFacet{Code: proto.NoticeCodeServerRestart}}}
	for name, tc := range map[string]struct {
		ends []proto.Item
		want string
	}{
		"its result is the reply":  {[]proto.Item{task(proto.TaskStatusCompleted, true), words("At noon.")}, "the reply"},
		"its result needs no word": {[]proto.Item{task(proto.TaskStatusCompleted, true), words(prompts.RoomSilent)}, "nothing"},
		"it fails unnoticed":       {[]proto.Item{task(proto.TaskStatusFailed, false)}, "nothing"},
		"it is cancelled":          {[]proto.Item{task(proto.TaskStatusCancelled, false)}, "nothing"},
		"a restart ends it":        {[]proto.Item{restart}, "nothing"},
	} {
		t.Run(name, func(t *testing.T) {
			n, alice, bob, room := pair(t)
			inventory := &roomInventory{row: proto.Session{SessionID: row(t, bob, room).Session.SessionID}}
			var items []proto.Item
			var public string // the delivery whose turn runs
			var reading func()
			agent := roomagent.New(roomagent.Dependencies{
				Rooms: func() roomagent.Rooms { return bob.Domain }, Conversations: inventory, PublicTurn: func(string) string { return public },
				Page: func(context.Context, string, int) ([]proto.Item, bool, error) {
					if then := reading; then != nil {
						reading = nil
						then()
					}
					return items, false, nil
				},
				Outgoing: func(_ context.Context, _, _, text string) (string, error) { return text, nil },
			})
			bob.Configure = func(d *rooms.Dependencies) {
				d.Finish = func(ctx context.Context, session, room, line, answers string, _, posted bool) error {
					return agent.Finish(ctx, session, room, line, answers, posted)
				}
			}
			ours, theirs := opened(t, bob), opened(t, alice)
			alice.Start()
			bob.Start()
			lists := func(status string, more ...proto.Item) {
				t.Helper()
				items = append(items, more...)
				inventory.row.Status = status
				inventory.row.Rev++
				agent.Listed([]proto.Session{inventory.row})
				exchange(t, bob, room)
			}
			opens := func() {
				for _, p := range []*page{ours, theirs} {
					p.on(room, row(t, bob, room).Me)
					p.look()
				}
			}
			shows := func(step string, want ...string) {
				t.Helper()
				ours.showed(step, want...)
				theirs.showed(step, want...)
			}

			opens()
			say(t, n, alice, bob, room, "@Kira what time?")
			public = bob.Told[len(bob.Told)-1].OnceID
			lists(proto.StatusWorking, proto.Item{Role: "user", Kind: proto.KindText, Source: roomagent.RoomSource("chat", public)})
			public = ""
			lists(proto.StatusIdle, starts, words(prompts.RoomSilent))
			shows("its turn is over", "nothing", "at work")
			reading = func() { inventory.row.Rev++ }
			lists(proto.StatusIdle)
			shows("the transcript grew while it was read", "nothing", "at work")
			for _, pause := range []time.Duration{time.Minute, 5 * time.Minute} { // it cannot be read, twice
				reading = func() { inventory.row.Rev++ }
				n.Advance(pause)
			}
			n.Advance(30 * time.Minute)
			n.Advance(time.Hour)
			ours.showed("a long command", "nothing", "at work")
			bob.Start()
			bob.Domain.Tick(t.Context())
			exchange(t, bob, room)
			opens()
			shows("after a restart of the manager", "at work")
			lists(proto.StatusIdle)
			bob.Domain.Unreachable("computer-Bob")
			exchange(t, bob, room)
			shows("its computer left", "at work", "nothing")
			inventory.row.Rev-- // it comes back as it was
			lists(proto.StatusIdle)
			opens()
			shows("its computer is back", "at work")
			lists(proto.StatusWorking, tc.ends[0])
			shows("the turn it wakes", "at work")
			lists(proto.StatusIdle, tc.ends[1:]...)
			shows("in the end", "at work", tc.want)
		})
	}
}

// An exchange that its owner stops is no work any more, though a command still runs for it. Resumed, it is again, and its
// reply is not lost.
func TestAStoppedExchangeKeepsNobodyAtWork(t *testing.T) {
	n, alice, bob, room := pair(t)
	runs := true
	bob.Configure = func(d *rooms.Dependencies) {
		reply := replies(bob)
		d.Finish = func(ctx context.Context, session, room, line, answers string, owner, posted bool) error {
			if runs {
				return rooms.ErrRunning
			}
			return reply(ctx, session, room, line, answers, owner, posted)
		}
	}
	ours := opened(t, bob)
	bob.Start()
	n.Sync()
	ours.on(room, row(t, bob, room).Me)
	sent, err := alice.Domain.Send(t.Context(), rooms.Say{Room: room, Text: "@Kira verify", Outcome: assistantwire.RoomOutcomeMessage})
	if err != nil {
		t.Fatal(err)
	}
	n.Sync()
	session := row(t, bob, room).Session.SessionID
	bob.Domain.Doing(session, assistantwire.RoomChecking+":"+sent.Line)
	do := func(do string) {
		t.Helper()
		if status, code, _ := bob.Route("POST", "/api/v1/rooms/"+room+"/lines/"+sent.Line, assistantwire.RoomLineDo{Do: do}); status != 200 {
			t.Fatal(status, code)
		}
	}
	do(assistantwire.RoomStopExchange)
	do(assistantwire.RoomResumeExchange)
	ours.showed("its turn still runs", "nothing", "at work")
	bob.Domain.Doing(session, "")
	bob.Domain.Idle(room, session, rooms.Terminal{Status: "idle"})
	ours.showed("its command runs", "nothing", "at work")
	do(assistantwire.RoomStopExchange)
	ours.showed("stopped", "nothing", "at work", "nothing")
	do(assistantwire.RoomResumeExchange)
	ours.showed("resumed", "nothing", "at work", "nothing", "at work")
	runs = false
	bob.Domain.Idle(room, session, rooms.Terminal{Status: "idle", Revision: 2})
	ours.showed("in the end", "nothing", "at work", "nothing", "at work", "the reply")
}

var ids, times = regexp.MustCompile(`(side|room|line)_[0-9a-f]{24}`), regexp.MustCompile(`2030-05-06T[0-9:.]+Z`)

// recorded holds what the pages read to the record at path, with its random ids and its times made the same.
func recorded(t *testing.T, path string, pages map[string][]read) {
	t.Helper()
	got, err := json.MarshalIndent(pages, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	named := map[string]string{}
	got = ids.ReplaceAllFunc(append(got, '\n'), func(id []byte) []byte {
		if named[string(id)] == "" {
			named[string(id)] = fmt.Sprintf("%s_%024x", id[:4], len(named)+1)
		}
		return []byte(named[string(id)])
	})
	got = times.ReplaceAll(got, []byte("2030-01-01T11:00:00Z"))
	if os.Getenv("UPDATE_GOLDEN") != "" {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if want, err := os.ReadFile(path); err != nil || !bytes.Equal(want, got) {
		t.Fatalf("the pages differ from %s (UPDATE_GOLDEN=1 writes it): %v\n%s", path, err, got)
	}
}

// Nobody stays at work for a reply that does not come.
func TestAnAssistantWithoutAReplyIsAtWorkNoLonger(t *testing.T) {
	for name, tc := range map[string]struct {
		finish     error
		want, then int // when its turn is over, and after a pause
	}{
		"it chose to say nothing":            {nil, 0, 0},
		"its transcript cannot be read":      {errors.New("no transcript"), 1, 0},
		"its transcript never shows its end": {rooms.ErrIncomplete, 1, 0},
		"it goes on":                         {rooms.ErrBusy, 1, 1},
	} {
		t.Run(name, func(t *testing.T) {
			n, alice, bob, room := pair(t)
			alice.Configure = func(d *rooms.Dependencies) {
				d.Finish = func(context.Context, string, string, string, string, bool, bool) error { return tc.finish }
			}
			alice.Start()
			say(t, n, bob, bob, room, "@Friday what time?")
			session := row(t, alice, room).Session.SessionID
			alice.Domain.Doing(session, assistantwire.RoomThinking)
			alice.Domain.Free(session)
			if got := row(t, alice, room).Now; len(got) != tc.want {
				t.Fatalf("after its turn: %+v", got)
			}
			n.Advance(10 * time.Second)
			if got := row(t, alice, room).Now; len(got) != tc.then {
				t.Fatalf("after a pause: %+v", got)
			}
		})
	}
}

// Once the room stops looking for a reply that it cannot read, nobody is at work on it, whatever ran before.
func TestNobodyIsAtWorkOnceTheRoomStopsLooking(t *testing.T) {
	for name, first := range map[string]error{"a turn": rooms.ErrIncomplete, "a command": rooms.ErrRunning} {
		t.Run(name, func(t *testing.T) {
			n, alice, bob, room := pair(t)
			looks, alerts := 0, 0
			alice.Configure = func(d *rooms.Dependencies) {
				d.Unresolved = func(context.Context, string) { alerts++ }
				d.Finish = func(context.Context, string, string, string, string, bool, bool) error {
					if looks++; looks == 1 {
						return first
					}
					return errors.New("no transcript")
				}
			}
			ours := opened(t, alice)
			alice.Start()
			ours.on(room, row(t, alice, room).Me)
			say(t, n, bob, bob, room, "@Friday what time?")
			session := row(t, alice, room).Session.SessionID
			alice.Domain.Doing(session, assistantwire.RoomThinking)
			alice.Domain.Doing(session, "")
			for range 4 {
				alice.Domain.Idle(room, session, rooms.Terminal{Revision: int64(looks + 1)}) // it changes, and is looked at at once
			}
			ours.showed("still looking", "nothing", "at work")
			alice.Domain.Idle(room, session, rooms.Terminal{Revision: int64(looks + 1)})
			ours.showed("it stopped", "nothing", "at work", "nothing")
			if looks != 5 || alerts != 1 {
				t.Fatalf("%d looks, %d alerts", looks, alerts)
			}
		})
	}
}

// Rest is the end of the work when no call waits for its reply, though no turn is reported to have ended.
func TestAnAssistantThatOwesNoReplyIsAtWorkNoLonger(t *testing.T) {
	_, alice, _, room := pair(t)
	session := row(t, alice, room).Session.SessionID
	for _, doing := range []string{assistantwire.RoomThinking, ""} {
		alice.Domain.Doing(session, doing)
		if got := row(t, alice, room).Now; (len(got) == 0) != (doing == "") {
			t.Fatalf("listed at %q: %+v", doing, got)
		}
	}
}

// The work on the next call is told with the reply to the one before it.
func TestTheNextCallsWorkCrossesWithTheReplyBefore(t *testing.T) {
	n, alice, bob, room := pair(t)
	alice.Configure = func(d *rooms.Dependencies) { d.Finish = replies(alice) }
	alice.Start()
	alice.Told = nil
	first := say(t, n, bob, bob, room, "@Friday what time?")
	second := say(t, n, bob, bob, room, "@Friday which room?")
	session := alice.Told[0].Session
	alice.Domain.Doing(session, assistantwire.RoomThinking+":"+first)
	exchange(t, bob, room)
	alice.Domain.Doing(session, "")
	alice.Domain.Idle(room, session, rooms.Terminal{Status: "idle"})
	if len(alice.Told) != 2 || alice.Told[1].Call.ID != second {
		t.Fatalf("told of %d calls", len(alice.Told))
	}
	alice.Domain.Doing(session, assistantwire.RoomThinking+":"+second)
	exchange(t, bob, room)
	lines, now := bob.Lines(room), row(t, bob, room).Now
	if last := lines[len(lines)-1]; !last.Assistant || len(now) != 1 || now[0].Answers != second {
		t.Fatalf("after %s: at work %+v", last.Body, now)
	}
}

// A computer can list a conversation at rest just after it was called. That there is no reply to read then says nothing of
// the work that begins meanwhile.
func TestARestFromBeforeTheTurnDoesNotEndItsWork(t *testing.T) {
	n, alice, bob, room := pair(t)
	session := row(t, alice, room).Session.SessionID
	alice.Configure = func(d *rooms.Dependencies) {
		d.Finish = func(context.Context, string, string, string, string, bool, bool) error {
			alice.Domain.Doing(session, assistantwire.RoomThinking) // listed at work while the transcript is read
			return rooms.ErrIncomplete
		}
	}
	alice.Start()
	say(t, n, bob, bob, room, "@Friday what time?")
	alice.Domain.Doing(session, "")
	alice.Domain.Idle(room, session, rooms.Terminal{})
	if got := row(t, alice, room).Now; len(got) != 1 || got[0].Doing != assistantwire.RoomThinking {
		t.Fatalf("its turn has begun: %+v", got)
	}
}

// What an assistant is at is known from its computer alone.
func TestAnAssistantWhoseComputerLeftIsAtWorkNoLonger(t *testing.T) {
	n, alice, bob, room := pair(t)
	alice.Configure = func(d *rooms.Dependencies) {
		d.Finish = func(context.Context, string, string, string, string, bool, bool) error { return rooms.ErrBusy }
	}
	alice.Start()
	say(t, n, bob, bob, room, "@Friday what time?")
	alice.Domain.Doing(row(t, alice, room).Session.SessionID, assistantwire.RoomThinking)
	for _, tc := range []struct {
		left string
		want int
	}{{"computer-Bob", 1}, {"computer-Alice", 0}} {
		alice.Domain.Unreachable(tc.left)
		exchange(t, bob, room)
		for _, s := range []*roomstest.Side{alice, bob} {
			if got := row(t, s, room).Now; len(got) != tc.want {
				t.Fatalf("%s left, %s reads %+v", tc.left, s.Name, got)
			}
		}
	}
}
