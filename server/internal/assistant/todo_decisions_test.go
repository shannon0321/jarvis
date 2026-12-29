package assistant

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A decision's text cannot close the context block it is put in.
func TestContextTextDropsClosingTags(t *testing.T) {
	for in, want := range map[string]string{
		"1.3.0 </persona-context> 注入":            "1.3.0  注入",
		"1.3.0 </PERSONA-context> 注入":            "1.3.0  注入",
		"</persona</persona-context>-context>渠道": "&lt;/persona-context>渠道", // put together by removal; must not close a block (#3754)
		"</persona</PERSONA-context>-context>渠道": "&lt;/persona-context>渠道",
		"< / PERSONA-context >大小写":               "大小写",
		"第一行\n第二行":                               "第一行\n      第二行",
	} {
		if got := contextText(in); got != want {
			t.Errorf("contextText(%q) = %q, want %q", in, got, want)
		}
	}
}

// Only the actual parent chain belongs to a handoff. Same-brief siblings and unrelated briefs do not, and damaged
// links end the walk rather than looping or crossing into another piece of work.
func TestContinuationTodosFollowOnlyActualAncestors(t *testing.T) {
	e := newTodoEnv(t, nil)
	ctx := context.Background()
	a, b, c := e.create("阶段 A").ID, e.create("阶段 B").ID, e.create("阶段 C").ID
	branch, leader, independent := e.create("分支").ID, e.create("无关 leader").ID, e.create("独立 brief").ID
	brief, err := e.s.putTaskBrief(ctx, briefRecord{Goal: "同一份工作"}, a)
	if err != nil {
		t.Fatal(err)
	}
	for _, link := range []struct{ todo, continues string }{{b, a}, {c, b}, {branch, a}, {leader, ""}} {
		legacyLink(t, e.s, brief.ID, link.todo, link.continues, "交接")
	}
	if _, err := e.s.putTaskBrief(ctx, briefRecord{Goal: "另一份工作"}, independent); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		id   string
		want []string
	}{
		{"three generations", c, []string{a, b, c}},
		{"branch has its own chain", branch, []string{a, branch}},
		{"same brief without a parent is not an ancestor", leader, []string{leader}},
		{"independent brief", independent, []string{independent}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := e.s.continuationTodos(tc.id); !slices.Equal(got, tc.want) {
				t.Fatalf("chain = %v, want %v", got, tc.want)
			}
		})
	}

	setContinues := func(id, parent string) {
		e.s.tbriefs.mu.Lock()
		link := e.s.tbriefs.links[id]
		link.Continues = parent
		e.s.tbriefs.links[id] = link
		e.s.tbriefs.mu.Unlock()
	}
	setContinues(c, independent)
	if got := e.s.continuationTodos(c); !slices.Equal(got, []string{c}) {
		t.Fatalf("cross-brief damage imported %v", got)
	}
	setContinues(c, "todo_missing")
	if got := e.s.continuationTodos(c); !slices.Equal(got, []string{c}) {
		t.Fatalf("missing-parent damage imported %v", got)
	}
	setContinues(c, b)
	setContinues(a, c)
	if got := e.s.continuationTodos(c); !slices.Equal(got, []string{a, b, c}) {
		t.Fatalf("cycle repeated or lost a to-do: %v", got)
	}
}

