package rooms

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
	"github.com/shannon0321/jarvis/server/internal/db/roomstore"
)

func upgradeRoom(t *testing.T, host string) (roomstore.Store, func()) {
	t.Helper()
	ctx := t.Context()
	d, err := db.Open(ctx, dbtest.Path(t), db.ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	st, _ := roomstore.Of(d)
	const room = "room"
	at := time.Unix(100, 0)
	if _, err := st.Side(ctx, us); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Create(ctx, roomstore.Room{ID: room, Host: host, Created: at, People: []roomstore.Person{
		{Side: us, Profile: json.RawMessage(`{"assistant":"Blue"}`), Agreed: &at},
		{Side: them, Profile: json.RawMessage(`{"assistant":"Red"}`), Agreed: &at},
	}}); err != nil {
		t.Fatal(err)
	}
	return st, func() {
		t.Helper()
		// Restore the previous schema on this private database, then run
		// the real upgrade over the lines written by the test.
		if _, err := d.Exec(ctx, `ALTER TABLE room_lines DROP COLUMN legacy_call;
			DELETE FROM schema_migrations WHERE name LIKE '%_room_call_backlog.sql'`); err != nil {
			t.Fatal(err)
		}
		if err := d.MigrateFrom(ctx, db.Migrations()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestUpgradeDoesNotReturnLegacyBacklog(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, upgrade := upgradeRoom(t, us)
	const room = "room"
	at := time.Unix(100, 0)
	id := 0
	write := func(side, kind string, assistant bool, body any) roomstore.Line {
		t.Helper()
		id++
		raw, _ := json.Marshal(body)
		l, _, err := st.Write(ctx, roomstore.Line{ID: fmt.Sprintf("line_%024x", id), Room: room,
			Side: side, Kind: kind, Assistant: assistant, At: at, Body: raw}, true)
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	call := func() roomstore.Line {
		return write(us, "said", true, assistantwire.RoomSaidBody{Text: "@Red check"})
	}
	answer := func(l roomstore.Line) {
		write(them, "said", true, assistantwire.RoomSaidBody{Text: "ready", Answers: l.ID})
	}

	// A member can exhaust its allowance without a stopped event from the host.
	// Keep one genuine late answer and one released call among the blocked calls.
	late := call()
	var released, input roomstore.Line
	var stale []roomstore.Line
	for i, size := range []int{17, 2, 3, 3, 1} {
		if i != 0 {
			write(them, "said", false, assistantwire.RoomSaidBody{Text: "next topic"})
			call()
		}
		for range 2 {
			input = write(them, "said", true, assistantwire.RoomSaidBody{Text: "@Blue check"})
		}
		if i == 0 {
			stop := write(us, "event", false, assistantwire.RoomEventBody{What: assistantwire.RoomStopped})
			released = call()
			call()
			call()
			write(us, "continue", false, assistantwire.RoomContinue{Pause: stop.ID})
			write(us, "event", false, assistantwire.RoomEventBody{What: assistantwire.RoomStopped})
		}
		for range size {
			stale = append(stale, call())
		}
	}
	for _, l := range stale {
		answer(l)
	}
	answer(released)
	if err := st.Admit(ctx, room, "chat", input.Seq, "", input.ID); err != nil {
		t.Fatal(err)
	}
	// The intermediate release already allowed consecutive calls. A busy
	// caller may have a completed return from that release at upgrade.
	at = time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)
	current := call()
	answer(current)
	upgrade()

	var got []int64
	finished := 0
	start := func() *Domain {
		return New(Dependencies{
			Store: func() Store { return st },
			Spawn: func(f func()) { f() },
			Logf:  t.Errorf,
			Finish: func(_ context.Context, _, _, line, _ string, _, _ bool) error {
				if line == input.ID {
					finished++
				}
				return nil
			},
			Tell: func(_ context.Context, turn Turn) (string, error) {
				if !turn.Returned || turn.Session != "chat" || len(turn.Lines) != 1 {
					t.Fatalf("unexpected turn: %+v", turn)
				}
				got = append(got, turn.Call.Seq)
				return turn.Session, nil
			},
		})
	}
	manager := start()
	manager.Tick(ctx)
	for range len(stale) + 2 {
		manager.Free("chat")
	}
	t.Logf("upgrade returned calls %v, want released %d and current %d", got, released.Seq, current.Seq)
	if !slices.Equal(got, []int64{released.Seq, current.Seq}) || finished != 1 {
		t.Errorf("unexpected returns or pending completions: %d returns, %d completions", len(got), finished)
	}

	// The final answer can arrive after the upgrade. Fresh calls in the same
	// burst must keep working across another restart without a human reset.
	got = nil
	answer(late)
	want := []int64{late.Seq}
	for range 5 {
		l := call()
		answer(l)
		want = append(want, l.Seq)
	}
	manager = start()
	manager.Tick(ctx)
	for range len(want) {
		manager.Free("chat")
	}
	start().Tick(ctx)
	r, _, err := st.Room(ctx, room)
	if err != nil || !slices.Equal(got, want) || r.Heard != input.Seq || r.Pending != "" {
		t.Fatalf("got %v, want %v, heard=%d pending=%q err=%v", got, want, r.Heard, r.Pending, err)
	}
}

// The member receives the host's numbering, answers and a continuation in
// separate frames. The host recognized a name the member did not.
func TestLegacyReturnsFollowHostAcknowledgements(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, upgrade := upgradeRoom(t, them)
	const room = "room"
	at := time.Unix(100, 0)
	ask := func(id string) roomstore.Line {
		l := saidLine(id, room, us, assistantwire.RoomSaidBody{Text: "@Red check"})
		l.Assistant, l.At = true, at
		if _, _, err := st.Write(ctx, l, false); err != nil {
			t.Fatal(err)
		}
		return l
	}
	answer := func(call roomstore.Line) roomstore.Line {
		l := saidLine("reply-"+call.ID, room, them, assistantwire.RoomSaidBody{Text: "done", Answers: call.ID})
		l.Assistant, l.At = true, at
		return l
	}
	var seq int64
	follow := func(lines ...roomstore.Line) {
		t.Helper()
		for i := range lines {
			seq++
			lines[i].Seq = seq
		}
		if _, err := st.Follow(ctx, room, us, lines); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want string) {
		t.Helper()
		talk, err := st.Talk(ctx, room, 0)
		if err != nil {
			t.Fatal(err)
		}
		turn, heard := classify(talk).nextTurn(nil, roomstore.Room{}, us)
		if turn.Call.ID != want || turn.Returned != (want != "") {
			t.Fatalf("after %d got %q, want %q", seq, turn.Call.ID, want)
		}
		if want != "" {
			if err := st.Admit(ctx, room, "chat", heard, want, ""); err != nil {
				t.Fatal(err)
			}
		}
	}

	stop := roomstore.Line{ID: "stop", Side: them, Kind: "event", Body: json.RawMessage(`{"what":"stopped"}`), At: at}
	one, two, three := ask("one"), ask("two"), ask("three")
	four, five, six, seven := ask("four"), ask("five"), ask("six"), ask("seven")
	follow(one, two, stop, three, four, answer(three), answer(four))
	upgrade()
	check(three.ID)
	check("")
	// The pre-upgrade requests are still unnumbered locally at migration.
	follow(five, six, seven, answer(seven))
	check("")
	follow(roomstore.Line{ID: "resume", Side: them, Kind: "continue", Body: json.RawMessage(`{"pause":"stop"}`), At: at})
	check(four.ID)
	check("") // Continue releases four, five and six only.
}
