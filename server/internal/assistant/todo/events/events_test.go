package events

import (
	"context"
	"fmt"
	"maps"
	"reflect"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

type marks map[string]Mark

func (m marks) Snapshot() map[string]Mark { return maps.Clone(m) }
func (m marks) Mark(id string) (Mark, bool) {
	mark, ok := m[id]
	return mark, ok
}

type recorder struct {
	changes   []assistantwire.TodoChangedEvent
	decisions []assistantwire.TodoDecisionEvent
	block     <-chan struct{}
}

func (r *recorder) PublishChanged(event assistantwire.TodoChangedEvent) error {
	if r.block != nil {
		<-r.block
	}
	r.changes = append(r.changes, event)
	return nil
}

func (r *recorder) PublishDecision(event assistantwire.TodoDecisionEvent) error {
	r.decisions = append(r.decisions, event)
	return nil
}

type alarm struct {
	in   time.Duration
	fire func()
}

func TestDeletionWaitsForItsLastEvidence(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const id = "todo_example"
		source := marks{id: {Title: "Example"}}
		publisher := &recorder{}
		var alarms []alarm
		verdict := Untold
		removed := &Evidence{Conversations: []string{"conversation_example"}}
		d := New(Dependencies{
			Source: source, Publisher: publisher, Context: t.Context,
			Verdicts: func(_ context.Context, ids []string, gone map[string]*Evidence) map[string]Verdict {
				if !reflect.DeepEqual(ids, []string{id}) || !reflect.DeepEqual(gone[id], removed) {
					t.Errorf("visibility of %v used evidence %v", ids, gone[id])
				}
				return map[string]Verdict{id: verdict}
			},
			After: func(in time.Duration, fire func()) { alarms = append(alarms, alarm{in, fire}) }, Log: t.Logf,
		})
		d.Baseline(source.Snapshot())
		d.Remove(id, removed)
		delete(source, id)
		d.Schedule()
		d.Schedule()
		if len(alarms) != 1 || alarms[0].in != settle {
			t.Fatalf("scheduled %v, want one settled change", alarms)
		}
		alarms[0].fire()
		synctest.Wait()
		if len(publisher.changes) != 0 || len(alarms) != 2 || alarms[1].in != firstRetry {
			t.Fatalf("first attempt sent %v and scheduled %v", publisher.changes, alarms)
		}
		verdict = Shown
		alarms[1].fire()
		synctest.Wait()
		want := []assistantwire.TodoChangedEvent{{ID: id, Title: "Example", What: assistantwire.TodoDeleted}}
		if !reflect.DeepEqual(publisher.changes, want) || len(alarms) != 2 {
			t.Fatalf("retry sent %v and scheduled %v", publisher.changes, alarms)
		}
	})
}

func TestPendingDecisionKeepsNewerDecisionsInOrder(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const id = "todo_example"
		publisher := &recorder{}
		ready := false
		var alarms []alarm
		d := New(Dependencies{
			Source: marks{id: {Title: "Example"}, "todo_hidden": {}}, Publisher: publisher, Context: t.Context,
			Verdicts: func(_ context.Context, ids []string, _ map[string]*Evidence) map[string]Verdict {
				if ids[0] == "todo_hidden" {
					return map[string]Verdict{"todo_hidden": Hidden}
				}
				if ready {
					return map[string]Verdict{id: Shown}
				}
				return map[string]Verdict{id: Untold}
			},
			After: func(in time.Duration, fire func()) { alarms = append(alarms, alarm{in, fire}) }, Log: t.Logf,
		})
		d.Decision(id, assistantwire.TodoEventDecision{ID: "first"})
		synctest.Wait()
		ready = true
		d.Decision(id, assistantwire.TodoEventDecision{ID: "second", Source: "thread"})
		d.Decision("todo_hidden", assistantwire.TodoEventDecision{ID: "private"})
		synctest.Wait()
		if len(publisher.decisions) != 0 || len(alarms) != 1 || alarms[0].in != firstRetry {
			t.Fatalf("before retry sent %v and scheduled %v", publisher.decisions, alarms)
		}
		alarms[0].fire()
		synctest.Wait()
		want := []assistantwire.TodoDecisionEvent{
			{ID: id, Title: "Example", Decision: assistantwire.TodoEventDecision{ID: "first"}},
			{ID: id, Title: "Example", Decision: assistantwire.TodoEventDecision{ID: "second", Source: "thread"}},
		}
		if !reflect.DeepEqual(publisher.decisions, want) {
			t.Fatalf("decisions = %v, want %v", publisher.decisions, want)
		}
	})
}

func TestBacklogMergesChangesAndDropsOldest(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		block := make(chan struct{})
		publisher := &recorder{block: block}
		warnings := 0
		d := New(Dependencies{
			Publisher: publisher, Context: t.Context,
			Verdicts: func(context.Context, []string, map[string]*Evidence) map[string]Verdict { return nil },
			Log:      func(string, ...any) { warnings++ },
		})
		released := false
		defer func() {
			if !released {
				close(block)
			}
		}()
		d.enqueue(notice{change: &assistantwire.TodoChangedEvent{ID: "first", What: assistantwire.TodoCreated}})
		synctest.Wait()
		const count = 400
		for i := range count {
			id := fmt.Sprintf("todo_example_%d", i)
			for _, what := range []string{assistantwire.TodoCreated, assistantwire.TodoUpdated, assistantwire.TodoUpdated} {
				d.enqueue(notice{change: &assistantwire.TodoChangedEvent{ID: id, What: what, Done: what == assistantwire.TodoUpdated}})
			}
			if i%2 == 1 {
				d.enqueue(notice{change: &assistantwire.TodoChangedEvent{ID: id, What: assistantwire.TodoDeleted}})
			}
		}
		close(block)
		released = true
		synctest.Wait()
		if got := len(publisher.changes); got != count/2+1 || warnings != 0 {
			t.Fatalf("published %d changes with %d warnings", got, warnings)
		}
		for i, change := range publisher.changes[1:] {
			if change.ID != fmt.Sprintf("todo_example_%d", 2*i) || change.What != assistantwire.TodoCreated || !change.Done {
				t.Errorf("event %d did not retain the latest state: %+v", i, change)
			}
		}
		for batch := range 2 {
			block := make(chan struct{})
			publisher.block = block
			d.enqueue(notice{change: &assistantwire.TodoChangedEvent{ID: "barrier", What: assistantwire.TodoCreated}})
			synctest.Wait()
			for i := range eventLimit + 5 {
				d.enqueue(notice{decision: &assistantwire.TodoDecisionEvent{ID: "todo_example", Decision: assistantwire.TodoEventDecision{
					ID: fmt.Sprintf("decision_%d", i),
				}}})
			}
			close(block)
			synctest.Wait()
			if got := len(publisher.decisions); got != eventLimit || warnings != batch+1 {
				t.Fatalf("batch %d published %d decisions with %d warnings", batch, got, warnings)
			}
			for i, decision := range publisher.decisions {
				if want := fmt.Sprintf("decision_%d", i+5); decision.Decision.ID != want {
					t.Errorf("decision %d = %s, want %s", i, decision.Decision.ID, want)
				}
			}
			publisher.decisions = nil
		}
	})
}

func TestScheduleIsIdleWithoutPublisher(t *testing.T) {
	t.Parallel()
	d := New(Dependencies{After: func(time.Duration, func()) { t.Error("scheduled without a publisher") }})
	d.Baseline(map[string]Mark{})
	d.Schedule()
	d.Decision("todo_example", assistantwire.TodoEventDecision{ID: "decision_example"})
}
