package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const (
	seenFirst = "PR 合并到 master"
	seenLast  = "浅色 / 深色截图贴进 PR"
)

// supervisedLongIDs is supervisedRequest with session ids a tool can name (at least 8 characters).
func supervisedLongIDs(t *testing.T) (*Service, *fakeHub, Todo, TodoAgent) {
	t.Helper()
	s, f := newQuietServiceOn(t, nil)
	f.judge = `{"verdict":"done","reason":"PR 已合并"}`
	f.startReply = func(_ map[string]any, sess *proto.Session) { sess.SessionID = fmt.Sprintf("agent-%06d", f.agents) }
	raw, _ := json.Marshal(map[string]any{"tasks": []map[string]any{{
		"title": "修登录崩溃", "prompt": "iPad 横屏时登录页崩溃，修好并补测试", "machine": "box", "cwd": "/code/app",
		"done_when": []string{seenFirst, seenLast},
	}}})
	if _, err := s.toolTaskPlan(context.Background(), "conv1", raw); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the link", func() bool { return len(onlyTodo(s).Agents) == 1 })
	todo := onlyTodo(s)
	wantSupervisors(t, s)
	listAutoAgents(s, f)
	reviewWaits(t, s, todo.ID)
	waitFor(t, "the supervisor Agent", func() bool { cur, _ := s.todoNow(todo.ID); return isMemberSupervised(cur) })
	listAutoAgents(s, f)
	lead, _ := supervisorAgentOf(s, todo.ID)
	return s, f, todoNow(s, todo.ID), lead
}

func memberOf(t *testing.T, s *Service, id string) TodoAgent {
	t.Helper()
	member, ok := workerAgent(todoNow(s, id))
	if !ok {
		t.Fatal("no member")
	}
	return member
}

func TestSpecEditWaitsForNaturalWakeAndExplicitRead(t *testing.T) {
	s, _, todo := newSupervisedService(t)
	holdDigests(s)
	ctx := t.Context()
	// The main conversation edits a task another conversation (conv1) supervises: news to conv1.
	setSettings(t, s, func(v *Settings) { v.Main = "conv-main" })
	notes := strings.Repeat("updated background ", 220) + "final constraint"
	for _, fields := range []map[string]any{
		{"title": "Revised goal", "notes": notes},
		{"title": "Revised goal", "notes": notes},
		{"done_when": []string{"new criterion"}, "effects": []string{}, "why": "use the revised result"},
	} {
		fields["id"] = todo.ID
		if out, err := runJSON(t, s, "conv-main", "todo_update", fields); err != nil {
			t.Fatalf("todo_update: %q, %v", out, err)
		}
	}
	setSettings(t, s, func(v *Settings) { v.Main = "conv1" })
	cur := todoNow(s, todo.ID)
	if v := cur.Supervision; v.SpecRev != 2 || v.SeenSpecRev != 0 || v.SpecUpdatedAt == nil {
		t.Fatalf("spec revision: %+v", v)
	}
	s.supervise.mu.Lock()
	for _, g := range s.supervise.Pending {
		if g.Todo == todo.ID && g.Kind == "owner_update" {
			t.Error("spec edit enqueued a wake")
		}
	}
	s.supervise.mu.Unlock()

	entries := []prompts.SuperviseEntry{
		{ID: todo.ID, Title: "Revised goal", Kind: "worker_stopped"},
		{ID: todo.ID, Title: "Revised goal", Kind: "worker_input"},
	}
	other := s.renderQueuedDigest(ctx, "other", entries)
	if strings.Contains(other, "Specification updated") {
		t.Fatalf("another conversation received the watermark:\n%s", other)
	}
	wake := s.renderQueuedDigest(ctx, "conv1", entries)
	if strings.Count(wake, "Specification updated (rev 0 → 2)") != 1 || strings.Contains(wake, "new criterion") {
		t.Fatalf("natural wake:\n%s", wake)
	}
	if _, err := runJSON(t, s, "conv1", "task_review", reworkOneGap(todo.ID, "pending evidence")); err == nil || !strings.Contains(err.Error(), "Call todo_get") {
		t.Fatalf("stale rework: %v", err)
	}
	if _, err := runJSON(t, s, "conv1", "task_review", acceptByNumbers(todo.ID, 1)); err == nil || !strings.Contains(err.Error(), "Call todo_get") {
		t.Fatalf("stale accept: %v", err)
	}
	cur = todoNow(s, todo.ID)
	if cur.Supervision.SeenSpecRev != 0 || len(cur.Supervision.Reviews) != 0 || cur.DoneAt != nil {
		t.Fatalf("a wake or refused review changed the task: %+v", cur.Supervision)
	}
	read := json.RawMessage(fmt.Sprintf(`{"id":%q}`, todo.ID))
	if _, err := s.toolTodoGet(ctx, "server", "other", read); err != nil {
		t.Fatal(err)
	}
	if got := todoNow(s, todo.ID).Supervision.SeenSpecRev; got != 0 {
		t.Fatalf("another reader acknowledged revision %d", got)
	}
	text, err := s.toolTodoGet(ctx, "server", "conv1", read)
	if err != nil || !strings.Contains(text, "Revised goal") || !strings.Contains(text, "final constraint") || !strings.Contains(text, "new criterion") {
		t.Fatalf("current specification: %v\n%s", err, text)
	}
	if got := todoNow(s, todo.ID).Supervision.SeenSpecRev; got != 2 {
		t.Fatalf("the assigned supervisor acknowledged revision %d", got)
	}
	if got := s.renderQueuedDigest(ctx, "conv1", entries); strings.Contains(got, "Specification updated") {
		t.Fatalf("the acknowledged revision was repeated:\n%s", got)
	}
	workerReportedDone(t, s, todo.ID)
	if out, err := runJSON(t, s, "conv1", "task_review", acceptByNumbers(todo.ID, 1)); err != nil || !strings.Contains(out, "accepted and closed") {
		t.Fatalf("fresh accept: %q, %v", out, err)
	}
}

