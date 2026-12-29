package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/uplink"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestP13SigAcceptedPointerUnder300BytesPreservesFieldsAndSQLiteProofs(t *testing.T) {
	store := todoTestDB(t)
	s, f, todo := newSupervisedServiceOn(t, store)
	ctx := t.Context()

	doneWhen := []string{
		"Unit tests pass with race detector enabled",
		"Architecture guard and privacy scan pass",
		"Conclusion card renders complete evidence from SQLite",
		"Unresolved signals preserve full diagnostic context",
	}
	now := time.Now().UTC()
	proofs := make([]string, len(doneWhen))
	criteria := make([]managerstore.TodoCriterion, len(doneWhen))
	structured := make([]assistantwire.CriterionEvidence, len(doneWhen))
	reviewChecks := make([]ReviewCheck, len(doneWhen))
	for i, text := range doneWhen {
		proofs[i] = fmt.Sprintf("FULL_PROOF_%d %s", i+1, strings.Repeat("verified-output-chunk ", 18))
		criteria[i] = managerstore.TodoCriterion{Criterion: text, State: "met", Evidence: proofs[i], At: &now, By: "supervisor:box/lead9"}
		structured[i] = assistantwire.CriterionEvidence{
			CriterionID: text, SubjectFingerprint: fmt.Sprintf("commit:abc%d", i), VerifierID: "box/lead9",
			Policy: "cacheable", Result: "pass", VerifiedAt: now, TTL: 3600, Proof: proofs[i],
		}
		reviewChecks[i] = ReviewCheck{Criterion: text, Met: true, Evidence: proofs[i]}
	}
	prURL := "https://github.com/example/repo/pull/42"
	reviewNote := "All 4 acceptance criteria independently verified.\nSecond detail line stays in SQLite."
	if _, _, err := s.updateSupervision(ctx, todo.ID, func(v *Supervision) bool {
		v.DoneWhen = doneWhen
		v.Criteria = criteria
		v.CriterionEvidence = structured
		v.State = reviewAccepted
		v.Reviews = []TaskReview{{At: now, Verdict: reviewAccepted, Note: reviewNote, Reviewer: "box/lead9", Checks: reviewChecks}}
		return true
	}); err != nil {
		t.Fatal(err)
	}
	todoEdit := s.todos.Edit()
	todoEdit.Item(todo.ID).PRURL = prURL
	todoEdit.Item(todo.ID).PRStatus = &TodoPRStatus{URL: prURL, State: "merged"}
	todoEdit.Close()
	done := true
	if _, err := s.editTodo(ctx, todo.ID, managerstore.TodoEdit{Done: &done}); err != nil {
		t.Fatal(err)
	}

	// 1. Standard sigAccepted pointer must be strictly < 300 bytes while keeping key metadata.
	entry, ok := s.acceptedDigestEntry(ctx, superviseSignal{Todo: todo.ID, Kind: sigAccepted}, "https://hub.example.com")
	if !ok {
		t.Fatal("acceptedDigestEntry returned ok=false")
	}
	blocks := prompts.SuperviseBlocks([]prompts.SuperviseEntry{entry}, prompts.SuperviseForMain)
	if len(blocks) != 1 {
		t.Fatalf("got %d blocks, want 1", len(blocks))
	}
	pointerBlock := prompts.RenderSuperviseBlock(blocks[0])
	if len(pointerBlock) >= 300 {
		t.Fatalf("sigAccepted pointer block exceeded 300 B (%d B):\n%s", len(pointerBlock), pointerBlock)
	}
	for _, want := range []string{todo.Title, todo.ID, "Accepted", "its supervisor Agent", prURL, "merged", "All 4 acceptance criteria", `todo_get(id="` + todo.ID + `")`} {
		if !strings.Contains(pointerBlock, want) {
			t.Errorf("sigAccepted pointer missing %q:\n%s", want, pointerBlock)
		}
	}
	for _, unwanted := range []string{"Acceptance criteria", "FULL_PROOF_1", "Unit tests pass with race detector", "Second detail line"} {
		if strings.Contains(pointerBlock, unwanted) {
			t.Errorf("sigAccepted pointer leaked %q:\n%s", unwanted, pointerBlock)
		}
	}

	// 2. Adversarial long Chinese title + long conclusion note still fits strictly under 300 bytes.
	longTitle := "上下文工程重构四跳消息放大链全面指针化改造与端到端回归验证专项任务"
	longNote := strings.Repeat("已完成独立验收并通过全量门禁校验与体积压测，", 10)
	todoEdit = s.todos.Edit()
	todoEdit.Item(todo.ID).Title = longTitle
	todoEdit.Close()
	if _, _, err := s.updateSupervision(ctx, todo.ID, func(v *Supervision) bool {
		v.Reviews[len(v.Reviews)-1].Note = longNote
		return true
	}); err != nil {
		t.Fatal(err)
	}
	advEntry, ok := s.acceptedDigestEntry(ctx, superviseSignal{Todo: todo.ID, Kind: sigAccepted}, "https://hub.example.com")
	if !ok {
		t.Fatal("adversarial acceptedDigestEntry returned ok=false")
	}
	advBlock := prompts.RenderSuperviseBlock(prompts.SuperviseBlocks([]prompts.SuperviseEntry{advEntry}, prompts.SuperviseForMain)[0])
	if len(advBlock) >= 300 {
		t.Fatalf("adversarial sigAccepted pointer exceeded 300 B (%d B):\n%s", len(advBlock), advBlock)
	}
	for _, want := range []string{todo.ID, "Accepted", prURL, `todo_get(id="` + todo.ID + `")`} {
		if !strings.Contains(advBlock, want) {
			t.Errorf("adversarial sigAccepted pointer missing %q:\n%s", want, advBlock)
		}
	}

	// 3. SQLite criterion_evidence & reviews and Web completionFacts / todo_get remain 100% intact.
	rows, err := store.ListTodoSupervision(ctx)
	if err != nil || len(rows) != 1 || len(rows[0].CriterionEvidence) != len(doneWhen) {
		t.Fatalf("SQLite supervision rows altered: %+v, err=%v", rows, err)
	}
	for i, wantProof := range proofs {
		if rows[0].CriterionEvidence[i].Proof != wantProof || !strings.Contains(string(rows[0].Reviews), wantProof) {
			t.Fatalf("SQLite proof %d lost", i+1)
		}
	}
	facts := s.completionFacts(ctx, todoNow(s, todo.ID))
	if len(facts.Criteria) != len(doneWhen) || facts.Criteria[0].Evidence != proofs[0] {
		t.Fatalf("Web/card completionFacts lost full evidence: %+v", facts.Criteria)
	}
	getRes, err := s.toolTodoGetResult(ctx, "server", "conv1", mustJSON(map[string]any{"id": todo.ID, "include_evidence": true}), true)
	if err != nil {
		t.Fatalf("todo_get: %v", err)
	}
	var gotStruct struct {
		CriterionEvidence []assistantwire.CriterionEvidenceView `json:"criterion_evidence"`
	}
	if err := json.Unmarshal(getRes.StructuredContent, &gotStruct); err != nil || len(gotStruct.CriterionEvidence) != len(doneWhen) || gotStruct.CriterionEvidence[0].Proof != proofs[0] {
		t.Fatalf("todo_get structured criterion_evidence incomplete: %+v, err=%v", gotStruct, err)
	}

	// 4. Red line: unresolved signals (worker_stopped, worker_input, worker_fault) are never pointerized.
	openTodo := onBoxTask(t, s, "s2", "conv1", false, "Check API contract", "Verify rollback")
	if _, _, err := s.updateSupervision(ctx, openTodo.ID, func(v *Supervision) bool {
		v.Criteria = []managerstore.TodoCriterion{{Criterion: v.DoneWhen[0], State: "met", Evidence: "UNRESOLVED_PROOF_ALPHA", At: &now, By: "agent:box/s2"}}
		return true
	}); err != nil {
		t.Fatal(err)
	}
	f.setSessions("box", proto.Session{SessionID: "s2", MachineID: "box", Status: proto.StatusIdle, State: proto.StateIdle})
	stopped, ok := s.digestEntry(ctx, superviseSignal{
		Todo: openTodo.ID, Kind: sigWorkerStopped, Machine: "box", Session: "s2", At: time.Now(),
		Detail: "Final turn transcript line", ReportSaid: "Worker reported done summary", Evidence: []string{"go test -race ok"},
	}, "https://hub.example.com")
	if !ok {
		t.Fatal("worker_stopped digestEntry returned ok=false")
	}
	stoppedRendered := prompts.RenderSupervise(prompts.Supervise{Entries: []prompts.SuperviseEntry{stopped}})
	for _, want := range []string{"Acceptance criteria:", "UNRESOLVED_PROOF_ALPHA", "Final turn transcript line", "Worker reported done summary", "go test -race ok"} {
		if !strings.Contains(stoppedRendered, want) {
			t.Errorf("worker_stopped lost %q:\n%s", want, stoppedRendered)
		}
	}
	t.Logf("P1-3 sigAccepted pointer bytes: standard=%d adversarial=%d", len(pointerBlock), len(advBlock))
}

