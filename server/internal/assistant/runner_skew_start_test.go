package assistant

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// skewedDevs is a fleet whose box runs its codex runner on build-1 while the hub runs build-2.
type skewedDevs struct {
	*resourceDevs
	installed string
	stages    bool
	mu        sync.Mutex
	staged    []string
}

func (d *skewedDevs) RunnerSkew(machine string) *proto.RunnerSkew {
	if machine != "box" {
		return nil
	}
	info := proto.NodeInfo{Capabilities: []string{nodeproto.RunnerBuilds}, Runners: &proto.RunnerBuilds{Installed: d.installed,
		Runners: []proto.RunnerGeneration{{Kind: "codex", Gen: "build-1", Current: true}}}}
	return info.RunnerSkew("build-2")
}

func (d *skewedDevs) StageRunnerBuild(_ context.Context, machine string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.staged = append(d.staged, machine)
	return d.stages
}

// A task that starts on a runner behind the hub's build has the hub's build staged on its machine, and its plan task
// says so; a machine that takes no update gets the task started with a warning instead.
func TestTaskStartOnARunnerBehindTheHubStagesOrWarns(t *testing.T) {
	for _, c := range []struct {
		name, installed string
		stages          bool
		key             string
		staged          int
	}{
		{"staged", "build-1", true, "assistant-machinedeploy.runner_behind_staged", 1},
		{"warned", "build-2", true, "assistant-machinedeploy.runner_behind", 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, f := launcherRetryHub(t)
			f.startReply = func(_ map[string]any, sess *proto.Session) { sess.Agent, sess.RunnerDriven = "codex", true }
			d := &skewedDevs{resourceDevs: &resourceDevs{fleetDevs: newFleetDevs(), machines: map[string]*proto.Machine{},
				samples: map[string]*proto.MetricSample{}, versions: map[string]*bool{}}, installed: c.installed, stages: c.stages}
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
			d.mu.Lock()
			defer d.mu.Unlock()
			if len(d.staged) != c.staged {
				t.Fatalf("staged %v", d.staged)
			}
		})
	}
}
