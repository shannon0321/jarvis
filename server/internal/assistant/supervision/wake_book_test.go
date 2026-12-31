package supervision

import (
	"context"
	"errors"
	"maps"
	"testing"
	"time"
)

type wakeStore struct {
	marks map[string]WakeMark
	fail  error
}

func (s *wakeStore) Setting(_ context.Context, _ string, v any) (bool, error) {
	*v.(*map[string]WakeMark) = maps.Clone(s.marks)
	return s.marks != nil, s.fail
}

func (s *wakeStore) PutSetting(_ context.Context, _ string, v any) error {
	if s.fail == nil {
		s.marks = maps.Clone(v.(map[string]WakeMark))
	}
	return s.fail
}

func TestUntargetedWakeSurvivesUpgradeUntilExplicitHandover(t *testing.T) {
	st := &wakeStore{marks: map[string]WakeMark{"parent": {Key: "children:a", Count: 1}}}
	b := &WakeBook{Setting: "wakes", Store: func() WakeStore { return st }, Now: func() time.Time { return time.Unix(1000, 0) }}
	b.Told(t.Context(), Signal{Todo: "parent", Key: "children:a#2", To: "main"})
	m := st.marks["parent"]
	if m.Count != 2 || m.Target != "main" {
		t.Fatalf("ordinary reminder lost its count: %+v", m)
	}
	b.Told(t.Context(), Signal{Todo: "parent", Key: "children:a#handover:next", To: "next"})
	if m := st.marks["parent"]; m.Count != 1 || m.Target != "next" {
		t.Fatalf("handover inherited previous count: %+v", m)
	}
}

func TestWakeMarksPersistAndCount(t *testing.T) {
	t.Parallel()
	now, st := time.Unix(1000, 0), &wakeStore{}
	open := func() *WakeBook {
		return &WakeBook{Setting: "wakes", Now: func() time.Time { return now }, Logf: t.Logf, Store: func() WakeStore { return st }}
	}
	b, ctx := open(), t.Context()
	tell := func(id, key string) { b.Told(ctx, Signal{Todo: id, Key: key, To: "conv"}) }
	tell("p1", "children:a")
	now = now.Add(time.Hour)
	tell("p1", "children:a") // the same wake again: nothing changes
	if m := st.marks["p1"]; m.Count != 1 || !m.At.Equal(time.Unix(1000, 0)) {
		t.Fatalf("told twice: %+v", m)
	}
	tell("p1", "children:a#2")
	tell("p2", "children:x")
	if m, err := b.Of(ctx, "p1"); err != nil || m == nil || m.Count != 2 || m.Key != "children:a#2" || m.Target != "conv" {
		t.Fatalf("second attempt: %+v %v", m, err)
	}
	tell("p1", "children:a,b")
	if m := st.marks["p1"]; m.Count != 1 {
		t.Fatalf("another set counts on: %+v", m)
	}
	if m, err := open().Of(ctx, "p2"); err != nil || m == nil || m.Key != "children:x" {
		t.Fatalf("after a restart: %+v %v", m, err)
	}
	st.fail = errors.New("store down")
	b.Forget(ctx, func(string) bool { return true })
	if m, _ := b.Of(ctx, "p2"); m == nil {
		t.Fatal("a mark the store still has was forgotten")
	}
	if _, err := open().Of(ctx, "p2"); err == nil {
		t.Fatal("an unreadable store reads as never told")
	}
	st.fail = nil
	b.Forget(ctx, func(id string) bool { return id == "p1" })
	if len(st.marks) != 1 {
		t.Fatalf("forgot %+v", st.marks)
	}
}
