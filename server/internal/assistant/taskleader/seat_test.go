package taskleader

import "testing"

func TestSeatChainWithTopic(t *testing.T) {
	chain := []SeatChoice{{"slice", Follow}, {"topic", Follow}, {"root", ByAgent}}
	if got := SeatChain(chain); got != "root" {
		t.Fatalf("root seat: %q", got)
	}
	chain[1].Choice = ByAgent
	if got := SeatChain(chain); got != "topic" {
		t.Fatalf("topic seat: %q", got)
	}
	chain[0].Choice = ByMain
	if got := SeatChain(chain); got != "" {
		t.Fatalf("slice's Main choice lost to %q", got)
	}
}

// The whole rule, cell by cell: the to-do's own choice, then the open request it is a part of.
func TestEveryTodoHasOneSeatByTheNearestChoice(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		own     Choice
		request string
		above   Choice
		want    string
	}{
		{Follow, "", Follow, ""}, {Follow, "", ByAgent, ""}, {Follow, "", ByMain, ""}, // on its own, or its request is closed
		{Follow, "request", Follow, ""}, {Follow, "request", ByMain, ""}, {Follow, "request", ByAgent, "request"},
		{ByAgent, "", Follow, "part"}, {ByAgent, "", ByAgent, "part"}, {ByAgent, "", ByMain, "part"},
		{ByAgent, "request", Follow, "part"}, {ByAgent, "request", ByMain, "part"}, {ByAgent, "request", ByAgent, "part"},
		{ByMain, "", Follow, ""}, {ByMain, "", ByAgent, ""}, {ByMain, "", ByMain, ""},
		{ByMain, "request", Follow, ""}, {ByMain, "request", ByMain, ""}, {ByMain, "request", ByAgent, ""},
		{"of a later build", "request", ByAgent, ""}, {Follow, "request", "of a later build", ""},
	} {
		if got := Seat("part", tc.own, tc.request, tc.above); got != tc.want {
			t.Errorf("own %q, request %q with %q: seat %q, want %q", tc.own, tc.request, tc.above, got, tc.want)
		}
	}
}

func TestAChoiceIsReadByItsThreeWords(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]Choice{"agent": ByAgent, "main": ByMain, "parent": Follow, "": Follow} {
		if got, err := ReadChoice(in); err != nil || got != want {
			t.Errorf("%q: %q, %v", in, got, err)
		}
	}
	for _, bad := range []string{"fresh", "Agent", "true", "todo_1"} {
		if _, err := ReadChoice(bad); err == nil {
			t.Errorf("took %q", bad)
		}
	}
}

// Every single reason keeps the close with Main, whatever else holds.
func TestAnAgentClosesOnlyAnOrdinaryPart(t *testing.T) {
	t.Parallel()
	if !(Acceptance{Part: true}).AgentCloses() {
		t.Fatal("an ordinary part stays with Main")
	}
	for name, a := range map[string]Acceptance{
		"the request itself, or a to-do on its own": {},
		"merges":                     {Part: true, Effects: []string{"merge"}},
		"declares what is not read":  {Part: true, Unread: true},
		"lets a deployment start":    {Part: true, Releases: []string{"todo_deploy"}},
		"waits for the owner":        {Part: true, Owner: true},
		"a request that also merges": {Effects: []string{"merge"}},
	} {
		if a.AgentCloses() {
			t.Errorf("%s: closed by the Agent", name)
		}
	}
}
