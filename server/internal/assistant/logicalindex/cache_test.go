package logicalindex

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/conversationlog"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

type load func(context.Context) ([]managerstore.LogicalConversation, error)

func (l load) LogicalConversations(ctx context.Context) ([]managerstore.LogicalConversation, error) {
	return l(ctx)
}

func TestInvalidationDuringReadCannotPublishTheOldGeneration(t *testing.T) {
	t.Parallel()
	var c Cache
	entered, release := make(chan struct{}), make(chan struct{})
	var reads atomic.Int32
	now := func() time.Time { return time.Unix(100, 0) }
	st := load(func(context.Context) ([]managerstore.LogicalConversation, error) {
		n := reads.Add(1)
		if n == 1 {
			close(entered)
			<-release
		}
		return []managerstore.LogicalConversation{{MachineID: "a", SessionID: "s", Epoch: int64(n)}}, nil
	})
	read := func() int64 {
		_, index, err := c.Read(t.Context(), st, now)
		if err != nil {
			t.Error(err)
			return 0
		}
		return index[[2]string{"a", "s"}].Epoch
	}
	result := make(chan int64, 1)
	go func() { result <- read() }()
	<-entered
	c.Invalidate()
	latest := read()
	close(release)
	if old := <-result; latest != 2 || old != 2 || read() != 2 || reads.Load() != 2 {
		t.Fatalf("old=%d latest=%d reads=%d", old, latest, reads.Load())
	}
	gen := c.Generation()
	c.Invalidate()
	if got := c.Generation(); got != gen+1 {
		t.Fatalf("generation = %d, want %d", got, gen+1)
	}
}

func TestIndexSnapshotResolvesDirectKeysFirstAndExpires(t *testing.T) {
	t.Parallel()
	var c Cache
	now := time.Unix(200, 0)
	calls := 0
	st := load(func(context.Context) ([]managerstore.LogicalConversation, error) {
		calls++
		return []managerstore.LogicalConversation{{MachineID: "a", SessionID: "s"}, {MachineID: "b", SessionID: "s", Segments: []conversationlog.Segment{{MachineID: "a", SessionID: "s"}, {MachineID: "c", SessionID: "s"}}}}, nil
	})
	for range 2 {
		rows, index, err := c.Read(t.Context(), st, func() time.Time { return now })
		if err != nil || index[[2]string{"a", "s"}] != &rows[0] || index[[2]string{"c", "s"}] != &rows[1] {
			t.Fatal("identity mismatch", err)
		}
		now = now.Add(time.Second)
	}
	if calls != 2 {
		t.Fatal(calls)
	}
}
