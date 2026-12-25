package assistant

import (
	"context"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// skewedDevs is a fleet whose box runs its codex runner on build-1 while the hub runs build-2.
type skewedDevs struct {
	*resourceDevs
	installed string
	updating  bool
}

func (d *skewedDevs) RunnerSkew(machine string) *proto.RunnerSkew {
	if machine != "box" {
		return nil
	}
	info := proto.NodeInfo{Capabilities: []string{nodeproto.RunnerBuilds}, Runners: &proto.RunnerBuilds{Installed: d.installed,
		Runners: []proto.RunnerGeneration{{Kind: "codex", Gen: "build-1", Current: true}}}}
	return info.RunnerSkew("build-2")
}

func (d *skewedDevs) Updating(string) bool { return d.updating }

// A task that starts on a runner behind the hub's build says so on its plan task, and that the hub's build is on its way
// when it is; nothing is sent for it.
func TestTaskStartOnARunnerBehindTheHubWarns(t *testing.T) {
	for _, c := range []struct {
		name, installed string
		updating        bool
		key             string
	}{
		{"on its way", "build-1", true, "assistant-machinedeploy.runner_behind_staged"},
		{"warned", "build-1", false, "assistant-machinedeploy.runner_behind"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, f := launcherRetryHub(t)
			f.startReply = func(_ map[string]any, sess *proto.Session) { sess.Agent, sess.RunnerDriven = "codex", true }
			d := &skewedDevs{resourceDevs: &resourceDevs{fleetDevs: newFleetDevs(), machines: map[string]*proto.Machine{},
				samples: map[string]*proto.MetricSample{}, versions: map[string]*bool{}}, installed: c.installed, updating: c.updating}
			d.add("server", "server")
			d.add("box", "box")
			s.devs = d
			if _, err := s.planTasksIn(context.Background(), "conv1", PlanTask{Title: "Inspect", Prompt: "Inspect the logs",
				Machine: "box", Cwd: "/code/app", Launcher: "cx"}); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "the agent to start", func() bool { return len(onlyTodo(s).Agents) == 1 && s.taskStarting.Load() == 0 })
			_, p, i, err := s.remedyOf(context.Background(), onlyTodo(s).ID)
			if err != nil {
				t.Fatal(err)
			}
			want := i18n.T(s.lang(context.Background()), c.key, i18n.Args{"kind": "codex", "runner": "build-1", "hub": "build-2"})
			if pt := p.Tasks[i]; pt.Error != "" || !strings.Contains(pt.Why, want) {
				t.Fatalf("plan task why %q, want %q", pt.Why, want)
			}
		})
	}
}
