package assistant

import (
	"encoding/json"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Both machines are reachable. Only the resource samples vary.
func admissionHub(t *testing.T) (*Service, *fakeHub, *resourceDevs) {
	t.Helper()
	f := newFakeHub().withMachine()
	f.ownModels = true // Dispatch tests need no HTTP model server inside synctest.
	f.devices = []Device{
		{ID: "busy", Name: "Busy", Home: "/home/me", Online: true, Reachable: true},
		{ID: "idle", Name: "Idle", Home: "/home/me", Online: true, Reachable: true},
	}
	f.sessions["busy"], f.sessions["idle"] = nil, nil
	f.launcherList = []proto.Launcher{{Name: "work"}}
	s := newStorelessService(t, f)
	d := &resourceDevs{fleetDevs: newFleetDevs(),
		machines: map[string]*proto.Machine{}, samples: map[string]*proto.MetricSample{}, versions: map[string]*bool{}}
	d.add("busy", "Busy")
	d.add("idle", "Idle")
	s.devs = d
	return s, f, d
}

func admissionSample(load float64, memTotal, memUsed, procs int64) *proto.MetricSample {
	p := int(procs)
	return &proto.MetricSample{
		T: time.Now().Unix(), Load: &load,
		MemTotal: memTotal, MemUsed: memUsed,
		ClaudeProcs: &p,
	}
}

func admissionMachine(cores int) *proto.Machine {
	return &proto.Machine{System: &proto.System{Cores: cores}}
}

func admissionPlanTask(machine, policy string) *PlanTask {
	return &PlanTask{
		Title: "Ship it", Prompt: "do the work", Machine: machine, Cwd: "/home/me/code/app",
		MachinePolicy: policy, Launcher: "work", TodoID: "todo-1", Supervisor: "dir-1",
	}
}

// fleetKeepPrevious keeps what setSessions reads of list for the machine's next one. A session id listed twice keeps
// its later row.
func (s *Service) fleetKeepPrevious(machine string, list []proto.Session) {
	s.fleetKeep(machine, list, time.Time{}, nil)
}

func TestExecutionStartsIndependentlyOfMachineMetrics(t *testing.T) {
	for _, kind := range []string{"overload", "missing", "normal", "stale"} {
		t.Run(kind, func(t *testing.T) {
			s, f, d := admissionHub(t)
			d.machines["busy"] = admissionMachine(4)
			switch kind {
			case "overload":
				d.samples["busy"] = admissionSample(99, 8<<30, 7<<30, 25)
			case "normal":
				d.samples["busy"] = admissionSample(1, 8<<30, 2<<30, 1)
			case "stale":
				d.samples["busy"] = admissionSample(1, 8<<30, 2<<30, 1)
				d.samples["busy"].T = 1
			}
			p, todo := queuedStart(t, s, "busy")
			starts := taskStartMachines(f)
			if len(starts) != 1 || starts[0] != "busy" || p.Tasks[0].Queue != nil || len(todo.Agents) != 1 || todo.StartError != "" {
				t.Fatalf("starts=%v queue=%+v task=%+v", starts, p.Tasks[0].Queue, todo)
			}
		})
	}
}

func TestTaskPlanStartsAcrossBatchesWithLegacyLimits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f, d := admissionHub(t)
		f.launcherList = []proto.Launcher{{Name: "claude", Agent: "claude"}}
		setSettings(t, s, func(settings *Settings) { settings.Main = "conv1" })
		var cfg AdmissionSettings
		if err := json.Unmarshal([]byte(`{"direction_cap":1,"launcher_groups":[{"name":"shared","launchers":["claude"],"cap":1}]}`), &cfg); err != nil {
			t.Fatal(err)
		}
		s.admission.cached, s.admission.at = &cfg, time.Now()
		d.machines["busy"] = admissionMachine(4)
		d.samples["busy"] = admissionSample(99, 8<<30, 7<<30, 25)
		for batch := range 3 {
			var tasks []map[string]any
			for i := range 3 {
				title := fmt.Sprintf("Review package %d", 3*batch+i)
				tasks = append(tasks, map[string]any{"title": title, "prompt": title, "machine": "busy", "cwd": "/home/me/code/app", "done_when": []string{"Review delivered."}})
			}
			pieceTool(t, s, "conv1", "task_plan", map[string]any{"supervisor": false, "tasks": tasks})
			synctest.Wait()
			if got := len(f.started()); got != 3*(batch+1) {
				t.Fatalf("after batch %d: %d starts", batch+1, got)
			}
			for _, task := range tasks {
				todo := mustTodo(t, s, task["title"].(string))
				if len(todo.Agents) != 1 || onlyPlanOf(t, s, todo.Title).Queue != nil {
					t.Fatalf("task did not start directly: %+v", todo)
				}
			}
		}
	})
}
