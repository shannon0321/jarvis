package supervision

import "testing"

func TestResolveNewTaskSupervisorAssignsLiveNonMainOwner(t *testing.T) {
	t.Parallel()
	if sup, src := ResolveNewTaskSupervisor("sched-1", "main-1", "", true, false); sup != "sched-1" || src != "plan" {
		t.Fatalf("live non-main got (%q, %q), want (sched-1, plan)", sup, src)
	}
	if sup, src := ResolveNewTaskSupervisor("sched-1", "main-1", "", false, false); sup != "main-1" || src != "" {
		t.Fatalf("missing non-main got (%q, %q), want (main-1, '')", sup, src)
	}
	if sup, src := ResolveNewTaskSupervisor("main-1", "main-1", "", true, false); sup != "main-1" || src != "" {
		t.Fatalf("main got (%q, %q), want (main-1, '')", sup, src)
	}
	if sup, src := ResolveNewTaskSupervisor("sched-1", "main-1", "box/sup1", true, false); sup != "box/sup1" || src != "" {
		t.Fatalf("request supervisor got (%q, %q), want (box/sup1, '')", sup, src)
	}
	if sup, src := ResolveNewTaskSupervisor("reporter-1", "main-1", "", true, true); sup != "" || src != "" {
		t.Fatalf("reporter got (%q, %q), want ('', '')", sup, src)
	}
}

func TestResolveRouteTargetKeepsNonMainSignalsAndFallsBackOnlyWhenGone(t *testing.T) {
	t.Parallel()
	deleted := map[string]bool{"deleted-conv": true}
	unavailable := func(id string) bool { return deleted[id] }

	for _, kind := range []string{"check_due", "worker_stopped", "worker_input", "worker_fault", MainCloseout} {
		in := ConversationRoute{
			Kind:                 kind,
			Main:                 "main-1",
			HasTodo:              true,
			TodoOrigin:           "sched-1",
			TodoSupervisor:       "sched-1",
			TodoSupervisorSource: "plan",
			PreferAssigned:       true,
			UseLegacyOrigin:      true,
			ConversationAbove:    func() string { return "sched-1" },
			OwningLive:           func(id string) bool { return id == "sched-1" },
			CloseoutOwner:        func(id string) bool { return id == "sched-1" },
			DeletedOrMissing:     unavailable,
			Available:            func(id string) bool { return id == "sched-1" || id == "main-1" },
		}
		if got := ResolveRouteTarget(in); got != "sched-1" {
			t.Fatalf("kind %s routed to %q, want sched-1", kind, got)
		}

		// When the owning conversation is deleted, all supervision signals fall back to main.
		in.TodoOrigin, in.TodoSupervisor = "deleted-conv", "deleted-conv"
		in.ConversationAbove = func() string { return "deleted-conv" }
		in.OwningLive = func(string) bool { return false }
		in.CloseoutOwner = func(string) bool { return false }
		if got := ResolveRouteTarget(in); got != "main-1" {
			t.Fatalf("kind %s with deleted owner routed to %q, want main-1", kind, got)
		}
	}

	// When Main is unset, MainCloseout for a non-scheduled task must wait (return "") and never leak to dispatcher.
	unsetMainCloseout := ConversationRoute{
		Kind:              MainCloseout,
		Main:              "",
		HasTodo:           true,
		TodoOrigin:        "conv1",
		TodoSupervisor:    "box/sup1",
		ConversationAbove: func() string { return "conv1" },
		CloseoutOwner:     func(string) bool { return false },
		Dispatcher:        func() string { return "conv1" },
	}
	if got := ResolveRouteTarget(unsetMainCloseout); got != "" {
		t.Fatalf("MainCloseout while Main is unset routed to %q, want empty", got)
	}

	// Explicit escalation to Main stays on Main.
	escalated := ConversationRoute{
		Kind:             "worker_input",
		SignalTo:         "main-1",
		Main:             "main-1",
		SupervisorUp:     true,
		HasTodo:          true,
		TodoOrigin:       "sched-1",
		TodoSupervisor:   "sched-1",
		DeletedOrMissing: unavailable,
	}
	if got := ResolveRouteTarget(escalated); got != "main-1" {
		t.Fatalf("explicit escalation routed to %q, want main-1", got)
	}

	// Main-created tasks keep routing to Main.
	mainTask := ConversationRoute{
		Kind:              MainCloseout,
		Main:              "main-1",
		HasTodo:           true,
		TodoOrigin:        "main-1",
		TodoSupervisor:    "box/sup1",
		ConversationAbove: func() string { return "main-1" },
		DeletedOrMissing:  unavailable,
	}
	if got := ResolveRouteTarget(mainTask); got != "main-1" {
		t.Fatalf("main closeout routed to %q, want main-1", got)
	}
}
