package projection

import (
	"slices"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestGoalKeepsItsOwnSupervisingConversationWhenAWorkingStepLeads(t *testing.T) {
	main := &assistantwire.TodoConversationRef{ConversationID: "main", IsMain: true}
	step := actorTask(proto.Session{State: proto.StateWorking, Status: proto.StatusWorking})
	step.SupervisingConversation = &assistantwire.TodoConversationRef{ConversationID: "scheduled"}
	goal := Facts{ID: "parent", Title: "Release", CreatedAt: hours(-6), SupervisingConversation: main, Steps: []Facts{step}}
	view := View(goal, testNow)
	if view.Section != assistantwire.TodoListSectionWorking || view.SupervisingConversation != main {
		t.Fatalf("working goal's section = %q, supervisor = %+v, want %+v", view.Section, view.SupervisingConversation, main)
	}
}

// actorTask is an open dispatched to-do with one linked run whose session is s.
func actorTask(s proto.Session) Facts {
	s.MachineID, s.SessionID = "m1", "w1"
	return Facts{ID: "todo_a", Title: "Fix the export", CreatedAt: hours(-6), UpdatedAt: hours(-6), Origin: "conv_main",
		Agents: []Agent{{MachineID: "m1", SessionID: "w1", Title: "Export fix"}}, Sessions: []proto.Session{s}}
}

// cutOff is a run whose turn a model error cut off an hour ago.
var cutOff = proto.Session{State: proto.StateIdle, Status: proto.StatusIdle, TurnError: "API Error: 500 internal error",
	StateSince: hours(-1), UpdatedAt: hours(-1)}

// looked is run s, cut off then, once the owner looked at it a moment ago.
func looked(s proto.Session) proto.Session {
	s.CompletedAt, s.StateSince = at(s.StateSince), testNow.Add(time.Minute)
	return s
}

// failedStart is a dispatched to-do whose start failed an hour ago.
func failedStart() Facts {
	return Facts{ID: "todo_a", Title: "Fix the export", CreatedAt: hours(-6), UpdatedAt: hours(-1), Origin: "conv_main",
		StartError: "Desk Mac is offline", StartFailedAt: at(hours(-1))}
}

// heldQuestion is a worker blocked on a question card under supervisor ref, which still holds the card or (held false)
// let it reach the owner.
func heldQuestion(ref string, held bool) Facts {
	f := actorTask(proto.Session{State: proto.StateNeedsYou, Status: proto.StatusBlocked, PendingInteractions: 1, StateSince: hours(-1)})
	f.Supervision = supervisedBy(ref)
	f.Interactions = []proto.Interaction{{ID: "ix_confirm", MachineID: "m1", SessionID: "w1", Kind: proto.IxQuestion, CreatedAt: hours(-1),
		SupervisorPending: held, Questions: []proto.Question{{Question: "Confirm the release?"}}}}
	return f
}

func supervisedBy(ref string) *Supervision {
	return &Supervision{Supervisor: ref, State: "working", UpdatedAt: hours(-5)}
}

// asked is a to-do supervised by v whose running worker asked a question that is open.
func asked(v *Supervision) Facts {
	f := actorTask(proto.Session{State: proto.StateWorking, Status: proto.StatusWorking, StateSince: hours(-1)})
	f.Supervision, v.WorkerAsked = v, true
	return f
}

func parkedBy(ref string, at int) *Supervision {
	return &Supervision{Supervisor: ref, State: reviewParked, UpdatedAt: hours(at),
		Parked:  &Parked{Reason: "Waits for the vendor's reply", Until: hours(24), WaitingOn: parkSomeoneElse},
		Reviews: []Review{{At: hours(at), Verdict: reviewParked, Note: "Waits for the vendor's reply"}}}
}

func TestEveryOpenTodoHasOneNextActor(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name            string
		facts           func() Facts
		section, reason string
		want            string
	}{
		{"a worker resumed after its permission card was withdrawn", func() Facts {
			return actorTask(proto.Session{State: proto.StateNeedsYou, Status: proto.StatusWorking, StateSince: hours(-1)})
		}, assistantwire.TodoListSectionWorking, assistantwire.TodoReasonAgentRunning, assistantwire.TodoNextActorSystem},
		{"the worker reported for review before its working status cleared", func() Facts {
			f := actorTask(proto.Session{State: proto.StateWorking, Status: proto.StatusWorking, StateSince: hours(-1)})
			f.Supervision = supervisedBy("m2/lead")
			f.Supervision.State = reviewPending
			return f
		}, assistantwire.TodoListSectionWorking, assistantwire.TodoReasonAgentRunning, assistantwire.TodoNextActorSupervisor},
		{"a running worker's question is open under Main", func() Facts {
			return asked(supervisedBy("conv_main"))
		}, assistantwire.TodoListSectionWorking, assistantwire.TodoReasonAgentRunning, assistantwire.TodoNextActorMain},
		{"a running worker's question is open under a supervisor Agent", func() Facts {
			return asked(supervisedBy("m2/lead"))
		}, assistantwire.TodoListSectionWorking, assistantwire.TodoReasonAgentRunning, assistantwire.TodoNextActorSupervisor},
		{"the question was answered", func() Facts {
			f := asked(supervisedBy("conv_main"))
			f.Supervision.WorkerAsked = false
			return f
		}, assistantwire.TodoListSectionWorking, assistantwire.TodoReasonAgentRunning, assistantwire.TodoNextActorSystem},
		{"a question is open on a parked to-do", func() Facts {
			f := actorTask(proto.Session{State: proto.StateIdle, StateSince: hours(-4)})
			f.Supervision = parkedBy("conv_main", -1)
			f.Supervision.WorkerAsked = true
			return f
		}, assistantwire.TodoListSectionWaiting, assistantwire.TodoReasonSomeoneElse, assistantwire.TodoNextActorExternal},
		{"a question is open while a card waits for the owner", func() Facts {
			f := asked(supervisedBy("conv_main"))
			f.Interactions = []proto.Interaction{{ID: "ix-bash", MachineID: "m1", SessionID: "w1", Kind: proto.IxPermission, ToolName: "Bash", CreatedAt: hours(-1)}}
			return f
		}, assistantwire.TodoListSectionNeedsYou, assistantwire.TodoReasonAgentAsks, assistantwire.TodoNextActorOwner},
		{"a working worker still has a live permission card", func() Facts {
			f := actorTask(proto.Session{State: proto.StateWorking, Status: proto.StatusWorking, StateSince: hours(-1)})
			f.Interactions = []proto.Interaction{{ID: "ix-bash", MachineID: "m1", SessionID: "w1", Kind: proto.IxPermission, ToolName: "Bash", CreatedAt: hours(-1)}}
			return f
		}, assistantwire.TodoListSectionNeedsYou, assistantwire.TodoReasonAgentAsks, assistantwire.TodoNextActorOwner},
		{"a question Main holds for its worker", func() Facts {
			return heldQuestion("conv_main", true)
		}, assistantwire.TodoListSectionWorking, assistantwire.TodoReasonPersonaWorking, assistantwire.TodoNextActorMain},
		{"a question Main holds while it waits for another Agent to clear it", func() Facts {
			f := heldQuestion("conv_main", true)
			f.Supervision, f.MainPending = parkedBy("conv_main", 0), hours(-1)
			return f
		}, assistantwire.TodoListSectionWorking, assistantwire.TodoReasonPersonaWorking, assistantwire.TodoNextActorMain},
		{"a question a supervisor Agent holds", func() Facts {
			return heldQuestion("m2/lead", true)
		}, assistantwire.TodoListSectionWorking, assistantwire.TodoReasonPersonaWorking, assistantwire.TodoNextActorSupervisor},
		{"a question a supervisor Agent passed up to Main", func() Facts {
			f := heldQuestion("m2/lead", true)
			f.MainPending = hours(-1)
			return f
		}, assistantwire.TodoListSectionWorking, assistantwire.TodoReasonPersonaWorking, assistantwire.TodoNextActorMain},
		{"a question that reached the owner", func() Facts {
			return heldQuestion("conv_main", false)
		}, assistantwire.TodoListSectionNeedsYou, assistantwire.TodoReasonAgentAsks, assistantwire.TodoNextActorOwner},
		{"a question in words of a worker Main supervises", func() Facts {
			f := actorTask(proto.Session{State: proto.StateIdle, Status: proto.StatusIdle, AwaitsReply: true, Asks: "Which region?", StateSince: hours(-1)})
			f.Supervision = supervisedBy("conv_main")
			return f
		}, assistantwire.TodoListSectionWorking, assistantwire.TodoReasonPersonaWorking, assistantwire.TodoNextActorMain},
		{"a question in words of a worker nobody supervises", func() Facts {
			return actorTask(proto.Session{State: proto.StateIdle, Status: proto.StatusIdle, AwaitsReply: true, Asks: "Which region?", StateSince: hours(-1)})
		}, assistantwire.TodoListSectionCanWait, assistantwire.TodoReasonAwaitsReply, assistantwire.TodoNextActorOwner},
		{"a sign-in only the owner can do, under Main's supervision", func() Facts {
			f := actorTask(proto.Session{State: proto.StateNeedsYou, Status: proto.StatusBlocked, TurnError: "sign in again", StateSince: hours(-1)})
			f.Supervision, f.Recovery = supervisedBy("conv_main"), map[string]string{"w1": recoverOwner}
			return f
		}, assistantwire.TodoListSectionNeedsYou, assistantwire.TodoReasonAgentAsks, assistantwire.TodoNextActorOwner},
		{"an owner decision is pending", func() Facts {
			f := actorTask(proto.Session{State: proto.StateWorking, Status: proto.StatusWorking, StateSince: hours(-1)})
			f.Ask = &Ask{Outcome: outcomeDecide, Verdict: "Which region?", Question: "Which region?", AskedAt: hours(-2)}
			return f
		}, assistantwire.TodoListSectionNeedsYou, assistantwire.TodoReasonOwnerDecides, assistantwire.TodoNextActorOwner},
		{"interrupted with nobody supervising it", func() Facts {
			return actorTask(cutOff)
		}, assistantwire.TodoListSectionNeedsYou, assistantwire.TodoReasonInterrupted, assistantwire.TodoNextActorOwner},
		{"interrupted with its supervisor Agent alive", func() Facts {
			f := actorTask(cutOff)
			f.Supervision = supervisedBy("m2/lead")
			return f
		}, assistantwire.TodoListSectionWorking, assistantwire.TodoReasonInterrupted, assistantwire.TodoNextActorSupervisor},
		{"interrupted with its supervisor Agent gone", func() Facts {
			f := actorTask(cutOff)
			f.Supervision, f.SupervisorGone = supervisedBy("m2/lead"), true
			return f
		}, assistantwire.TodoListSectionNeedsYou, assistantwire.TodoReasonInterrupted, assistantwire.TodoNextActorOwner},
		{"interrupted under Main's supervision", func() Facts {
			f := actorTask(cutOff)
			f.Supervision = supervisedBy("conv_main")
			return f
		}, assistantwire.TodoListSectionWorking, assistantwire.TodoReasonInterrupted, assistantwire.TodoNextActorMain},
		{"interrupted, then parked by Main", func() Facts {
			f := actorTask(cutOff)
			f.Supervision = parkedBy("conv_main", 0)
			return f
		}, assistantwire.TodoListSectionWaiting, assistantwire.TodoReasonSomeoneElse, assistantwire.TodoNextActorExternal},
		{"parked, then interrupted", func() Facts {
			f := actorTask(cutOff)
			f.Supervision = parkedBy("conv_main", -3)
			return f
		}, assistantwire.TodoListSectionWorking, assistantwire.TodoReasonInterrupted, assistantwire.TodoNextActorMain},
		{"a sign-in failure under a live supervisor", func() Facts {
			f := actorTask(cutOff)
			f.Supervision, f.Recovery = supervisedBy("m2/lead"), map[string]string{"w1": recoverOwner}
			return f
		}, assistantwire.TodoListSectionNeedsYou, assistantwire.TodoReasonInterrupted, assistantwire.TodoNextActorOwner},
		{"interrupted, and its supervisor Agent escalated", func() Facts {
			f := actorTask(cutOff)
			f.Supervision = supervisedBy("m2/lead")
			f.Supervision.Escalation = &Escalation{Text: "The vendor API refuses the request", At: hours(-1)}
			return f
		}, assistantwire.TodoListSectionWorking, assistantwire.TodoReasonPersonaWorking, assistantwire.TodoNextActorMain},
		{"interrupted, then parked, then looked at", func() Facts {
			f := actorTask(looked(cutOff))
			f.Supervision = parkedBy("conv_main", 0)
			return f
		}, assistantwire.TodoListSectionWaiting, assistantwire.TodoReasonSomeoneElse, assistantwire.TodoNextActorExternal},
		{"interrupted, and the owner gave it to Main", func() Facts {
			f := actorTask(cutOff)
			f.Handed = Handed{At: hours(0)}
			return f
		}, assistantwire.TodoListSectionWorking, assistantwire.TodoReasonInterrupted, assistantwire.TodoNextActorMain},
		{"interrupted, given to Main, then looked at", func() Facts {
			f := actorTask(looked(cutOff))
			f.Handed = Handed{At: hours(0)}
			return f
		}, assistantwire.TodoListSectionWorking, assistantwire.TodoReasonInterrupted, assistantwire.TodoNextActorMain},
		{"given to Main, then interrupted again", func() Facts {
			f := actorTask(cutOff)
			f.Handed = Handed{At: hours(-2)}
			return f
		}, assistantwire.TodoListSectionNeedsYou, assistantwire.TodoReasonInterrupted, assistantwire.TodoNextActorOwner},
		{"a failed start", failedStart, assistantwire.TodoListSectionNeedsYou, assistantwire.TodoReasonFailedStart, assistantwire.TodoNextActorOwner},
		{"a failed start the owner gave Main", func() Facts {
			f := failedStart()
			f.Handed = Handed{At: hours(0)}
			return f
		}, assistantwire.TodoListSectionWorking, assistantwire.TodoReasonPersonaWorking, assistantwire.TodoNextActorMain},
		{"the owner's own to-do that failed to start, given to Main", func() Facts {
			f := failedStart()
			f.Origin, f.Handed = "", Handed{At: hours(0)}
			return f
		}, assistantwire.TodoListSectionWorking, assistantwire.TodoReasonPersonaWorking, assistantwire.TodoNextActorMain},
		{"given to Main, then failed to start again", func() Facts {
			f := failedStart()
			f.Handed = Handed{At: hours(-2)}
			return f
		}, assistantwire.TodoListSectionNeedsYou, assistantwire.TodoReasonFailedStart, assistantwire.TodoNextActorOwner},
		{"a worker's question to the owner, who wrote to Main about the to-do", func() Facts {
			f := heldQuestion("conv_main", false)
			f.Handed = Handed{At: hours(0)}
			return f
		}, assistantwire.TodoListSectionNeedsYou, assistantwire.TodoReasonAgentAsks, assistantwire.TodoNextActorOwner},
		{"interrupted, then superseded", func() Facts {
			f := actorTask(cutOff)
			f.Supervision, f.DoneAt, f.DoneBy = supervisedBy("conv_main"), at(hours(-1)), doneBySuperseded
			return f
		}, assistantwire.TodoListSectionJustFinished, assistantwire.TodoReasonClosedUnseen, ""},
		{"interrupted while a replacement run works", func() Facts {
			f := actorTask(cutOff)
			f.Agents = append(f.Agents, Agent{MachineID: "m1", SessionID: "w2", Title: "Export fix again"})
			f.Sessions = append(f.Sessions, proto.Session{MachineID: "m1", SessionID: "w2", State: proto.StateWorking,
				Status: proto.StatusWorking, StateSince: hours(-1)})
			return f
		}, assistantwire.TodoListSectionWorking, assistantwire.TodoReasonAgentRunning, assistantwire.TodoNextActorSystem},
		{"interrupted, then another run finished the work", func() Facts {
			f := actorTask(cutOff)
			f.Agents = append(f.Agents, Agent{MachineID: "m1", SessionID: "w2", Title: "Export fix again"})
			f.Sessions = append(f.Sessions, proto.Session{MachineID: "m1", SessionID: "w2", State: proto.StateUnread, StateSince: hours(0)})
			return f
		}, assistantwire.TodoListSectionJustFinished, assistantwire.TodoReasonFinishedUnseen, assistantwire.TodoNextActorMain},
		{"interrupted on its own part, while another run finished its part", func() Facts {
			f := actorTask(cutOff)
			f.Agents[0].Assignment = &Assignment{Title: "The export"}
			f.Agents = append(f.Agents, Agent{MachineID: "m1", SessionID: "w2", Title: "The import"})
			f.Sessions = append(f.Sessions, proto.Session{MachineID: "m1", SessionID: "w2", State: proto.StateUnread, StateSince: hours(0)})
			return f
		}, assistantwire.TodoListSectionNeedsYou, assistantwire.TodoReasonInterrupted, assistantwire.TodoNextActorOwner},
		{"a fault under automatic retry", func() Facts {
			s := cutOff
			s.Work = &proto.WorkState{Phase: proto.WorkBlocked, On: proto.WaitTransient, WakeAt: at(hours(1))}
			s.Wait = &proto.SessionWait{Kind: assistantwire.TodoWaitKindModel, Until: hours(1)}
			return actorTask(s)
		}, assistantwire.TodoListSectionWaiting, assistantwire.TodoReasonBackground, assistantwire.TodoNextActorSystem},
		{"stopped on a usage limit", func() Facts {
			return actorTask(proto.Session{State: proto.StateIdle, TurnError: "usage limit reached",
				TurnErrorKind: proto.TurnErrorUsageLimit, TurnErrorResetsAt: at(hours(2)), StateSince: hours(-1)})
		}, assistantwire.TodoListSectionWaiting, assistantwire.TodoReasonUsageLimit, assistantwire.TodoNextActorSystem},
		{"a queue decision is pending while an Agent works", func() Facts {
			f := actorTask(proto.Session{State: proto.StateWorking, Status: proto.StatusWorking, StateSince: hours(-1)})
			f.Decisions = 1
			return f
		}, assistantwire.TodoListSectionWorking, assistantwire.TodoReasonAgentRunning, assistantwire.TodoNextActorOwner},
		{"parked on someone else", func() Facts {
			f := actorTask(proto.Session{State: proto.StateIdle, StateSince: hours(-4)})
			f.Supervision = parkedBy("m2/lead", -2)
			return f
		}, assistantwire.TodoListSectionWaiting, assistantwire.TodoReasonSomeoneElse, assistantwire.TodoNextActorExternal},
		{"the owner's own to-do", func() Facts {
			return Facts{ID: "todo_own", Title: "Renew the passport", CreatedAt: hours(-6), UpdatedAt: hours(-6)}
		}, assistantwire.TodoListSectionTodo, assistantwire.TodoReasonRest, assistantwire.TodoNextActorOwner},
		{"a concern Main reports on", func() Facts {
			return Facts{ID: "todo_c", Title: "Why did the build slow down?", CreatedAt: hours(-6), UpdatedAt: hours(-6), Kind: kindConcern}
		}, assistantwire.TodoListSectionTodo, assistantwire.TodoReasonRest, assistantwire.TodoNextActorMain},
		{"a supervisor Agent's to-do at rest", func() Facts {
			f := actorTask(proto.Session{State: proto.StateIdle, StateSince: hours(-4)})
			f.Supervision = supervisedBy("m2/lead")
			return f
		}, assistantwire.TodoListSectionTodo, assistantwire.TodoReasonRest, assistantwire.TodoNextActorSupervisor},
		{"a supervisor Agent's to-do at rest once it is gone", func() Facts {
			f := actorTask(proto.Session{State: proto.StateIdle, StateSince: hours(-4)})
			f.Supervision, f.SupervisorGone = supervisedBy("m2/lead"), true
			return f
		}, assistantwire.TodoListSectionTodo, assistantwire.TodoReasonRest, assistantwire.TodoNextActorOwner},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := c.facts()
			v := View(f, testNow)
			if v.Section != c.section || v.Reason != c.reason || v.NextActor != c.want {
				t.Errorf("section %s, reason %s, next actor %q; want %s, %s, %q", v.Section, v.Reason, v.NextActor,
					c.section, c.reason, c.want)
			}
			if c.want != "" && !contains(assistantwire.TodoNextActors, v.NextActor) {
				t.Errorf("next actor %q is not a wire value", v.NextActor)
			}
			if inQueue := v.Section == assistantwire.TodoListSectionNeedsYou; inQueue && v.NextActor != assistantwire.TodoNextActorOwner {
				t.Errorf("in Needs you, yet the move is %q's", v.NextActor)
			}
			if all := Views([]Facts{f}, testNow); all[0].NextActor != v.NextActor {
				t.Errorf("in a list the next actor is %q, alone %q", all[0].NextActor, v.NextActor)
			}
		})
	}
}

