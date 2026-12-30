package roomstore

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
)

func TestMain(m *testing.M) { os.Exit(dbtest.Main(m)) }

var t0 = time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)

const (
	host, member = "side_host", "side_member"
	roomA, roomB = "room_a", "room_b"
)

// open is a manager database, the rooms' store over it, and two rooms: roomA with both sides, roomB with its host only.
func open(t *testing.T) (*db.DB, Store, context.Context) {
	t.Helper()
	d, err := db.Open(t.Context(), dbtest.Path(t), db.ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	s, ok := Of(d)
	if !ok {
		t.Fatal("db.DB is no database")
	}
	ctx := t.Context()
	for i, id := range []string{roomA, roomB} {
		r := Room{ID: id, Host: host, Created: t0.Add(time.Duration(i) * time.Second),
			People: []Person{{Side: host, Profile: json.RawMessage(`{"name":"Alice"}`)}}}
		if created, err := s.Create(ctx, r); err != nil || !created {
			t.Fatalf("create %s: %v %v", id, created, err)
		}
	}
	if joined, err := s.Join(ctx, roomA, Person{Side: member, Profile: json.RawMessage(`{"name":"Bob"}`), Link: "sealed"}); err != nil || !joined {
		t.Fatalf("join: %v %v", joined, err)
	}
	return d, s, ctx
}

// A profile says when its side changed it: an older one never replaces a newer one, whether a side says it of itself or
// a group's host tells it. One without a time counts as older than any that has one, and among those the later wins, as
// it did before profiles had a time.
func TestAnOlderProfileNeverReplacesANewerOne(t *testing.T) {
	_, s, ctx := open(t)
	set := func(profile string) {
		t.Helper()
		if _, err := s.SetProfile(ctx, roomA, member, json.RawMessage(profile)); err != nil {
			t.Fatal(err)
		}
	}
	meet := func(profile string) {
		t.Helper()
		if _, err := s.Meet(ctx, roomA, Person{Side: member, Profile: json.RawMessage(profile), Agreed: &t0}); err != nil {
			t.Fatal(err)
		}
	}
	for _, step := range []struct {
		write func(string)
		given string
		shows string
	}{
		{set, `{"name":"Robert"}`, `{"name":"Robert"}`},
		{meet, `{"name":"Bert"}`, `{"name":"Bert"}`},
		{set, `{"name":"Bo","at":2000}`, `{"name":"Bo","at":2000}`},
		{set, `{"name":"Older","at":1000}`, `{"name":"Bo","at":2000}`},
		{set, `{"name":"Untimed"}`, `{"name":"Bo","at":2000}`},
		{meet, `{"name":"Older","at":1000}`, `{"name":"Bo","at":2000}`},
		{meet, `{"name":"Untimed"}`, `{"name":"Bo","at":2000}`},
		{meet, `{"name":"Bobby","at":3000}`, `{"name":"Bobby","at":3000}`},
		{set, `{"name":"Rob","at":4000}`, `{"name":"Rob","at":4000}`},
	} {
		step.write(step.given)
		r := room(t, s, ctx, roomA)
		if got := string(r.People[1].Profile); got != step.shows {
			t.Fatalf("after %s the room shows %s, want %s", step.given, got, step.shows)
		}
	}
}

func said(id, room, side, text string, at time.Time) Line {
	return Line{ID: id, Room: room, Kind: "said", Side: side, Body: json.RawMessage(`{"text":"` + text + `"}`), At: at}
}

func room(t *testing.T, s Store, ctx context.Context, id string) Room {
	t.Helper()
	r, found, err := s.Room(ctx, id)
	if err != nil || !found {
		t.Fatalf("room %s: %v %v", id, found, err)
	}
	return r
}

// texts is each line as "seq id text held".
func texts(t *testing.T, lines []Line) []string {
	t.Helper()
	var out []string
	for _, l := range lines {
		var body struct{ Text string }
		if err := json.Unmarshal(l.Body, &body); err != nil {
			t.Fatal(err)
		}
		out = append(out, strings.TrimSpace(strings.Join([]string{string(rune('0' + l.Seq)), l.ID, body.Text, l.Held}, " ")))
	}
	return out
}

func TestSideIsKept(t *testing.T) {
	_, s, ctx := open(t)
	first, err := s.Side(ctx, "side_one")
	if err != nil || first != "side_one" {
		t.Fatalf("first: %q %v", first, err)
	}
	if again, err := s.Side(ctx, "side_two"); err != nil || again != "side_one" {
		t.Fatalf("a second side was made: %q %v", again, err)
	}
}

// A room has one other side, an id once, and no new side once it is closed.
func TestRoomsAndPeople(t *testing.T) {
	d, s, ctx := open(t)
	if created, err := s.Create(ctx, Room{ID: roomA, Host: "side_other", Created: t0}); err != nil || created {
		t.Fatalf("an id was taken twice: %v %v", created, err)
	}
	if joined, err := s.Join(ctx, roomA, Person{Side: "side_third", Profile: json.RawMessage(`{}`)}); err != nil || joined {
		t.Fatalf("a second side took the invitation: %v %v", joined, err)
	}
	r := room(t, s, ctx, roomA)
	if r.Host != host || len(r.People) != 2 || r.People[1].Side != member || r.People[1].Link != "sealed" || !r.Created.Equal(t0) {
		t.Fatalf("room: %+v", r)
	}
	all, err := s.Rooms(ctx)
	if err != nil || len(all) != 2 || all[0].ID != roomA || len(all[1].People) != 1 {
		t.Fatalf("rooms: %+v %v", all, err)
	}

	rev := r.Rev
	changed := func(what string, ok bool, err error, want bool) {
		t.Helper()
		if err != nil || ok != want {
			t.Fatalf("%s: %v %v, want %v", what, ok, err, want)
		}
		if now := room(t, s, ctx, roomA).Rev; (now > rev) != want {
			t.Fatalf("%s: rev %d after %d", what, now, rev)
		} else {
			rev = now
		}
	}
	ok, err := s.Agree(ctx, roomA, member, t0)
	changed("agree", ok, err, true)
	ok, err = s.Agree(ctx, roomA, member, t0.Add(time.Hour))
	changed("agree again", ok, err, false)
	if got := room(t, s, ctx, roomA).People[1].Agreed; got == nil || !got.Equal(t0) {
		t.Fatalf("agreed at %v", got)
	}
	ok, err = s.SetProfile(ctx, roomA, member, json.RawMessage(`{"name":"Bobby"}`))
	changed("rename", ok, err, true)
	ok, err = s.SetProfile(ctx, roomA, member, json.RawMessage(`{"name":"Bobby"}`))
	changed("the same name", ok, err, false)
	// What the page does not show by its lines leaves rev alone.
	for _, set := range []func() error{
		func() error { return s.SetSession(ctx, roomA, "s1") },
		func() error { return s.SetPermissionMode(ctx, roomA, "plan") },
		func() error { return s.SetLink(ctx, roomA, member, "") },
		func() error { return s.SetHeard(ctx, roomA, 7) },
		func() error { _, err := s.SetSeen(ctx, roomA, 5); return err },
		func() error { _, err := s.SetMuted(ctx, roomA, true); return err },
	} {
		if err := set(); err != nil {
			t.Fatal(err)
		}
	}
	r = room(t, s, ctx, roomA)
	if r.Rev != rev || r.Session != "s1" || r.People[1].Link != "" || r.Heard != 7 || r.Seen != 5 || !r.Muted || r.PermissionMode != "plan" || room(t, s, ctx, roomB).PermissionMode != "" {
		t.Fatalf("settings: %+v (rev %d)", r, rev)
	}
	if err := s.SetHeard(ctx, roomA, 3); err != nil || room(t, s, ctx, roomA).Heard != 7 {
		t.Fatalf("heard went back: %v", err)
	}
	if moved, err := s.SetSeen(ctx, roomA, 3); err != nil || moved {
		t.Fatalf("seen went back: %v %v", moved, err)
	}
	if muted, err := s.SetMuted(ctx, roomA, true); err != nil || muted {
		t.Fatalf("muting a muted room changed: %v %v", muted, err)
	}
	_, added, err := s.Write(ctx, said("line_1", roomA, host, "x", t0), true)
	changed("write before close", added, err, true)
	ok, err = s.Close(ctx, roomA, member, t0.Add(time.Minute))
	changed("close", ok, err, true)
	ok, err = s.Close(ctx, roomA, host, t0.Add(time.Hour))
	changed("close again", ok, err, false)
	r = room(t, s, ctx, roomA)
	if r.Closed == nil || !r.Closed.Equal(t0.Add(time.Minute)) || r.ClosedBy != member {
		t.Fatalf("closed: %+v", r)
	}
	if joined, err := s.Join(ctx, roomB, Person{Side: member, Profile: json.RawMessage(`{}`)}); err != nil || !joined {
		t.Fatalf("join b: %v %v", joined, err)
	}
	if _, err := s.Close(ctx, roomB, host, t0); err != nil {
		t.Fatal(err)
	}
	if joined, err := s.Join(ctx, roomB, Person{Side: "side_late", Profile: json.RawMessage(`{}`)}); err != nil || joined {
		t.Fatalf("a closed room took a side: %v %v", joined, err)
	}

	if _, added, err := s.Write(ctx, said("line_late", roomA, host, "late", t0), true); err != ErrRoomClosed || added {
		t.Fatalf("closed room accepted a line: %v %v", added, err)
	}
	if lines, _, err := s.Page(ctx, roomA, 0, 10); err != nil || len(lines) != 1 || lines[0].ID != "line_1" {
		t.Fatalf("closing changed history: %+v %v", lines, err)
	}
	// Only a closed room is removed; its lines go at once.
	if err := s.Remove(ctx, roomA, t0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if r := room(t, s, ctx, roomA); r.Removed == nil || !r.Removed.Equal(t0.Add(time.Hour)) {
		t.Fatalf("removed: %+v", r)
	}
	if lines, _, err := s.Page(ctx, roomA, 0, 10); err != nil || len(lines) != 0 {
		t.Fatalf("lines of a removed room: %v %v", lines, err)
	}
	if created, err := s.Create(ctx, Room{ID: "room_open", Host: host, Created: t0}); err != nil || !created {
		t.Fatalf("create: %v %v", created, err)
	}
	if err := s.Remove(ctx, "room_open", t0); err != nil || room(t, s, ctx, "room_open").Removed != nil {
		t.Fatalf("an open room was removed: %v", err)
	}
	if err := s.Delete(ctx, roomA); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := d.QueryRow(ctx, `SELECT (SELECT count(*) FROM room_people WHERE room_id = $1) + (SELECT count(*) FROM room_lines WHERE room_id = $1)`,
		roomA).Scan(&left); err != nil || left != 0 {
		t.Fatalf("people or lines outlived their room: %d %v", left, err)
	}
}

func TestOnlyEarlierPublicMessagesInTheSameRoomCanBeQuoted(t *testing.T) {
	t.Parallel()
	_, s, ctx := open(t)
	private := said("private", roomA, host, "private", t0)
	private.Held = "private"
	for _, l := range []Line{private, said("other", roomB, host, "another room", t0)} {
		if _, _, err := s.Write(ctx, l, true); err != nil {
			t.Fatal(err)
		}
	}
	first := said("first", "", host, "first", t0)
	first.Seq = 1
	reply := said("reply", "", host, "reply", t0)
	reply.Seq, reply.ReplyTo = 3, first.ID
	earlier := said("earlier", "", host, "earlier", t0)
	earlier.Seq, earlier.ReplyTo = 2, reply.ID
	added, err := s.Follow(ctx, roomA, member, []Line{first, reply, earlier})
	if err != nil || len(added) != 3 || added[1].ReplyTo != first.ID || added[2].ReplyTo != "" {
		t.Fatalf("same frame: %+v %v", added, err)
	}
	for _, target := range []string{"private", "other", "unknown", "itself"} {
		line := said(target+"-reply", roomA, member, "still delivered", t0)
		line.ReplyTo = target
		if target == "itself" {
			line.ReplyTo = line.ID
		}
		got, added, err := s.Write(ctx, line, true)
		if err != nil || !added || got.ReplyTo != "" || !slices.Equal(got.Body, line.Body) {
			t.Fatalf("invalid quote %s: %+v %v", target, got, err)
		}
	}
}

func TestOlderLineWritesStillHaveNoQuote(t *testing.T) {
	t.Parallel()
	d, s, ctx := open(t)
	_, err := d.Exec(ctx, `INSERT INTO room_lines (id,room_id,seq,kind,side_id,by_assistant,body,at)
		VALUES ('legacy',$1,1,'said',$2,0,'{"text":"hello"}',$3)`, roomA, host, t0)
	if err != nil {
		t.Fatal(err)
	}
	var reply string
	if err := d.QueryRow(ctx, "SELECT reply_to FROM room_lines WHERE id='legacy'").Scan(&reply); err != nil || reply != "" {
		t.Fatalf("old write reply_to = %q, %v", reply, err)
	}
	if l, ok, err := s.Line(ctx, "legacy"); err != nil || !ok || l.Seq != 1 {
		t.Fatalf("reading old write: %+v %v", l, err)
	}
}

// The host numbers each room's lines in the order they are written; a held line has no number until it is let go.
func TestWritingAndReleasing(t *testing.T) {
	_, s, ctx := open(t)
	write := func(l Line, number bool) Line {
		t.Helper()
		kept, _, err := s.Write(ctx, l, number)
		if err != nil {
			t.Fatal(err)
		}
		return kept
	}
	held := said("line_h", roomA, host, "held", t0)
	held.Held = "five_seconds"
	if got := write(held, true); got.Seq != 0 || got.Held != "five_seconds" {
		t.Fatalf("a held line was numbered: %+v", got)
	}
	if got := write(said("line_1", roomA, host, "one", t0), true); got.Seq != 1 {
		t.Fatalf("first: %+v", got)
	}
	if got := write(said("line_b", roomB, host, "other room", t0), true); got.Seq != 1 {
		t.Fatalf("each room counts on its own: %+v", got)
	}
	before := room(t, s, ctx, roomA).Rev
	if got, added, err := s.Write(ctx, said("line_1", roomA, host, "changed", t0), true); err != nil || added || got.Seq != 1 || !strings.Contains(string(got.Body), "one") {
		t.Fatalf("a repeat: %+v %v %v", got, added, err)
	}
	if room(t, s, ctx, roomA).Rev != before {
		t.Fatal("a repeat grew the rev")
	}

	if _, released, err := s.Release(ctx, "line_h", true, "private"); err != nil || released {
		t.Fatalf("released from a state it is not in: %v %v", released, err)
	}
	got, released, err := s.Release(ctx, "line_h", true, "five_seconds", "private")
	if err != nil || !released || got.Seq != 2 || got.Held != "" || string(got.Body) != string(held.Body) {
		t.Fatalf("release: %+v %v %v", got, released, err)
	}
	if _, released, err := s.Release(ctx, "line_h", true, "five_seconds"); err != nil || released {
		t.Fatalf("released twice: %v %v", released, err)
	}
	if _, released, err := s.Release(ctx, "line_none", true, "five_seconds"); err != nil || released {
		t.Fatalf("released a line that is not there: %v %v", released, err)
	}

	kept := said("line_k", roomA, host, "kept", t0)
	kept.Held = "five_seconds"
	write(kept, false)
	if held, err := s.Hold(ctx, "line_k", "private"); err != nil || !held {
		t.Fatalf("hold: %v %v", held, err)
	}
	if held, err := s.Hold(ctx, "line_k", "for_assistant"); err != nil || held {
		t.Fatalf("held twice: %v %v", held, err)
	}
	if held, err := s.Hold(ctx, "line_1", "private"); err != nil || held {
		t.Fatalf("held a line that left: %v %v", held, err)
	}
	waiting, err := s.Waiting(ctx)
	if err != nil || len(waiting) != 0 {
		t.Fatalf("waiting: %+v %v", waiting, err)
	}
	five := said("line_w", roomB, host, "soon", t0)
	five.Held = "five_seconds"
	write(five, false)
	if waiting, err := s.Waiting(ctx); err != nil || len(waiting) != 1 || waiting[0].ID != "line_w" {
		t.Fatalf("waiting: %+v %v", waiting, err)
	}
	// Only a line without a number is taken back.
	if taken, err := s.TakeBack(ctx, "line_1", true); err != nil || taken {
		t.Fatalf("took back a numbered line: %v %v", taken, err)
	}
	if taken, err := s.TakeBack(ctx, "line_k", true); err != nil || !taken {
		t.Fatalf("take back: %v %v", taken, err)
	}
	if _, found, err := s.Line(ctx, "line_k"); err != nil || found {
		t.Fatalf("a held line taken back left a mark: %v %v", found, err)
	}
}

// The host keeps a member's lines once each, in their order and with their first words.
func TestReceiving(t *testing.T) {
	_, s, ctx := open(t)
	added, err := s.Receive(ctx, roomA, []Line{said("line_1", "", member, "a", t0), said("line_2", "", member, "b", t0)})
	if err != nil || len(added) != 2 || added[0].Seq != 1 || added[1].Seq != 2 || added[0].Room != roomA {
		t.Fatalf("first: %+v %v", added, err)
	}
	rev := room(t, s, ctx, roomA).Rev
	held := said("line_1", "", member, "other words", t0)
	held.Held, held.Todo = "private", "todo_x"
	added, err = s.Receive(ctx, roomA, []Line{held})
	if err != nil || len(added) != 0 || room(t, s, ctx, roomA).Rev != rev {
		t.Fatalf("a repeat: %+v %v", added, err)
	}
	if got, _, err := s.Line(ctx, "line_1"); err != nil || got.Held != "" || got.Todo != "" || !strings.Contains(string(got.Body), `"a"`) {
		t.Fatalf("changed by a repeat: %+v %v", got, err)
	}
}

// A member takes the host's numbers: only the number for its own lines, the whole line once for the others'.
func TestFollowing(t *testing.T) {
	_, s, ctx := open(t)
	for _, l := range []Line{said("line_mine", roomA, member, "mine", t0), said("line_back", roomA, member, "taken back", t0)} {
		if _, _, err := s.Write(ctx, l, false); err != nil {
			t.Fatal(err)
		}
	}
	if taken, err := s.TakeBack(ctx, "line_back", true); err != nil || !taken {
		t.Fatalf("take back: %v %v", taken, err)
	}
	if got, _, _ := s.Line(ctx, "line_back"); got.Held != HeldTaken {
		t.Fatalf("a released line taken back left no mark: %+v", got)
	}
	unsent, err := s.Unsent(ctx, roomA, member, 10)
	if err != nil || !slices.Equal(texts(t, unsent), []string{"0 line_mine mine"}) {
		t.Fatalf("unsent: %v %v", texts(t, unsent), err)
	}
	mine := said("line_mine", "", member, "the host's version", t0)
	mine.Seq = 2
	theirs := said("line_h", "", host, "hello", t0)
	theirs.Seq = 1
	unknown := said("line_forged", "", member, "never said", t0)
	unknown.Seq = 3
	back := said("line_back", "", member, "x", t0)
	back.Seq = 4
	noNumber := said("line_none", "", host, "no number", t0)
	added, err := s.Follow(ctx, roomA, member, []Line{theirs, mine, unknown, back, noNumber})
	if err != nil || len(added) != 1 || added[0].ID != "line_h" {
		t.Fatalf("added: %+v %v", added, err)
	}
	lines, more, err := s.Page(ctx, roomA, 0, 10)
	if err != nil || more {
		t.Fatal(err)
	}
	want := []string{"1 line_h hello", "2 line_mine mine", "4 line_back taken back"}
	if got := texts(t, lines); !slices.Equal(got, want) {
		t.Fatalf("lines: %v, want %v", got, want)
	}
	// A second time with other words, and a number already taken, change nothing.
	rev := room(t, s, ctx, roomA).Rev
	again := theirs
	again.Body = json.RawMessage(`{"text":"changed"}`)
	clash := said("line_c", "", host, "clash", t0)
	clash.Seq = 2
	if added, err := s.Follow(ctx, roomA, member, []Line{again, clash, mine}); err != nil || len(added) != 0 {
		t.Fatalf("again: %+v %v", added, err)
	}
	lines, _, _ = s.Page(ctx, roomA, 0, 10)
	if got := texts(t, lines); !slices.Equal(got, want) || room(t, s, ctx, roomA).Rev != rev {
		t.Fatalf("after a repeat: %v (rev %d, was %d)", got, room(t, s, ctx, roomA).Rev, rev)
	}
}

// A to-do has one card: it is written when its title or state differs from what it says, under the card's first id.
func TestCards(t *testing.T) {
	_, s, ctx := open(t)
	n := 0
	card := func(todo, title, state string) (Line, bool) {
		t.Helper()
		n++
		l := Line{ID: fmt.Sprintf("line_%d", n), Room: roomA, Kind: "task", Side: host, Assistant: true, Todo: todo, At: t0,
			Body: json.RawMessage(fmt.Sprintf(`{"card":"card_%d","title":%q,"state":%q}`, n, title, state))}
		kept, written, err := s.WriteCard(ctx, l, true, false, nil)
		if err != nil {
			t.Fatal(err)
		}
		return kept, written
	}
	body := func(l Line) string { return string(l.Body) }
	first, written := card("todo_1", "Check", "working")
	if !written || first.Seq != 1 || body(first) != `{"card":"card_1","title":"Check","state":"working"}` {
		t.Fatalf("first: %+v %s", first, body(first))
	}
	if _, written := card("todo_1", "Check", "working"); written {
		t.Fatal("the same card was written again")
	}
	changed, written := card("todo_1", "Check the rollout", "working")
	if !written || body(changed) != `{"card":"card_1","title":"Check the rollout","state":"working"}` {
		t.Fatalf("a new title: %v %s", written, body(changed))
	}
	if done, written := card("todo_1", "Check the rollout", "done"); !written || body(done) != `{"card":"card_1","title":"Check the rollout","state":"done"}` {
		t.Fatalf("done: %v %s", written, body(done))
	}
	if _, written := card("todo_1", "Renamed", "gone"); !written {
		t.Fatal("a card was not taken away")
	}
	if _, written := card("todo_1", "Renamed again", "gone"); written {
		t.Fatal("a card that is gone was written again")
	}
	if _, written := card("todo_2", "Never there", "gone"); written {
		t.Fatal("a to-do without a card got one that is gone")
	}
	other, written := card("todo_2", "Second", "waiting")
	if !written || body(other) != `{"card":"card_8","title":"Second","state":"waiting"}` {
		t.Fatalf("another to-do: %v %s", written, body(other))
	}
}

func TestReading(t *testing.T) {
	_, s, ctx := open(t)
	task := func(id, card, state, todo string, seq bool) {
		t.Helper()
		l := Line{ID: id, Room: roomA, Kind: "task", Side: host, Assistant: true, Todo: todo, At: t0,
			Body: json.RawMessage(`{"card":"` + card + `","title":"Check","state":"` + state + `"}`)}
		if _, _, err := s.Write(ctx, l, seq); err != nil {
			t.Fatal(err)
		}
	}
	write := func(l Line, number bool) {
		t.Helper()
		if _, _, err := s.Write(ctx, l, number); err != nil {
			t.Fatal(err)
		}
	}
	mine := said("line_1", roomA, host, "from the owner", t0)
	write(mine, true)
	helper := said("line_2", roomA, host, "from my assistant", t0.Add(time.Minute))
	helper.Assistant = true
	write(helper, true)
	write(said("line_3", roomA, member, "from Bob", t0.Add(2*time.Minute)), true)
	task("line_4", "card_a", "working", "todo_1", true)
	task("line_5", "card_b", "waiting", "todo_2", true)
	task("line_6", "card_a", "done", "todo_1", false)
	event := Line{ID: "line_7", Room: roomA, Kind: "event", Side: host, Body: json.RawMessage(`{"what":"stopped"}`), At: t0}
	write(event, true)
	held := said("line_8", roomA, host, "held", t0.Add(3*time.Minute))
	held.Held = "private"
	write(held, false)

	if last, err := s.Last(ctx, roomA); err != nil || last != 6 {
		t.Fatalf("last: %d %v", last, err)
	}
	ids := func(lines []Line, err error) []string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, l := range lines {
			out = append(out, l.ID)
		}
		return out
	}
	if got := ids(s.After(ctx, roomA, 2, 2)); !slices.Equal(got, []string{"line_3", "line_4"}) {
		t.Fatalf("after: %v", got)
	}
	lines, more, err := s.Page(ctx, roomA, 0, 3)
	if got := ids(lines, err); !more || !slices.Equal(got, []string{"line_4", "line_5", "line_7", "line_6", "line_8"}) {
		t.Fatalf("newest page: %v %v", got, more)
	}
	lines, more, err = s.Page(ctx, roomA, 4, 3)
	if got := ids(lines, err); more || !slices.Equal(got, []string{"line_1", "line_2", "line_3"}) {
		t.Fatalf("older page: %v %v", got, more)
	}
	if got := ids(s.Talk(ctx, roomA, 3)); !slices.Equal(got, []string{"line_2", "line_3", "line_7"}) {
		t.Fatalf("talk: %v", got)
	}
	if got := ids(s.Cards(ctx, roomA)); !slices.Equal(got, []string{"line_5", "line_6"}) {
		t.Fatalf("cards: %v", got)
	}
	// The owner's own line counts for nobody's unread.
	unread, at, err := s.Unread(ctx, roomA, host, 0)
	if err != nil || unread != 2 || !at.Equal(t0.Add(3*time.Minute)) {
		t.Fatalf("unread: %d %v %v", unread, at, err)
	}
	if unread, at, err := s.Unread(ctx, roomB, host, 0); err != nil || unread != 0 || !at.IsZero() {
		t.Fatalf("an empty room: %d %v %v", unread, at, err)
	}
}

// A group's people as a member keeps them, and what says how its questions stand.
func TestGroups(t *testing.T) {
	_, s, ctx := open(t)
	const group, other = "room_g", "side_other"
	at := t0
	if created, err := s.Create(ctx, Room{ID: group, Name: "Plans", Host: host, Created: at,
		People: []Person{{Side: host, Profile: json.RawMessage(`{"name":"Alice"}`), Agreed: &at}}}); err != nil || !created {
		t.Fatal(created, err)
	}
	meet := func(p Person, want bool) {
		t.Helper()
		if changed, err := s.Meet(ctx, group, p); err != nil || changed != want {
			t.Fatalf("meet %+v: %v %v", p, changed, err)
		}
	}
	bob := func(profile string, left *time.Time) Person {
		return Person{Side: member, Profile: json.RawMessage(profile), Agreed: &at, Left: left}
	}
	meet(bob(`{}`, nil), true)
	meet(bob(`{"name":"Bob"}`, nil), true)
	meet(bob(`{}`, nil), false) // an empty profile changes none
	meet(bob(`{"name":"Bob"}`, nil), false)
	meet(bob(`{}`, &at), true)
	meet(bob(`{}`, nil), false) // who left stays left
	meet(Person{Side: other, Profile: json.RawMessage(`{}`)}, true)
	departure := Line{ID: "line_depart", Room: group, Side: host, At: at, Kind: "event", Body: json.RawMessage(`{"what":"left","side":"side_other"}`)}
	if ok, err := s.Depart(ctx, other, departure); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if ok, err := s.Depart(ctx, other, departure); err != nil || ok {
		t.Fatal("left twice", err)
	}
	r := room(t, s, ctx, group)
	if r.Name != "Plans" || len(r.People) != 3 || r.People[1].Side != member || string(r.People[1].Profile) != `{"name":"Bob"}` ||
		r.People[1].Left == nil || r.People[2].Left == nil {
		t.Fatalf("people: %+v", r.People)
	}
	for _, want := range []bool{true, false} {
		if changed, err := s.SetGroups(ctx, roomA, member, true); err != nil || changed != want {
			t.Fatal("groups", changed, err)
		}
	}
	if !room(t, s, ctx, roomA).People[1].Groups {
		t.Fatal("the flag is not kept")
	}

	line := func(id, kind, body string, seq int64) {
		t.Helper()
		l := Line{ID: id, Room: group, Kind: kind, Side: host, Body: json.RawMessage(body), At: at}
		if _, _, err := s.Write(ctx, l, seq != 0); err != nil {
			t.Fatal(err)
		}
	}
	line("line_ask", "ask", `{}`, 1)
	line("line_said", "said", `{"text":"hi"}`, 2)
	line("line_left", "event", `{"what":"left"}`, 3)
	line("line_mine", "answer", `{}`, 0)
	line("line_stopped", "event", `{"what":"stopped"}`, 4)
	line("line_answer", "answer", `{}`, 5)
	line("line_closed", "event", `{"what":"closed"}`, 6)
	line("line_card", "task", `{"card":"c"}`, 7)
	ids := func(lines []Line, err error) string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, l := range lines {
			out = append(out, l.ID)
		}
		return strings.Join(out, " ")
	}
	if got := ids(s.Questions(ctx, group)); got != "line_depart line_ask line_left line_answer line_closed line_mine" {
		t.Fatalf("questions: %s", got)
	}
	if got := ids(s.Tasks(ctx, group)); got != "line_card" {
		t.Fatalf("tasks: %s", got)
	}
	page, _, err := s.Page(ctx, group, 0, 10)
	if got := ids(page, err); strings.Contains(got, "answer") || strings.Contains(got, "mine") {
		t.Fatalf("a page holds answers: %s", got)
	}
	if got := ids(s.PageAfter(ctx, group, 4, 10)); got != "line_stopped line_closed line_card" {
		t.Fatalf("after: %s", got)
	}
}

