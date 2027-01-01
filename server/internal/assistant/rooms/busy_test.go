package rooms_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/rooms"
	"github.com/shannon0321/jarvis/server/internal/assistant/rooms/roomagent"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/roomstore"
	"github.com/shannon0321/jarvis/server/internal/mcpwait"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type roomInventory struct {
	roomagent.Conversations
	row  proto.Session
	send func(roomagent.Message) error
}

func (c *roomInventory) Look(_ context.Context, session string) (roomagent.Seen, error) {
	return roomagent.Seen{Row: &c.row}, nil
}

func (c *roomInventory) Send(_ context.Context, _ string, m roomagent.Message) error {
	return c.send(m)
}

func TestRoomRuntimeErrorReleasesPendingCall(t *testing.T) {
	n, alice, bob, room := pair(t)
	session := row(t, bob, room).Session.SessionID
	inventory := &roomInventory{row: proto.Session{SessionID: session, Status: proto.StatusIdle, UpdatedAt: n.Clock.Now()}}
	var items []proto.Item
	var published []string
	agent := roomagent.New(roomagent.Dependencies{
		Rooms:         func() roomagent.Rooms { return bob.Domain },
		Conversations: inventory,
		Page: func(context.Context, string, int) ([]proto.Item, bool, error) {
			return items, false, nil
		},
		Outgoing: func(_ context.Context, _, _, text string) (string, error) {
			published = append(published, text)
			return text, nil
		},
	})
	bob.Configure = func(d *rooms.Dependencies) {
		d.Finish = func(ctx context.Context, session, room, line, answers string, _, posted bool) error {
			return agent.Finish(ctx, session, room, line, answers, posted)
		}
	}
	bob.Start()
	bob.Told = nil
	first := say(t, n, alice, bob, room, "@Kira first")
	second := say(t, n, alice, bob, room, "@Kira second")
	check := func(pending string, calls, replies int) {
		t.Helper()
		r, found, err := bob.Store.Room(t.Context(), room)
		if err != nil || !found || r.Pending != pending || len(bob.Told) != calls || len(published) != replies {
			t.Fatalf("pending=%q calls=%d replies=%v found=%v err=%v", r.Pending, len(bob.Told), published, found, err)
		}
	}
	check(first, 1, 0)
	// The runtime notice reaches the transcript before the inventory catches up.
	at := n.Clock.Now()
	items = []proto.Item{
		{Role: "user", Kind: proto.KindText, TS: at, Source: roomagent.RoomSource("chat", bob.Told[0].OnceID)},
		{Role: "system", Kind: proto.KindNotice, Facets: &proto.ItemFacets{Notice: &proto.NoticeFacet{Code: proto.NoticeCodeRuntimeError}}},
	}
	agent.Listed([]proto.Session{inventory.row})
	check(second, 2, 1)

	// An error row alone settles the next call only once it postdates the input.
	items = []proto.Item{{Role: "user", Kind: proto.KindText, TS: at, Source: roomagent.RoomSource("chat", bob.Told[1].OnceID)}}
	inventory.row.UpdatedAt, inventory.row.TurnError = at, "internal detail"
	agent.Listed([]proto.Session{inventory.row})
	check(second, 2, 1)
	inventory.row.UpdatedAt = at.Add(time.Second)
	agent.Listed([]proto.Session{inventory.row})
	agent.Listed([]proto.Session{inventory.row})
	check("", 2, 2)
	if published[0] == "" || published[0] != published[1] || published[1] == inventory.row.TurnError {
		t.Fatalf("unexpected public failure notices: %v", published)
	}
}

