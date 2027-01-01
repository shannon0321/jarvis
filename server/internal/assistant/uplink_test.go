package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/digestfmt"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistant/uplink"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// uplinkRequest is a request of the main conversation whose supervisor Agent s2 the hub attached.
func uplinkRequest(t *testing.T) (s *Service, f *fakeHub, todo Todo, lead TodoAgent) {
	t.Helper()
	st := newMemRepoStore()
	s, f, todo = conclusionServiceOn(t, st, false)
	bindRepos(st, todo.ID, "o/r") // the hub ties pull requests to a to-do by its repositories
	answerGit(f, "", "work")      // and by the branch its Agent's directory is on
	wantSupervisors(t, s)
	listAutoAgents(s, f)
	workerReportedDone(t, s, todo.ID)
	reviewWaits(t, s, todo.ID)
	waitFor(t, "the supervisor Agent", func() bool { cur, _ := s.todoNow(todo.ID); return isMemberSupervised(cur) })
	listAutoAgents(s, f)
	lead, _ = supervisorAgentOf(s, todo.ID)
	return s, f, todo, lead
}

func leadCall(s *Service, lead TodoAgent, name string, args map[string]any) proto.ToolResult {
	raw, _ := json.Marshal(args)
	return s.mcpCall(context.Background(), lead.MachineID, lead.SessionID, name, raw, false)
}

func leadAccepts(t *testing.T, s *Service, lead TodoAgent, id string) {
	t.Helper()
	workerReportedDone(t, s, id)
	res := leadCall(s, lead, "task_review", acceptEveryCriterion(todoNow(s, id)))
	if res.IsError {
		t.Fatalf("accepted: %+v", res)
	}
}

