package supervision

import (
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestEvaluateLivenessHealthyWorkingDefersAndAdvancesWatermark(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	now := base.Add(20 * time.Minute)
	worker := proto.Session{
		MachineID: "box",
		SessionID: "w1",
		Status:    proto.StatusWorking,
		State:     proto.StateWorking,
		Rev:       15,
		UpdatedAt: now.Add(-2 * time.Minute),
	}
	prev := SnapshotLiveness([]proto.Session{{
		MachineID: "box",
		SessionID: "w1",
		Rev:       10,
		UpdatedAt: base,
	}}, base)

	dec := EvaluateLiveness(LivenessInput{
		Now:            now,
		CheckArmedAt:   base,
		ExpectMinutes:  40,
		NextCheckAt:    now,
		ExpectedAgents: 1,
		Sessions:       []proto.Session{worker},
		Previous:       prev,
	})
	if !dec.Defer || dec.Reason != "healthy_working" {
		t.Fatalf("decision = %+v, want Defer=true healthy_working", dec)
	}
	wantNext := now.Add(20 * time.Minute) // a 20m step: half of a 40m estimate
	if !dec.NextCheckAt.Equal(wantNext) {
		t.Fatalf("NextCheckAt = %s, want %s", dec.NextCheckAt, wantNext)
	}
	if dec.NextState == nil || dec.NextState.DeferCount != 1 || dec.NextState.Samples["box/w1"].Seq != 15 {
		t.Fatalf("NextState = %+v, want DeferCount=1 Seq=15", dec.NextState)
	}
}

func TestEvaluateLivenessIdleWorkerNeedsMovingBackgroundWorkAndProgress(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 9, 10, 20, 0, 0, time.UTC)
	row := proto.Session{SessionID: "worker", Status: proto.StatusIdle, State: proto.StateIdle, Rev: 10,
		UpdatedAt: now, BackgroundWorking: true, Background: []proto.BackgroundTask{{Kind: proto.TaskKindShell, Command: "go test ./example"}}}
	in := LivenessInput{Now: now, ExpectedAgents: 1, Sessions: []proto.Session{row}, Previous: SnapshotLiveness([]proto.Session{row}, now.Add(-time.Minute))}
	check := func(want string) {
		t.Helper()
		in.Sessions[0] = row
		if got := EvaluateLiveness(in); got.Reason != want || got.Defer != (want == "healthy_working") {
			t.Errorf("decision = %+v, want %s", got, want)
		}
	}
	check("seq_stalled")
	row.Rev++
	check("healthy_working")
	row.BackgroundWaiting = true
	check("worker_not_working")
	row.BackgroundWaiting = false
	row.Status = proto.StatusOffline
	check("worker_not_working")
}

func TestEvaluateLivenessApplyDeferNeverMovesAnExplicitPark(t *testing.T) {
	t.Parallel()
	due := time.Date(2026, 12, 9, 10, 20, 0, 0, time.UTC)
	later := due.Add(20 * time.Minute)
	nextCheck := &due
	var liveness *LivenessState
	park := &TaskReview{Verdict: "parked", WaitingOn: "date", Until: due}
	dec := LivenessDecision{
		Defer:       true,
		NextCheckAt: later,
		NextState:   &LivenessState{DeferCount: 1, CheckedAt: due},
	}

	if ApplyDefer(&nextCheck, &liveness, park, "date", due.Add(time.Minute), dec) {
		t.Fatal("ApplyDefer should reject mismatched wantDue")
	}
	dec.Reason = "healthy_working"
	if ApplyDefer(&nextCheck, &liveness, park, "date", due, dec) || !park.Until.Equal(due) || !nextCheck.Equal(due) {
		t.Fatalf("a healthy worker moved an explicit park: until %s, next %v", park.Until, nextCheck)
	}
	dec.Reason = "awaiting_prerequisites" // a start that waits for its prerequisites moves the park's time with it
	if !ApplyDefer(&nextCheck, &liveness, park, "date", due, dec) {
		t.Fatal("ApplyDefer returned false on matching due")
	}
	if nextCheck == nil || !nextCheck.Equal(later) {
		t.Fatalf("NextCheckAt = %v, want %s", nextCheck, later)
	}
	if !park.Until.Equal(later) {
		t.Fatalf("park.Until = %s, want %s", park.Until, later)
	}
	if liveness == nil || liveness.DeferCount != 1 {
		t.Fatalf("liveness = %+v, want DeferCount=1", liveness)
	}
}