// A turn that ends while Tell is still answering that the conversation is busy is not lost: what waited goes in at once.
func TestATurnThatEndsWhileTellAnswersIsNotLost(t *testing.T) {
	n, alice, bob, room := pair(t)
	var told []rooms.Turn
	bob.Tell = func(turn rooms.Turn) (string, error) {
		told = append(told, turn)
		if len(told) == 1 {
			bob.Domain.Free(turn.Session) // the turn it was busy with ends before the answer is read
			return "", rooms.ErrBusy
		}
		return turn.Session, nil
	}
	say(t, n, alice, bob, room, "@Kira Are you there?")
	if len(told) != 2 || told[1].Call.ID == "" {
		t.Fatalf("told %d time(s): %+v", len(told), told)
	}
}

// No public turn or TurnEnded reaches the agent. Only the room knows it has a pending call.
func TestIdleListDrainsPendingCallAndNextMention(t *testing.T) {
	n, alice, bob, room := pair(t)
	var finished []string
	reads := 0
	bob.Configure = func(d *rooms.Dependencies) {
		d.Store = func() rooms.Store { reads++; return bob.Store }
		d.Finish = func(_ context.Context, _, _, line, _ string, _, _ bool) error {
			finished = append(finished, line)
			return nil
		}
	}
	bob.Start()
	bob.Told = nil
	card := false
	agent := roomagent.New(roomagent.Dependencies{
		Rooms: func() roomagent.Rooms { return bob.Domain },
		Card:  func(string) bool { return card },
	})
	first := say(t, n, alice, bob, room, "@Kira first")
	second := say(t, n, alice, bob, room, "@Kira second")
	check := func(count int, pending string, done ...string) {
		t.Helper()
		r, found, err := bob.Store.Room(t.Context(), room)
		if err != nil || !found {
			t.Fatalf("room: found=%v err=%v", found, err)
		}
		if len(bob.Told) != count || r.Pending != pending || !slices.Equal(finished, done) {
			t.Fatalf("told=%d pending=%q heard=%d finished=%v, want %d %q %v", len(bob.Told), r.Pending, r.Heard, finished, count, pending, done)
		}
		if call := bob.Told[count-1].Call; call.Seq != r.Heard || pending != "" && call.ID != pending {
			t.Fatalf("last call %q at %d, heard=%d pending=%q", call.ID, call.Seq, r.Heard, pending)
		}
	}
	check(1, first)
	session := bob.Told[0].Session
	agent.Listed([]proto.Session{{SessionID: session, Status: proto.StatusWorking}})
	agent.Listed([]proto.Session{{SessionID: session, Status: proto.StatusBlocked}})
	agent.Listed([]proto.Session{{SessionID: session, Status: proto.StatusIdle, Starting: true}})
	idle := []proto.Session{{SessionID: session, Status: proto.StatusIdle}}
	card = true
	agent.Listed(idle)
	check(1, first)
	card = false
	agent.Listed(idle)
	check(2, second, first)
	agent.Listed(idle)
	check(2, "", first, second)
	before := reads
	for range 100 {
		agent.Listed(idle)
	}
	if reads != before {
		t.Fatalf("settled lists accessed the store %d times", reads-before)
	}
}

func TestIdleListResumesPendingCallFoundByTick(t *testing.T) {
	n, alice, bob, room := pair(t)
	attempts := 0
	bob.Configure = func(d *rooms.Dependencies) {
		d.Finish = func(context.Context, string, string, string, string, bool, bool) error {
			attempts++
			if attempts == 1 {
				return rooms.ErrBusy
			}
			return nil
		}
	}
	bob.Start()
	say(t, n, alice, bob, room, "@Kira still there?")
	session := row(t, bob, room).Session.SessionID
	bob.Start()
	bob.Domain.Tick(t.Context())
	if attempts != 1 {
		t.Fatalf("tick made %d finish attempts, want 1", attempts)
	}
	agent := roomagent.New(roomagent.Dependencies{Rooms: func() roomagent.Rooms { return bob.Domain }})
	agent.Listed([]proto.Session{{SessionID: session, Status: proto.StatusIdle}})
	r, found, err := bob.Store.Room(t.Context(), room)
	if err != nil || !found || r.Pending != "" || attempts != 2 {
		t.Fatalf("finish attempts=%d pending=%q found=%v err=%v", attempts, r.Pending, found, err)
	}
}