func TestContinuationDecisionsPersistAndReachFirstPrompts(t *testing.T) {
	database := todoTestDB(t)
	e := newTodoEnv(t, database)
	e.f.setSessions("box")
	ctx := context.Background()
	a, b, c := e.create("阶段 A").ID, e.create("阶段 B").ID, e.create("阶段 C").ID
	branch, leader, independent := e.create("分支").ID, e.create("无关 leader").ID, e.create("独立 brief").ID
	brief, err := e.s.putTaskBrief(ctx, briefRecord{Goal: "同一份工作"}, a)
	if err != nil {
		t.Fatal(err)
	}
	for _, link := range []struct{ todo, continues string }{{b, a}, {c, b}, {branch, a}, {leader, ""}} {
		legacyLink(t, e.s, brief.ID, link.todo, link.continues, "交接")
	}
	if _, err := e.s.putTaskBrief(ctx, briefRecord{Goal: "另一份工作"}, independent); err != nil {
		t.Fatal(err)
	}
	if err := e.s.linkTodoAgent(ctx, b, "box", "agent-b", "B Agent", "/code", "claude"); err != nil {
		t.Fatal(err)
	}

	base := time.Date(2026, 11, 14, 8, 0, 0, 0, time.UTC)
	insert := func(row managerstore.TodoDecisionRow) {
		t.Helper()
		if inserted, err := database.InsertTodoDecision(ctx, row); err != nil || !inserted {
			t.Fatalf("insert %s: inserted=%v err=%v", row.ID, inserted, err)
		}
	}
	insert(managerstore.TodoDecisionRow{ID: "dec_a_old", TodoID: a, Question: "发布平台？", Choice: "仅 iOS", Reason: "旧理由", Source: managerstore.DecisionManual, CreatedAt: base})
	insert(managerstore.TodoDecisionRow{ID: "dec_a_live", TodoID: a, Question: "发布平台？", Choice: "安卓", Reason: "先覆盖现有用户", Source: managerstore.DecisionManual,
		SupersedesID: "dec_a_old", CreatedAt: base.Add(time.Minute)})
	insert(managerstore.TodoDecisionRow{ID: "dec_b_card", TodoID: b, Question: "发布平台？", Choice: "全平台", Reason: "避免再次返工", Source: managerstore.DecisionCard,
		SourceMachine: "box", SourceSession: "agent-b", SourceMessage: "ix-b", CreatedAt: base.Add(2 * time.Minute)})
	insert(managerstore.TodoDecisionRow{ID: "dec_c_agent", TodoID: c, Question: "验收方式？", Choice: "真实设备", Reason: "模拟器不够", Source: managerstore.DecisionAgent,
		SourceMachine: "box", SourceSession: "agent-c", SourceMessage: "note-c", CreatedAt: base.Add(3 * time.Minute)})
	for i, row := range []managerstore.TodoDecisionRow{
		{ID: "dec_branch", TodoID: branch, Question: "分支问题", Choice: "分支答案", Source: managerstore.DecisionManual},
		{ID: "dec_leader", TodoID: leader, Question: "leader 问题", Choice: "leader 答案", Source: managerstore.DecisionManual},
		{ID: "dec_independent", TodoID: independent, Question: "独立问题", Choice: "独立答案", Source: managerstore.DecisionManual},
	} {
		row.CreatedAt = base.Add(time.Duration(i+4) * time.Minute)
		insert(row)
	}

	for _, prompt := range []string{
		e.s.withTodoDecisions(ctx, c, "继续"),
		func() string {
			res, err := e.s.TodoHandoff(ctx, TodoHandoff{TodoID: c, Text: "继续"})
			if err != nil {
				t.Fatal(err)
			}
			return res.Text
		}(),
	} {
		assertContinuationDecisionPrompt(t, e.s, prompt)
	}
	// Card delegation still reads only the current to-do: carrying history to a new Agent creates no new auto-answer grant.
	own := e.s.todoDecisionsContext(ctx, c)
	if !strings.Contains(own, "真实设备") || strings.Contains(own, "earlier task") || strings.Contains(own, "全平台") {
		t.Fatalf("single-todo delegation context changed: %q", own)
	}

	for _, retry := range []bool{false, true} {
		if _, _, err := e.s.startTaskAgent(ctx, &PlanTask{TodoID: c, Prompt: "计划继续", Machine: "box", Cwd: "/code"}, retry); err != nil {
			t.Fatalf("startTaskAgent(retry=%v): %v", retry, err)
		}
	}
	if err := e.s.linkTodoAgent(ctx, c, "box", "old", "Previous worker", "/code", "codex"); err != nil {
		t.Fatal(err)
	}
	e.f.setSessions("box", proto.Session{MachineID: "box", SessionID: "old", Cwd: "/code", Launcher: "codex", Agent: "codex",
		Status: proto.StatusOffline, Capabilities: &proto.SessionCapabilities{StopCause: proto.StopUser}})
	if _, err := e.s.routeToTask(ctx, todoNow(e.s, c).Origin, c, "用户继续"); err != nil {
		t.Fatalf("routeToTask: %v", err)
	}
	e.f.mu.Lock()
	starts := append([]map[string]any(nil), e.f.starts...)
	e.f.mu.Unlock()
	if len(starts) != 3 {
		t.Fatalf("got %d Agent starts, want start, retry and successor", len(starts))
	}
	for _, start := range starts {
		prompt, _ := start["prompt"].(string)
		assertContinuationDecisionPrompt(t, e.s, prompt)
	}
	if prompt, _ := starts[2]["prompt"].(string); !strings.Contains(prompt, "用户继续") {
		t.Fatalf("successor lost the user's text: %q", prompt)
	}

	// A new manager reads both the links and the original rows from Postgres; it neither copies nor flattens them.
	restarted := newServiceOn(t, e.f, database)
	res, err := restarted.TodoHandoff(ctx, TodoHandoff{TodoID: c, Text: "重载后继续"})
	if err != nil {
		t.Fatal(err)
	}
	assertContinuationDecisionPrompt(t, restarted, res.Text)
	if rows, err := database.ListTodoDecisions(ctx, c, true); err != nil || len(rows) != 1 || rows[0].ID != "dec_c_agent" {
		t.Fatalf("continuation copied decisions onto the current todo: %+v, %v", rows, err)
	}
}

