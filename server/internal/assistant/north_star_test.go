package assistant

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	engine "github.com/shannon0321/jarvis/server/internal/knowledge"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

func TestNorthStarHelpers(t *testing.T) {
	for _, c := range []struct{ code, msg, want string }{
		{"internal", "assistant exited: No conversation found with session ID: x", "conversation_not_found"},
		{"timeout", "", "timeout"},
		{"node_unreachable", "", "machine_offline"},
		{"", "context canceled", "cancelled"},
		{"claude_missing", "", "claude_missing"},
		{"internal", "boom", "internal"},
	} {
		if got := sendReason(c.code, c.msg); got != c.want {
			t.Errorf("sendReason(%q, %q) = %q, want %q", c.code, c.msg, got, c.want)
		}
	}
	for dir, want := range map[string]bool{"/tmp": true, "/tmp/x/y": true, "/private/tmp/a": true, "/var/folders/ab/T/x": true, "/tmpfoo": false, "/home/me/code": false, "": false} {
		if probeDir(dir) != want {
			t.Errorf("probeDir(%q) != %v", dir, want)
		}
	}
	if percent(1) != "100%" || percent(2.0/3) != "66.7%" || signedPoints(0.25) != "+25 pp" || signedPoints(-0.0001) != "0 pp" || signed(-2) != "-2" {
		t.Fatal("formatting")
	}
}

func TestGoldenNorthStarBriefFacts(t *testing.T) {
	golden(t, "routine_facts.north_star", prompts.RenderBriefFacts(prompts.BriefFacts{Hours: 12, NorthStar: []string{
		"Interruptions today: 1 (0 questions · 0 cards to act on · 1 notifications · 0 authorization cards); yesterday by this time 3, -2",
		"Availability today (main and leader conversations): 75% (3 of 4 starts and resumes worked); yesterday by this time 50%, +25 pp",
	}}))
}

// Failure reasons are said in the briefing's language; a node's own code without a text is named as it is.
func TestNorthStarFailureReasonsAreLocalized(t *testing.T) {
	b := briefNorthStar{todayOK: true, Today: NorthStar{Availability: Availability{Failures: []FailureReason{{"conversation_not_found", 2}, {"claude_missing", 1}}}}}
	for l, want := range map[i18n.Lang]string{
		"en":        "Failures by reason: conversation not found 2, other (claude_missing) 1",
		i18n.ZhHans: "失败原因：找不到对话 2, 其他（claude_missing） 1",
	} {
		lines := b.lines(l)
		if lines[2] != want {
			t.Errorf("%s: %q, want %q", l, lines[2], want)
		}
	}
}

func TestGoldenNorthStarRunFacts(t *testing.T) {
	golden(t, "north_star_facts", prompts.RenderNorthStarFacts([]string{
		"Interruptions today: 1 (0 questions · 0 cards to act on · 1 notifications · 0 authorization cards); yesterday by this time 3, -2",
		"Availability today (main and leader conversations): 75% (3 of 4 starts and resumes worked); yesterday by this time 50%, +25 pp",
	}))
}

func TestNorthStarWeeklyKnowledgeRow(t *testing.T) {
	ctx := t.Context()
	managerDB, err := managerstore.Open(ctx, dbtest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	defer managerDB.Close()
	hubDB, err := db.Open(ctx, dbtest.Path(t), db.HubSet)
	if err != nil {
		t.Fatal(err)
	}
	defer hubDB.Close()

	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)

	// Mount a synthetic knowledge store with one rule and one disputed runbook.
	s, _ := newQuietServiceOn(t, managerDB)
	notes := "Concise owner preferences."
	setSettings(t, s, func(v *Settings) { v.Timezone, v.Notes = "UTC", &notes })
	store := rulesKnowledge(t, s)
	ownerRule(t, store, "simplicity-first", "Delete before you add.", "global")
	if _, err := store.Create(ctx, engine.Article{
		Domain:    "tooling",
		Kind:      "runbook",
		Markdown:  "# Fast checks\n\n快速检查 Fast checks.\n\n## Steps\nRun it.\n\n## Evidence\n- 2026-12-20 test Checked.\n",
		Questions: []string{"快速检查", "Fast checks"},
	}, "test/seed"); err != nil {
		t.Fatal(err)
	}
	doc, err := store.Document(ctx, "runbook:fast-checks", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Patch(ctx, doc.Ref, engine.PagePatch{Dispute: "Flag changed"}, "test/seed"); err != nil {
		t.Fatal(err)
	}

	// Record a started plan with Catalog, link a worker agent, and record a read in the latest week.
	readAt := time.Date(2026, 12, 24, 15, 0, 0, 0, time.UTC)
	td, err := s.createTodo(ctx, "Catalog task", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	tasksRaw, _ := json.Marshal([]PlanTask{{TodoID: td.ID, Catalog: []string{"runbook:fast-checks"}}})
	if err := managerDB.CreateTaskPlan(ctx, managerstore.TaskPlanRow{
		ID: "plan_cat1", Conversation: "conv1", Tasks: tasksRaw, State: planStarted, CreatedAt: readAt, UpdatedAt: readAt,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := managerDB.LinkTodoAgentWithSource(ctx, td.ID, "box", "w-cat1", "Catalog task", "/work", "claude", "", "worker", "", readAt); err != nil {
		t.Fatal(err)
	}
	if err := managerDB.PutKnowledgeRead(ctx, "box", "w-cat1", "knowledge/entities/runbooks/fast-checks.md", readAt); err != nil {
		t.Fatal(err)
	}

	out, err := northStarWeeklyCommandWithKnowledge(ctx, managerDB, hubDB, store, "2026-12-26", "UTC", now)
	if err != nil {
		t.Fatal(err)
	}
	var kbRow *northStarRowOut
	for i := range out.Rows {
		if out.Rows[i].ID == "knowledge" {
			kbRow = &out.Rows[i]
			break
		}
	}
	if kbRow == nil {
		t.Fatalf("missing knowledge row in weekly north-star: %+v", out.Rows)
	}
	snap, ok := kbRow.Snapshot.(map[string]any)
	if !ok {
		t.Fatalf("knowledge snapshot = %#v, want map", kbRow.Snapshot)
	}
	summary, _ := snap["summary"].(string)
	for _, want := range []string{"rules=1", "disputed=1", "about_me=26B", "reads_7d=1", "sessions_7d=1", "catalog_hit=1/1"} {
		if !strings.Contains(summary, want) {
			t.Errorf("weekly knowledge summary lacks %q: %q", want, summary)
		}
	}
	latestCell, ok := kbRow.Cells[len(kbRow.Cells)-1].(map[string]any)
	if !ok || latestCell["reads"] != 1 || latestCell["catalog_hits"] != 1 {
		t.Fatalf("latest week cell = %#v", kbRow.Cells[len(kbRow.Cells)-1])
	}

	// Unmounted store degrades cleanly without failing weekly north-star.
	unmounted := engine.New(engine.Options{StateDir: t.TempDir()})
	out2, err := northStarWeeklyCommandWithKnowledge(ctx, managerDB, hubDB, unmounted, "2026-12-26", "UTC", now)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range out2.Rows {
		if r.ID == "knowledge" {
			s2, _ := r.Snapshot.(map[string]any)
			if s2["mounted"] != false || !strings.Contains(s2["summary"].(string), "unmounted") {
				t.Fatalf("unmounted knowledge snapshot = %#v", r.Snapshot)
			}
		}
	}
}