func TestP13SupervisorCompletionRequiresMainAndPreservesOrchestrationWakes(t *testing.T) {
	t.Run("standalone web-only task wakes Main before the conclusion", func(t *testing.T) {
		store := todoTestDB(t)
		s, f, todo := conclusionServiceOn(t, store, false)
		wantSupervisors(t, s)
		listAutoAgents(s, f)
		reviewWaits(t, s, todo.ID)
		waitFor(t, "the supervisor Agent", func() bool { cur, _ := s.todoNow(todo.ID); return isMemberSupervised(cur) })
		listAutoAgents(s, f)
		lead, _ := supervisorAgentOf(s, todo.ID)
		leadAccepts(t, s, lead, todo.ID)
		s.sendDigest(t.Context())
		mainAcceptsVerified(t, s, todo.ID)
		cur := todoNow(s, todo.ID)
		if cur.DoneAt == nil || cur.ReviewState() != reviewAccepted {
			t.Fatalf("task not closed: %+v", cur.Supervision)
		}
		ask, ok := s.askCopy(todo.ID)
		if !ok || !ask.Conclusion || ask.Outcome != outcomeDone || !ask.BySupervisor {
			t.Fatalf("conclusion ask not persisted for UI card: ok=%v ask=%+v", ok, ask)
		}
		if got := f.notices(); len(got) != 1 || !strings.Contains(got[0], sigMainCloseout) {
			t.Fatalf("expected a single Main review: %q", got)
		}
		// Verify Web UI feed received the supervisor review entry directly in SQLite.
		items, _, err := s.feed(context.Background(), "conv1", time.Time{})
		if err != nil {
			t.Fatalf("feed: %v", err)
		}
		var sawReview bool
		for _, it := range items {
			if it.Kind == feedReview && it.Ref == todo.ID {
				sawReview = true
				break
			}
		}
		if !sawReview {
			t.Fatalf("standalone supervisor completion did not append feedReview for Web UI")
		}
	})

	t.Run("on_done wake preserves full proofs and the final compact pointer", func(t *testing.T) {
		s, f, todo, lead := uplinkRequest(t)
		if _, _, err := s.updateSupervision(context.Background(), todo.ID, func(v *Supervision) bool {
			v.OnDone = uplink.OnDoneWake
			return true
		}); err != nil {
			t.Fatal(err)
		}
		leadAccepts(t, s, lead, todo.ID)
		waitFor(t, "on_done wake", func() bool { return len(f.notices()) >= 1 })
		settled(s)
		got := f.notices()
		if len(got) != 1 || !strings.Contains(got[0], todo.ID) || !strings.Contains(got[0], sigMainCloseout) || !strings.Contains(got[0], "verified: ") {
			t.Fatalf("unexpected on_done wake: %q", got)
		}
		mainAcceptsVerified(t, s, todo.ID)
		entry, ok := s.acceptedDigestEntry(context.Background(), superviseSignal{Todo: todo.ID, Kind: sigAccepted}, "")
		if !ok {
			t.Fatal("acceptedDigestEntry returned ok=false")
		}
		block := prompts.RenderSuperviseBlock(prompts.SuperviseBlocks([]prompts.SuperviseEntry{entry}, prompts.SuperviseForMain)[0])
		if len(block) >= 300 {
			t.Fatalf("on_done wake pointer >= 300 B (%d B):\n%s", len(block), block)
		}
	})

	t.Run("after dependent wakes Main only after Main accepts the prerequisite", func(t *testing.T) {
		store := todoTestDB(t)
		s, f, todo := conclusionServiceOn(t, store, false)
		wantSupervisors(t, s)
		listAutoAgents(s, f)
		reviewWaits(t, s, todo.ID)
		waitFor(t, "the supervisor Agent", func() bool { cur, _ := s.todoNow(todo.ID); return isMemberSupervised(cur) })
		listAutoAgents(s, f)
		lead, _ := supervisorAgentOf(s, todo.ID)
		ctx := context.Background()
		dep, err := s.createTodo(ctx, "Downstream rollout", "Launch after prereq", "conv1", "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.editTodo(ctx, dep.ID, managerstore.TodoEdit{After: &[]string{todo.ID}}); err != nil {
			t.Fatal(err)
		}
		leadAccepts(t, s, lead, todo.ID)
		s.sendDigest(ctx)
		if got := f.notices(); len(got) != 1 || !strings.Contains(got[0], sigMainCloseout) || strings.Contains(got[0], dep.ID) {
			t.Fatalf("early downstream wake: %q", got)
		}
		mainAcceptsVerified(t, s, todo.ID)
		waitFor(t, "downstream dispatch", func() bool { return len(f.notices()) > 1 })
		got := f.notices()[1:]
		if len(got) != 1 || !strings.Contains(got[0], sigTodoReady) || !strings.Contains(got[0], dep.ID) || !strings.Contains(got[0], todo.ID) {
			t.Fatalf("downstream after dependent did not wake Main cleanly: %q", got)
		}
	})

	t.Run("part_of child under parent needing main closeout wakes main with parent_closeout", func(t *testing.T) {
		store := todoTestDB(t)
		s, f, child := conclusionServiceOn(t, store, false)
		off := closeoutClock(s)
		ctx := context.Background()
		wantSupervisors(t, s)
		listAutoAgents(s, f)
		reviewWaits(t, s, child.ID)
		waitFor(t, "the supervisor Agent", func() bool { cur, _ := s.todoNow(child.ID); return isMemberSupervised(cur) })
		listAutoAgents(s, f)
		lead, _ := supervisorAgentOf(s, child.ID)
		// Create a parent owned by Main with its own criteria, then link child under it.
		parent, err := s.createTodo(ctx, "Parent release", "Main owns final review", "conv1", "")
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.updateSupervision(ctx, parent.ID, func(v *Supervision) bool {
			v.Supervisor = "conv1"
			v.DoneWhen = []string{"All pieces integrated and verified by Main"}
			return true
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.editTodo(ctx, child.ID, managerstore.TodoEdit{PartOf: &parent.ID}); err != nil {
			t.Fatal(err)
		}
		leadAccepts(t, s, lead, child.ID)
		s.sendDigest(ctx)
		before := len(f.notices())
		mainAcceptsVerified(t, s, child.ID)
		*off = 2 * time.Minute
		s.sweepParentCloseout(ctx)
		waitFor(t, "parent_closeout wake", func() bool { return len(f.notices()) > before })
		settled(s)
		got := f.notices()[before:]
		if len(got) != 1 || !strings.Contains(got[0], sigParentCloseout) || !strings.Contains(got[0], parent.ID) {
			t.Fatalf("part_of parent closeout did not wake Main: %q", got)
		}
	})

	t.Run("conclusion persistence failure still wakes main", func(t *testing.T) {
		st := &acceptSaveFailStore{memRepoStore: newMemRepoStore()}
		s, f, todo := conclusionServiceOn(t, st, false)
		bindRepos(st.memRepoStore, todo.ID, "o/r")
		answerGit(f, "", "work")
		wantSupervisors(t, s)
		listAutoAgents(s, f)
		reviewWaits(t, s, todo.ID)
		waitFor(t, "the supervisor Agent", func() bool { cur, _ := s.todoNow(todo.ID); return isMemberSupervised(cur) })
		listAutoAgents(s, f)
		lead, _ := supervisorAgentOf(s, todo.ID)
		st.failAcceptance.Store(true)
		leadAccepts(t, s, lead, todo.ID)
		waitFor(t, "fallback wake on conclusion save failure", func() bool { return len(f.notices()) >= 1 })
		settled(s)
		if got := f.notices(); len(got) != 1 || !strings.Contains(got[0], sigMainCloseout) {
			t.Fatalf("failed conclusion persistence did not wake Main: %q", got)
		}
	})
}

type acceptSaveFailStore struct {
	*memRepoStore
	failAcceptance atomic.Bool
}

func (m *acceptSaveFailStore) PutSetting(ctx context.Context, key string, v any) error {
	if key == acceptanceKey && m.failAcceptance.Load() {
		return fmt.Errorf("acceptance store unavailable")
	}
	return m.memRepoStore.PutSetting(ctx, key, v)
}

func TestP13SuperviseDetailDeduplicatesOverlappingSaidEvidenceLastAndPreservesDistinct(t *testing.T) {
	t.Run("exact duplicate said last and evidence collapses to one copy", func(t *testing.T) {
		summary := "Refactored connection pool and ran go test -race ./internal/pool (42/42 passed)."
		entry := prompts.SuperviseEntry{
			ID:       "todo_dup1",
			Title:    "Refactor pool",
			Kind:     sigWorkerStopped,
			Machine:  "box",
			Session:  "s1",
			Said:     summary,
			Last:     summary + "  \n",
			Evidence: []string{summary, "commit abcdef123456"},
		}
		rendered := prompts.RenderSupervise(prompts.Supervise{Entries: []prompts.SuperviseEntry{entry}})
		if n := strings.Count(rendered, "Refactored connection pool"); n != 1 {
			t.Fatalf("expected summary once after dedup, got %d:\n%s", n, rendered)
		}
		if strings.Contains(rendered, "What the Agent said last") {
			t.Fatalf("duplicate Last block was not omitted:\n%s", rendered)
		}
		if !strings.Contains(rendered, "commit abcdef123456") {
			t.Fatalf("unique evidence item was lost:\n%s", rendered)
		}
		t.Logf("P1-3 supervise_detail dedup exact-overlap rendered bytes=%d (saved 2 duplicate copies of %d-byte summary)", len(rendered), len(summary))
	})

	t.Run("strict substring containment keeps richer superset without losing facts", func(t *testing.T) {
		shortSaid := "All unit tests pass."
		richLast := "Completed migration handler.\n\nAll unit tests pass.\nReady for review on branch task/migrate."
		entry := prompts.SuperviseEntry{
			ID:       "todo_sub1",
			Title:    "Migration handler",
			Kind:     sigWorkerStopped,
			Machine:  "box",
			Session:  "s2",
			Said:     shortSaid,
			Last:     richLast,
			Evidence: []string{"All unit tests pass.", "go vet clean"},
		}
		rendered := prompts.RenderSupervise(prompts.Supervise{Entries: []prompts.SuperviseEntry{entry}})
		if strings.Contains(rendered, "It said:") {
			t.Fatalf("redundant subset Said block was not omitted:\n%s", rendered)
		}
		if n := strings.Count(rendered, shortSaid); n != 1 {
			t.Fatalf("expected substring once in richer Last, got %d:\n%s", n, rendered)
		}
		for _, want := range []string{"Completed migration handler.", "Ready for review on branch task/migrate.", "go vet clean"} {
			if !strings.Contains(rendered, want) {
				t.Errorf("richer facts missing %q:\n%s", want, rendered)
			}
		}

		// Reverse direction: Last is a strict substring of Said (including CJK).
		cjkSaid := "已完成改造，测试全绿，等待验收。"
		cjkLast := "测试全绿"
		rev := prompts.RenderSupervise(prompts.Supervise{Entries: []prompts.SuperviseEntry{{
			ID: "todo_sub2", Title: "CJK dedup", Kind: sigWorkerStopped, Said: cjkSaid, Last: cjkLast,
		}}})
		if strings.Contains(rev, "What the Agent said last") || strings.Count(rev, cjkLast) != 1 || !strings.Contains(rev, cjkSaid) {
			t.Fatalf("reverse CJK substring dedup failed:\n%s", rev)
		}

		// Negative CJK rune-boundary checks: adjacent CJK letters must never be treated as duplicates.
		negEv := prompts.RenderSupervise(prompts.Supervise{Entries: []prompts.SuperviseEntry{{
			ID: "todo_cjk_neg1", Title: "CJK boundary 1", Kind: sigWorkerStopped, Said: "单测未通过，请修复", Evidence: []string{"通过"},
		}}})
		if !strings.Contains(negEv, "单测未通过，请修复") || !strings.Contains(negEv, "- 通过") {
			t.Fatalf("negated CJK evidence was falsely dropped:\n%s", negEv)
		}
		negLast := prompts.RenderSupervise(prompts.Supervise{Entries: []prompts.SuperviseEntry{{
			ID: "todo_cjk_neg2", Title: "CJK boundary 2", Kind: sigWorkerStopped, Said: "回归测试通过率下降，请排查", Last: "测试通过",
		}}})
		if !strings.Contains(negLast, "回归测试通过率下降，请排查") || !strings.Contains(negLast, "What the Agent said last") || !strings.Contains(negLast, "测试通过") {
			t.Fatalf("compound CJK Last was falsely dropped:\n%s", negLast)
		}
	})

	t.Run("distinct said evidence and last are all preserved verbatim including short tokens", func(t *testing.T) {
		entry := prompts.SuperviseEntry{
			ID:       "todo_dist1",
			Title:    "Distinct content",
			Kind:     sigWorkerStopped,
			Machine:  "box",
			Session:  "s3",
			Said:     "BOOKING service refactor finished.",
			Evidence: []string{"in", "go test ./... passed (18 tests)"},
			Last:     "OK",
		}
		rendered := prompts.RenderSupervise(prompts.Supervise{Entries: []prompts.SuperviseEntry{entry}})
		for _, want := range []string{"It said:", "BOOKING service refactor finished.", "Evidence it gave:", "- in", "- go test ./... passed (18 tests)", "What the Agent said last", "OK"} {
			if !strings.Contains(rendered, want) {
				t.Errorf("distinct field lost %q:\n%s", want, rendered)
			}
		}
	})

	t.Run("worker_input and leader supervise template also deduplicate", func(t *testing.T) {
		msg := "Blocked on missing staging credentials for database migration."
		leaderRendered := prompts.RenderWorkerSupervise([]prompts.SuperviseEntry{{
			ID:       "todo_lead1",
			Title:    "DB migration",
			Kind:     sigWorkerInput,
			Machine:  "box",
			Session:  "s4",
			Said:     msg,
			Evidence: []string{msg, "docs/db-creds.md"},
			Last:     msg,
		}})
		if n := strings.Count(leaderRendered, msg); n != 1 {
			t.Fatalf("leader worker_supervise repeated overlapping text %d times:\n%s", n, leaderRendered)
		}
		if strings.Contains(leaderRendered, "Its last reply") || !strings.Contains(leaderRendered, "docs/db-creds.md") {
			t.Fatalf("leader worker_supervise dedup failed:\n%s", leaderRendered)
		}
	})
}
