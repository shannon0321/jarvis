package continuity

import (
	"context"
	"testing"
	"time"
)

func TestALostContextIsForgottenByEveryStoreAndACompactionCountsOnce(t *testing.T) {
	t.Parallel()
	var board, notes []Reader
	m := NewMemory(func(_ context.Context, r Reader) { board = append(board, r) }, func(_ context.Context, r Reader) { notes = append(notes, r) })
	agent, other := Reader{"box", "agent"}, Reader{"desk", "agent"}
	began := time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)
	for _, step := range []struct {
		what string
		do   func()
		want int
	}{
		{"a lost context", func() { m.Lost(t.Context(), agent) }, 1},
		{"nobody", func() { m.Lost(t.Context(), Reader{Machine: "box"}) }, 1},
		{"a compaction", func() { m.Compacting(t.Context(), agent, began) }, 2},
		{"the same compaction in the next listing", func() { m.Compacting(t.Context(), agent, began.In(time.Local)) }, 2},
		{"another computer's session of that name", func() { m.Compacting(t.Context(), other, began) }, 3},
		{"the next compaction", func() { m.Compacting(t.Context(), agent, began.Add(time.Hour)) }, 4},
	} {
		if step.do(); len(board) != step.want || len(notes) != step.want {
			t.Fatalf("after %s: %d and %d stores forgot, want %d", step.what, len(board), len(notes), step.want)
		}
	}
	if board[2] != other {
		t.Fatalf("forgot %+v", board)
	}
}
