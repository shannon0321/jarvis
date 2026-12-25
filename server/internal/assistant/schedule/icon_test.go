package schedule

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// followupConfiguration lets schedule_followup create a task in an Assistant conversation on Main chat's model.
type followupConfiguration struct{ updateConfiguration }

func (*followupConfiguration) ResolveAgentTarget(context.Context, json.RawMessage, bool) (*assistantwire.AgentTarget, bool, error) {
	return nil, false, nil
}
func (*followupConfiguration) SetTaskModel(context.Context, string, *string, *string, *string) error {
	return nil
}

func TestScheduleToolsSetTheTaskIcon(t *testing.T) {
	t.Parallel()
	f := newUpdateFixture(t)
	f.deps.Configuration = &followupConfiguration{}
	f.deps.NewID = func(int) string { return "ab12" }
	if _, err := f.ToolScheduleFollowup(t.Context(), "server", "conv-main", json.RawMessage(`{"every":"30m","prompt":"Check the build queue","title":"Queue patrol","icon":"search"}`)); err != nil {
		t.Fatal(err)
	}
	if got := f.task(t, "fu_ab12"); got.Icon != "search" {
		t.Fatalf("created %+v, want the search icon", got)
	}
	if _, err := f.ToolScheduleFollowup(t.Context(), "server", "conv-main", json.RawMessage(`{"at":"1h","prompt":"Ping","icon":"star"}`)); err == nil || !strings.Contains(err.Error(), `icon "star"`) {
		t.Fatalf("an unknown icon: %v", err)
	}

	out, err := f.update(t, `{"id":"fu_ab12","icon":"todo"}`)
	if err != nil {
		t.Fatal(err)
	}
	if got := f.task(t, "fu_ab12"); got.Icon != "todo" || got.Title != "Queue patrol" || got.EveryMinutes != 30 {
		t.Fatalf("updated %+v", got)
	}
	if !strings.Contains(out, "icon: search → todo") {
		t.Fatalf("the icon change is not reported:\n%s", out)
	}
	if _, err := f.update(t, `{"id":"fu_ab12","icon":""}`); err == nil || !strings.Contains(err.Error(), `icon ""`) {
		t.Fatalf("an empty icon: %v", err)
	}
	if _, err := f.update(t, `{"id":"fu_ab12","title":"Build queue patrol"}`); err != nil {
		t.Fatal(err)
	}
	if got := f.task(t, "fu_ab12"); got.Icon != "todo" {
		t.Fatalf("an update without icon changed it: %+v", got)
	}
}

func TestIconInKeepsAnAbsentIconAndRefusesUnknownOnes(t *testing.T) {
	t.Parallel()
	if icon, has, err := iconIn(map[string]json.RawMessage{"title": json.RawMessage(`"Weekly report"`)}); icon != "" || has || err != nil {
		t.Fatalf("absent: %q %v %v", icon, has, err)
	}
	if icon, has, err := iconIn(map[string]json.RawMessage{"icon": json.RawMessage(`"read"`)}); icon != "read" || !has || err != nil {
		t.Fatalf("read: %q %v %v", icon, has, err)
	}
	for _, raw := range []string{`null`, `""`, `"star"`, `7`} {
		if _, has, err := iconIn(map[string]json.RawMessage{"icon": json.RawMessage(raw)}); !has || !isMessage(err, "assistant-schedule.invalid_icon") {
			t.Errorf("%s: has %v, %v", raw, has, err)
		}
	}
}

func TestDefaultRoutinesCarryTheirIcons(t *testing.T) {
	t.Parallel()
	tasks := tasksFrom(DefaultRoutines(i18n.En), nil)
	if len(tasks) != 2 || tasks[0].Icon != "sun" || tasks[1].Icon != "moon" {
		t.Fatalf("defaults %+v", tasks)
	}
	saved := []Task{{ID: "morning", Title: "Morning brief"}, {ID: "evening", Icon: "read"}, {ID: "task_cd34", Title: "Morning standup"}}
	if !markDefaultRoutines(saved) || saved[0].Icon != "sun" || saved[1].Icon != "read" || saved[2].Icon != "" {
		t.Fatalf("marked %+v: only a default routine without an icon gets its own, by id", saved)
	}
	if markDefaultRoutines(saved) {
		t.Fatal("marked twice")
	}
}