func TestIdleListDuringBusyTellIsNotLost(t *testing.T) {
	n, alice, bob, room := pair(t)
	agent := roomagent.New(roomagent.Dependencies{Rooms: func() roomagent.Rooms { return bob.Domain }})
	bob.Told = nil
	bob.Tell = func(turn rooms.Turn) (string, error) {
		if len(bob.Told) == 1 {
			agent.Listed([]proto.Session{{SessionID: turn.Session, Status: proto.StatusIdle}})
			return "", rooms.ErrBusy
		}
		return turn.Session, nil
	}
	line := say(t, n, alice, bob, room, "@Kira hello")
	if len(bob.Told) != 2 || bob.Told[1].Call.ID != line {
		t.Fatalf("told %d times, want the same call retried once", len(bob.Told))
	}
}

func TestReplacementSessionEndsBeforeTellReturns(t *testing.T) {
	n, alice, bob, room := pair(t)
	const replacement = "new-session"
	var finished []string
	bob.Configure = func(d *rooms.Dependencies) {
		d.Finish = func(_ context.Context, session, _, line, _ string, _, _ bool) error {
			if session != replacement {
				t.Fatalf("finished on %q", session)
			}
			finished = append(finished, line)
			return nil
		}
	}
	bob.Start()
	bob.Tell = func(turn rooms.Turn) (string, error) {
		bob.Domain.Idle(room, replacement, rooms.Terminal{})
		return replacement, nil
	}
	line := say(t, n, alice, bob, room, "@Kira hello")
	r, found, err := bob.Store.Room(t.Context(), room)
	if err != nil || !found || r.Session != replacement || r.Pending != "" || !slices.Equal(finished, []string{line}) {
		t.Fatalf("session=%q pending=%q finished=%v found=%v err=%v", r.Session, r.Pending, finished, found, err)
	}
}

func TestRoomIdleBelongsToTheAdmittedTurn(t *testing.T) {
	for _, tc := range []struct {
		name               string
		replacement, bound bool
	}{
		{"retry after busy", false, false},
		{"replacement with the old session's idle", true, false},
		{"replacement with its own idle", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n, alice, bob, room := pair(t)
			session := row(t, bob, room).Session.SessionID
			if tc.replacement {
				session = "new-session"
			}
			reads := 0
			bob.Configure = func(d *rooms.Dependencies) {
				d.Finish = func(context.Context, string, string, string, string, bool, bool) error {
					reads++
					if reads == 1 {
						return rooms.ErrBusy
					}
					return nil
				}
			}
			bob.Start()
			bob.Told = nil
			idle := rooms.Terminal{Revision: 1}
			bob.Tell = func(turn rooms.Turn) (string, error) {
				if tc.bound {
					if err := turn.Bind(session, turn.OnceID); err != nil {
						t.Fatal(err)
					}
					bob.Domain.Idle(room, session, idle)
				} else if len(bob.Told) == 1 {
					bob.Domain.Idle(room, turn.Session, idle)
					if !tc.replacement {
						return turn.Session, rooms.ErrBusy
					}
				} else {
					bob.Domain.Free(turn.Session)
				}
				return session, nil
			}
			line := say(t, n, alice, bob, room, "@Kira hello")
			if reads != 1 {
				t.Fatalf("finish calls during admission = %d, want 1", reads)
			}
			bob.Domain.Idle(room, session, idle)
			if tc.bound {
				if reads != 1 {
					t.Fatal("replacement consumed the same idle twice")
				}
				bob.Domain.Idle(room, session, rooms.Terminal{Revision: 2})
			}
			r, _, err := bob.Store.Room(t.Context(), room)
			if err != nil || r.Session != session || r.Pending != "" || reads != 2 || bob.Told[len(bob.Told)-1].Call.ID != line {
				t.Fatalf("session=%q pending=%q reads=%d err=%v", r.Session, r.Pending, reads, err)
			}
		})
	}
}

