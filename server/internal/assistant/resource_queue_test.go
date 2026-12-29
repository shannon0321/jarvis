package assistant

import (
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	rq "github.com/shannon0321/jarvis/server/internal/resourcequeue"
)

func TestResourceQueueKeepsOrderingAndFencesAfterReopen(t *testing.T) {
	ctx, path := t.Context(), dbtest.Path(t)
	database, err := managerstore.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(database.Close)
	if _, err := database.Exec(ctx, `UPDATE resource_lease_sequence SET value=41 WHERE id=1;
		UPDATE resource_fence_tokens SET value=500 WHERE id=1`); err != nil {
		t.Fatal(err)
	}

	def := rq.Definition{ID: "example-resource", Capacity: 2,
		Mirror: rq.Mirror{Machine: "example-machine", Target: "example-runner"}}
	running := rq.Job{Ticket: "example-running", Project: "example", Commit: strings.Repeat("a", 40), Slot: 1}
	waiting := rq.Job{Ticket: "example-waiting", Project: "example", Commit: strings.Repeat("b", 40)}
	queue := &rq.Queue{Running: []rq.Job{running}, Waiting: []rq.Job{waiting}}
	putMirror := func() {
		t.Helper()
		if err := database.PutSetting(ctx, resourceMirrorKey(def.ID), rq.Snapshot{Queue: queue, ObservedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}

	putMirror()
	service := newServiceOn(t, newFakeHub(), database)
	first, err := service.resourceRows(ctx, def, nil)
	if err != nil || len(first) != 2 || first[0].Seq != 42 || first[0].Token != 501 || first[1].Seq != 43 || first[1].Token != 0 {
		t.Fatalf("first snapshot did not continue the imported sequence values: %+v, %v", first, err)
	}

	waiting.Slot = 2
	queue.Running, queue.Waiting = append(queue.Running, waiting), nil
	putMirror()
	reopened, err := managerstore.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(reopened.Close)
	after, err := newServiceOn(t, newFakeHub(), reopened).resourceRows(ctx, def, nil)
	if err != nil || len(after) != 2 || after[0].ID != first[0].ID || after[0].Token != 501 ||
		after[1].ID != first[1].ID || after[1].Seq != 43 || after[1].Token != 502 {
		t.Fatalf("reopened snapshot changed identities, order or fencing: %+v, %v", after, err)
	}
}
