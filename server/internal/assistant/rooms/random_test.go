package rooms_test

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/rooms"
	"github.com/shannon0321/jarvis/server/internal/assistant/rooms/roomstest"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

// Whatever order lines are written, held, taken back and let go in, and whatever calls and answers get lost or come
// twice and whichever side restarts, both sides end with the same numbered lines, once each, in the same order.
func TestBothSidesEndTheSame(t *testing.T) {
	t.Parallel()
	for seed := range uint64(4) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) { randomDay(t, seed) })
	}
}

func randomDay(t *testing.T, seed uint64) {
	t.Parallel()
	rng := rand.New(rand.NewPCG(seed, 7))
	n := roomstest.New(t)
	alice, bob := n.Side("Alice", "Friday"), n.Side("Bob", "Kira")
	for _, s := range []*roomstest.Side{alice, bob} {
		s.Configure = func(d *rooms.Dependencies) {
			d.Judge = func(_ context.Context, draft rooms.Draft) rooms.Slip {
				if len(draft.Text)%5 == 0 {
					return rooms.Private
				}
				return rooms.Fine
			}
		}
		s.Start()
	}
	room := n.Connect(alice, bob)
	ctx := context.Background()
	for _, s := range []*roomstest.Side{alice, bob} {
		s.Tell = func(turn rooms.Turn) (string, error) {
			if len(turn.Lines) > 0 && rng.IntN(3) == 0 {
				if _, err := s.Domain.Send(ctx, rooms.Say{Room: room, Text: "An answer from " + s.Name}); err != nil {
					t.Fatal(err)
				}
			}
			return "session-" + s.Name, nil
		}
	}
	var last string // the member's last request, to come again
	n.Tamper = func(answer bool, s *assistantwire.RoomSync) {
		if !answer && s.Key != "" {
			raw, _ := json.Marshal(s)
			last = string(raw)
		}
	}
	side := func() *roomstest.Side { return []*roomstest.Side{alice, bob}[rng.IntN(2)] }
	var trail []string
	note := func(format string, args ...any) { trail = append(trail, fmt.Sprintf(format, args...)) }
	for step := range 60 {
		s := side()
		switch op := rng.IntN(14); op {
		case 0:
			note("%s says", s.Name)
			s.Say(room, fmt.Sprintf("line %d%s", step, []string{"", "x", "xx", "xxx", "xxxx"}[rng.IntN(5)]))
		case 1:
			note("%s sends", s.Name)
			if _, err := s.Domain.Send(ctx, rooms.Say{Room: room, Text: fmt.Sprintf("assistant %d", step), ShowFirst: rng.IntN(5) == 0}); err != nil {
				t.Fatal(err)
			}
		case 2:
			note("%s cards", s.Name)
			state := []string{"working", "waiting", "done", "blocked", "gone"}[rng.IntN(5)]
			if err := s.Domain.Task(ctx, rooms.Card{Room: room, Todo: fmt.Sprintf("todo_%d", rng.IntN(3)), Title: "Check", State: state}); err != nil {
				t.Fatal(err)
			}
		case 3:
			note("time passes")
			n.Advance(time.Duration(rng.IntN(7)) * time.Second)
		case 4, 5, 6:
			note("exchange")
			bob.Exchange(room)
		case 7:
			note("exchange, request lost")
			n.Lose = func() (bool, bool) { return true, false }
			bob.Exchange(room)
			n.Lose = nil
		case 8:
			note("exchange, answer lost")
			n.Lose = func() (bool, bool) { return false, true }
			bob.Exchange(room)
			n.Lose = nil
		case 9:
			note("the last request again")
			if last != "" {
				alice.Call(room, last)
			}
		case 10:
			note("%s restarts", s.Name)
			s.Start()
		case 11, 12:
			var waiting []assistantwire.RoomLineView
			for _, l := range s.Lines(room) {
				if l.Seq == 0 && l.Kind == "said" {
					waiting = append(waiting, l)
				}
			}
			if len(waiting) == 0 {
				continue
			}
			l := waiting[rng.IntN(len(waiting))]
			do := []string{"take_back", "send"}[op-11]
			note("%s: %s of a line %q", s.Name, do, l.Held)
			status, code, raw := s.Route(http.MethodPost, "/api/v1/rooms/"+room+"/lines/"+l.ID, assistantwire.RoomLineDo{Do: do})
			if status != http.StatusOK && code != "room_line_secret" {
				t.Fatalf("%s %s: %d %s", do, l.Held, status, raw)
			}
		case 13:
			note("%s is at work", s.Name)
			s.Domain.Doing("session-"+s.Name, []string{"", "thinking", "checking"}[rng.IntN(3)])
		}
	}
	for _, s := range []*roomstest.Side{alice, bob} {
		s.Tell = nil
	}
	n.Advance(time.Minute)
	for range 10 {
		n.Advance(time.Second)
		exchange(t, bob, room)
	}
	numbered := func(s *roomstest.Side) []string {
		lines, err := s.Store.After(ctx, room, 0, 10000)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for i, l := range lines {
			if l.Seq != int64(i+1) {
				t.Fatalf("%s has a gap at %d: %d\n%v", s.Name, i+1, l.Seq, trail)
			}
			out = append(out, fmt.Sprintf("%d %s %s %s %v %s", l.Seq, l.ID, l.Kind, l.Side, l.Assistant, l.Body))
		}
		return out
	}
	a, b := numbered(alice), numbered(bob)
	if !slices.Equal(a, b) {
		i := 0
		for i < min(len(a), len(b)) && a[i] == b[i] {
			i++
		}
		t.Fatalf("they differ from line %d:\nAlice %q\nBob   %q\n%v", i+1, a[i:min(len(a), i+3)], b[i:min(len(b), i+3)], trail)
	}
	for _, s := range []*roomstest.Side{alice, bob} {
		me := row(t, s, room).Me
		if unsent, err := s.Store.Unsent(ctx, room, me, 100); err != nil || len(unsent) != 0 {
			t.Fatalf("%s still has %d to send: %v\n%v", s.Name, len(unsent), err, trail)
		}
	}
	if len(a) < 4 {
		t.Fatalf("a quiet day: %d lines, %v", len(a), trail)
	}
}