func TestEvaluateLivenessNoBaselineSilentHistoricalSessionWakesImmediately(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	now := base.Add(3 * time.Minute)
	// Old session already has historical Rev=42 from before baselineAt, with no new activity since baselineAt.
	silentOld := proto.Session{
		MachineID: "box",
		SessionID: "w1",
		Status:    proto.StatusWorking,
		State:     proto.StateWorking,
		Rev:       42,
		UpdatedAt: base.Add(-1 * time.Minute),
	}
	dec := EvaluateLiveness(LivenessInput{
		Now:            now,
		CheckArmedAt:   base,
		NextCheckAt:    now,
		ExpectedAgents: 1,
		Sessions:       []proto.Session{silentOld},
	})
	if dec.Defer || dec.Reason != "seq_stalled" {
		t.Fatalf("silent historical session without baseline = %+v, want Defer=false seq_stalled", dec)
	}

	// Once the session shows activity strictly after baselineAt, it is healthy.
	silentOld.UpdatedAt = base.Add(2 * time.Minute)
	dec = EvaluateLiveness(LivenessInput{
		Now:            now,
		CheckArmedAt:   base,
		NextCheckAt:    now,
		ExpectedAgents: 1,
		Sessions:       []proto.Session{silentOld},
	})
	if !dec.Defer || dec.Reason != "healthy_working" {
		t.Fatalf("active session after baseline = %+v, want Defer=true healthy_working", dec)
	}
}

func TestEvaluateLivenessZeroSecondAnomalyWakeRedLines(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	now := base.Add(20 * time.Minute)
	prev := SnapshotLiveness([]proto.Session{{MachineID: "box", SessionID: "w1", Rev: 10, OutputTokens: 100, UpdatedAt: base}}, base)

	healthy := func() proto.Session {
		return proto.Session{
			MachineID:    "box",
			SessionID:    "w1",
			Status:       proto.StatusWorking,
			State:        proto.StateWorking,
			Rev:          15,
			OutputTokens: 200,
			UpdatedAt:    now.Add(-time.Minute),
		}
	}

	cases := []struct {
		name   string
		mutate func(*LivenessInput)
		want   string
	}{
		{
			name: "seq stalled even with fresh heartbeat",
			mutate: func(in *LivenessInput) {
				in.Sessions[0].Rev = 10
				in.Sessions[0].OutputTokens = 100
				in.Sessions[0].UpdatedAt = now.Add(-10 * time.Second)
			},
			want: "seq_stalled",
		},
		{
			name: "stale heartbeat even with rev growth",
			mutate: func(in *LivenessInput) {
				in.Sessions[0].UpdatedAt = now.Add(-(LivenessStaleAfter + time.Second))
			},
			want: "heartbeat_stale",
		},
		{
			name: "silent turn error",
			mutate: func(in *LivenessInput) {
				in.Sessions[0].State = proto.StateUnread
				in.Sessions[0].TurnError = "stream ended silently"
				in.Sessions[0].TurnErrorKind = proto.TurnErrorNoOutput
			},
			want: "silent_turn",
		},
		{
			name: "upstream stall error",
			mutate: func(in *LivenessInput) {
				in.Sessions[0].State = proto.StateIdle
				in.Sessions[0].TurnError = "upstream 503"
				in.Sessions[0].TurnErrorCode = proto.TurnErrorUpstreamUnavailable
			},
			want: "upstream_stall",
		},
		{
			name: "generic worker error",
			mutate: func(in *LivenessInput) {
				in.Sessions[0].TurnError = "HTTP 500"
			},
			want: "worker_error",
		},
		{
			name: "tool loop detected",
			mutate: func(in *LivenessInput) {
				in.Sessions[0].ToolLoop = &proto.ToolLoop{}
			},
			want: "tool_loop",
		},
		{
			name: "worker needs user input",
			mutate: func(in *LivenessInput) {
				in.Sessions[0].PendingInteractions = 1
			},
			want: "worker_input",
		},
		{
			name: "worker no longer working",
			mutate: func(in *LivenessInput) {
				in.Sessions[0].Status = proto.StatusIdle
			},
			want: "worker_not_working",
		},
		{
			name: "missing worker session",
			mutate: func(in *LivenessInput) {
				in.ExpectedAgents = 2
			},
			want: "missing_worker_session",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := LivenessInput{
				Now:            now,
				CheckArmedAt:   base,
				ExpectMinutes:  60,
				NextCheckAt:    now,
				ExpectedAgents: 1,
				Sessions:       []proto.Session{healthy()},
				Previous:       prev,
			}
			tc.mutate(&in)
			dec := EvaluateLiveness(in)
			if dec.Defer || dec.Reason != tc.want {
				t.Fatalf("decision = %+v, want Defer=false reason=%q", dec, tc.want)
			}
		})
	}
}
