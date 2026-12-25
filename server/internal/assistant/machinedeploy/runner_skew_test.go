package machinedeploy

import (
	"context"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type fakeFleet struct {
	info    proto.NodeInfo
	row     *proto.Session
	stages  bool
	staged  []string
	session string
}

func (f *fakeFleet) RunnerSkew(string) *proto.RunnerSkew { return f.info.RunnerSkew("build-2") }

func (f *fakeFleet) Session(_, session string) (proto.Session, bool) {
	f.session = session
	if f.row == nil {
		return proto.Session{}, false
	}
	return *f.row, true
}

func (f *fakeFleet) StageRunnerBuild(_ context.Context, machine string) bool {
	f.staged = append(f.staged, machine)
	return f.stages
}

func reporting(installed string, runners ...proto.RunnerGeneration) proto.NodeInfo {
	return proto.NodeInfo{Capabilities: []string{nodeproto.RunnerBuilds}, Runners: &proto.RunnerBuilds{Installed: installed, Runners: runners}}
}

// A task that starts on a runner behind the hub's build gets the hub's build staged on its machine, or, when the
// machine takes none, a warning on its start; a current runner, a session in no runner and a node that does not report
// its runners get nothing.
func TestTaskStartOnARunnerBehindTheHubStagesOrWarns(t *testing.T) {
	t.Parallel()
	old := proto.RunnerGeneration{Kind: "codex", Gen: "build-1", Current: true, Installed: true}
	inRunner := &proto.Session{SessionID: "s1", RunnerDriven: true}
	staged := i18n.T(i18n.Default, "assistant-machinedeploy.runner_behind_staged", i18n.Args{"kind": "codex", "runner": "build-1", "hub": "build-2"})
	warned := i18n.T(i18n.Default, "assistant-machinedeploy.runner_behind", i18n.Args{"kind": "codex", "runner": "build-1", "hub": "build-2"})
	cases := []struct {
		name   string
		fleet  *fakeFleet
		agent  string
		want   string
		staged int
	}{
		{"the image is behind and the machine stages", &fakeFleet{info: reporting("build-1", old), row: inRunner, stages: true}, "codex", staged, 1},
		{"the machine takes no update", &fakeFleet{info: reporting("build-1", old), row: inRunner}, "codex", warned, 1},
		{"the image is the hub's, its runner is not", &fakeFleet{info: reporting("build-2", old), row: inRunner, stages: true}, "codex", warned, 0},
		{"the row is not listed yet", &fakeFleet{info: reporting("", old), stages: true}, "codex", warned, 0},
		{"a current runner", &fakeFleet{info: reporting("build-2", proto.RunnerGeneration{Kind: "codex", Gen: "build-2", Current: true}), row: inRunner, stages: true}, "codex", "", 0},
		{"another kind", &fakeFleet{info: reporting("build-1", old), row: inRunner, stages: true}, "claude", "", 0},
		{"a session in no runner", &fakeFleet{info: reporting("build-1", old), row: &proto.Session{SessionID: "s1"}, stages: true}, "codex", "", 0},
		{"an older node", &fakeFleet{info: proto.NodeInfo{Runners: &proto.RunnerBuilds{Runners: []proto.RunnerGeneration{old}}}, row: inRunner, stages: true}, "codex", "", 0},
	}
	for _, c := range cases {
		if got := AtStart(context.Background(), c.fleet, "box", "s1", c.agent, i18n.Default); got != c.want {
			t.Errorf("%s: note %q, want %q", c.name, got, c.want)
		}
		if len(c.fleet.staged) != c.staged {
			t.Errorf("%s: staged %v", c.name, c.fleet.staged)
		}
	}
	if !strings.Contains(warned, "build-1") || AtStart(context.Background(), struct{}{}, "box", "s1", "codex", i18n.Default) != "" {
		t.Fatal("a manager that tells no runners said something")
	}
	if got := AtStart(context.Background(), &fakeFleet{info: reporting("build-1", old), row: inRunner}, "", "", "codex", i18n.Default); got != "" {
		t.Fatalf("a start that did not start: %q", got)
	}
}

func TestTargetPicksAMachineByIDThenByItsOneName(t *testing.T) {
	t.Parallel()
	ids, names := []string{"box-1", "box-2", "box-3"}, []string{"Desk", "Laptop", "Laptop"}
	for _, c := range []struct {
		selector string
		complete bool
		want     int
		err      string
	}{
		{" box-2 ", false, 1, ""},
		{"Desk", true, 0, ""},
		{"Desk", false, 0, "incomplete"},
		{"Laptop", true, 0, "ambiguous"},
		{"Studio", true, 0, "no machine"},
		{"  ", true, 0, "required"},
	} {
		got, err := Target(c.selector, ids, names, c.complete)
		if c.err == "" && (err != nil || got != c.want) || c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)) {
			t.Errorf("%q complete=%v: %d, %v", c.selector, c.complete, got, err)
		}
	}
}