func TestRoomIdleDuringAdmissionConsumesOneObservation(t *testing.T) {
	n, alice, bob, room := pair(t)
	session := row(t, bob, room).Session.SessionID
	inventory := &roomInventory{row: proto.Session{SessionID: session, Status: proto.StatusIdle, Rev: 1}}
	var items []proto.Item
	var reads, warnings, replies int
	agent := roomagent.New(roomagent.Dependencies{
		Rooms: func() roomagent.Rooms { return bob.Domain }, Conversations: inventory,
		Page: func(context.Context, string, int) ([]proto.Item, bool, error) {
			reads++
			return items, false, nil
		},
		Outgoing: func(_ context.Context, _, _, text string) (string, error) { replies++; return text, nil },
	})
	list := func() { agent.Listed([]proto.Session{inventory.row}) }
	bob.Configure = func(d *rooms.Dependencies) {
		d.Logf = func(format string, args ...any) {
			if strings.Contains(fmt.Sprintf(format, args...), rooms.ErrIncomplete.Error()) {
				warnings++
			}
		}
		d.Finish = func(ctx context.Context, session, room, line, answers string, _, posted bool) error {
			return agent.Finish(ctx, session, room, line, answers, posted)
		}
	}
	bob.Start()
	bob.Told = nil
	bob.Tell = func(turn rooms.Turn) (string, error) {
		items = []proto.Item{{Role: "user", Kind: proto.KindText, Source: roomagent.RoomSource("chat", turn.OnceID)}}
		list() // The idle list arrives before the send receipt is stored.
		return session, nil
	}
	first := say(t, n, alice, bob, room, "@Kira first")
	list()
	r, _, err := bob.Store.Room(t.Context(), room)
	if err != nil || r.Pending != first || reads != 1 || warnings != 0 {
		t.Errorf("before pause: pending=%q reads=%d warnings=%d err=%v", r.Pending, reads, warnings, err)
	}
	n.Advance(10 * time.Second)
	if reads != 2 || warnings != 1 {
		t.Errorf("after pause: reads=%d warnings=%d", reads, warnings)
	}
	// Turn end is a new signal, but replaying the same list after it isn't.
	agent.TurnEnded(session)
	list()
	if reads != 3 || warnings != 1 {
		t.Errorf("after turn end: reads=%d warnings=%d", reads, warnings)
	}
	items = append(items, proto.Item{Role: "assistant", Kind: proto.KindText, Text: "Ready"})
	inventory.row.Rev++
	list()
	list()
	r, _, err = bob.Store.Room(t.Context(), room)
	if err != nil || r.Pending != "" || reads != 4 || len(bob.Told) != 1 || warnings != 1 || replies != 1 {
		t.Errorf("after reply: pending=%q reads=%d sends=%d replies=%d warnings=%d err=%v", r.Pending, reads, len(bob.Told), replies, warnings, err)
	}
}

