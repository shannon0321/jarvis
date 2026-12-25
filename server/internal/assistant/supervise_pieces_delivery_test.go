package assistant

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// piecesRequest is a request root of the main conversation with two planned pieces (page, tests; part_of through
// task_plan as the model does it), under the setting auto. ownAgent gives the root an Agent of its own too (a root with
// its own criteria and pieces). Nothing is attached yet.
func piecesRequest(t *testing.T, ownAgent bool) (s *Service, f *fakeHub, root Todo, pieces map[string]Todo) {
	t.Helper()
	s, f = newQuietService(t)
	ctx := context.Background()
	quickDigest(s, time.Minute)
	var err error
	if root, err = s.createTodo(ctx, "login rework", "all of it", "conv1", ""); err != nil {
		t.Fatal(err)
	}
	if ownAgent {
		raw, _ := json.Marshal(map[string]any{"tasks": []map[string]any{{"title": "own", "prompt": "own", "machine": "box", "cwd": "/code/app",
			"role": "worker", "todo_id": root.ID, "done_when": []string{"own done"}}}})
		if _, err := s.toolTaskPlan(ctx, "conv1", raw); err != nil {
			t.Fatal(err)
		}
	}
	plan := func(title string) {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{"tasks": []map[string]any{{"title": title, "prompt": title, "machine": "box", "cwd": "/code/app",
			"role": "worker", "part_of": root.ID, "done_when": []string{title + " done"}}}})
		if _, err := s.toolTaskPlan(ctx, "conv1", raw); err != nil {
			t.Fatal(err)
		}
	}
	plan("page")
	plan("tests")
	want := 2
	if ownAgent {
		want = 3
	}
	waitFor(t, "the workers", func() bool { return f.agentCount() == want })
	waitFor(t, "the links", func() bool {
		n := 0
		for _, c := range s.todosOf(ctx, "*") {
			n += len(c.Agents)
		}
		return n == want
	})
	wantSupervisors(t, s)
	pieces = map[string]Todo{}
	for _, c := range s.todosOf(ctx, "*") {
		if c.PartOf == root.ID {
			pieces[c.Title] = c
		}
	}
	return s, f, root, pieces
}

// supervisorOnline lists the workers and the supervisor sessions the fake hub will start on their machine.
func supervisorOnline(s *Service, f *fakeHub) {
	listAutoAgents(s, f)
	f.mu.Lock()
	defer f.mu.Unlock()
	sessions := f.sessions["box"]
	for _, id := range []string{"s3", "s4", "s5", "s6", "s7", "s8", "s9"} {
		if !slices.ContainsFunc(sessions, func(s proto.Session) bool { return s.SessionID == id }) {
			sessions = append(sessions, proto.Session{SessionID: id, MachineID: "box", Agent: "claude", Status: proto.StatusIdle, UpdatedAt: time.Now()})
		}
	}
	f.sessions["box"] = sessions
}

// toldTo counts the signal kinds each to-do's entries had in what the supervisor Agent lead was told, over both of the
// ways a message goes into a session.
func toldTo(f *fakeHub, lead TodoAgent) map[string]int {
	out := map[string]int{}
	for _, text := range append(sendsTo(f, lead.MachineID, lead.SessionID), f.noticesTo(lead.SessionID)...) {
		for _, m := range toldRe.FindAllStringSubmatch(text, -1) {
			for _, kind := range strings.Split(strings.ReplaceAll(m[2], " ", ""), ",") {
				out[m[1]+" "+kind]++
			}
		}
	}
	return out
}

// noLeaderQueue fails when a message waits in the relay queue for a conversation whose id is a supervisor reference.
func noLeaderQueue(t *testing.T, s *Service) {
	t.Helper()
	s.relays.mu.Lock()
	defer s.relays.mu.Unlock()
	for to, q := range s.relays.st.Queue {
		if s.isLeaderRef(to) && len(q) > 0 {
			t.Errorf("%d message(s) wait for the conversation %q, which is a supervisor reference", len(q), to)
		}
	}
}

// piecesFlush attaches nothing by itself: it digests until every pending signal is gone.
func piecesFlush(t *testing.T, s *Service, f *fakeHub) {
	t.Helper()
	waitFor(t, "the digest", func() bool {
		if s.taskStarting.Load() != 0 {
			return false
		}
		supervisorOnline(s, f)
		s.sendDigest(context.Background())
		s.supervise.mu.Lock()
		defer s.supervise.mu.Unlock()
		return len(s.supervise.Pending) == 0
	})
}

