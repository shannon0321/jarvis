package sessioncap

import (
	"slices"
	"testing"
)

// Exercise Select as discovery and invocation do, including explicit grants.
// Adding a kind requires deciding which side of each boundary it belongs on.
func TestDecisionAuthorityForEveryConversationKind(t *testing.T) {
	t.Parallel()
	allowed := map[Kind][]string{
		KindMain:       {"decision_request", "ask_escalate", "interaction_answer", "agent_send"},
		KindSupervisor: {"ask_escalate", "interaction_answer", "agent_send", "report_to_supervisor"},
		KindWorker:     {"report_to_supervisor"},
		KindAssistant:  {"interaction_answer", "agent_send"},
		KindScheduled:  {"interaction_answer", "agent_send"},
		KindRoom:       {"interaction_answer", "agent_send", "decision_request"},
		KindGuest:      {},
	}
	tools := []string{"decision_request", "ask_escalate", "interaction_answer", "agent_send", "report_to_supervisor"}
	for _, kind := range append(slices.Clone(Kinds), KindRoom) {
		a := kind.Authority()
		want, classified := allowed[kind]
		if !classified || a.Level == Unassigned || builtin(a.Role).ID == "" {
			t.Fatalf("unclassified kind %q", kind)
		}
		policy := Builtin(a.Role, tools).ForKind(kind).Under(&KindPolicy{Allow: tools})
		for _, tool := range tools {
			_, _, ok := policy.Select(tool, []string{"assistant", "worker", "decisions:request"}, false)
			if ok != slices.Contains(want, tool) {
				t.Errorf("%s may call %s = %t", kind, tool, ok)
			}
		}
	}
}

func TestOnlyTheImmediateParentReceivesARequest(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		child     Authority
		parent    Level
		recipient string
	}{
		{Member(true, true), SupervisorLevel, "node/lead"},
		{Member(true, false), MainLevel, "main"},
		{KindSupervisor.Authority(), MainLevel, "main"},
		{KindMain.Authority(), OwnerLevel, ""},
		{Member(false, false), OwnerLevel, ""},
	} {
		if tc.child.Parent != tc.child.Level+1 || tc.child.Parent != tc.parent || tc.child.Recipient("main", "node/lead") != tc.recipient {
			t.Errorf("wrong edge for %+v", tc)
		}
	}
	if Member(true, true).Recipient("main", "") != "" {
		t.Fatal("a missing supervisor was bypassed")
	}
}
