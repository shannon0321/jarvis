package digestfmt

import (
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

func TestDeliveryFactsNeedConfirmationAndResetWithSpecOrReader(t *testing.T) {
	t.Parallel()
	var m RuleMemory
	build := func(to string, rev int, state string) (*Delivery, string) {
		facts := Facts(rev, []managerstore.TodoCriterion{{Criterion: "build", By: "agent:box/a", State: state}, {Criterion: "probe", State: "pending"}}, []assistantwire.CriterionEvidenceView{{CriterionEvidence: assistantwire.CriterionEvidence{CriterionID: "probe", SubjectFingerprint: "build-one", VerifierID: "review", Policy: "fresh_required", Result: "pass"}, Expired: true}})
		es := []prompts.SuperviseEntry{{ID: "task", Kind: "worker_stopped", Facts: facts, SpecFromTodo: true}}
		ack := m.Prepare(to, es)
		return ack, prompts.RenderWorkerSupervise(es)
	}
	check := func(text string, first bool) {
		t.Helper()
		if strings.Contains(text, "How to handle") != first || strings.Contains(text, "#2 [pending]") != first || !strings.Contains(text, "Needs verification: #1 #2") {
			t.Fatal(text)
		}
	}
	stale, first := build("one", 1, "pending")
	check(first, true)
	for _, part := range []string{"source=agent:box/a", "subject_fingerprint=", "expired=true", "verifier=review", "spec_rev=1", "source=agent:box/a · build", "expired=true · probe"} {
		if !strings.Contains(first, part) {
			t.Fatal(first)
		}
	}
	delivered, second := build("one", 1, "met")
	check(second, true)
	m.Confirm(delivered)
	m.Confirm(stale)
	_, next := build("one", 1, "met")
	check(next, false)
	_, change := build("one", 1, "not_met")
	if !strings.Contains(change, "#1 [not_met]") || strings.Contains(change, "#2 [pending]") {
		t.Fatal(change)
	}
	_, peer := build("two", 1, "met")
	check(peer, true)
	late, newSpec := build("one", 2, "met")
	check(newSpec, true)
	m.Reset("one")
	m.Confirm(late)
	_, reset := build("one", 2, "met")
	check(reset, true)
}

func TestDeliveredRulesAreSharedAcrossTasksButFactsAreNot(t *testing.T) {
	t.Parallel()
	for _, leader := range []bool{false, true} {
		var mem RuleMemory
		render := func(id string, rev int, change bool, rule, line bool) *Delivery {
			t.Helper()
			e := prompts.SuperviseEntry{ID: id, Kind: "worker_stopped", SpecFromTodo: true, Facts: Facts(rev, []managerstore.TodoCriterion{{Criterion: "build", State: "met"}}, nil)}
			if change {
				e.SpecChange = &prompts.SpecChange{TodoID: id, Seen: rev - 1, Current: rev}
			}
			entries := []prompts.SuperviseEntry{e}
			receipt := mem.Prepare("reader", entries)
			text := prompts.RenderSupervise(prompts.Supervise{Entries: entries})
			if leader {
				text = prompts.RenderWorkerSupervise(entries)
			}
			if strings.Contains(text, "How to handle") != rule || strings.Contains(text, "#1 [met]") != line {
				t.Errorf("leader=%t task=%s want rule=%t line=%t got %s", leader, id, rule, line, text)
			}
			return receipt
		}
		first := render("one", 1, false, true, true)
		render("two", 1, false, true, true)
		mem.Confirm(first)
		second := render("two", 1, false, false, true)
		mem.Confirm(second)
		render("two", 1, false, false, false)
		render("two", 1, true, true, true)
		late := render("two", 2, false, true, true)
		mem.Reset("reader")
		mem.Confirm(late)
		render("one", 1, false, true, true)
	}
}

func TestReviewFactsOmitEmptyBlocksAndMissingLabels(t *testing.T) {
	t.Parallel()
	empty := Facts(1, nil, nil)
	if empty != nil {
		t.Error("no criteria should yield no facts")
	}
	verified := Facts(1, []managerstore.TodoCriterion{{Criterion: "build", State: "met"}}, []assistantwire.CriterionEvidenceView{{CriterionEvidence: assistantwire.CriterionEvidence{CriterionID: "build", VerifierID: "review", Result: "pass", Policy: "cacheable"}, Reusable: true}})
	for _, facts := range []*prompts.ReviewFacts{empty, verified} {
		text := prompts.RenderWorkerSupervise([]prompts.SuperviseEntry{{ID: "task", Kind: "worker_stopped", SpecFromTodo: true, Facts: facts}})
		if strings.Contains(text, "Needs verification:") || strings.Contains(text, "spec_rev=") != (facts == verified) {
			t.Error(text)
		}
	}
}