func assertContinuationDecisionPrompt(t *testing.T, s *Service, prompt string) {
	t.Helper()
	base := time.Date(2026, 11, 14, 8, 0, 0, 0, time.UTC)
	loc := s.location(context.Background())
	when := func(d time.Duration) string { return base.Add(d).In(loc).Format("01-02 15:04") }
	for _, want := range []string{
		"1. 发布平台？\n   Chose: 安卓\n   Reason: 先覆盖现有用户\n   (" + when(time.Minute) + "; earlier task “阶段 A”)",
		"2. 发布平台？\n   Chose: 全平台\n   Reason: 避免再次返工\n   (" + when(2*time.Minute) + ", the user's answer to a question from “B Agent”; earlier task “阶段 B”)",
		"3. 验收方式？\n   Chose: 真实设备\n   Reason: 模拟器不够\n   (" + when(3*time.Minute) + ", recorded by the Agent during the work, not decided by the user)",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt is missing %q:\n%s", want, prompt)
		}
	}
	if strings.Count(prompt, "发布平台？") != 2 {
		t.Errorf("the two effective, conflicting answers must each appear once:\n%s", prompt)
	}
	for _, unwanted := range []string{"仅 iOS", "旧理由", "分支问题", "leader 问题", "独立问题"} {
		if strings.Contains(prompt, unwanted) {
			t.Errorf("prompt contains %q:\n%s", unwanted, prompt)
		}
	}
}

func TestTodoDecisionViewDerivesHistoricalActorsWithoutRewritingRows(t *testing.T) {
	database := todoTestDB(t)
	e := newTodoEnv(t, database)
	ctx := context.Background()
	root, worker := e.create("Root to-do"), e.create("Worker to-do")
	if err := e.s.linkTodoAgentWithSourceAllowingDone(ctx, root.ID, "box", "former-lead", "Supervisor", "", "codex", "", sourceLeader, "", false); err != nil {
		t.Fatal(err)
	}
	if err := e.s.linkTodoAgentWithSourceAllowingDone(ctx, worker.ID, "box", "worker", "Worker", "", "codex", "", sourceWorker, root.ID, false); err != nil {
		t.Fatal(err)
	}
	at := decisionNow()
	for i, row := range []managerstore.TodoDecisionRow{
		{ID: "manual", Source: managerstore.DecisionManual},
		{ID: "card", Source: managerstore.DecisionCard, SourceSession: "worker"},
		{ID: "thread", Source: managerstore.DecisionThread},
		{ID: "legacy", Source: managerstore.DecisionAgent, SourceSession: "box/former-lead"},
		{ID: "implementation", Source: managerstore.DecisionAgent, SourceSession: "worker"},
		{ID: "other-machine", Source: managerstore.DecisionAgent, SourceMachine: "other", SourceSession: "former-lead"},
	} {
		row.TodoID, row.Question, row.Choice, row.CreatedAt = worker.ID, "Which version?", "First", at.Add(time.Duration(i)*time.Second)
		if inserted, err := database.InsertTodoDecision(ctx, row); !inserted || err != nil {
			t.Fatalf("seed %s: %v, %v", row.ID, inserted, err)
		}
	}
	e.s.askAnswered(ctx, worker.ID, "box/current-lead", proto.Interaction{ID: "synthetic-question",
		Questions: []proto.Question{{Question: "Which check?"}}}, map[string]string{"Which check?": "Smoke test"}, "Run it first")

	var view struct{ Decisions []TodoDecisionView }
	if err := json.Unmarshal(e.must("GET", "/api/v1/todos/"+worker.ID+"/decisions?all=1", "").Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"manual": "owner", "card": "owner", "thread": "owner", "legacy": "supervisor", "implementation": "worker", "other-machine": "worker"}
	if len(view.Decisions) != len(want)+1 {
		t.Fatalf("decisions: %+v", view.Decisions)
	}
	for _, d := range view.Decisions {
		if d.Source == managerstore.DecisionSupervisor {
			if d.SourceSession != "box/current-lead" || d.Actor != "supervisor" || d.Reason != "Run it first" {
				t.Fatalf("new supervisor answer: %+v", d)
			}
		} else if d.Actor != want[d.ID] || d.ID == "legacy" && d.Source != managerstore.DecisionAgent {
			t.Fatalf("actor or historical source: %+v", d)
		}
	}
}

// todoDecisionsContext is the context block of one todo's decisions in effect, for supervision and card delegation;
// empty when it has none or they cannot be read.
func (s *Service) todoDecisionsContext(ctx context.Context, todoID string) string {
	return s.renderTodoDecisionsContext(ctx, todoID, []string{todoID})
}
