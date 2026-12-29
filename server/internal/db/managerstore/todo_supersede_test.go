package managerstore

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

// supersedeFixture is an open to-do with a working agent, and its successor on a brief of its own.
func supersedeFixture(t *testing.T, linkSuccessor bool) (*Store, context.Context, time.Time) {
	t.Helper()
	d, ctx := open(t), context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	for _, id := range []string{"todo_old", "todo_new"} {
		if err := d.CreateTodo(ctx, TodoRow{ID: id, Title: id, CreatedAt: now, UpdatedAt: now, Origin: "main"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.LinkTodoAgent(ctx, "todo_old", "box", "w1", "Worker", "/work", "claude", "", now); err != nil {
		t.Fatal(err)
	}
	if _, err := d.CreateTaskBrief(ctx, TaskBriefRow{ID: "brief_new", Brief: json.RawMessage(`{"goal":"replace it"}`), CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if linkSuccessor {
		if _, err := d.LinkTaskBriefTodo(ctx, TaskBriefTodoRow{TodoID: "todo_new", BriefID: "brief_new", LinkedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	return d, ctx, now
}

func TestSupersedingClosesReleasesAndLinksInOneWrite(t *testing.T) {
	d, ctx, now := supersedeFixture(t, true)
	at := now.Add(time.Minute)
	row, _, err := d.CloseTodo(ctx, "todo_old", Close{By: DoneBySuperseded, Successor: "todo_new"}, at)
	if err != nil || row.DoneBy != DoneBySuperseded || row.DoneAt == nil || !row.DoneAt.Equal(at) {
		t.Fatalf("supersede: row=%+v err=%v", row, err)
	}
	agents, err := d.ListAllTodoAgents(ctx)
	if err != nil || len(agents) != 1 || agents[0].ReleasedAt == nil || !agents[0].ReleasedAt.Equal(at) {
		t.Fatalf("its agent is not released: %+v, %v", agents, err)
	}
	_, links, err := d.ListTaskBriefs(ctx)
	if err != nil || len(links) != 1 || links[0].TodoID != "todo_new" || links[0].Continues != "todo_old" {
		t.Fatalf("the successor is not linked: %+v, %v", links, err)
	}
	if _, _, err := d.CloseTodo(ctx, "todo_old", Close{By: DoneBySuperseded, Successor: "todo_new"}, at); !errors.Is(err, ErrSupersedeRefused) {
		t.Fatalf("a closed to-do is superseded again: %v", err)
	}
	if _, _, err := d.CloseTodo(ctx, "todo_gone", Close{By: DoneBySuperseded, Successor: "todo_new"}, at); !errors.Is(err, ErrTodoNotFound) {
		t.Fatalf("missing to-do: %v", err)
	}
}

// A successor that cannot carry the link fails the write in its middle: the to-do stays open and its agent linked.
func TestAFailedSupersedeLeavesNothingHalfDone(t *testing.T) {
	d, ctx, now := supersedeFixture(t, false)
	if _, _, err := d.CloseTodo(ctx, "todo_old", Close{By: DoneBySuperseded, Successor: "todo_new"}, now.Add(time.Minute)); !errors.Is(err, ErrSupersedeRefused) {
		t.Fatalf("supersede without a successor link: %v", err)
	}
	old, err := d.GetTodo(ctx, "todo_old")
	if err != nil || old.DoneAt != nil || old.DoneBy != "" {
		t.Fatalf("the to-do was closed by a write that failed: %+v, %v", old, err)
	}
	agents, err := d.ListAllTodoAgents(ctx)
	if err != nil || len(agents) != 1 || agents[0].ReleasedAt != nil {
		t.Fatalf("its agent was released by a write that failed: %+v, %v", agents, err)
	}
}

func TestAConcernIsNeverSuperseded(t *testing.T) {
	d, ctx, now := supersedeFixture(t, true)
	if err := d.CreateTodo(ctx, TodoRow{ID: "todo_concern", Title: "Why is it slow?", CreatedAt: now, UpdatedAt: now, Kind: KindConcern}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := d.CloseTodo(ctx, "todo_concern", Close{By: DoneBySuperseded, Successor: "todo_new"}, now); !errors.Is(err, ErrSupersedeRefused) {
		t.Fatalf("a concern was superseded: %v", err)
	}
}