func TestRoomPeerCursorExcludesLocalAndNonMessageLines(t *testing.T) {
	t.Parallel()
	_, s, ctx := open(t)
	write := func(line Line) int64 {
		t.Helper()
		got, _, err := s.Write(ctx, line, true)
		if err != nil {
			t.Fatal(err)
		}
		return got.Seq
	}
	seq := write(said("first", roomA, member, "peer", t0))
	write(said("mine", roomA, host, "local", t0))
	write(Line{ID: "event", Room: roomA, Side: member, Kind: "event", At: t0, Body: json.RawMessage(`{"what":"stopped"}`)})
	for _, after := range []int64{0, seq} {
		if got, err := s.PeerMessagesAfter(ctx, roomA, host, after); err != nil || got.After(after, "") != (after < seq) {
			t.Errorf("after=%d got=%v err=%v", after, got, err)
		}
	}
	quote := said("quote", roomA, member, "reply", t0)
	quote.ReplyTo = "mine"
	quoted := write(quote)
	answer := said("answer", roomA, member, "response", t0)
	answer.Body = json.RawMessage(`{"answers":"second","text":"response"}`)
	write(answer)
	write(Line{ID: "vote", Room: roomA, Side: member, Kind: "answer", At: t0, Body: json.RawMessage(`{"ask":"question","yes":true}`)})
	news, err := s.PeerMessagesAfter(ctx, roomA, host, seq)
	if err != nil || !news.After(seq, "mine") || news.After(quoted, "mine") || !news.After(seq, "second") || !news.After(seq, "question") || news.After(seq, "unrelated") {
		t.Fatalf("reply correlations: %v, %v", news, err)
	}
}

func TestRoomAttachmentBytesFollowTheirLine(t *testing.T) {
	d, s, ctx := open(t)
	line := said("file", roomA, host, "file", t0)
	line.Held = "five_seconds"
	line.Files = []assistantwire.RoomFile{{Name: "x.txt", Data: []byte("first")}}
	if _, _, err := s.Write(ctx, line, false); err != nil {
		t.Fatal(err)
	}
	line.Files[0].Data = []byte("replay")
	if _, added, err := s.Write(ctx, line, false); err != nil || added {
		t.Fatalf("replay: %t %v", added, err)
	}
	if got, err := s.Attachment(ctx, roomA, line.ID, 0); err != nil || string(got) != "first" {
		t.Fatalf("original: %q %v", got, err)
	}
	if got, err := s.Attachment(ctx, roomB, line.ID, 0); err != nil || got != nil {
		t.Fatalf("wrong room: %q %v", got, err)
	}
	if _, err := s.TakeBack(ctx, line.ID, false); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := d.QueryRow(ctx, "SELECT count(*) FROM room_line_attachments").Scan(&n); err != nil || n != 0 {
		t.Fatalf("orphaned bytes: %d %v", n, err)
	}
}
