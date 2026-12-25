package assistant

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/schedule"
)

// The facts setting of a routine (schedule.go): on for the default routines of a new hub, turned on for a hub set up before
// only where the routine still holds a default prompt.

// A routine an owner edited keeps its facts off, even when it started from the old default: only a morning or evening routine
// that still holds an earlier default prompt, byte for byte, gets the current one with its facts on.

// A hub set up before, whose morning and evening routines still hold a default prompt, gets the current one and facts on, in
// the stored list too; a routine that holds another task's text under another id is not touched.

// A new hub starts with facts on for both routines.

// An app that does not know the setting leaves it out of a change and the task keeps it; one that sends it sets it.
func TestEditingATaskKeepsOrSetsItsFacts(t *testing.T) {
	h := newStorelessService(t, newFakeHub().withMachine())
	setTasks(h, schedule.Task{ID: "morning", Title: "早报", Prompt: "p", Repeat: schedule.RepeatDaily, Time: "09:00", Enabled: true, Facts: true})
	put := func(body string) {
		t.Helper()
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("PUT", "/api/v1/assistant/tasks/morning", strings.NewReader(body)))
		if rec.Code != 200 {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
	}
	put(`{"title":"早报","prompt":"p","repeat":"daily","time":"09:30","enabled":true}`)
	if got, _ := taskByID(h, "morning"); !got.Facts || got.Time != "09:30" {
		t.Fatalf("a change without the setting lost it: %+v", got)
	}
	put(`{"title":"早报","prompt":"p","repeat":"daily","time":"09:30","enabled":true,"facts":false}`)
	if got, _ := taskByID(h, "morning"); got.Facts {
		t.Fatalf("facts did not go off: %+v", got)
	}
	put(`{"title":"早报","prompt":"p","repeat":"daily","time":"09:30","enabled":true,"facts":true}`)
	if got, _ := taskByID(h, "morning"); !got.Facts {
		t.Fatalf("facts did not go on: %+v", got)
	}
}

func TestNewHubRoutinesHaveFactsOn(t *testing.T) {
	h := newServiceOn(t, newFakeHub(), &flakyScheduleStore{data: map[string][]byte{}})
	for _, id := range []string{"morning", "evening"} {
		if got, ok := taskByID(h, id); !ok || !got.Facts {
			t.Fatalf("%s: %+v", id, got)
		}
	}
}

func TestScheduleLoadsAndPersistsUpgradedRoutineFacts(t *testing.T) {
	formerM := schedule.FormerMorningRoutines()
	store := &flakyScheduleStore{data: map[string][]byte{}}
	if err := store.PutSetting(context.Background(), schedule.TasksKey, []schedule.Task{{ID: "morning", Title: "早报", Repeat: schedule.RepeatDaily, Time: "09:00",
		Enabled: true, Prompt: formerM[len(formerM)-1]}}); err != nil {
		t.Fatal(err)
	}
	h := newServiceOn(t, newFakeHub(), store)
	if got, _ := taskByID(h, "morning"); !got.Facts {
		t.Fatalf("loaded: facts off on a default routine: %+v", got)
	}
	var saved []schedule.Task
	if _, err := store.Setting(context.Background(), schedule.TasksKey, &saved); err != nil || len(saved) != 1 || !saved[0].Facts {
		t.Fatalf("saved: %+v %v", saved, err)
	}
}
