package external

import (
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/appserver"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestCodexObservationPreservesTheNewerTurnAndThrottlesDeltas(t *testing.T) {
	t.Parallel()
	now := time.Unix(200, 0)
	view := ThreadView{Turn: "current", Status: proto.StatusWorking}
	obs := Observation{Ended: "previous"}
	delta := appserver.Event{Kind: appserver.AgentMessageDelta, Delta: "first"}
	if got := obs.Observe(delta, now, &view); !got.Emit || got.Delta != "first" {
		t.Fatalf("first delta = %+v", got)
	}
	delta.Delta = " second"
	if got := obs.Observe(delta, now.Add(20*time.Millisecond), &view); got.Emit || obs.Partial != "first second" {
		t.Fatalf("throttled delta = %+v, buffered %q", got, obs.Partial)
	}
	end := appserver.Event{Kind: appserver.TurnCompleted, Failure: "failed"}
	end.Turn.ID = "previous"
	if got := obs.Observe(end, now, &view); got.Emit || got.Refresh || view.Turn != "current" || obs.Partial != "first second" {
		t.Fatalf("stale completion = %+v, view %+v, output %q", got, view, obs.Partial)
	}
	end.Turn.ID = "current"
	if got := obs.Observe(end, now, &view); !got.Emit || !got.Refresh || !got.Publish || view.Turn != "" ||
		view.Status != proto.StatusDone || obs.Partial != "" || obs.Failure != "failed" {
		t.Fatalf("current completion = %+v, view %+v, observation %+v", got, view, obs)
	}
}