func TestMainSteeringDoesNotChangeTheSpecOrBrief(t *testing.T) {
	s, f, todo, lead := supervisedLongIDs(t)
	member := memberOf(t, s, todo.ID)
	holdDigests(s)
	settled(s)
	before := todoNow(s, todo.ID).Supervision.SpecRev
	beforeSends := len(sendsTo(f, lead.MachineID, lead.SessionID))
	const instruction = "Use the staging database for investigation."
	if _, err := runJSON(t, s, "conv1", "agent_send", map[string]any{"session_id": member.SessionID, "text": instruction}); err == nil {
		t.Fatal("Main skipped its supervisor")
	}
	if out, err := runJSON(t, s, "conv1", "agent_send", map[string]any{"session_id": lead.SessionID, "text": instruction}); err != nil {
		t.Fatalf("agent_send: %s, %v", out, err)
	}
	if len(sendsTo(f, lead.MachineID, lead.SessionID)) != beforeSends+1 || todoNow(s, todo.ID).Supervision.SpecRev != before {
		t.Fatal("steering changed the spec or missed its supervisor")
	}
	if brief, _ := s.briefOfTodo(todo.ID); len(brief.Log) > 0 {
		for _, event := range brief.Log {
			if strings.Contains(event.Change, instruction) {
				t.Fatalf("steering appeared in the brief: %+v", event)
			}
		}
	}
	if got := s.ownerInputs.LastDirectInput(s.ownerInputRef(lead.MachineID, lead.SessionID)); got.Text == instruction {
		t.Fatalf("Main's instruction acquired direct owner authority: %+v", got)
	}
}

func TestGoldenSpecWake(t *testing.T) {
	entries := []prompts.SuperviseEntry{
		{
			ID: "todo_example", Title: "Check the staging read", Kind: sigWorkerStopped, SpecFromTodo: true,
			SpecChange: &prompts.SpecChange{TodoID: "todo_example", Seen: 2, Current: 4},
		},
		{
			ID: "todo_example", Title: "Check the staging read", Kind: sigWorkerInput, SpecFromTodo: true,
			SpecChange: &prompts.SpecChange{TodoID: "todo_example", Seen: 2, Current: 4},
		},
	}
	golden(t, "supervisor_message.spec_wake", prompts.RenderWorkerSupervise(entries))
}

func TestTodoUpdatePublishesOneSpecRevision(t *testing.T) {
	for _, mode := range []string{"memory", "postgres"} {
		t.Run(mode, func(t *testing.T) {
			var store Store
			if mode == "postgres" {
				store = todoTestDB(t)
			}
			s, _, todo := newSupervisedServiceOn(t, store)
			for _, step := range []struct {
				title, notes, criterion string
				revision                int
			}{
				{"Revised goal", "New background", "the comparison is included", 1},
				{"Revised goal", "New background", "the comparison is included", 1},
				{"Adjusted goal", "New background", "the comparison is included", 2},
				{"Adjusted goal", "New background", "the second comparison is included", 3},
			} {
				before := todoNow(s, todo.ID)
				_, err := runJSON(t, s, "conv1", "todo_update", map[string]any{
					"id": todo.ID, "title": step.title, "notes": step.notes,
					"done_when": []string{step.criterion}, "effects": []string{}, "why": "publish the current specification",
					"project": "reporting",
				})
				if err != nil {
					t.Fatal(err)
				}
				cur := todoNow(s, todo.ID)
				v := cur.Supervision
				if cur.Title != step.title || cur.Notes != step.notes || cur.Project != "reporting" ||
					!slices.Equal(v.DoneWhen, []string{step.criterion}) || v.SpecRev != step.revision ||
					v.SeenSpecRev != 0 || v.SpecUpdatedAt == nil {
					t.Fatalf("spec revision %d: %+v, %+v", step.revision, cur, v)
				}
				if before.Supervision.SpecRev == v.SpecRev && !before.Supervision.SpecUpdatedAt.Equal(*v.SpecUpdatedAt) {
					t.Fatalf("a no-op changed the spec timestamp: %v", v.SpecUpdatedAt)
				}
			}
			if stored, ok := store.(*managerstore.Store); ok {
				row, err := stored.GetTodo(t.Context(), todo.ID)
				if err != nil || row.Title != "Adjusted goal" || row.Notes != "New background" {
					t.Fatalf("stored metadata: %+v, %v", row, err)
				}
				rows, err := stored.ListTodoSupervision(t.Context())
				if err != nil || len(rows) != 1 || rows[0].SpecRev != 3 || rows[0].SpecUpdatedAt == nil ||
					!slices.Equal(rows[0].DoneWhen, []string{"the second comparison is included"}) {
					t.Fatalf("stored spec: %+v, %v", rows, err)
				}
			}
		})
	}
}