func TestRoomIdleRecoveryStopsUntilEvidenceChanges(t *testing.T) {
	n, alice, bob, room := pair(t)
	session := row(t, bob, room).Session.SessionID
	inventory := &roomInventory{row: proto.Session{SessionID: session, Status: proto.StatusIdle, UpdatedAt: n.Clock.Now()}}
	var pages, replies, notices int
	var logs []string
	agent := roomagent.New(roomagent.Dependencies{
		Rooms: func() roomagent.Rooms { return bob.Domain }, Conversations: inventory,
		Page: func(context.Context, string, int) ([]proto.Item, bool, error) {
			pages++
			return []proto.Item{{Role: "user", Kind: proto.KindText, TS: inventory.row.UpdatedAt.Add(-time.Second), Source: roomagent.RoomSource("chat", bob.Told[0].OnceID)}}, false, nil
		},
		Outgoing: func(_ context.Context, _, _, text string) (string, error) { replies++; return text, nil },
	})
	bob.Configure = func(d *rooms.Dependencies) {
		d.Logf = func(format string, args ...any) { logs = append(logs, fmt.Sprintf(format, args...)) }
		d.Unresolved = func(context.Context, string) { notices++ }
		d.Finish = func(ctx context.Context, session, room, line, answers string, _, posted bool) error {
			return agent.Finish(ctx, session, room, line, answers, posted)
		}
	}
	bob.Start()
	bob.Told = nil
	first := say(t, n, alice, bob, room, "@Kira first")
	second := say(t, n, alice, bob, room, "@Kira next")
	list := func() { agent.Listed([]proto.Session{inventory.row}) }
	for range 10 {
		list()
	}
	if pages != 1 || replies != 0 {
		t.Errorf("unchanged inventory: reads=%d replies=%d", pages, replies)
	}
	for _, pause := range []time.Duration{10 * time.Second, time.Minute, 5 * time.Minute, 30 * time.Minute, time.Hour} {
		n.Advance(pause)
		list()
	}
	r, _, err := bob.Store.Room(t.Context(), room)
	if err != nil || notices != 1 || pages != 5 || r.Pending != first || replies != 0 || !strings.Contains(strings.Join(logs, " "), "unresolved") {
		t.Errorf("reads=%d pending=%q replies=%d notices=%d logs=%v err=%v", pages, r.Pending, replies, notices, logs, err)
	}
	inventory.row.TurnError = "terminal"
	list()
	r, _, err = bob.Store.Room(t.Context(), room)
	if err != nil || r.Pending != second || replies != 1 || pages != 6 {
		t.Errorf("changed evidence: reads=%d pending=%q replies=%d err=%v", pages, r.Pending, replies, err)
	}
}

func TestRoomNewIdleRevisionWinsDuringFinalRetry(t *testing.T) {
	n, alice, bob, room := pair(t)
	session := row(t, bob, room).Session.SessionID
	inventory := &roomInventory{row: proto.Session{SessionID: session, Status: proto.StatusIdle, Rev: 1}}
	var reads, replies, alerts int
	var agent *roomagent.Domain
	agent = roomagent.New(roomagent.Dependencies{
		Rooms: func() roomagent.Rooms { return bob.Domain }, Conversations: inventory,
		Page: func(context.Context, string, int) ([]proto.Item, bool, error) {
			reads++
			items := []proto.Item{{Role: "user", Kind: proto.KindText, Source: roomagent.RoomSource("chat", bob.Told[0].OnceID)}}
			if inventory.row.Rev == 2 {
				items = append(items, proto.Item{Role: "assistant", Kind: proto.KindText, Text: "Ready"})
			}
			if reads == 5 {
				// The last retry already read revision 1 when revision 2 arrived.
				inventory.row.Rev = 2
				agent.Listed([]proto.Session{inventory.row})
			}
			return items, false, nil
		},
		Outgoing: func(_ context.Context, _, _, text string) (string, error) {
			replies++
			if text != "Ready" {
				t.Errorf("unexpected reply %q", text)
			}
			return text, nil
		},
	})
	bob.Configure = func(d *rooms.Dependencies) {
		d.Unresolved = func(context.Context, string) { alerts++ }
		d.Finish = func(ctx context.Context, session, room, line, answers string, _, posted bool) error {
			return agent.Finish(ctx, session, room, line, answers, posted)
		}
	}
	bob.Start()
	bob.Told = nil
	say(t, n, alice, bob, room, "@Kira first")
	next := say(t, n, alice, bob, room, "@Kira next")
	agent.Listed([]proto.Session{inventory.row})
	for _, pause := range []time.Duration{10 * time.Second, time.Minute, 5 * time.Minute, 30 * time.Minute} {
		n.Advance(pause)
	}
	r, _, err := bob.Store.Room(t.Context(), room)
	if err != nil || reads != 6 || replies != 1 || alerts != 0 || len(bob.Told) != 2 || r.Pending != next {
		t.Fatalf("reads=%d replies=%d alerts=%d calls=%d pending=%q want %q err=%v", reads, replies, alerts, len(bob.Told), r.Pending, next, err)
	}
}

