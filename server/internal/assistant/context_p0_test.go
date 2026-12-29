package assistant

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/assistant/readsize"
	"github.com/shannon0321/jarvis/server/internal/assistant/todo/related"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestP01TodoGetFoldsRepeatedNotesPreservesSpecGuardAndDeduplicatesProofs(t *testing.T) {
	store := todoTestDB(t)
	s, _, todo := newSupervisedServiceOn(t, store)
	ctx := t.Context()

	longNotes := strings.Repeat("Detailed architectural background and constraints for this task. ", 60)
	if _, err := s.editTodo(ctx, todo.ID, managerstore.TodoEdit{Notes: &longNotes}); err != nil { // not conv1's own edit
		t.Fatalf("update notes: %v", err)
	}
	// Attach 1 direct peer and 15 transitive peers behind it.
	direct, err := s.createTodo(ctx, "Direct peer task", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.editTodo(ctx, todo.ID, managerstore.TodoEdit{RelatedTo: &[]string{direct.ID}}); err != nil {
		t.Fatal(err)
	}
	for i := range 15 {
		trans, err := s.createTodo(ctx, fmt.Sprintf("Transitive peer %d", i), "", "", "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.editTodo(ctx, trans.ID, managerstore.TodoEdit{RelatedTo: &[]string{direct.ID}}); err != nil {
			t.Fatal(err)
		}
	}

	// Populate identical 550-char proofs in both done_when criteria and structured criterion_evidence.
	proof1 := strings.Repeat("criterion-one-verified-command-output ", 14) + "END1"
	now := time.Now().UTC()
	cur := todoNow(s, todo.ID)
	critID := cur.Supervision.DoneWhen[0]
	if _, _, err := s.updateSupervision(ctx, todo.ID, func(v *Supervision) bool {
		v.Criteria = managerstore.AlignTodoCriteria(v.DoneWhen, v.Criteria)
		v.Criteria[0] = managerstore.TodoCriterion{Criterion: critID, State: "met", Evidence: proof1, At: &now, By: "supervisor:server/conv1"}
		v.CriterionEvidence = []assistantwire.CriterionEvidence{{
			CriterionID: critID, SubjectFingerprint: "commit:abc123", VerifierID: "server/conv1",
			Policy: "cacheable", Result: "pass", VerifiedAt: now.Add(-time.Second), TTL: 3600, Proof: proof1,
		}}
		return true
	}); err != nil {
		t.Fatal(err)
	}

	// 1. First read in session conv1: must deliver full notes, single proof (deduplicated from criterion_evidence text),
	// machine-readable fingerprint/reusable fields, and only direct related peers.
	firstRes, err := s.toolTodoGetResult(ctx, "server", "conv1", mustJSON(map[string]any{"id": todo.ID}), true)
	if err != nil {
		t.Fatalf("first todo_get: %v", err)
	}
	firstText := firstRes.Content[0].Text
	if !strings.Contains(firstText, "Detailed architectural background") {
		t.Fatalf("first read omitted notes:\n%s", firstText)
	}
	// The 536-character proof is one line cut around its middle in done_when (todoread.EvidenceRunes) and not repeated below.
	if strings.Contains(firstText, proof1) || strings.Count(firstText, "END1") != 1 || strings.Contains(firstText, "proof:") {
		t.Fatalf("expected the proof once, cut, in todo_get text (no duplicate between done_when and criterion_evidence):\n%s", firstText)
	}
	for _, want := range []string{`subject_fingerprint="commit:abc123"`, " reusable\n", "showing 1 direct of 16 reachable"} {
		if !strings.Contains(firstText, want) {
			t.Errorf("first read missing %q:\n%s", want, firstText)
		}
	}
	if strings.Contains(firstText, "Transitive peer 0") {
		t.Fatalf("default todo_get leaked transitive peers:\n%s", firstText)
	}
	// StructuredContent (what some runtimes show the model) has the records whole only with include_evidence=true.
	var firstStruct struct {
		RelatedTodos      []related.Summary                     `json:"related_todos"`
		CriterionEvidence []assistantwire.CriterionEvidenceView `json:"criterion_evidence"`
	}
	if err := json.Unmarshal(firstRes.StructuredContent, &firstStruct); err != nil {
		t.Fatal(err)
	}
	if len(firstStruct.RelatedTodos) != 1 || len(firstStruct.CriterionEvidence) != 0 || strings.Contains(string(firstRes.StructuredContent), proof1) {
		t.Fatalf("unexpected structured content: %+v", firstStruct)
	}

	// 2. Repeated read in the same session with unchanged spec_rev: notes fold to one line.
	secondText, err := s.toolTodoGet(ctx, "server", "conv1", mustJSON(map[string]any{"id": todo.ID}))
	if err != nil {
		t.Fatalf("second todo_get: %v", err)
	}
	if strings.Contains(secondText, "Detailed architectural background") {
		t.Fatalf("second read failed to fold static notes:\n%s", secondText)
	}
	wantPlaceholder := fmt.Sprintf("notes: (unchanged since you read them, %d characters, spec_rev=%d; include_notes=true to re-read)",
		utf8.RuneCountInString(strings.TrimSpace(longNotes)), todoNow(s, todo.ID).Supervision.SpecRev)
	if !strings.Contains(secondText, wantPlaceholder) {
		t.Fatalf("second read missing placeholder %q:\n%s", wantPlaceholder, secondText)
	}

	// include_evidence=true returns the whole proof and the evidence records.
	evidenceRes, err := s.toolTodoGetResult(ctx, "server", "conv1", mustJSON(map[string]any{"id": todo.ID, "include_evidence": true}), true)
	if evidenceText := evidenceRes.Content[0].Text; err != nil || strings.Count(evidenceText, proof1) != 1 || !strings.Contains(evidenceText, `"subject_fingerprint":"commit:abc123"`) ||
		!strings.Contains(string(evidenceRes.StructuredContent), `"criterion_evidence":`) {
		t.Fatalf("include_evidence=true did not return the proof and records: %v\n%s", err, evidenceText)
	}

	var receipt struct {
		Version string `json:"state_version"`
	}
	if err := json.Unmarshal(evidenceRes.StructuredContent, &receipt); err != nil {
		t.Fatal(err)
	}
	repeat, err := s.toolTodoGet(ctx, "server", "conv1", mustJSON(map[string]any{"id": todo.ID, "state_version": receipt.Version}))
	t.Logf("todo_get repeat: evidence %d bytes, version check %d bytes", len(resultText(evidenceRes)), len(repeat))
	if err != nil || !strings.Contains(repeat, "unchanged: true") || len(repeat) >= len(resultText(evidenceRes)) {
		t.Fatalf("repeat: %s, %v", repeat, err)
	}

	// 3. Explicit include_notes=true re-sends full notes.
	rereadText, err := s.toolTodoGet(ctx, "server", "conv1", mustJSON(map[string]any{"id": todo.ID, "include_notes": true}))
	if err != nil || !strings.Contains(rereadText, "Detailed architectural background") {
		t.Fatalf("include_notes=true failed to return full notes: %v\n%s", err, rereadText)
	}

	// 4. Explicit include_related_history=true returns full 16-peer graph.
	histRes, err := s.toolTodoGetResult(ctx, "server", "conv1", mustJSON(map[string]any{"id": todo.ID, "include_related_history": true}), false)
	if err != nil {
		t.Fatal(err)
	}
	var histStruct struct {
		RelatedTodos []related.Summary `json:"related_todos"`
	}
	if err := json.Unmarshal(histRes.StructuredContent, &histStruct); err != nil || len(histStruct.RelatedTodos) != 16 {
		t.Fatalf("include_related_history=true got %d peers, want 16 (%v)", len(histStruct.RelatedTodos), err)
	}

	// 5. Safety red line: spec_rev bump MUST refuse stale task_review; done_when is always whole on the next todo_get.
	// Notes the supervisor wrote itself are no news to it (todo_update refreshes its read mark); anyone else's are.
	updatedNotes := "Updated requirement after spec change: verify migration rollback. " + strings.Repeat("More detail. ", 10)
	if _, err := runJSON(t, s, "conv1", "todo_update", map[string]any{
		"id": todo.ID, "notes": updatedNotes, "done_when": []string{"Updated criterion passes"}, "effects": []string{}, "why": "spec change",
	}); err != nil {
		t.Fatalf("spec update: %v", err)
	}
	if _, err := runJSON(t, s, "conv1", "task_review", acceptByNumbers(todo.ID, 1)); err == nil || !strings.Contains(err.Error(), "Call todo_get") {
		t.Fatalf("specReviewGuard did not refuse stale review after spec_rev bump: %v", err)
	}
	afterSpecText, err := s.toolTodoGet(ctx, "server", "conv1", mustJSON(map[string]any{"id": todo.ID, "state_version": receipt.Version}))
	if err != nil || strings.Contains(afterSpecText, updatedNotes) || !strings.Contains(afterSpecText, "notes: (unchanged") ||
		!strings.Contains(afterSpecText, "Updated criterion passes") {
		t.Fatalf("todo_get right after the supervisor's own spec update resent its notes or lost done_when: %v\n%s", err, afterSpecText)
	}
	othersNotes := strings.Repeat("The owner narrowed the scope: only the rollback path. ", 3) + "OWNER_END"
	if _, err := s.editTodo(ctx, todo.ID, managerstore.TodoEdit{Notes: &othersNotes}); err != nil { // no spec editor: the owner
		t.Fatal(err)
	}
	if text, err := s.toolTodoGet(ctx, "server", "conv1", mustJSON(map[string]any{"id": todo.ID, "include_notes": false})); err != nil || !strings.Contains(text, othersNotes) {
		t.Fatalf("a spec change by someone else was not sent whole to the supervisor: %v\n%s", err, text)
	}
	if got := todoNow(s, todo.ID).Supervision; got.SeenSpecRev != got.SpecRev {
		t.Fatalf("rememberSpecRead did not advance SeenSpecRev: %d != %d", got.SeenSpecRev, got.SpecRev)
	}
	t.Logf("P0-1 todo_get bytes: first=%d folded_repeat=%d (saved %d bytes, %.1f%%)",
		len(firstText), len(secondText), len(firstText)-len(secondText), float64(len(firstText)-len(secondText))*100/float64(len(firstText)))
}

func TestP02SupervisionFoldsAcceptedProofsPreservesUnresolvedSignalsAndDeduplicatesRules(t *testing.T) {
	store := todoTestDB(t)
	s, f, todo := newSupervisedServiceOn(t, store)
	ctx := t.Context()

	now := time.Now().UTC()
	longProof1 := strings.Repeat("LONG_PROOF_ONE ", 35)
	longProof2 := strings.Repeat("LONG_PROOF_TWO ", 35)
	if _, _, err := s.updateSupervision(ctx, todo.ID, func(v *Supervision) bool {
		v.Criteria = []managerstore.TodoCriterion{
			{Criterion: v.DoneWhen[0], State: "met", Evidence: longProof1, At: &now, By: "supervisor:box/lead1"},
			{Criterion: v.DoneWhen[1], State: "met", Evidence: longProof2, At: &now, By: "supervisor:box/lead1"},
		}
		v.CriterionEvidence = []assistantwire.CriterionEvidence{
			{CriterionID: v.DoneWhen[0], SubjectFingerprint: "fp1", VerifierID: "box/lead1", Policy: "cacheable", Result: "pass", VerifiedAt: now, TTL: 3600, Proof: longProof1},
			{CriterionID: v.DoneWhen[1], SubjectFingerprint: "fp2", VerifierID: "box/lead1", Policy: "cacheable", Result: "pass", VerifiedAt: now, TTL: 3600, Proof: longProof2},
		}
		return true
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Safety red line: unresolved signals (worker_stopped, worker_input, worker_fault) keep full criteria evidence.
	workerMachine, workerSess := todo.Agents[0].MachineID, todo.Agents[0].SessionID
	f.setSessions(workerMachine, proto.Session{SessionID: workerSess, MachineID: workerMachine, Status: proto.StatusIdle, State: proto.StateIdle})
	stoppedEntry, ok := s.digestEntry(ctx, superviseSignal{
		Todo: todo.ID, Kind: sigWorkerStopped, Machine: workerMachine, Session: workerSess, At: time.Now(),
		Detail: "worker stopped with full output", ReportSaid: "Done with details", Evidence: []string{"go test ok"},
	}, "https://example.com")
	if !ok {
		t.Fatal("worker_stopped digestEntry returned ok=false")
	}
	stoppedMsg := prompts.RenderSupervise(prompts.Supervise{Entries: []prompts.SuperviseEntry{stoppedEntry}})
	if !strings.Contains(stoppedMsg, strings.TrimSpace(longProof1)) || !strings.Contains(stoppedMsg, "worker stopped with full output") || !strings.Contains(stoppedMsg, "Done with details") {
		t.Fatalf("worker_stopped lost full context/proofs:\n%s", stoppedMsg)
	}

	inputEntry, ok := s.digestEntry(ctx, superviseSignal{
		Todo: todo.ID, Kind: sigWorkerInput, Machine: workerMachine, Session: workerSess, At: time.Now(),
		Report: upReportQuestion, Detail: "Need decision on schema", Evidence: []string{"migration.sql"},
	}, "https://example.com")
	if !ok || inputEntry.Said != "Need decision on schema" || len(inputEntry.Evidence) != 1 {
		t.Fatalf("worker_input lost context: ok=%v entry=%+v", ok, inputEntry)
	}
	faultEntry, ok := s.digestEntry(ctx, superviseSignal{
		Todo: todo.ID, Kind: sigWorkerFault, FaultKind: "turn_error", Machine: workerMachine, Session: workerSess, At: time.Now(),
		Detail: "upstream 502 error trace",
	}, "https://example.com")
	if !ok || faultEntry.Detail != "upstream 502 error trace" {
		t.Fatalf("worker_fault lost detail: ok=%v entry=%+v", ok, faultEntry)
	}

	// 2. Closed sigAccepted folds full proof bodies while SQLite criterion_evidence & reviews stay 100% intact.
	if _, _, err := s.updateSupervision(ctx, todo.ID, func(v *Supervision) bool {
		v.State = reviewAccepted
		v.Reviews = []TaskReview{{At: now, Verdict: reviewAccepted, Checks: []ReviewCheck{
			{Criterion: v.DoneWhen[0], Met: true, Evidence: longProof1},
			{Criterion: v.DoneWhen[1], Met: true, Evidence: longProof2},
		}}}
		return true
	}); err != nil {
		t.Fatal(err)
	}
	done := true
	if _, err := s.editTodo(ctx, todo.ID, managerstore.TodoEdit{Done: &done}); err != nil {
		t.Fatal(err)
	}
	accEntry, ok := s.acceptedDigestEntry(ctx, superviseSignal{Todo: todo.ID, Kind: sigAccepted}, "https://example.com")
	if !ok {
		t.Fatal("acceptedDigestEntry returned ok=false")
	}
	accFullBaseline := prompts.RenderSupervise(prompts.Supervise{Entries: []prompts.SuperviseEntry{{
		ID: accEntry.ID, Title: accEntry.Title, Kind: sigAccepted, Detail: accEntry.Detail,
		Criteria: criterionReadings(todoNow(s, todo.ID).Supervision), Link: accEntry.Link,
	}}})
	var delivered relayMsg
	accCompact := s.renderQueuedDigest(ctx, "conv1", []prompts.SuperviseEntry{accEntry}, &delivered)
	if strings.Contains(accCompact, "LONG_PROOF_ONE") || strings.Contains(accCompact, "LONG_PROOF_TWO") {
		t.Fatalf("sigAccepted leaked full criterion proofs:\n%s", accCompact)
	}
	for _, want := range []string{todo.Title, todo.ID, "Accepted", "todo_get(id=\"" + todo.ID + "\")"} {
		if !strings.Contains(accCompact, want) {
			t.Errorf("sigAccepted missing %q:\n%s", want, accCompact)
		}
	}
	if strings.Contains(accCompact, "Acceptance criteria") {
		t.Errorf("sigAccepted leaked Acceptance criteria list:\n%s", accCompact)
	}
	// Verify SQLite persistence is completely unchanged.
	rows, err := store.ListTodoSupervision(ctx)
	if err != nil || len(rows) != 1 || len(rows[0].CriterionEvidence) != 2 || rows[0].CriterionEvidence[0].Proof != longProof1 ||
		!strings.Contains(string(rows[0].Reviews), longProof1) || !strings.Contains(string(rows[0].Reviews), longProof2) {
		t.Fatalf("SQLite persistence was altered: %+v, %v", rows, err)
	}

	// 3. Session-level "How to handle" deduplication + reset after compaction.
	if !strings.Contains(accCompact, "How to handle this signal:") || !strings.Contains(accCompact, "- `accepted`:") {
		t.Fatalf("first digest for conv1 missing How to handle tail:\n%s", accCompact)
	}
	s.supervise.seenRules.Confirm(delivered.reviewReceipt)

	secondAccepted := s.renderQueuedDigest(ctx, "conv1", []prompts.SuperviseEntry{accEntry})
	if strings.Contains(secondAccepted, "How to handle") || strings.Contains(secondAccepted, "- `accepted`:") {
		t.Fatalf("second accepted digest repeated How to handle tail:\n%s", secondAccepted)
	}
	// A new signal kind (worker_fault) in the same session still gets its own rule once.
	mixed := s.renderQueuedDigest(ctx, "conv1", []prompts.SuperviseEntry{accEntry, faultEntry})
	if !strings.Contains(mixed, "- `worker_fault`:") || strings.Contains(mixed, "- `accepted`:") {
		t.Fatalf("mixed digest should show only unseen signal kind rule:\n%s", mixed)
	}
	// Another session still sees the rule.
	otherSession := s.renderQueuedDigest(ctx, "conv2", []prompts.SuperviseEntry{accEntry})
	if !strings.Contains(otherSession, "How to handle this signal:") {
		t.Fatalf("other session did not receive How to handle tail:\n%s", otherSession)
	}
	// Compaction resets seenRules for conv1 so the next digest shows the tail once again.
	setSettings(t, s, func(v *Settings) { v.Main = "conv1" })
	_ = s.Context(ctx, ContextParams{MachineID: "server", SessionID: "conv1", RecoveryID: "ckpt-1"})
	afterCompact := s.renderQueuedDigest(ctx, "conv1", []prompts.SuperviseEntry{accEntry})
	if !strings.Contains(afterCompact, "How to handle this signal:") {
		t.Fatalf("compaction did not reset How to handle rule deduplication:\n%s", afterCompact)
	}
	t.Logf("P0-2 sigAccepted bytes: before=%d after_first=%d after_repeat=%d",
		len(accFullBaseline), len(accCompact), len(secondAccepted))
}

// Beside a long reply that it reads, Main is told to send the owner there. A short one it says itself, and no other
// conversation answers the owner.
func TestMainIsToldToLinkALongReplyItReads(t *testing.T) {
	s, f := newQuietService(t)
	setSettings(t, s, func(v *Settings) { v.MachineID, v.Main = "server", "conv1" })
	f.setSessions("box", boxAgent("worker-1"))
	for _, c := range []struct {
		reader string
		words  int
		told   bool
	}{{"conv1", 900, true}, {"conv1", 20, false}, {"conv2", 900, false}} {
		f.answerNode(DeviceSessionItems, func(string, json.RawMessage) (any, error) {
			return map[string]any{"items": []proto.Item{{ID: "design#0", Kind: proto.KindText, Role: "assistant", Text: strings.Repeat("word ", c.words)}}}, nil
		})
		out, err := runJSON(t, s, c.reader, "agent_read", map[string]any{"session_id": "worker-1", "mode": "final_reply", "full": true})
		if err != nil || !strings.Contains(out, "?at=design%230") || strings.Contains(out, prompts.SuperviseRule("reply_link")) != c.told {
			t.Errorf("%s reads %d words, told %v: %v\n%.400s", c.reader, c.words, c.told, err, out)
		}
	}
}

func TestP03AgentReadBoundsExplicitTurnsSupportsFinalReplyAndClampsLeaderTurns(t *testing.T) {
	s, f := newQuietService(t)
	startTaskLeader(t, s, f)
	w := planWorker(t, s, f, nil)
	workerSess := w.Agents[0].SessionID
	f.setSessions("box", boxAgent("s1"), boxAgent(workerSess))

	var items []proto.Item
	for i := range 20 {
		items = append(items,
			proto.Item{ID: fmt.Sprintf("th%d", i), Kind: proto.KindThinking, Text: fmt.Sprintf("step %d thinking %s", i, strings.Repeat("x", 220))},
			proto.Item{ID: fmt.Sprintf("tu%d", i), Kind: proto.KindToolUse, ToolName: "run_command", ToolInput: []byte(fmt.Sprintf(`{"command":"cmd %d %s"}`, i, strings.Repeat("c", 140)))},
		)
	}
	items = append(items,
		proto.Item{ID: "err1", Kind: proto.KindToolResult, IsError: true, Text: "CRITICAL_TOOL_FAILURE: exit status 1"},
		proto.Item{ID: "mid", Kind: proto.KindText, Role: "assistant", Text: "Intermediate note " + strings.Repeat("m", 1200)},
		proto.Item{ID: "tu_last", Kind: proto.KindToolUse, ToolName: "run_command", ToolInput: []byte(`{"command":"go test ./..."}`)},
		proto.Item{ID: "final", Kind: proto.KindText, Role: "assistant", Text: "FINAL_VERIFIED_SUMMARY: all tests pass."},
	)
	f.answerNode(DeviceSessionItems, func(string, json.RawMessage) (any, error) { return map[string]any{"items": items}, nil })

	// 1. Assistant agent_read with turns=4 (no full) stays under 8KB preview.
	bounded, err := runJSON(t, s, "conv1", "agent_read", map[string]any{"session_id": workerSess, "turns": 4})
	if err != nil || len(bounded) > readsize.TranscriptPreview+200 {
		t.Fatalf("turns=4 without full exceeded preview: %d bytes, %v", len(bounded), err)
	}
	// Each message comes with the path of its page, which holds at whatever address the owner reads.
	if want := "Agent (/s/box/" + workerSess + "?at=final): FINAL_VERIFIED_SUMMARY"; !strings.Contains(bounded, want) || strings.Contains(bounded, "://") {
		t.Fatalf("agent_read lacks %q or has an address:\n%s", want, bounded)
	}
	fullOut, err := runJSON(t, s, "conv1", "agent_read", map[string]any{"session_id": workerSess, "turns": 4, "full": true})
	if err != nil || len(fullOut) <= readsize.TranscriptPreview {
		t.Fatalf("full=true did not expand output: %d bytes, %v", len(fullOut), err)
	}

	// 2. Assistant agent_read with mode="final_reply" keeps the final reply alone.
	finalOut, err := runJSON(t, s, "conv1", "agent_read", map[string]any{"session_id": workerSess, "turns": 4, "mode": "final_reply"})
	if err != nil {
		t.Fatalf("final_reply read: %v", err)
	}
	if !strings.Contains(finalOut, "FINAL_VERIFIED_SUMMARY: all tests pass.") {
		t.Fatalf("final_reply missing reply:\n%s", finalOut)
	}
	for _, unwanted := range []string{"→ run_command", "(agent, progress summary)", "Intermediate note", "CRITICAL_TOOL_FAILURE"} {
		if strings.Contains(finalOut, unwanted) {
			t.Errorf("final_reply leaked %q:\n%s", unwanted, finalOut)
		}
	}

	// 3. Supervisor leader_agent_read accepts turns=25 (clamped server-side, no schema maximum:10 rejection) and mode=final_reply.
	var leaderSchema map[string]any
	if err := json.Unmarshal(prompts.Tool("leader_agent_read").InputSchema, &leaderSchema); err != nil {
		t.Fatal(err)
	}
	turnsProp := leaderSchema["properties"].(map[string]any)["turns"].(map[string]any)
	if _, hasMax := turnsProp["maximum"]; hasMax {
		t.Fatalf("leader_agent_read schema still enforces maximum on turns: %v", turnsProp)
	}
	leaderRes := leaderCall(s, "agent_read", map[string]any{"todo_id": w.ID, "turns": 25, "mode": "final_reply"})
	if leaderRes.IsError || strings.Contains(resultText(leaderRes), "CRITICAL_TOOL_FAILURE") || !strings.Contains(resultText(leaderRes), "FINAL_VERIFIED_SUMMARY") {
		t.Fatalf("leader agent_read with turns=25 & final_reply failed: %+v", leaderRes)
	}
	t.Logf("P0-3 agent_read bytes: full(old turns>0)=%d bounded=%d final_reply=%d",
		len(fullOut), len(bounded), len(finalOut))
}

func TestP04AgentsListIncludeStatusIsCompactWhileMachinesListStaysFull(t *testing.T) {
	s, f, store := modelService(t)
	ctx := t.Context()
	setSettings(t, s, func(v *Settings) { v.Main = "conv1"; v.Timezone = "Asia/Shanghai" })

	// Populate a large active model profile (~2.5 KB of static tiers JSON).
	tiers := map[string]ModelTier{}
	for i := range 8 {
		tiers[fmt.Sprintf("tier_%d", i)] = ModelTier{
			Launcher: "claude", Model: fmt.Sprintf("example-model-v%d", i), Effort: "high", Speed: "fast",
			PermissionMode: "default", Description: strings.Repeat("Static tier guidance text for routing. ", 6),
		}
	}
	if err := store.PutSetting(ctx, modelProfilesKey, modelProfiles{Profiles: []ModelProfile{{ID: "prod", Name: "Production", Tiers: tiers}}}); err != nil {
		t.Fatal(err)
	}
	if err := store.PutSetting(ctx, modelProfileStateKey, modelProfileState{Active: "prod"}); err != nil {
		t.Fatal(err)
	}

	cpu, load := 25.0, 1.75
	now := time.Now()
	d := &resourceDevs{
		fleetDevs: newFleetDevs(),
		machines: map[string]*proto.Machine{
			"box": {System: &proto.System{Name: "Linux", Cores: 16}},
			"gpu": {System: &proto.System{Name: "Linux", Cores: 32}},
			"mac": {Error: "connection timed out"},
		},
		samples: map[string]*proto.MetricSample{
			"box": {T: now.Unix(), CPU: &cpu, Load: &load, MemTotal: 64 << 30, MemUsed: 20 << 30, DiskTotal: 500 << 30, DiskUsed: 100 << 30},
			"gpu": {T: now.Unix(), CPU: &cpu, Load: &load, MemTotal: 128 << 30, MemUsed: 40 << 30, DiskTotal: 1000 << 30, DiskUsed: 200 << 30},
		},
	}
	f.devices = []Device{
		{ID: "box", Name: "Dev Box", Online: true, Reachable: true},
		{ID: "gpu", Name: "GPU Host", Online: true, Reachable: true},
		{ID: "mac", Name: "Laptop"},
	}
	f.devicesFull = true
	var sessions []proto.Session
	for i := range 15 {
		sessions = append(sessions, proto.Session{
			SessionID: fmt.Sprintf("work%04d", i), MachineID: "box", Cwd: fmt.Sprintf("/code/repo-%d", i),
			Agent: "claude", Title: fmt.Sprintf("Task worker %d", i), State: proto.StateWorking, Status: proto.StatusWorking,
			Model: "example-model", UpdatedAt: now.Add(-time.Duration(i) * time.Minute),
			LastText: strings.Repeat("long status line ", 15),
		})
	}
	f.setSessions("box", sessions...)
	d.add("box", "Dev Box")
	d.setSessions("box", sessions)
	d.add("gpu", "GPU Host")
	s.devs = d

	for i := range 15 {
		putTodo(s, Todo{
			ID: fmt.Sprintf("todo_%02d", i), Title: fmt.Sprintf("Open project task %d", i),
			Notes: strings.Repeat("Verbose multi-sentence to-do notes snippet. ", 6),
		})
	}

	statusOut, err := runJSON(t, s, "conv1", "agents_list", map[string]any{"include_status": true})
	if err != nil {
		t.Fatalf("agents_list(include_status=true): %v", err)
	}
	if len(statusOut) >= 6000 {
		t.Fatalf("agents_list(include_status=true) exceeded 6KB target: %d bytes\n%s", len(statusOut), statusOut)
	}
	for _, want := range []string{"Agents\n", "\n\nOpen to-dos\n", "\n\nComputers\n", "box (Dev Box) [online]", "cores=16", "load=1.75", "mem=44.0GiB", "working=15", "mac (Laptop) [offline: timeout]"} {
		if !strings.Contains(statusOut, want) {
			t.Errorf("include_status output missing %q:\n%s", want, statusOut)
		}
	}
	for _, unwanted := range []string{"model_profile", "tier_0", "Static tier guidance", "  notes:"} {
		if strings.Contains(statusOut, unwanted) {
			t.Errorf("include_status output leaked %q:\n%s", unwanted, statusOut)
		}
	}

	// Safety red line: independent machines_list still returns full JSON including model_profile.tiers!
	fullMachines, err := runJSON(t, s, "conv1", "machines_list", map[string]any{})
	if err != nil {
		t.Fatalf("machines_list: %v", err)
	}
	if !strings.Contains(fullMachines, `"model_profile"`) || !strings.Contains(fullMachines, `"tier_0"`) || !strings.Contains(fullMachines, `"Asia/Shanghai"`) {
		t.Fatalf("independent machines_list lost full model_profile/timezone:\n%s", fullMachines)
	}
	if strings.Contains(fullMachines, "Static tier guidance") || strings.Contains(fullMachines, "not_applicable") {
		t.Fatalf("independent machines_list repeated inapplicable or redundant facts:\n%s", fullMachines)
	}
	// Standalone todo_list has compact rows; notes are opt-in.
	fullTodos, err := runJSON(t, s, "conv1", "todo_list", map[string]any{"limit": 15})
	if err != nil || strings.Contains(fullTodos, "  notes:") {
		t.Fatalf("default todo_list includes notes: %v\n%s", err, fullTodos)
	}
	withNotes, err := runJSON(t, s, "conv1", "todo_list", map[string]any{"limit": 15, "include_notes": true, "query": "multi-sentence"})
	if err != nil || strings.Count(withNotes, "  notes:") != 15 {
		t.Fatalf("todo_list did not find and show opted-in notes: %v\n%s", err, withNotes)
	}
	t.Logf("P0-4 agents_list(include_status=true) bytes: compact=%d (vs standalone machines_list=%d + todo_list=%d, opted-in notes=%d)",
		len(statusOut), len(fullMachines), len(fullTodos), len(withNotes))
}

func TestP05TaskReviewIdempotencyReportSchemaAndCompactRecoverySlim(t *testing.T) {
	store := todoTestDB(t)
	s, _, todo := newSupervisedServiceOn(t, store)
	ctx := t.Context()

	// 1. task_review: dual accept.evidence + re-sent identical cacheable verification succeeds idempotently.
	id1 := todo.Supervision.DoneWhen[0]
	verifiedAt := time.Now().Add(-2 * time.Second).UTC().Truncate(time.Second)
	probe := map[string]any{
		"criterion_id": id1, "subject_fingerprint": "sha:deadbeef", "policy": "cacheable",
		"result": "pass", "proof": "independent go test passed", "verified_at": verifiedAt, "ttl": 3600,
	}
	if _, err := runJSON(t, s, "conv1", "task_review", map[string]any{"todo_id": todo.ID, "verification": []map[string]any{probe}}); err != nil {
		t.Fatalf("initial probe record: %v", err)
	}
	// Submit BOTH accept.evidence covering criteria 1 & 2 AND full identical verification probe for criterion 1.
	accept := acceptByNumbers(todo.ID, 1, 2)
	accept["verification"] = []map[string]any{probe}
	if out, err := runJSON(t, s, "conv1", "task_review", accept); err != nil || !strings.Contains(out, "accepted and closed") {
		t.Fatalf("dual accept.evidence + identical cacheable probe should succeed idempotently: %q, %v", out, err)
	}
	if cur := todoNow(s, todo.ID); cur.DoneAt == nil || cur.Supervision.Criteria[0].Evidence != "independent go test passed" {
		t.Fatalf("structured probe did not take precedence on acceptance: %+v", cur.Supervision)
	}

	// 2. report_to_supervisor schema no longer has maxLength:600; >600-char criterion evidence is clipped server-side.
	if strings.Contains(string(prompts.Tool("report_to_supervisor").InputSchema), `"maxLength": 600`) ||
		strings.Contains(string(prompts.Tool("report_to_supervisor").InputSchema), `"maxLength":600`) {
		t.Fatalf("report_to_supervisor schema still has maxLength 600: %s", prompts.Tool("report_to_supervisor").InputSchema)
	}
	s2, _, todo2 := newSupervisedServiceOn(t, todoTestDB(t))
	longEvidence := strings.Repeat("evidence-chunk-", 60) // 900 runes
	res := s2.mcpCall(ctx, todo2.Agents[0].MachineID, todo2.Agents[0].SessionID, "report_to_supervisor", mustJSON(map[string]any{
		"kind": "progress",
		"text": "Reporting long criterion evidence",
		"criteria": []map[string]any{{
			"number": 1, "state": "met", "evidence": longEvidence,
		}},
	}), false)
	if res.IsError {
		t.Fatalf("report_to_supervisor rejected >600-char evidence: %s", resultText(res))
	}
	savedEv := todoNow(s2, todo2.ID).Supervision.Criteria[0].Evidence
	if gotRunes := utf8.RuneCountInString(savedEv); gotRunes > 601 || !strings.HasSuffix(savedEv, "…") {
		t.Fatalf("server did not smoothly clip >600-char evidence: %d runes, %q", gotRunes, savedEv)
	}

	// 3. Compaction recovery omits duplicate assistant/about notes. Notes of a to-do with criteria stay in the to-do, those
	// of one without are clipped.
	aboutNotes := "STANDING_ABOUT_NOTE_ALREADY_IN_AGENTS_MD"
	setSettings(t, s2, func(v *Settings) { v.Main = "conv1"; v.Notes = &aboutNotes })
	hugeTodoNotes := strings.Repeat("活跃任务背景说明文字", 120) // 1200 runes
	if _, err := s2.editTodo(ctx, todo2.ID, managerstore.TodoEdit{Notes: &hugeTodoNotes}); err != nil {
		t.Fatal(err)
	}
	if _, err := runJSON(t, s2, "conv1", "todo_create", map[string]any{"title": "Renew the certificate", "notes": strings.Repeat("到期前需本人登录办理", 40)}); err != nil {
		t.Fatal(err)
	}
	rec := s2.Context(ctx, ContextParams{MachineID: "server", SessionID: "conv1", RecoveryID: "ckpt-p05"}).Recovery
	if strings.Contains(rec, aboutNotes) || strings.Contains(rec, "assistant/about") {
		t.Fatalf("compaction recovery duplicated assistant/about:\n%s", rec)
	}
	if strings.Contains(rec, "活跃任务背景说明文字") || !strings.Contains(rec, "todo_get id="+todo2.ID) {
		t.Fatalf("compaction recovery repeats the notes of a to-do with criteria, or lost it:\n%s", rec)
	}
	if !strings.Contains(rec, "background: 到期前需本人登录办理") || strings.Contains(rec, strings.Repeat("到期前需本人登录办理", 20)) {
		t.Fatalf("compaction recovery lost why a to-do without criteria is open, or did not clip it:\n%s", rec)
	}
	t.Logf("P0-5 compaction recovery bytes=%d", len(rec))
}