// attached digests until the request root has its supervisor Agent, which has taken its pieces over.
func attached(t *testing.T, s *Service, f *fakeHub, root Todo) TodoAgent {
	t.Helper()
	var lead TodoAgent
	waitFor(t, "the request's supervisor", func() bool {
		supervisorOnline(s, f)
		s.sendDigest(context.Background())
		var ok bool
		lead, ok = supervisorAgentOf(s, root.ID)
		return ok && s.taskStarting.Load() == 0
	})
	return lead
}

func pieceReport(s *Service, td Todo, kind string) {
	s.signal(superviseSignal{Todo: td.ID, Kind: sigWorkerInput, Report: kind, Session: td.Agents[0].SessionID, Machine: td.Agents[0].MachineID, Key: "r-" + td.ID + kind})
}

// Case 1: a pure container root with two pieces; the first piece's review attaches the supervisor.

// pending puts the review of td in front of its supervisor and raises it.
func pieceReview(t *testing.T, s *Service, td Todo) {
	t.Helper()
	if _, _, err := s.updateSupervision(context.Background(), td.ID, func(v *Supervision) bool { v.State = reviewPending; return true }); err != nil {
		t.Fatal(err)
	}
	cur, _ := s.todoNow(td.ID)
	s.signal(superviseSignal{Todo: cur.ID, Kind: sigWorkerStopped, Key: reviewKey(cur.Supervision)})
}

func wantOnce(t *testing.T, told map[string]int, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if told[w] != 1 {
			t.Errorf("%s reached the supervisor Agent %d times, want once (told: %v)", w, told[w], told)
		}
	}
}

// Case 2: a root with an Agent of its own and a piece: the piece's three kinds and the root's own Agent's question.

// Case 3: a piece planned after the supervisor was attached names it from its creation; its first report reaches it.
func TestAPieceAddedAfterTheAttachReportsToTheSupervisorAgent(t *testing.T) {
	s, f, root, pieces := piecesRequest(t, false)
	ctx := context.Background()
	pieceReview(t, s, pieces["page"])
	lead := attached(t, s, f, root)
	piecesFlush(t, s, f)
	raw, _ := json.Marshal(map[string]any{"tasks": []map[string]any{{"title": "docs", "prompt": "docs", "machine": "box", "cwd": "/code/app",
		"role": "worker", "part_of": root.ID, "supervisor": true, "done_when": []string{"docs done"}}}})
	if _, err := s.toolTaskPlan(ctx, "conv1", raw); err != nil {
		t.Fatal(err)
	}
	var docs Todo
	waitFor(t, "the late piece and its Agent", func() bool {
		for _, c := range s.todosOf(ctx, "*") {
			if c.Title == "docs" && len(c.Agents) == 1 && c.Supervision != nil && c.Supervision.Supervisor == leaderRef(lead.MachineID, lead.SessionID) {
				docs = c
				return true
			}
		}
		return false
	})
	pieceReport(s, docs, upReportQuestion)
	piecesFlush(t, s, f)
	wantOnce(t, toldTo(f, lead), docs.ID+" "+sigWorkerInput)
	if got := f.notices(); len(got) != 0 {
		t.Errorf("the main conversation was told: %q", got)
	}
	noLeaderQueue(t, s)
}

// The guard: whatever the target of a signal says, a supervisor reference is never a conversation id of the delivery
// path; the conversation above the to-do hears it instead. A ledger with no source names the Agent but digestTo would
// hand its reference on as the conversation (the shape every adopted piece had before it was fixed).
func TestASupervisorReferenceIsNeverTheConversationOfADelivery(t *testing.T) {
	s, f, root, pieces := piecesRequest(t, false)
	pieceReview(t, s, pieces["page"])
	lead := attached(t, s, f, root)
	piecesFlush(t, s, f)
	page := pieces["page"].ID
	ref := leaderRef(lead.MachineID, lead.SessionID)
	if _, _, err := s.updateSupervision(context.Background(), page, func(v *Supervision) bool { v.SupervisorSource = ""; return true }); err != nil {
		t.Fatal(err)
	}
	g := superviseSignal{Todo: page, Kind: sigWorkerFault, To: ref, Key: "guard"}
	if got := s.digestTo(context.Background(), s.settings(context.Background()), g); got != ref {
		t.Fatalf("the fixture no longer produces a reference as the target: %q", got)
	}
	if got := s.routeTo(context.Background(), s.settings(context.Background()), g, func(string) bool { return true }); got != "conv1" {
		t.Fatalf("a supervisor reference was routed as %q, want the conversation above (conv1)", got)
	}
}

func (s *Service) digestTo(ctx context.Context, cfg Settings, g superviseSignal) string {
	return supervision.ResolveDigestTarget(s.routeInput(ctx, cfg, g, false, nil))
}