type combinedScopeStore struct {
	*managerstore.Store
	entered chan struct{}
	resume  chan struct{}
	reject  bool
}

func (st *combinedScopeStore) PutTodoScope(ctx context.Context, row managerstore.TodoSupervisionRow, edit managerstore.TodoScopeEdit) error {
	if st.entered != nil {
		close(st.entered)
		<-st.resume
		if st.reject {
			edit.BriefID = "missing-brief" // fail after the metadata and ledger statements
		}
	}
	return st.Store.PutTodoScope(ctx, row, edit)
}

func TestCombinedSpecWritePublishesTogetherAndRollsBack(t *testing.T) {
	for _, reject := range []bool{false, true} {
		t.Run(fmt.Sprintf("rollback=%v", reject), func(t *testing.T) {
			store := &combinedScopeStore{Store: todoTestDB(t), entered: make(chan struct{}), resume: make(chan struct{}), reject: reject}
			s, _, todo := newSupervisedServiceOn(t, store)
			before := todoNow(s, todo.ID)
			beforeBrief, _ := s.briefOfTodo(todo.ID)
			ctx := t.Context()
			args := json.RawMessage(fmt.Sprintf(`{"id":%q,"title":"Current goal","notes":"Current context","done_when":["comparison is included"],"effects":[],"why":"capture the change"}`, todo.ID))
			result := make(chan error, 1)
			go func() {
				_, err := s.toolTodoUpdate(ctx, "server", "conv1", args)
				result <- err
			}()
			select {
			case <-store.entered:
			case err := <-result:
				t.Fatalf("combined edit returned before reaching the store: %v", err)
			}
			snapshot := todoNow(s, todo.ID)
			if snapshot.Title != before.Title || snapshot.Notes != before.Notes || snapshot.Supervision.SpecRev != before.Supervision.SpecRev ||
				!slices.Equal(snapshot.Supervision.DoneWhen, before.Supervision.DoneWhen) {
				t.Errorf("uncommitted specification was visible: %+v", snapshot)
			}
			if brief, _ := s.briefOfTodo(todo.ID); len(brief.Log) != len(beforeBrief.Log) {
				t.Errorf("uncommitted scope was visible in the brief: %+v", brief.Log)
			}
			close(store.resume)
			if err := <-result; (err != nil) != reject {
				t.Fatalf("combined write: %v", err)
			}
			if reject {
				row, err := store.Store.GetTodo(ctx, todo.ID)
				if err != nil || row.Title != before.Title || row.Notes != before.Notes {
					t.Fatalf("the metadata write did not roll back: %+v, %v", row, err)
				}
				rows, err := store.Store.ListTodoSupervision(ctx)
				if err != nil || len(rows) != 1 || rows[0].SpecRev != before.Supervision.SpecRev ||
					!slices.Equal(rows[0].DoneWhen, before.Supervision.DoneWhen) {
					t.Fatalf("the supervision write did not roll back: %+v, %v", rows, err)
				}
				cur := todoNow(s, todo.ID)
				if cur.Title != before.Title || cur.Supervision.SpecRev != before.Supervision.SpecRev {
					t.Fatalf("failed edit changed the in-memory spec: %+v", cur)
				}
				store.entered = nil
				if _, err := s.toolTodoUpdate(ctx, "server", "conv1", args); err != nil {
					t.Fatalf("retry: %v", err)
				}
			}
			cur := todoNow(s, todo.ID)
			if cur.Title != "Current goal" || cur.Notes != "Current context" || cur.Supervision.SpecRev != before.Supervision.SpecRev+1 ||
				!slices.Equal(cur.Supervision.DoneWhen, []string{"comparison is included"}) {
				t.Fatalf("partial or repeated spec revision: %+v", cur)
			}
			if err := s.specReviewError(ctx, cur, "conv1", snapshot.Supervision); err == nil {
				t.Fatal("the earlier review snapshot was accepted")
			}
		})
	}
}
