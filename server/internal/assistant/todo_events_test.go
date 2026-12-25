package assistant

import (
	"testing"
	"testing/synctest"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

type todoEventHub struct {
	*fakeHub
	changed []assistantwire.TodoChangedEvent
}

func (f *todoEventHub) TodoEvent(event string, params any) error {
	if event == assistantwire.EventTodoChanged {
		f.changed = append(f.changed, params.(assistantwire.TodoChangedEvent))
	}
	return nil
}

func TestTodoEventsPublishThroughManager(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hub := &todoEventHub{fakeHub: newFakeHub().withMachine()}
		s := New(Options{Hub: hub, Logf: testLogf(t)})
		e := &todoEnv{t: t, s: s, f: hub.fakeHub}
		todo := e.create("Example")
		s.tevents.Flush()
		synctest.Wait()
		if len(hub.changed) != 1 || hub.changed[0].ID != todo.ID || hub.changed[0].Title != "Example" || hub.changed[0].What != assistantwire.TodoCreated {
			t.Fatalf("extension received %+v for %s", hub.changed, todo.ID)
		}
	})
}