type lookupFailure struct {
	rooms.Store
	err error
}

func (s lookupFailure) Rooms(context.Context) ([]roomstore.Room, error) { return nil, s.err }

func TestRoomLookupFailureKeepsThePendingReply(t *testing.T) {
	_, _, bob, room := pair(t)
	session := row(t, bob, room).Session.SessionID
	sentinel := errors.New("room lookup failed")
	inventory := &roomInventory{row: proto.Session{SessionID: session, Status: proto.StatusIdle}}
	agent := roomagent.New(roomagent.Dependencies{
		Rooms: func() roomagent.Rooms { return bob.Domain }, Conversations: inventory,
		Page: func(context.Context, string, int) ([]proto.Item, bool, error) {
			return []proto.Item{{Role: "user", Kind: proto.KindText, Source: roomagent.RoomSource("chat", bob.Told[0].OnceID)},
				{Role: "assistant", Kind: proto.KindText, Text: "Answer"}}, false, nil
		},
		Outgoing: func(_ context.Context, _, _, text string) (string, error) { return text, nil },
	})
	bob.Configure = func(d *rooms.Dependencies) {
		d.Store = func() rooms.Store { return lookupFailure{bob.Store, sentinel} }
	}
	bob.Told = nil
	bob.Start()
	line := "line_000000000000000000000001"
	bob.Told = []rooms.Turn{{OnceID: rooms.DeliveryID(room, line, line)}}
	if err := agent.Finish(t.Context(), session, room, line, line, false); !errors.Is(err, sentinel) {
		t.Fatalf("missing transient lookup failure: %v", err)
	}
}

type failedAdmission struct{ rooms.Store }

func (s failedAdmission) Admit(context.Context, string, string, int64, string, string) error {
	return errors.New("admission failed")
}

type replacementConversation struct {
	roomagent.Conversations
	old, id  string
	busy     bool
	dispatch func(string, roomagent.Message)
}

func (c *replacementConversation) Look(_ context.Context, session string) (roomagent.Seen, error) {
	if session == c.old {
		return roomagent.Seen{Gone: true}, nil
	}
	c.id = session
	if c.busy {
		return roomagent.Seen{Row: &proto.Session{SessionID: session}, Busy: true}, nil
	}
	return roomagent.Seen{}, nil
}
func (c *replacementConversation) Start(_ context.Context, id, title string) (string, error) {
	return "runtime-" + id, nil
}
func (c *replacementConversation) Send(_ context.Context, id string, m roomagent.Message) error {
	c.dispatch(id, m)
	return nil
}

type emptyTasks struct{ roomagent.Todos }

func (emptyTasks) Waiting(context.Context, string) []roomagent.Waiting { return nil }

