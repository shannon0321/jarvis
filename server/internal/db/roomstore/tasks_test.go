package roomstore

import (
	"errors"
	"testing"

	w "github.com/shannon0321/jarvis/server/internal/assistantwire"
)

func TestSharedRoomLocalSchema(t *testing.T) {
	d, _, ctx := open(t)
	var count int
	if err := d.QueryRow(ctx, `SELECT count(*) FROM sqlite_schema WHERE name IN ('room_task_steps','room_lines_task')`).Scan(&count); err != nil || count != 2 {
		t.Fatalf("task table and index: %d/2, %v", count, err)
	}
}

func TestSharedRoomBindAndWithdrawalRollback(t *testing.T) {
	d, s, ctx := open(t)
	create := func(id string) {
		if _, _, err := s.Write(ctx, Line{Room: roomA, Kind: "room_task", Side: host, ID: id, Assistant: true, At: t0, Body: []byte(`{"op":"create","room_task_id":"` + id + `"}`)}, true); err != nil {
			t.Fatal(err)
		}
	}
	create("one")
	create("two")
	rev := room(t, s, ctx, roomA).Rev
	if err := s.BindSteps(ctx, roomA, "one", rev, []Binding{{"todo", "step"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.BindSteps(ctx, roomA, "two", rev, []Binding{{"another", "s2"}, {"todo", "s3"}}); !errors.Is(err, ErrBinding) {
		t.Fatalf("double binding: %v", err)
	}
	if steps, err := s.LocalSteps(ctx, roomA); err != nil || len(steps) != 1 || steps["step"] != "todo" {
		t.Fatal(steps, err)
	}
	publish := func(id, state string) error {
		l := Line{Room: roomA, Kind: "task", Todo: "todo", Side: host, ID: id, Assistant: true, At: t0, Body: []byte(`{"card":"unused","title":"Check","state":"` + state + `"}`)}
		_, _, err := s.WriteCard(ctx, l, true, true, func(a w.RoomTaskAction, lines []Line) error { return nil })
		return err
	}
	if err := publish("first", "working"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(ctx, `CREATE TRIGGER refuse BEFORE DELETE ON room_task_steps BEGIN SELECT RAISE(ABORT,'refused'); END`); err != nil {
		t.Fatal(err)
	}
	if err := publish("withdraw", "gone"); err == nil {
		t.Fatal("failed withdrawal accepted")
	}
	if _, ok, err := s.Line(ctx, "withdraw"); err != nil || ok {
		t.Fatal("partial withdrawal", err)
	}
	var version int
	if err := d.QueryRow(ctx, `SELECT version FROM room_task_steps WHERE todo_id='todo'`).Scan(&version); err != nil || version != 1 {
		t.Fatal(version, err)
	}
	if _, err := d.Exec(ctx, `DROP TRIGGER refuse`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Close(ctx, roomA, host, t0); err != nil {
		t.Fatal(err)
	}
	if err := publish("late", "done"); !errors.Is(err, ErrRoomClosed) {
		t.Fatal(err)
	}
	if err := s.Remove(ctx, roomA, t0); err != nil {
		t.Fatal(err)
	}
	if steps, err := s.LocalSteps(ctx, roomA); err != nil || len(steps) != 0 {
		t.Fatal(steps, err)
	}
}

func TestSharedRoomCloseFencesAllNumbering(t *testing.T) {
	_, s, ctx := open(t)
	l := said("reply", roomA, host, "Yes", t0)
	l.Body = []byte(`{"text":"Yes","room_task_id":"one"}`)
	l.Held = w.RoomHeldFiveSeconds
	if _, _, err := s.Write(ctx, l, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Close(ctx, roomA, member, t0); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.Release(ctx, l.ID, true, l.Held); err != nil || ok {
		t.Fatal(ok, err)
	}
	if _, ok, err := s.Write(ctx, Line{ID: "late", Room: roomA, Kind: "said", Side: host, Body: l.Body, At: t0}, true); !errors.Is(err, ErrRoomClosed) || ok {
		t.Fatal(ok, err)
	}
	if ok, err := s.Depart(ctx, member, Line{Room: roomA, Side: host, Kind: "event", ID: "left", At: t0}); err != nil || ok {
		t.Fatal(ok, err)
	}
	if last, err := s.Last(ctx, roomA); err != nil || last != 0 {
		t.Fatal(last, err)
	}
}

func TestSharedRoomReservationsRejectLegacyCards(t *testing.T) {
	_, s, ctx := open(t)
	anchor := Line{Room: roomA, ID: "one", Kind: "room_task", Side: host, Assistant: true, At: t0, Body: []byte(`{"op":"create","room_task_id":"one"}`)}
	if _, _, err := s.Write(ctx, anchor, true); err != nil {
		t.Fatal(err)
	}
	legacy := Line{Room: roomA, ID: "legacy", Kind: "task", Todo: "used", Side: host, Assistant: true, At: t0, Body: []byte(`{"card":"legacy","title":"Check","state":"working"}`)}
	if _, _, err := s.WriteCard(ctx, legacy, true, true, nil); err != nil {
		t.Fatal(err)
	}
	rev := room(t, s, ctx, roomA).Rev
	if err := s.BindSteps(ctx, roomA, "one", rev, []Binding{{"fresh", "step1"}, {"used", "step2"}}); !errors.Is(err, ErrBinding) {
		t.Fatalf("legacy card admitted: %v", err)
	}
	if steps, err := s.LocalSteps(ctx, roomA); err != nil || len(steps) != 0 {
		t.Fatal(steps, err)
	}
}