func TestCannotConclusionKeepsTheReasonWithoutPriorSupervisorEvidence(t *testing.T) {
	s, _, todo, lead := uplinkRequest(t)
	ctx := t.Context()
	oldEvidence := "Earlier supervisor completion evidence"
	reason := "The required evidence is now unavailable"
	if _, _, err := s.updateSupervision(ctx, todo.ID, func(v *Supervision) bool {
		applyReviewChecks(v, []ReviewCheck{{Criterion: v.DoneWhen[0], Met: true, Evidence: oldEvidence}}, time.Now(),
			"supervisor:"+leaderRef(lead.MachineID, lead.SessionID))
		return true
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := reviewErr(s, todo.ID, closeTaskArgs("cannot", reason)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the cannot conclusion ask", func() bool {
		a := askOf(s, todo.ID)
		return a != nil && a.Conclusion && a.Outcome == outcomeCannot
	})
	a := askOf(s, todo.ID)
	if a.Reason != reason {
		t.Fatalf("cannot conclusion ask = %+v", a)
	}
	if entry, ok := s.acceptedDigestEntry(ctx, superviseSignal{Todo: todo.ID, Kind: sigAccepted}, ""); !ok ||
		!strings.Contains(entry.Detail, reason) || strings.Contains(entry.Detail, oldEvidence) {
		t.Fatalf("cannot digest entry = %+v (ok=%v)", entry, ok)
	}
}

// settled gives what the hub might still send (a digest waits a moment to gather) the time to arrive.
func settled(s *Service) {
	s.tasks.outcomeRuns.Wait()
	time.Sleep(60 * time.Millisecond)
}

func mainAcceptsVerified(t *testing.T, s *Service, id string) string {
	t.Helper()
	if cur := todoNow(s, id); !cur.AwaitingMain() || cur.DoneAt != nil {
		t.Fatalf("missing pending review: %+v", cur.Supervision)
	}
	out, err := runJSON(t, s, "conv1", "task_review", map[string]any{"todo_id": id, "accept": map[string]any{}})
	if err != nil || !strings.Contains(out, "accepted and closed") || todoNow(s, id).DoneBy != "review" {
		t.Fatalf("Main closeout: %q %v", out, err)
	}
	return out
}

func TestASupervisorSubmitsProofBeforeMainStoresTheConclusion(t *testing.T) {
	s, f, todo, lead := uplinkRequest(t)
	leadAccepts(t, s, lead, todo.ID)
	s.sendDigest(t.Context())
	if got := f.notices(); len(got) != 1 || !strings.Contains(got[0], sigMainCloseout) || !strings.Contains(got[0], "verified: ") || askOf(s, todo.ID) != nil {
		t.Fatalf("Main needs proof before the card: %q", got)
	}
	mainAcceptsVerified(t, s, todo.ID)
	a := askOf(s, todo.ID)
	if a == nil || !a.Conclusion || !a.NoCard || a.Outcome != outcomeDone || a.AcceptedAt.IsZero() || !a.BySupervisor {
		t.Fatalf("ask: %+v", a)
	}
	facts := s.completionFacts(t.Context(), todoNow(s, todo.ID))
	if len(facts.Criteria) == 0 || !strings.Contains(facts.Criteria[0].Evidence, "verified: ") {
		t.Fatalf("missing proof: %+v", facts)
	}
}

func TestTheHubsVerificationOfASupervisorRunRootRequiresMain(t *testing.T) {
	s, f, todo, _ := uplinkRequest(t)
	s.acceptanceFetcher = testHTTPFetch(passingHTTP)

	deliveryOn(t, s)
	s.setTaskStage(context.Background(), todo.ID, "review", "https://github.com/o/r/pull/9")
	if _, err := declareChecks(s, todo.ID, bothTyped); err != nil {
		t.Fatal(err)
	}
	reviewWaits(t, s, todo.ID)
	s.tasks.outcomeRuns.Wait()
	cur := todoNow(s, todo.ID)
	if !cur.AwaitingMain() || cur.Supervision.LastReview().By != reviewerHub {
		t.Fatalf("hub review: %+v", cur.Supervision)
	}
	s.sendDigest(t.Context())
	if got := f.notices(); len(got) != 1 || !strings.Contains(got[0], sigMainCloseout) || !strings.Contains(got[0], "pull/9") {
		t.Fatalf("Main: %q", got)
	}
	mainAcceptsVerified(t, s, todo.ID)
	cur = todoNow(s, todo.ID)
	a := askOf(s, todo.ID)
	if a == nil || !a.Conclusion || !a.NoCard || a.Outcome != outcomeDone {
		t.Fatalf("the ask: %+v", a)
	}
	facts := s.completionFacts(context.Background(), cur)
	if !strings.Contains(facts.PR, "pull/9") || len(facts.Criteria) == 0 {
		t.Fatalf("completionFacts missing PR/criteria: %+v", facts)
	}
}

func TestAPieceUnderAnOpenParentClosesWithoutWakingMainOrAConclusion(t *testing.T) {
	s, f := newQuietService(t)
	ctx := context.Background()
	root, err := s.createTodo(ctx, "login rework", "all of it", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, title := range []string{"page", "tests"} {
		raw, _ := json.Marshal(map[string]any{"tasks": []map[string]any{{"title": title, "prompt": title, "machine": "box", "cwd": "/code/app",
			"role": "worker", "part_of": root.ID, "done_when": []string{title + " done"}}}})
		if _, err := s.toolTaskPlan(ctx, "conv1", raw); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, "both pieces to run", func() bool { return f.agentCount() == 2 })
	waitFor(t, "both links", func() bool {
		n := 0
		for _, c := range s.todosOf(ctx, "*") {
			if c.PartOf == root.ID && len(c.Agents) == 1 {
				n++
			}
		}
		return n == 2
	})
	wantSupervisors(t, s)
	listAutoAgents(s, f)
	var piece Todo
	for _, c := range s.todosOf(ctx, "*") {
		if c.PartOf == root.ID && c.Title == "page" {
			piece = c
		}
	}
	reviewWaits(t, s, piece.ID)
	waitFor(t, "the request's supervisor", func() bool { _, ok := supervisorAgentOf(s, root.ID); return ok })
	lead, _ := supervisorAgentOf(s, root.ID)
	waitFor(t, "the piece adopted", func() bool {
		cur := todoNow(s, piece.ID)
		return cur.Supervision != nil && cur.Supervision.Supervisor == leaderRef(lead.MachineID, lead.SessionID)
	})
	listAutoAgents(s, f)
	n := len(f.notices())
	leadAccepts(t, s, lead, piece.ID)
	s.sendDigest(ctx)
	if cur := todoNow(s, piece.ID); cur.DoneBy != "review" || cur.Supervision.LastReview().Reviewer != leaderRef(lead.MachineID, lead.SessionID) || askOf(s, piece.ID) != nil {
		t.Fatalf("not closed by its supervisor, or with a conclusion of its own: %+v", cur.Supervision)
	}
	if got := f.notices()[n:]; len(got) != 0 || len(eventsOf(testEvents(s), taskReviewedEvent)) != 1 {
		t.Fatalf("Main was woken for it, or it was counted twice: %q", got)
	}
}

func TestSupervisorHandoffOnSubtaskAcceptance(t *testing.T) {
	for _, tc := range []struct {
		name, sibling string
		wake          bool
	}{
		{"last active piece", "waiting", false},
		{"explicit wake during parallel work", "working", true},
		{"explicit wake with waiting sibling", "waiting", true},
		{"sibling just unblocked", "after", false},
		{"parent closeout takes over", "closed", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, f, parent, parts := seatRequest(t, nil, "report", "release")
			_, lead := attach(t, s, f, parent.ID)
			holdDigests(s)
			id, other := parts[0].ID, parts[1].ID
			switch tc.sibling {
			case "closed":
				leadAccepts(t, s, lead, other)
			case "waiting", "after":
				wait := map[string]any{"in": "1h", "label": "Release window"}
				if tc.sibling == "after" {
					wait = map[string]any{"in": "1h", "after": []string{id}}
				}
				res := leadCall(s, lead, "task_review", map[string]any{"todo_id": other, "wait": wait})
				if res.IsError || todoNow(s, other).Supervision.Parking() == nil {
					t.Fatalf("park: %s", resultText(res))
				}
			}
			if tc.wake {
				if _, _, err := s.updateSupervision(t.Context(), id, func(v *Supervision) bool { v.OnDone = uplink.OnDoneWake; return true }); err != nil {
					t.Fatal(err)
				}
			}
			n := len(f.noticesTo("conv1"))
			workerReportedDone(t, s, id)
			res := leadCall(s, lead, "task_review", acceptEveryCriterion(todoNow(s, id)))
			if res.IsError || !strings.Contains(resultText(res), "accepted and closed") || strings.Contains(resultText(res), "not woken") {
				t.Fatalf("acceptance receipt: %s", resultText(res))
			}
			flushParentCloseoutDigest(s)
			flushParentCloseoutDigest(s)
			got := f.noticesTo("conv1")[n:]
			if len(got) != 0 {
				t.Fatalf("supervisor acceptance woke Main: %q", got)
			}
			if tc.sibling == "closed" {
				return
			}
			if todoNow(s, parent.ID).DoneAt != nil || todoNow(s, other).DoneAt != nil || askOf(s, id) != nil {
				t.Fatal("the handoff closed other work or sent an owner card")
			}
		})
	}
}

func TestTheOwnersConfirmationIsKeptWhenASupervisorAgentAccepts(t *testing.T) {
	for _, owner := range []bool{false, true} {
		t.Run(fmt.Sprint("owner verifies ", owner), func(t *testing.T) {
			s, _, todo, lead := uplinkRequest(t)
			if owner {
				todoEdit := s.todos.Edit()
				todoEdit.Item(todo.ID).Priority = "high"
				todoEdit.Close()
			}
			leadAccepts(t, s, lead, todo.ID)
			mainAcceptsVerified(t, s, todo.ID)
			s.verifySupervisedAsks(t.Context())
			a := askOf(s, todo.ID)
			if a == nil || !a.Conclusion {
				t.Fatalf("no conclusion ask: %+v", a)
			}
			if owner && (!a.AcceptedAt.IsZero() || waitingForOwner(s) != 1) {
				t.Fatalf("a high-priority to-do's confirmation is not asked: %+v, %d waiting", a, waitingForOwner(s))
			}
			if !owner && (a.AcceptedAt.IsZero() || waitingForOwner(s) != 0) {
				t.Fatalf("the supervisor's own check left the owner a task: %+v", a)
			}
		})
	}
}

func TestOnDoneWakeSendsTheConversationAboveExactlyOneMessage(t *testing.T) {
	s, f, todo, lead := uplinkRequest(t)
	if _, _, err := s.updateSupervision(context.Background(), todo.ID, func(v *Supervision) bool { v.OnDone = uplink.OnDoneWake; return true }); err != nil {
		t.Fatal(err)
	}
	res := leadCall(s, lead, "task_review", acceptEveryCriterion(todoNow(s, todo.ID)))
	if res.IsError || !strings.Contains(resultText(res), "still open") || !strings.Contains(resultText(res), "for Main, which closes this one") {
		t.Fatalf("unexpected receipt: %+v", res)
	}
	s.sendDigest(t.Context())
	mainAcceptsVerified(t, s, todo.ID)
	s.sendDigest(t.Context())
	if got := f.notices(); len(got) != 1 || !strings.Contains(got[0], sigMainCloseout) || !strings.Contains(got[0], todo.Title) {
		t.Fatalf("wakes: %q", got)
	}
}

func TestOnDoneIsKeptOnTheLedgerFromThePlan(t *testing.T) {
	s, f := newQuietServiceOn(t, nil)
	f.judge = `{"verdict":"done","reason":"ok"}`
	plan := func(onDone string) error {
		raw, _ := json.Marshal(map[string]any{"tasks": []map[string]any{{"title": "wake task", "prompt": "do it", "role": "worker", "machine": "box", "cwd": "/code/app",
			"done_when": []string{"done"}, "on_done": onDone}}})
		_, err := s.toolTaskPlan(context.Background(), "conv1", raw)
		return err
	}
	if err := plan("always"); err == nil || !strings.Contains(err.Error(), "on_done") {
		t.Fatalf("a value that is no wake: %v", err)
	}
	if err := plan("wake"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the to-do", func() bool { return len(s.todosOf(context.Background(), "*")) == 1 && onlyTodo(s).Supervision != nil })
	if got := onlyTodo(s).Supervision.OnDone; got != "wake" {
		t.Fatalf("on_done on the ledger: %q", got)
	}
}

func TestGoldenSuperviseAccepted(t *testing.T) {
	entry := prompts.SuperviseEntry{ID: "todo_example1", Title: "Fix the login crash", Kind: sigAccepted,
		Detail: prompts.RenderTodoAccepted(prompts.TodoAccepted{By: uplink.BySupervisor, Agent: "s2", PR: "https://github.com/o/r/pull/9", PRState: "merged",
			Pieces: []prompts.TodoAcceptedPiece{{Title: "tests", Verdict: "accepted"}}}),
		Criteria: []prompts.SuperviseCriterion{{Text: "The PR is merged", State: "met", Evidence: "merged at 10:02", By: "hub"}}}
	golden(t, "supervise.accepted", prompts.RenderSupervise(prompts.Supervise{Entries: digestfmt.Sorted([]prompts.SuperviseEntry{entry})}))
	for _, outcome := range []string{"cancelled", "cannot"} {
		entry.Detail = prompts.RenderTodoAccepted(prompts.TodoAccepted{Outcome: outcome, Reason: "the repository is archived"})
		golden(t, "supervise."+outcome, prompts.RenderSupervise(prompts.Supervise{Entries: digestfmt.Sorted([]prompts.SuperviseEntry{entry})}))
	}
}

// Where a supervisor Agent checked the work, Main hears what that one found. The owner is still sent to the words of the
// Agent that did it, so the message says where they are.
func TestMainIsToldWhereTheCheckedWorkIs(t *testing.T) {
	s, f, todo, lead := uplinkRequest(t)
	worker := lastAgent(todoNow(s, todo.ID))
	f.setItems(proto.Item{ID: "ask", Seq: 1, Role: "user", Kind: proto.KindText, Text: "Design the export"},
		proto.Item{ID: "design#0", Seq: 2, Role: "assistant", Kind: proto.KindText, Text: "Option B, in full."})
	leadAccepts(t, s, lead, todo.ID)
	s.sendDigest(t.Context())
	told := strings.Join(f.noticesTo("conv1"), "\n")
	if want := "Its worker's last reply: /s/" + worker.MachineID + "/" + worker.SessionID + "?at=design%230"; worker.SessionID == lead.SessionID ||
		!strings.Contains(told, "signal="+sigMainCloseout) || !strings.Contains(told, want) || !strings.Contains(told, "Never tell it again.") {
		t.Fatalf("Main's closeout lacks %q:\n%s", want, told)
	}
}

// A supervisor's fresh_required pass reaches Main's closeout: the digest says how long accept: {} takes it over, and once
// the probe has expired Main is told to send a new probe, which its acceptance then carries.
func TestMainTakesOverTheCloseoutSupervisorsFreshProbeOnlyInTime(t *testing.T) {
	for _, late := range []bool{false, true} {
		t.Run(fmt.Sprintf("late=%v", late), func(t *testing.T) {
			s, _, todo, lead := uplinkRequest(t)
			args := acceptEveryCriterion(todoNow(s, todo.ID))
			args["verification"] = []map[string]any{{"criterion": 1, "subject_fingerprint": "deploy-7", "policy": "fresh_required",
				"result": "pass", "proof": "HTTP 200 from the deployed page"}}
			if res := leadCall(s, lead, "task_review", args); res.IsError || !todoNow(s, todo.ID).AwaitingMain() {
				t.Fatalf("submit: %s", resultText(res))
			}
			if late {
				// The probe has outlived its ttl: the review's grace no longer covers it (the grace's own end is
				// criteria's TestAFreshPassIsHandedOverOnlyFromTheCloseoutSupervisorInTime). The observation is aged in
				// memory, as time would age it: a ledger write of evidence would itself withdraw the closeout.
				cur := todoNow(s, todo.ID)
				v := *cur.Supervision
				v.CriterionEvidence = slices.Clone(v.CriterionEvidence)
				v.CriterionEvidence[0].VerifiedAt, v.CriterionEvidence[0].TTL = v.CriterionEvidence[0].VerifiedAt.Add(-2*time.Minute), 60
				cur.Supervision = &v
				putTodo(s, cur)
				if !todoNow(s, todo.ID).AwaitingMain() {
					t.Fatal("aging the probe withdrew the closeout")
				}
			}
			entry, ok := s.digestEntry(t.Context(), superviseSignal(supervision.CloseoutSignal(todo.ID, *todoNow(s, todo.ID).Supervision.LastReview())), "")
			want := "criterion 1: nothing for 10 more minutes"
			if late {
				want = "criterion 1: a new probe in verification"
			}
			if msg := prompts.RenderSupervise(prompts.Supervise{Entries: []prompts.SuperviseEntry{entry}}); !ok || !strings.Contains(msg, want) {
				t.Fatalf("Main's closeout lacks %q (ok=%v):\n%s", want, ok, msg)
			}
			if !late {
				mainAcceptsVerified(t, s, todo.ID)
				return
			}
			out, err := runJSON(t, s, "conv1", "task_review", map[string]any{"todo_id": todo.ID, "accept": map[string]any{}})
			if err == nil || !strings.Contains(err.Error(), "criterion 1: fresh_required: run a new probe") || todoNow(s, todo.ID).DoneAt != nil {
				t.Fatalf("a stale handoff was accepted: %s %v", out, err)
			}
			probe := map[string]any{"criterion": 1, "subject_fingerprint": "deploy-7", "policy": "fresh_required", "result": "pass", "proof": "HTTP 200 again"}
			if out, err := runJSON(t, s, "conv1", "task_review", map[string]any{"todo_id": todo.ID, "accept": map[string]any{},
				"verification": []any{probe}}); err != nil || !strings.Contains(out, "accepted and closed") {
				t.Fatalf("Main's new probe: %s %v", out, err)
			}
		})
	}
}

func TestMainReviewReturnsOpenWorkToSupervisor(t *testing.T) {
	for _, tc := range []struct {
		name, action, sibling string
		want                  int
	}{
		{"accept", "accept", "pending", 1},
		{"close", "close", "pending", 1},
		{"repeated close", "twice", "pending", 1},
		{"held question", "accept", "question", 1},
		{"unlinked blocker", "direct", "pending", 1},
		{"rework with pending review", "rework", "pending", 0},
		{"rework alone", "rework", "", 0},
		{"other work", "accept", "running", 1},
		{"external wait", "accept", "parked", 1},
		{"last piece", "accept", "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			s, f, root, _ := seatRequest(t, nil)
			if err := s.superviseTodo(ctx, root.ID, "conv1", []string{"Release checked"}, 0); err != nil {
				t.Fatal(err)
			}
			piece := planWithTool(t, s, f, part(root.ID, "release", nil))
			var sibling Todo
			if tc.sibling != "" {
				sibling = planWithTool(t, s, f, part(root.ID, "verify", nil))
			}
			_, lead := attach(t, s, f, root.ID)
			freezeDigestTimers(ctx, s)
			switch tc.sibling {
			case "question":
				ix := proto.Interaction{ID: "question", Kind: proto.IxQuestion, MachineID: "box", SessionID: sibling.Agents[0].SessionID,
					CreatedAt: time.Now(), SupervisorPending: true, Questions: []proto.Question{{Question: "Which build?"}}}
				putPending(s, &pending{ix: ix, told: true, route: &askRoute{todo: sibling.ID, to: leaderRef(lead.MachineID, lead.SessionID)}})
			case "parked":
				wait := map[string]any{"in": "1h", "label": "Release window"}
				if res := leadCall(s, lead, "task_review", map[string]any{"todo_id": sibling.ID, "wait": wait}); res.IsError {
					t.Fatal(resultText(res))
				}
			case "pending":
				// The supervisor has seen this delivery and left it pending without a timer or an explicit dependency.
				if _, _, err := s.updateSupervision(ctx, sibling.ID, func(v *Supervision) bool {
					v.State, v.NextCheckAt, v.CheckNote = reviewPending, nil, ""
					return true
				}); err != nil {
					t.Fatal(err)
				}
			}
			if tc.action != "direct" {
				reservePiece(s, piece.ID)
				leadAccepts(t, s, lead, piece.ID)
				s.sendDigest(ctx)
				if !todoNow(s, piece.ID).AwaitingMain() || len(supervisionTo(f, "conv1", sigMainCloseout)) != 1 {
					t.Fatal("owner reservation did not reach Main for closeout")
				}
			}
			now := time.Now()
			rows := []proto.Session{workerRow(lead, proto.StatusIdle, now), workerRow(piece.Agents[0], proto.StatusIdle, now)}
			if tc.sibling != "" {
				rows = append(rows, workerRow(sibling.Agents[0], proto.StatusIdle, now))
			}
			f.setSessions("box", rows...)
			before := len(sendsTo(f, lead.MachineID, lead.SessionID))
			switch tc.action {
			case "rework":
				if _, err := runJSON(t, s, "conv1", "task_review", reworkOneGap(piece.ID, "Verify the result")); err != nil {
					t.Fatal(err)
				}
				if todoNow(s, piece.ID).ReviewState() != reviewRework || len(sendsTo(f, "box", piece.Agents[0].SessionID)) != 1 {
					t.Fatal("rework did not go to the worker")
				}
			case "accept":
				mainAcceptsVerified(t, s, piece.ID)
			default:
				closePiece := func() {
					t.Helper()
					if _, err := runJSON(t, s, "conv1", "task_review", closeTaskArgsFor(piece.ID, "unwanted", "Window ended")); err != nil {
						t.Fatal(err)
					}
				}
				closePiece()
				if tc.action == "twice" {
					closePiece()
				}
			}
			if tc.action != "rework" && todoNow(s, piece.ID).DoneAt == nil {
				t.Fatal("Main did not close the piece")
			}
			s.sendDigest(ctx)
			s.sendDigest(ctx)
			if tc.sibling == "pending" {
				other := todoNow(s, sibling.ID)
				if other.Supervision.ControlPhaseFor(other) != supervision.ReadyForReview || other.Supervision.NextCheckAt != nil || todoNow(s, root.ID).Supervision.NextCheckAt != nil {
					t.Fatal("expected a pending sibling and no scheduled check")
				}
			}
			got := sendsTo(f, lead.MachineID, lead.SessionID)[before:]
			if tc.sibling == "" && tc.action == "accept" {
				// The last handoff and parent decision share one delivery.
				if len(got) != 1 || !hasSignal(got[0], sigParentCloseout) || !hasSignal(got[0], "accepted") {
					t.Fatalf("want one handoff with the parent decision, got %q", got)
				}
				return
			}
			if len(got) != tc.want || tc.want == 1 && (!hasSignal(got[0], "accepted") || !strings.Contains(got[0], piece.ID) || !strings.Contains(got[0], "Main")) {
				t.Fatalf("supervisor wakes = %d, want %d with Main's closeout for %s: %q", len(got), tc.want, piece.ID, got)
			}
		})
	}
}

func TestMainReviewDeliveryStallBelongsToOpenParent(t *testing.T) {
	ctx := t.Context()
	s, f, root, parts := seatRequest(t, nil, "first", "second")
	_, lead := attach(t, s, f, root.ID)
	freezeDigestTimers(ctx, s)
	f.setSessions("box", workerRow(lead, proto.StatusIdle, time.Now()))
	failSends(f, fmt.Errorf("delivery refused"))
	if _, err := runJSON(t, s, "conv1", "task_review", closeTaskArgsFor(parts[0].ID, "unwanted", "Window ended")); err != nil {
		t.Fatal(err)
	}
	s.sendDigest(ctx)
	g, ok := s.waitsForSupervisor(root.ID)
	if !ok || g.Kind != "accepted" {
		t.Fatal("the parent stall watch cannot see the failed handoff")
	}
	failSends(f, nil)
	now := g.Delivery.Since.Add(supervision.StallRecoverWithin)
	s.stallWatch(ctx, todoNow(s, root.ID), nil, machineSessions{}, now, func() time.Duration { return 0 }, false, false)
	if st, shown := s.supervise.stalls.Of(root.ID); !shown || st.Reason != supervision.StallWaitOverdue || !st.Escalated {
		t.Fatalf("expected an overdue handoff to the listed supervisor: %+v", st)
	}
	if _, waiting := s.waitsForSupervisor(root.ID); waiting {
		t.Fatal("the failed handoff kept retrying after escalation")
	}
}

func TestMainReviewHandoffsKeepDistinctDecisionsAndRecheckTheRecipient(t *testing.T) {
	for _, scenario := range []string{"accept then rework", "parent awaiting an answer"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := t.Context()
			s, f, root, parts := seatRequest(t, nil, "other")
			release := func(name string) Todo {
				return planWithTool(t, s, f, part(root.ID, name, nil))
			}
			first, second := release("first"), release("second")
			_, lead := attach(t, s, f, root.ID)
			freezeDigestTimers(ctx, s)
			reservePiece(s, first.ID, second.ID)
			leadAccepts(t, s, lead, first.ID)
			leadAccepts(t, s, lead, second.ID)
			s.sendDigest(ctx)
			now := time.Now()
			f.setSessions("box", workerRow(lead, proto.StatusIdle, now), workerRow(second.Agents[0], proto.StatusIdle, now),
				workerRow(parts[0].Agents[0], proto.StatusWorking, now))
			mainAcceptsVerified(t, s, first.ID)
			switch scenario {
			case "accept then rework":
				if _, err := runJSON(t, s, "conv1", "task_review", reworkOneGap(second.ID, "Check again")); err != nil {
					t.Fatal(err)
				}
			case "parent awaiting an answer":
				if res := leadCall(s, lead, "report_to_supervisor", map[string]any{"todo_id": root.ID, "kind": "question", "text": "Which release window?"}); res.IsError {
					t.Fatal(resultText(res))
				}
				failSends(f, fmt.Errorf("delivery refused"))
			}
			s.sendDigest(ctx)
			got := sendsTo(f, lead.MachineID, lead.SessionID)
			if scenario == "accept then rework" {
				if len(got) != 1 || !strings.Contains(got[0], first.ID) {
					t.Fatalf("the later rework displaced the closeout: %q", got)
				}
			} else if len(got) != 0 {
				t.Fatalf("unexpected handoff: %q", got)
			}
		})
	}
}