func TestRoomReplacementOwnsWaitAndOpeningReply(t *testing.T) {
	for _, busy := range []bool{false, true} {
		t.Run(fmt.Sprintf("busy=%t", busy), func(t *testing.T) {
			n, alice, bob, room := pair(t)
			c := &replacementConversation{old: row(t, bob, room).Session.SessionID, busy: busy}
			agent := roomagent.New(roomagent.Dependencies{
				Rooms: func() roomagent.Rooms { return bob.Domain }, Conversations: c, Todos: emptyTasks{},
				Outgoing: func(_ context.Context, _, _, text string) (string, error) { return text, nil },
			})
			bob.Configure = func(d *rooms.Dependencies) {
				d.Tell = agent.Tell
				if !busy {
					d.Store = func() rooms.Store { return failedAdmission{bob.Store} }
				}
			}
			bob.Start()
			const invocation = "opening-reply"
			ctx := mcpwait.WithCall(t.Context(), invocation)
			var dispatched, actual, receipt string
			c.dispatch = func(id string, m roomagent.Message) {
				dispatched, actual = m.OnceID, id
				if got := row(t, bob, room).Session.SessionID; got != id || id == c.id {
					t.Errorf("dispatched on %s, stored %s requested %s", id, got, c.id)
				}
				var err error
				receipt, err = agent.Tool(ctx, id, "room_send", []byte(`{"text":"early answer"}`))
				if err != nil {
					t.Errorf("tool during first send: %v", err)
				}
				if got, err := agent.Tool(ctx, id, "room_send", []byte(fmt.Sprintf(`{"room_id":%q,"text":"duplicate"}`, room))); err != nil || got != receipt {
					t.Errorf("replay during first send: %q %v", got, err)
				}
			}
			line := say(t, n, alice, bob, room, "@Kira question")
			if busy {
				if dispatched != "" {
					t.Fatal("sent while busy")
				}
				c.busy = false
				agent.Listed([]proto.Session{{SessionID: c.id, Status: proto.StatusIdle}})
			}
			want := rooms.DeliveryID(room, line, line)
			if dispatched != want {
				t.Fatalf("replacement did not resume delivery: %q", dispatched)
			}
			if !busy {
				if got, err := agent.Tool(ctx, actual, "room_send", []byte(`{"text":"after failed admission"}`)); err != nil || got != receipt {
					t.Errorf("replay after failed admission: %q %v", got, err)
				}
			}
			sent, err := bob.Domain.Send(ctx, rooms.Say{Room: room, OnceID: want, Answers: line, Invocation: invocation, Text: "retry"})
			if err != nil || !sent.Repeated || !strings.Contains(receipt, "line_id="+sent.Line) {
				t.Fatalf("opening tool lost its delivery: %+v %v", sent, err)
			}
			lines, err := bob.Store.Unsent(ctx, room, row(t, bob, room).Me, 2)
			var body assistantwire.RoomSaidBody
			if err != nil || len(lines) != 1 || lines[0].ID != sent.Line || json.Unmarshal(lines[0].Body, &body) != nil ||
				body.Text != "early answer" || body.Answers != line {
				t.Fatalf("opening reply duplicated or redirected: %+v %v", lines, err)
			}
			final := rooms.Say{Room: room, OnceID: want, Answers: line, Text: "automatic"}
			published, err := bob.Domain.Send(ctx, final)
			if err != nil || published.Repeated || published.Line == sent.Line {
				t.Fatalf("tool consumed final delivery: %+v %v", published, err)
			}
			if retry, err := bob.Domain.Send(ctx, final); err != nil || !retry.Repeated || retry.Line != published.Line {
				t.Fatalf("duplicate final: %+v %v", retry, err)
			}
		})
	}
}

