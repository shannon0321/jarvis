package assistant

import "testing"

// Seen to-dos (todo_seen.go, #5707): Got it marks a to-do seen without counting as activity, Undo takes the mark off,
// the apps read it in the list and are told it changed; a seen to-do leaves Just finished.

func TestTodoSeenSurvivesRestart(t *testing.T) {
	database := todoTestDB(t)
	e := newTodoEnv(t, database)
	id := e.create("发版").ID
	e.must("PUT", "/api/v1/todos/"+id+"/seen", "")
	again := &todoEnv{t: t, s: newServiceOn(t, e.f, database), f: e.f}
	if got := again.get(id); got == nil || got.SeenAt == nil {
		t.Fatalf("after a restart: %+v", got)
	}
}