func TestMainReviewWakesSupervisorOnceAfterOpenTurn(t *testing.T) {
	for _, tc := range []struct {
		name, status string
		nodeQueues   bool
	}{
		{"queued by node", proto.StatusWorking, true},
		{"busy until turn ends", proto.StatusWorking, false},
		{"blocked until answered", proto.StatusBlocked, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			s, f, root, parts := seatRequest(t, nil, "verify")
			piece := planWithTool(t, s, f, part(root.ID, "release", nil))
			_, lead := attach(t, s, f, root.ID)
			freezeDigestTimers(ctx, s)
			s.reviewStoppedWorkers(ctx, todoNow(s, parts[0].ID))
			reservePiece(s, piece.ID)
			leadAccepts(t, s, lead, piece.ID)
			s.sendDigest(ctx)

			now := time.Now()
			turn := workerRow(lead, tc.status, now)
			turn.Facets = &proto.SessionFacets{Turn: &proto.TurnState{ID: "checking", Open: true, StartedAt: now}}
			sibling := workerRow(parts[0].Agents[0], proto.StatusIdle, now)
			f.setSessions("box", turn, sibling)
			// A node can queue session.send behind its turn or explicitly refuse it as busy.
			f.answerNode(DeviceSessionSend, func(machine string, raw json.RawMessage) (any, error) {
				var in struct {
					ID   string `json:"session_id"`
					Text string `json:"text"`
				}
				if err := json.Unmarshal(raw, &in); err != nil {
					return nil, err
				}
				if machine != lead.MachineID || in.ID != lead.SessionID {
					t.Errorf("unexpected recipient %s/%s", machine, in.ID)
				}
				if !tc.nodeQueues {
					return nil, &rpc.Error{Code: assistantwire.CodeConversationBusy, Data: json.RawMessage(`{"delivered":"none"}`)}
				}
				row := &f.sessions[machine][0]
				row.Queued = append(row.Queued, in.Text)
				return map[string]bool{"ok": true, "queued": true}, nil
			})
			mainAcceptsVerified(t, s, piece.ID)
			s.sendDigest(ctx)
			open, _ := s.session(ctx, lead.MachineID, lead.SessionID)
			handoff := superviseSignal{Todo: root.ID, Kind: sigAccepted, Key: pieceChangeKey(todoNow(s, piece.ID))}
			s.supervise.mu.Lock()
			pending := s.supervise.HasPending(handoff.id(), handoff.Key)
			waiting := s.supervise.Pending[supervision.ReceiptSlot(handoff.id(), handoff.Key)].Delivery
			s.supervise.mu.Unlock()
			if tc.nodeQueues && (waiting == nil || !waiting.AwaitingApplication || waiting.ID == "" || !waiting.Since.IsZero()) {
				t.Fatalf("native queue lost its receipt identity or reported an outage: %+v", waiting)
			}
			if (len(open.Queued) == 1) != tc.nodeQueues || pending == tc.nodeQueues {
				t.Fatalf("open turn: node queued %d, outbox pending %v", len(open.Queued), pending)
			}

			// A long native turn is not a failed delivery. A sweep must leave the wake intact.
			later := now.Add(supervision.StallRecoverWithin + time.Minute)
			s.stallWatch(ctx, todoNow(s, root.ID), nil, machineSessions{}, later, func() time.Duration { return 0 }, false, false)
			if st, _ := s.supervise.stalls.Of(root.ID); st.Escalated {
				t.Fatalf("busy supervisor was declared unreachable: %+v", st)
			}

			// Finish the native turn. Only the side still holding the message may deliver it.
			f.answerNode(DeviceSessionSend, nil)
			f.setSessions("box", workerRow(lead, proto.StatusIdle, now), sibling)
			before := len(sendsTo(f, lead.MachineID, lead.SessionID))
			s.sendDigest(ctx)
			s.sendDigest(ctx)
			got := append(open.Queued, sendsTo(f, lead.MachineID, lead.SessionID)[before:]...)
			if len(got) != 1 || !hasSignal(got[0], "accepted") || !strings.Contains(got[0], piece.ID) {
				t.Fatalf("after turn: want one handoff, got %q", got)
			}
		})
	}
}