func TestRoomFinishAfterEarlyPublication(t *testing.T) {
	for _, scenario := range []string{"tool before failed admission", "plan join during dispatch"} {
		t.Run(scenario, func(t *testing.T) {
			n, host, peer, room := pair(t)
			ctx := t.Context()
			session := row(t, host, room).Session.SessionID
			c := &roomInventory{row: proto.Session{SessionID: session, Status: proto.StatusIdle}}
			var items []proto.Item
			agent := roomagent.New(roomagent.Dependencies{
				Rooms: func() roomagent.Rooms { return host.Domain }, Conversations: c, Todos: emptyTasks{},
				Page:     func(context.Context, string, int) ([]proto.Item, bool, error) { return items, false, nil },
				Outgoing: func(_ context.Context, _, _, text string) (string, error) { return text, nil },
			})
			join := scenario == "plan join during dispatch"
			fail := !join
			host.Configure = func(d *rooms.Dependencies) {
				d.Store = func() rooms.Store {
					if fail {
						return failedAdmission{host.Store}
					}
					return host.Store
				}
				d.Tell = agent.Tell
				d.Finish = func(ctx context.Context, session, room, line, answers string, _, posted bool) error {
					return agent.Finish(ctx, session, room, line, answers, posted)
				}
			}
			host.Start()
			n.Sync()
			var call string
			dispatches := 0
			c.send = func(m roomagent.Message) error {
				dispatches++
				if m.OnceID != rooms.DeliveryID(room, call, "") {
					t.Fatalf("unexpected input %q", m.OnceID)
				}
				items = []proto.Item{{Role: "user", Kind: proto.KindText, Source: &m.Source},
					{Role: "assistant", Kind: proto.KindText, Text: "All clear."}}
				if join {
					return host.Domain.JoinPlan(ctx, room, call, session, m.OnceID, "Checking")
				}
				_, err := agent.Tool(mcpwait.WithCall(ctx, "post"), session, "room_send", []byte(`{"text":"Checking"}`))
				return err
			}
			if join {
				call = openShared(t, peer, room, "@Friday check").Line
			} else {
				sent, err := peer.Domain.Send(ctx, rooms.Say{Room: room, Text: "@Friday check", Outcome: "message"})
				if err != nil {
					t.Fatal(err)
				}
				call = sent.Line
			}
			n.Sync()
			first, err := host.Store.After(ctx, room, 2, 2)
			if err != nil || len(first) != 1 || first[0].Seq != 3 {
				t.Fatalf("missing early publication: %+v %v", first, err)
			}
			if join {
				host.Domain.Free(session)
			} else {
				fail = false
				n.Advance(10 * time.Second)
			}
			n.Sync()
			for _, store := range []roomstore.Store{host.Store, peer.Store} {
				lines, err := store.After(ctx, room, 2, 3)
				if err != nil || dispatches != 1 || len(lines) != 2 || lines[0].ID != first[0].ID || lines[0].ID == lines[1].ID {
					t.Fatalf("dispatches=%d publications=%+v err=%v", dispatches, lines, err)
				}
				var early, final assistantwire.RoomSaidBody
				if err := json.Unmarshal(lines[0].Body, &early); err != nil || early.Text != "Checking" || early.Answers != call {
					t.Fatalf("early publication: %s", lines[0].Body)
				}
				if join {
					var action assistantwire.RoomTaskAction
					if json.Unmarshal(lines[0].Body, &action) != nil || action.Op != "join" || action.RoomTaskID != call {
						t.Fatalf("join: %s", lines[0].Body)
					}
				}
				if lines[1].Kind != "said" || json.Unmarshal(lines[1].Body, &final) != nil || final.Text != "All clear." || final.Answers != call {
					t.Fatalf("terminal publication: %s", lines[1].Body)
				}
			}
		})
	}
}

func TestRoomUnnumberedSendKeepsExistingHistoryOutOfWait(t *testing.T) {
	n, alice, bob, room := pair(t)
	say(t, n, alice, bob, room, "earlier")
	ctx := t.Context()
	prior, err := bob.Store.Last(ctx, room)
	if err != nil || prior == 0 {
		t.Fatal(prior, err)
	}
	sent, err := bob.Domain.Send(ctx, rooms.Say{Room: room, Text: "Please check"})
	if err != nil || sent.Seq != 0 || sent.Cursor != prior {
		t.Fatalf("member send %+v prior=%d err=%v", sent, prior, err)
	}
	page, err := bob.Domain.Read(ctx, room, prior)
	if err != nil || page.Cursor != prior {
		t.Fatalf("empty read cursor=%d prior=%d err=%v", page.Cursor, prior, err)
	}
}
