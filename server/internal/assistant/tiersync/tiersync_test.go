package tiersync

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type fakeSessions struct {
	rows    map[string]proto.Session
	applied []string
	fail    string
}

func (f *fakeSessions) Session(_ context.Context, machine, session string) (proto.Session, bool) {
	row, ok := f.rows[machine+"/"+session]
	return row, ok
}

func (f *fakeSessions) ApplyModel(_ context.Context, machine, session, model, effort string) error {
	if session == f.fail {
		return errors.New("agent_busy")
	}
	f.applied = append(f.applied, machine+"/"+session+"="+model+"@"+effort)
	return nil
}

func TestOnlyIdleSessionsOnTheTiersLauncherMoveToItsNewModel(t *testing.T) {
	t.Parallel()
	idle := func(launcher, model string) proto.Session {
		return proto.Session{Status: proto.StatusIdle, Launcher: launcher, Model: model}
	}
	f := &fakeSessions{fail: "s-refused", rows: map[string]proto.Session{
		"desk/s-idle":    idle("gateway", "old"),
		"desk/s-lead":    idle("gateway", "old"),
		"desk/s-busy":    {Status: proto.StatusWorking, Launcher: "gateway", Model: "old"},
		"desk/s-queued":  {Status: proto.StatusIdle, Launcher: "gateway", Model: "old", Queued: []string{"next"}},
		"desk/s-offline": {Status: proto.StatusOffline, Launcher: "gateway", Model: "old"},
		"desk/s-other":   idle("native", "old"),
		"desk/s-done":    {Status: proto.StatusIdle, Launcher: "gateway", Model: "new", Effort: "high"},
		"desk/s-refused": idle("gateway", "old"),
	}}
	var bindings []Binding
	for _, s := range []string{"s-idle", "s-busy", "s-queued", "s-offline", "s-missing", "s-other", "s-done", "s-refused"} {
		bindings = append(bindings, Binding{TodoID: "todo_1", Role: RoleWorker, Machine: "desk", Session: s, Tier: "work"})
	}
	bindings = append(bindings, Binding{TodoID: "todo_1", Role: RoleSupervisor, Machine: "desk", Session: "s-lead", Tier: "work"},
		Binding{TodoID: "todo_2", Role: RoleWorker, Machine: "desk", Session: "s-idle", Tier: "simple"})
	r := New(Dependencies{Sessions: f}).Apply(t.Context(), map[string]assistantwire.ModelTier{"work": {Launcher: "gateway", Model: "new", Effort: "high"}}, bindings)
	if strings.Join(f.applied, " ") != "desk/s-idle=new@high desk/s-lead=new@high" || len(r.Updated) != 2 || len(r.Skipped) != 7 {
		t.Fatalf("applied %v report %+v", f.applied, r)
	}
	line := r.Line()
	for _, want := range []string{"moved to the new model: 2", "desk/s-lead (supervisor of todo_1)", "s-busy (worker of todo_1): busy", "s-offline (worker of todo_1): not running",
		"runs on launcher native", "s-done (worker of todo_1): already", "s-refused (worker of todo_1): agent_busy"} {
		if !strings.Contains(line, want) {
			t.Errorf("report lacks %q: %s", want, line)
		}
	}
}
