package assistant

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestLauncherHealthOtherModelCannotClearOpusLimit(t *testing.T) {
	s, f := launcherHealthHubOn(t, newStorelessService)
	ctx := context.Background()
	reset := time.Now().Add(time.Hour)
	s.recordHealth(ctx, "l4", "work", healthResult{err: "You've hit your Opus limit", kind: errKindUsageLimit, resetsAt: &reset, source: healthSourceSession})
	editHealth(t, s, "l4", "work", func(r *LauncherHealth) { r.CheckedAt = time.Now().Add(-time.Minute) })
	probes := 0
	f.answerNode(assistantwire.DeviceLaunchersCheck, func(_ string, params json.RawMessage) (any, error) {
		probes++
		var request struct{ Model string }
		if err := json.Unmarshal(params, &request); err != nil || request.Model != "opus" {
			t.Errorf("probe did not request limited Opus: %s", params)
		}
		return proto.LauncherCheck{OK: true, Agent: "claude", Model: "claude-sonnet-4-5"}, nil
	})
	postJSON(t, s, "/api/v1/launchers/health/check?machine=l4&launcher=work")
	mid, _, err := s.startTaskAgent(ctx, &PlanTask{Machine: "l4", Cwd: "/work", Launcher: "work", Model: "opus", MachinePolicy: machineFixed}, false)
	if err == nil {
		t.Fatalf("Sonnet success admitted limited Opus: machine=%q starts=%v", mid, taskStartMachines(f))
	}
	if r := healthState(s, "l4", "work"); !r.Unusable(time.Now()) || r.Kind != errKindUsageLimit || r.ResetsAt == nil || !r.ResetsAt.Equal(reset) {
		t.Fatalf("Sonnet success erased Opus limit: %+v", r)
	}
	if starts := taskStartMachines(f); len(starts) != 0 || probes != 1 {
		t.Fatalf("limited Opus: starts=%v probes=%d", starts, probes)
	}
}

func TestLauncherHealthMatchingModelClearsOpusLimit(t *testing.T) {
	s, f := launcherHealthHubOn(t, newStorelessService)
	ctx := context.Background()
	reset := time.Now().Add(time.Hour)
	s.recordHealth(ctx, "l4", "work", healthResult{err: "You've hit your Opus limit", kind: errKindUsageLimit, resetsAt: &reset, source: healthSourceSession})
	editHealth(t, s, "l4", "work", func(r *LauncherHealth) { r.CheckedAt = time.Now().Add(-time.Minute) })
	f.answerNode(assistantwire.DeviceLaunchersCheck, func(_ string, params json.RawMessage) (any, error) {
		var request struct{ Model string }
		if err := json.Unmarshal(params, &request); err != nil || request.Model != "opus" {
			t.Errorf("probe did not request Opus: %s", params)
		}
		return proto.LauncherCheck{OK: true, Agent: "claude", Model: "claude-opus-4-1"}, nil
	})
	postJSON(t, s, "/api/v1/launchers/health/check?machine=l4&launcher=work")
	mid, _, err := s.startTaskAgent(ctx, &PlanTask{Machine: "l4", Cwd: "/work", Launcher: "work", Model: "opus", MachinePolicy: machineFixed}, false)
	if err != nil || mid != "l4" {
		t.Fatalf("recovered Opus was refused: machine=%q error=%v", mid, err)
	}
	if r := healthState(s, "l4", "work"); r.State != healthOK || r.ResetsAt != nil {
		t.Fatalf("matching probe retained Opus limit: %+v", r)
	}
}

func TestLauncherHealthManualProbeCannotEraseNewLimit(t *testing.T) {
	s, f := launcherHealthHub(t)
	ctx := context.Background()
	oldReset, newReset := time.Now().Add(time.Hour), time.Now().Add(7*24*time.Hour)
	s.recordHealth(ctx, "l4", "work", healthResult{err: "You've hit your session limit", kind: errKindUsageLimit, resetsAt: &oldReset, source: healthSourceSession})
	f.answerNode(assistantwire.DeviceLaunchersCheck, func(_ string, _ json.RawMessage) (any, error) {
		s.recordHealth(ctx, "l4", "work", healthResult{err: "You've hit your weekly limit", kind: errKindUsageLimit, resetsAt: &newReset, source: healthSourceSession})
		return proto.LauncherCheck{OK: true, Model: "m"}, nil
	})
	postJSON(t, s, "/api/v1/launchers/work/check?machine=l4")
	if r := healthState(s, "l4", "work"); !r.Unusable(time.Now()) || r.ResetsAt == nil || !r.ResetsAt.Equal(newReset) {
		t.Fatalf("manual probe erased new weekly exhaustion: %+v", r)
	}
}
