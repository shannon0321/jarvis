package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

const testReportDelay = 50 * time.Millisecond

func reportService(t *testing.T) (*Service, *fakeHub) {
	t.Helper()
	s, f := newTaskService(t)
	f.mu.Lock()
	f.hello.PublicURL = "https://hub.example.com"
	f.mu.Unlock()
	s.reports.mu.Lock()
	s.reports.delay = testReportDelay
	s.reports.mu.Unlock()
	return s, f
}

// The stage and PR move as the Agent's report states them (report_to_supervisor's delivery and pr), never from what a
// reply says.
func TestReportAdvancesStageAndPR(t *testing.T) {
	ctx := context.Background()
	s, f := reportService(t)
	startedTask(t, s, f)
	agentTurn(s, f, proto.StatusWorking, "", 0)
	agentTurn(s, f, proto.StatusDone, "Fixed, https://github.com/o/r/pull/901 merged and deployed", 0)
	if got := onlyTodo(s); got.PRURL != "" || stageIndex(got.Stage) > stageIndex("develop") {
		t.Fatalf("a reply's words moved the stage: %q %q", got.Stage, got.PRURL)
	}
	for _, bad := range []string{`{"kind":"progress","text":"PR open","delivery":"shipped"}`,
		`{"kind":"progress","text":"PR open","pr":"see https://github.com/o/r/pull/901"}`} {
		if _, err := s.reportToSupervisor(ctx, "box", "s1", json.RawMessage(bad), time.Now()); err == nil || errors.Is(err, errNoSupervisor) {
			t.Fatalf("accepted %s", bad)
		}
	}
	report := `{"kind":"progress","text":"PR open","delivery":"merged","pr":"https://github.com/o/r/pull/901"}`
	// The task has no supervisor to tell; what the report states of its work is kept all the same.
	if _, err := s.reportToSupervisor(ctx, "box", "s1", json.RawMessage(report), time.Now()); !errors.Is(err, errNoSupervisor) {
		t.Fatal(err)
	}
	got := onlyTodo(s)
	if got.Stage != "merge" || got.PRURL != "https://github.com/o/r/pull/901" || got.StageKind != "code" ||
		got.Delivery == nil || got.Delivery.State != deliveryMerged {
		t.Fatalf("reported delivery: %q %q %q %+v", got.Stage, got.PRURL, got.StageKind, got.Delivery)
	}
}

func TestStagesReadFailureNeverOverwrites(t *testing.T) {
	ctx := context.Background()
	st := &downStore{memStore: &memStore{}}
	keep := map[string]todoStage{"a": {Stage: "review", PR: "https://git.example.com/team/repo/pull/1",
		Delivery: &TodoDelivery{State: deliveryPR}}}
	if err := st.PutSetting(ctx, reportStagesKey, keep); err != nil {
		t.Fatal(err)
	}
	s := newServiceOn(t, newFakeHub().withMachine(), st)

	st.failing(true)
	if got := s.todoStages(ctx); len(got) != 0 {
		t.Fatalf("stages while unreadable: %v", got)
	}
	st.failing(false)
	s.setTaskStage(ctx, "b", "review", "")
	s.setTaskDelivery(ctx, "c", TodoDelivery{State: deliveryMerged})

	var stored map[string]todoStage
	if _, err := st.Setting(ctx, reportStagesKey, &stored); err != nil {
		t.Fatal(err)
	}
	a := stored["a"]
	if a.Stage != "review" || a.PR != keep["a"].PR || a.Delivery == nil || a.Delivery.State != deliveryPR {
		t.Fatalf("task a after a failed read: %+v (stored %v)", a, stored)
	}
	if stored["b"].Stage != "review" || stored["c"].Delivery == nil || stored["c"].Stage != "merge" {
		t.Fatalf("the later changes were not kept: %v", stored)
	}

	st.failing(true)
	s.reports.mu.Lock()
	s.reports.loaded, s.reports.stages = false, nil
	s.reports.mu.Unlock()
	s.setTaskStage(ctx, "d", "review", "")
	s.setTaskDelivery(ctx, "e", TodoDelivery{State: deliveryPR})
	st.failing(false)
	stored = nil
	if _, err := st.Setting(ctx, reportStagesKey, &stored); err != nil {
		t.Fatal(err)
	}
	if _, ok := stored["d"]; ok || len(stored) != 3 {
		t.Fatalf("written while unreadable: %v", stored)
	}
	if got := s.todoStages(ctx); len(got) != 3 {
		t.Fatalf("stages after the store is back: %v", got)
	}
}