func reservePiece(s *Service, ids ...string) {
	e := s.todos.Edit()
	defer e.Close()
	for _, id := range ids {
		e.Item(id).Priority = "high"
	}
}

func TestQueuedWorkerQuestionKeepsItsReceiptWhenAnotherArrives(t *testing.T) {
	t.Parallel()
	a := superviseSignal{Todo: "task", Session: "worker", Kind: sigWorkerInput, Report: upReportQuestion, Key: "a", Detail: "First question"}
	b := a
	b.Key, b.Detail = "b", "Second question"
	var q supervision.Queue[superviseSignal]
	q.Init()
	pending := map[string]superviseSignal{a.id(): a}
	save := func(apply func(map[string]superviseSignal)) { apply(pending) }
	a.Delivery = &supervision.Delivery{To: "leader", ID: "first", Tries: 1, AwaitingApplication: true}
	q.RestoreDigestLocked([]superviseSignal{a}, save)
	if !q.AdmitLocked(nil, b, false, save) {
		t.Fatal("follow-up was not admitted")
	}
	if len(pending) != 2 || !q.HasPending(b.id(), b.Key) || pending[b.id()].Delivery != nil || pending[b.id()].Detail != b.Detail {
		t.Fatalf("follow-up inherited the prior question: %+v", pending)
	}
	if waiting := pending[a.id()].Delivery; waiting == nil || !waiting.AwaitingApplication || waiting.ID != "first" {
		t.Fatalf("lost first receipt: %+v", pending)
	}
	if q.AdmitLocked(nil, superviseSignal{Todo: "task", Session: "worker", Kind: sigWorkerInput, Report: upReportQuestion, Key: "a"}, false, save) {
		t.Fatal("waiting question re-admitted")
	}
	supervision.AckQueuedPending(pending, []superviseSignal{a})
	if len(pending) != 1 || pending[b.id()].Key != b.Key {
		t.Fatalf("first receipt retired follow-up: %+v", pending)
	}
}
