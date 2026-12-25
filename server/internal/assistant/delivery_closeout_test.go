package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A report that its work stopped at a PR must name one: a pushed branch with a "create a pull request" link, or no PR at
// all, is no delivery held at a PR (the link is no pull request either: pr takes the URL of one).
func TestReportedPRDeliveryNeedsAPR(t *testing.T) {
	ctx := context.Background()
	s, f := reportService(t)
	startedTask(t, s, f)
	agentTurn(s, f, proto.StatusWorking, "", 0)
	for _, bad := range []string{
		`{"kind":"done","text":"pushed","delivery":"pr"}`,
		`{"kind":"done","text":"pushed","delivery":"pr","pr":"https://github.com/o/r/pull/new/feat/x"}`,
		`{"kind":"done","text":"pushed","delivery":"pr","pr":"https://github.com/o/r/compare/main...feat/x"}`,
		`{"kind":"done","text":"pushed","delivery":"pr","pr":"https://gitlab.example.com/g/r/-/merge_requests/new"}`,
	} {
		if _, err := s.reportToSupervisor(ctx, "box", "s1", json.RawMessage(bad), time.Now()); err == nil || errors.Is(err, errNoSupervisor) {
			t.Fatalf("accepted %s", bad)
		}
		if got := onlyTodo(s); got.Delivery != nil || got.Stage == "review" {
			t.Fatalf("%s moved the task: %q %+v", bad, got.Stage, got.Delivery)
		}
	}
	ok := `{"kind":"progress","text":"PR open","delivery":"pr","pr":"https://github.com/o/r/pull/902"}`
	if _, err := s.reportToSupervisor(ctx, "box", "s1", json.RawMessage(ok), time.Now()); !errors.Is(err, errNoSupervisor) {
		t.Fatal(err)
	}
	if got := onlyTodo(s); got.Stage != "review" || got.Delivery == nil || got.Delivery.State != deliveryPR {
		t.Fatalf("a real PR: %q %+v", got.Stage, got.Delivery)
	}
	// the PR is on record now: a later report may say the work still stops at it without naming it again
	again := `{"kind":"progress","text":"still waiting","delivery":"pr"}`
	if _, err := s.reportToSupervisor(ctx, "box", "s1", json.RawMessage(again), time.Now()); !errors.Is(err, errNoSupervisor) {
		t.Fatal(err)
	}
}

func TestDeliveryUnfiled(t *testing.T) {
	now := time.Now()
	earlier, later := now.Add(-time.Hour), now.Add(time.Hour)
	for _, c := range []struct {
		name string
		todo Todo
		want bool
	}{
		{"open", Todo{Delivery: &TodoDelivery{State: deliveryMerged}}, false},
		{"merged", Todo{DoneAt: &now, Delivery: &TodoDelivery{State: deliveryMerged}}, true},
		{"pr with a pr", Todo{DoneAt: &now, PRURL: "https://github.com/o/r/pull/1", Delivery: &TodoDelivery{State: deliveryPR}}, true},
		{"pr without one", Todo{DoneAt: &now, Delivery: &TodoDelivery{State: deliveryPR}}, false},
		{"live", Todo{DoneAt: &now, Delivery: &TodoDelivery{State: deliveryLive}}, false},
		{"seen before it closed", Todo{DoneAt: &now, SeenAt: &earlier, Delivery: &TodoDelivery{State: deliveryOff}}, true},
		{"seen since", Todo{DoneAt: &now, SeenAt: &later, Delivery: &TodoDelivery{State: deliveryOff}}, false},
	} {
		if got := deliveryUnfiled(c.todo); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
