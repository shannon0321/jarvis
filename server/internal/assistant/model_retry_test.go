package assistant

import (
	"context"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestLegacyModelWakesDoNotReplayAfterRestart(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	due := now.Add(-time.Minute)
	for _, tc := range []struct {
		name string
		turn proto.Session
		work proto.WorkState
	}{
		{"transient 503", apiErrorTurn("s1", "HTTP 503 Service Unavailable"),
			proto.WorkState{Phase: proto.WorkBlocked, On: proto.WaitTransient, WakeAt: &due}},
		{"quota reset", limitTurn("s1", due, false),
			proto.WorkState{Phase: proto.WorkBlocked, On: proto.WaitExternal, WakeAt: &due, ResetsAt: &due}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeHub()
			st := &workMemStore{}
			tc.turn.UpdatedAt = now.Add(-time.Hour)
			f.setSessions("box", tc.turn)
			if err := st.PutSessionWork(ctx, managerstore.SessionWork{MachineID: "box", SessionID: "s1",
				TurnAt: tc.turn.UpdatedAt, UpdatedAt: now, WakeAt: &due, Work: tc.work}); err != nil {
				t.Fatal(err)
			}
			if err := st.PutSetting(ctx, triageSettingKey, TriageSwitches{
				Enabled: true, AutoContinue: true, TransientRetry: new(true), Wake: true,
			}); err != nil {
				t.Fatal(err)
			}
			s := newServiceOn(t, f, st)
			if !s.loadWork(ctx) {
				t.Fatal("could not load persisted work")
			}
			s.workTick(ctx, now)
			e := entryOf(t, s, "s1")
			if e.WakeAt != nil || e.Work.WakeAt != nil || len(f.sentToAgents()) != 0 {
				t.Fatalf("legacy model wake survived: %+v, sends %v", e, f.sentToAgents())
			}
		})
	}
}
