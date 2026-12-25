package projection

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The shared entries cases that pin whose move a to-do is (spec/fixtures/entries, expected.next_actor): the projection
// answers each from the same wire input the web reads, and the view each case hands the web says the same.

type entriesCase struct {
	Name  string `json:"name"`
	Input struct {
		Now          time.Time           `json:"now"`
		Todos        []json.RawMessage   `json:"todos"`
		Sessions     []proto.Session     `json:"sessions"`
		Interactions []proto.Interaction `json:"interactions"`
	} `json:"input"`
	Expected struct {
		NextActor map[string]string `json:"next_actor"`
	} `json:"expected"`
}

// sentView is what a case's to-do carries of its view for the web.
type sentView struct {
	Section   string `json:"section"`
	Reason    string `json:"reason"`
	NextActor string `json:"next_actor"`
}

func TestProjectionAnswersTheEntriesNextActors(t *testing.T) {
	t.Parallel()
	pinned := 0
	data, err := os.ReadFile(fixtures + "entries/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Cases []entriesCase `json:"cases"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	for _, c := range doc.Cases {
		if c.Expected.NextActor == nil {
			continue
		}
		pinned++
		t.Run(c.Name, func(t *testing.T) {
			t.Parallel()
			list := make([]Facts, len(c.Input.Todos))
			sent := make([]*sentView, len(c.Input.Todos))
			for i, raw := range c.Input.Todos {
				list[i] = decodeFacts(t, raw, c.Input.Sessions, nil)
				list[i].Interactions = c.Input.Interactions
				list[i].SupervisorGone = supervisorGoneIn(list[i], c.Input.Sessions)
				var row struct {
					View *sentView `json:"view"`
				}
				if err := json.Unmarshal(raw, &row); err != nil {
					t.Fatal(err)
				}
				sent[i] = row.View
			}
			views := Views(list, c.Input.Now)
			for i, f := range list {
				want, pinnedHere := c.Expected.NextActor[f.ID]
				if pinnedHere && views[i].NextActor != want {
					t.Errorf("%s: next actor %q, want %q", f.ID, views[i].NextActor, want)
				}
				if v := sent[i]; v != nil && (v.Section != views[i].Section || v.Reason != views[i].Reason || v.NextActor != views[i].NextActor) {
					t.Errorf("%s: the case hands the web %+v; the projection says section %s, reason %s, next actor %q",
						f.ID, *v, views[i].Section, views[i].Reason, views[i].NextActor)
				}
			}
		})
	}
	if pinned < 4 {
		t.Errorf("only %d entries cases pin a next actor", pinned)
	}
}

// supervisorGoneIn reads f's supervisor Agent over a case's sessions as the stall watch does (supervision.SupervisorAlive,
// which this package may not import): gone unless its computer lists it, not archived, offline or interrupted.
func supervisorGoneIn(f Facts, sessions []proto.Session) bool {
	if f.Supervision == nil || !supervisorAgent(f.Supervision.Supervisor) {
		return false
	}
	machine, sid, _ := strings.Cut(f.Supervision.Supervisor, "/")
	for _, s := range sessions {
		if s.MachineID == machine && s.SessionID == sid {
			return s.Archived || s.Status == proto.StatusOffline || s.Status == proto.StatusInterrupted
		}
	}
	return true
}