// A failed start in a message Main has not begun on is with Main for a while only, and the view says until when.
func TestAFailedStartMainNeverBeganOnIsTheOwnersAgain(t *testing.T) {
	t.Parallel()
	f := failedStart()
	f.Handed = Handed{At: hours(0), Until: hours(1)}
	v := View(f, testNow)
	if v.NextActor != assistantwire.TodoNextActorMain || !v.Since.Equal(hours(0)) || !v.NextChangeAt.Equal(hours(1)) {
		t.Errorf("given to Main: next actor %q since %v, next change at %v", v.NextActor, v.Since, v.NextChangeAt)
	}
	if v = View(f, hours(1)); v.NextActor != assistantwire.TodoNextActorOwner || v.Reason != assistantwire.TodoReasonFailedStart || len(v.Asks) != 1 {
		t.Errorf("once that is over: next actor %q, reason %s, asks %v", v.NextActor, v.Reason, v.Asks)
	}
}

func contains(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

// The old error of a helper that an Agent started says nothing of a task whose worker is at it, or finished a turn after it.
// A failure of anyone else is the task's: of another worker, and of its supervisor Agent.
func TestAHelpersErrorIsTheTasksOnlyWhileNobodyCarriesItOn(t *testing.T) {
	failed := cutOff
	failed.MachineID, failed.SessionID = "m1", "f1"
	works := proto.Session{State: proto.StateWorking, Status: proto.StatusWorking, StateSince: hours(0)}
	for _, c := range []struct {
		name   string
		worker proto.Session
		source string
		want   []string
	}{
		{"a helper, its worker works", works, sourceSpawned, []string{"w1"}},
		{"a helper, its worker finished a turn since", proto.Session{State: proto.StateIdle, Status: proto.StatusIdle, StateSince: hours(0)}, sourceSpawned, []string{"w1"}},
		{"a helper, its worker stopped before", proto.Session{State: proto.StateIdle, Status: proto.StatusIdle, StateSince: hours(-2)}, sourceSpawned, []string{"w1", "f1"}},
		{"a helper, its worker failed as well", cutOff, sourceSpawned, []string{"w1", "f1"}},
		{"another worker", works, "manual", []string{"w1", "f1"}},
		{"its supervisor Agent", works, sourceLeader, []string{"w1", "f1"}},
	} {
		f := actorTask(c.worker)
		f.Agents, f.Sessions = append(f.Agents, Agent{MachineID: "m1", SessionID: "f1", Source: c.source}), append(f.Sessions, failed)
		var got []string
		for _, s := range Accountable(f, testNow) {
			got = append(got, s.SessionID)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: %v answer for it, want %v", c.name, got, c.want)
		}
	}
}

func TestVerifiedWorkBelongsToMainEvenWithASupervisor(t *testing.T) {
	t.Parallel()
	f := actorTask(proto.Session{Status: proto.StatusIdle, State: proto.StateIdle})
	f.Supervision = supervisedBy("box/lead")
	f.Supervision.State = "ready_for_main_closeout"
	if got := View(f, testNow).NextActor; got != "main" {
		t.Fatalf("verified work is with %q, want main", got)
	}
}

func TestDateWaitReturnsToItsKeeperAtExpiry(t *testing.T) {
	t.Parallel()
	f := actorTask(proto.Session{State: proto.StateIdle, Status: proto.StatusIdle})
	f.Supervision = parkedBy("box/lead", -1)
	f.Supervision.Parked.WaitingOn = parkDate
	until := f.Supervision.Parked.Until
	before := View(f, testNow)
	if before.NextActor != "external" || !before.NextChangeAt.Equal(until) || View(f, until).NextActor != "supervisor" {
		t.Fatalf("date wait at %v: %q, next change %v, then %q", until, before.NextActor, before.NextChangeAt, View(f, until).NextActor)
	}
}
