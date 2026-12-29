package prompts

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

// A recovery state entry names the to-do and where it stands; its notes and criteria stay in the to-do. The entry is
// the same text whichever harness (any CLI or runtime) the recovered conversation runs on.
func TestARecoveryTodoIsLeanWhateverItsNotes(t *testing.T) {
	notes := "{\"source\": \"metadata\", \"run\": 7}\n\n# Background\nMigrate the export job to the streaming writer; keep the old path behind a flag.\n" +
		strings.Repeat("Long background paragraph that the to-do keeps for todo_get. ", 60)
	var criteria []string
	for i := range 6 {
		criteria = append(criteria, strings.Repeat("criterion "+string(rune('A'+i))+" with a long explanation; ", 8))
	}
	got := renderTestTodo(RecoveryTodo{ID: "todo_1", Title: "  Migrate the export job\n(second line)  ", Stage: "working",
		State: "pending_review", Notes: notes, DoneWhen: criteria,
		Agents: []string{"m1/s1", "m1/s2", "m2/s3", "m2/s4", "m3/s5", "m3/s6"}})
	for _, want := range []string{
		"stage=working · state=pending_review", "title: Migrate the export job (second line)",
		"background: Migrate the export job to the streaming writer; keep the old path behind a flag.",
		"done_when (6): criterion A with a long",
		"agents: m1/s1, m1/s2, m2/s3, m2/s4 +2",
		"todo_get id=todo_1",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
	if strings.Contains(got, "Long background paragraph") || strings.Contains(got, "metadata") || strings.Contains(got, "criterion E") {
		t.Errorf("the entry carries the notes, their metadata or criteria past the fourth:\n%s", got)
	}
	if len(got) > 900 {
		t.Errorf("entry of %d bytes:\n%s", len(got), got)
	}
}

func TestARecoveryTodoClipsByCharacters(t *testing.T) {
	title := strings.Repeat("迁移导出任务", 40) // 240 runes, 720 bytes
	got := renderTestTodo(RecoveryTodo{ID: "todo_2", Title: title, Stage: "planning", Notes: "\n\n" + strings.Repeat("状态", 200),
		DoneWhen: []string{strings.Repeat("验收", 100)}})
	_, fields, _ := strings.Cut(got, "title: ")
	first, _, _ := strings.Cut(fields, "\n")
	if n := utf8.RuneCountInString(first); n != recoveryTitleRunes || !strings.HasSuffix(first, "…") || !utf8.ValidString(got) {
		t.Fatalf("title of %d runes: %q", n, first)
	}
	status, _, _ := strings.Cut(strings.SplitN(got, "background: ", 2)[1], "\n")
	if utf8.RuneCountInString(status) != recoveryBackgroundRunes {
		t.Fatalf("status of %d runes", utf8.RuneCountInString(status))
	}
	if strings.Contains(got, "agents:") || strings.Contains(got, "state=") {
		t.Fatalf("empty parts are rendered:\n%s", got)
	}
	for want, todo := range map[string]RecoveryTodo{
		"stage=done · todo_get id=todo_3\ntitle: Plain":             {ID: "todo_3", Title: "Plain", Stage: "done"},
		"todo_get id=todo_4\ntitle: No stage":                       {ID: "todo_4", Title: "No stage"},
		"state=parked · waiting=owner · todo_get id=todo_5":         {ID: "todo_5", State: "parked", OwnerWait: true},
		"todo_get id=todo_6\ndone_when (3, 1 met, 1 not_met)":       {ID: "todo_6", CriterionStates: []string{"met", "not_met", "pending"}},
		"todo_get id=todo_7\ndone_when (2, 1 met): builds; is fast": {ID: "todo_7", CriterionStates: []string{"met", "pending"}, DoneWhen: []string{"builds", "is fast"}},
	} {
		if got := renderTestTodo(todo); got != want {
			t.Errorf("entry %q, want %q", got, want)
		}
	}
}

// Main has todo_get, so its entries carry no previews: with a busy board every to-do keeps its title and its Agent,
// where cut criteria of the first ones used to take that room.
func TestEveryOpenTodoOfABusyBoardKeepsItsTitle(t *testing.T) {
	t.Parallel()
	var data CompactRecovery
	for i := range 20 {
		data.State = append(data.State, RecoveryTodoEntry(RecoveryTodo{ID: fmt.Sprintf("todo_%016x", i), Title: fmt.Sprintf("%s第%d项", strings.Repeat("开发机任务迁移与验收", 3), i),
			Stage: "develop", CriterionStates: []string{"pending", "pending", "met"}, Agents: []string{"build-machine/00000000-0000-4000-8000-000000000000 (worker, working, model-a)"}}))
		data.Decisions = append(data.Decisions, RecoveryEntry{DecisionTask: fmt.Sprintf("todo_%016x", i), Source: fmt.Sprintf("decision/dec_%016x", i), Text: strings.Repeat("按推荐方案执行，先核实再发布。", 4)})
	}
	got := data.Within(16 * 1024)
	for i, e := range got.State {
		if !strings.Contains(e.Text, fmt.Sprintf("第%d项", i)) || !strings.Contains(e.Text, "(worker, working, model-a)") {
			t.Fatalf("to-do %d lost its title or its Agent:\n%s", i, e.Text)
		}
	}
	if len(got.State) != 20 || len(got.Decisions) != 20 {
		t.Fatalf("%d to-dos and %d decisions, want all 20", len(got.State), len(got.Decisions))
	}
}

func renderTestTodo(t RecoveryTodo) string { return RecoveryTodoEntry(t).todo.fit(6144) }

func TestRecoveryPreservesActionsAndReferencesBeforeBackground(t *testing.T) {
	t.Parallel()
	for _, budget := range []int{3072, 6144} {
		for _, text := range []string{"<&>", "界&", "é", "🚀", "A > B", "🧭 & \""} {
			data := CompactRecovery{ID: strings.Repeat("c", 36)}
			for _, id := range []string{"todo_one", "todo_two"} {
				data.State = append(data.State, RecoveryTodoEntry(RecoveryTodo{
					ID: id, Stage: "working", State: "review", Title: strings.Repeat(text, 120),
					Agents: []string{"box/worker", strings.Repeat("x", 900), "box/extra"},
					Notes:  strings.Repeat(text, 160), DoneWhen: []string{strings.Repeat(text, 100), "verify"},
				}))
			}
			data.Pins = []RecoveryEntry{{Source: "too-large", Text: strings.Repeat(text, 10000)}, {Source: "pin", Text: "Keep <this> & that"}}
			got := RenderBoundedCompactRecovery(data, budget)
			if len(got) > budget || !utf8.ValidString(got) || strings.Contains(got, "too-large") || !strings.Contains(got, "Keep <this> & that") {
				t.Fatalf("invalid recovery: %s", got)
			}
			for _, id := range []string{"todo_one", "todo_two"} {
				if !strings.Contains(got, "[state | todo/"+id+"]") || strings.Count(got, "stage=working · state=review · todo_get id="+id) != 1 {
					t.Fatal(got)
				}
			}
			if strings.Count(got, "box/worker +2") != 2 || strings.Count(got, "done_when (2)") != 2 {
				t.Fatal(got)
			}
			if strings.Contains(got, "&amp;") || strings.Contains(got, "&lt;") {
				t.Fatal("quoted wording was escaped", got)
			}
			if RenderBoundedCompactRecovery(data, budget) != got {
				t.Fatal("prepared state mutated")
			}
		}
	}
}

func TestRecoveryReclaimsSlackForOpenWorkAndWholeRecentQuotes(t *testing.T) {
	t.Parallel()
	for _, budget := range []int{3072, 6144} {
		quote := strings.Repeat("a", budget/4)
		data := CompactRecovery{ID: "checkpoint", State: []RecoveryEntry{RecoveryTodoEntry(RecoveryTodo{ID: "open", Stage: "review", Notes: strings.Repeat("background ", 50), DoneWhen: []string{"verify"}})}, Pins: []RecoveryEntry{{Source: "pin", Text: quote}}}
		got := RenderBoundedCompactRecovery(data, budget)
		if len(got) > budget || !strings.Contains(got, "todo_get id=open") || !strings.Contains(got, quote) || strings.Count(got, "[owner quote | pin]") != 1 {
			t.Fatal(got)
		}
		if len(got) >= budget-10 {
			t.Fatal("unneeded padding")
		}
	}
}

func TestRecoveryPrioritizesNonNegotiableRulesUnder16KiBBudgetAndRuneClips(t *testing.T) {
	t.Parallel()
	const budget = 16 * 1024
	data := CompactRecovery{
		ID: "checkpoint-16k",
		Rules: []RecoveryEntry{
			{Source: "settings/launch_policy", Text: "machine box: allow_launchers=codex; allow_cwd=~/work"},
			{Source: "standing_authorization/sa1", Text: "actions=push conditions=绝不直接推送到主分支；" + strings.Repeat("核心边界规则不可违反。", 600)},
		},
		State: []RecoveryEntry{
			RecoveryTodoEntry(RecoveryTodo{ID: "t1", Stage: "working", Title: strings.Repeat("状态", 50), Notes: strings.Repeat("背景", 100)}),
		},
		Decisions: []RecoveryEntry{
			{DecisionTask: "t1", Source: "decision/d1", Text: strings.Repeat("已确认的方案决策内容。", 150)},
		},
		Pins: []RecoveryEntry{
			{Source: "session/box/main/item/u1", Text: strings.Repeat("用户原始指令。", 120)},
		},
	}
	got := RenderBoundedCompactRecovery(data, budget)
	if len(got) > budget || !utf8.ValidString(got) {
		t.Fatalf("len=%d valid=%v", len(got), utf8.ValidString(got))
	}
	for _, want := range []string{"[rule | settings/launch_policy]", "allow_launchers=codex", "[rule | standing_authorization/sa1]", "绝不直接推送到主分支", "todo_get id=t1"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in recovery (%d bytes)", want, len(got))
		}
	}
	// Under tighter pressure, an overlong CJK rule is rune-safely clipped in pass 2 rather than dropped.
	tight := RenderBoundedCompactRecovery(CompactRecovery{
		ID:    "tight",
		Rules: []RecoveryEntry{{Source: "standing_authorization/sa1", Text: "禁止触碰生产库：" + strings.Repeat("保留中文规则", 400)}},
		Pins:  []RecoveryEntry{{Source: "pin", Text: "keep"}},
	}, 1024)
	if len(tight) > 1024 || !utf8.ValidString(tight) || !strings.Contains(tight, "[rule | standing_authorization/sa1]") || !strings.Contains(tight, "禁止触碰生产库") || !strings.HasSuffix(strings.TrimSpace(strings.Split(tight, "[owner quote")[0]), "…") {
		t.Fatalf("tight rule clipping failed (%d bytes):\n%s", len(tight), tight)
	}
}

// Even a full set of finished agent pointers must leave room for the open task's whole decisions.
func TestRecoverySpendsOnlySpareBytesOnFinishedWork(t *testing.T) {
	t.Parallel()
	const budget = 16 * 1024
	data := CompactRecovery{State: []RecoveryEntry{RecoveryTodoEntry(RecoveryTodo{ID: "open", Title: "T"})}}
	for i := range 4 {
		data.Decisions = append(data.Decisions, RecoveryEntry{DecisionTask: "open", Source: fmt.Sprintf("decision/d%d", i), Text: strings.Repeat(string(rune('a'+i)), 4000)})
	}
	for i := range 8 {
		data.Finished = append(data.Finished, RecoveryEntry{Source: fmt.Sprintf("todo/done%d", i), Text: fmt.Sprintf("box/agent%d · %s", i, strings.Repeat("t", 64))})
	}
	got := data.Within(budget)
	text := render("assistant/recovery_records", got.Sections())
	if len(text) > budget || !strings.Contains(text, "todo_get id=open") || len(got.Decisions) != 4 {
		t.Fatalf("%d choices and %d finished in %d bytes", len(got.Decisions), len(got.Finished), len(text))
	}
	for _, e := range data.Decisions {
		if !strings.Contains(text, e.Text) {
			t.Fatalf("lost %s", e.Source)
		}
	}
	for i := range data.Decisions {
		data.Decisions[i].DecisionTask, data.Decisions[i].Closed = "done0", true
	}
	if got := data.Within(budget); len(got.Finished) != 8 || len(got.Decisions) != 3 {
		t.Fatalf("finished pointers and recent history: got %d and %d", len(got.Finished), len(got.Decisions))
	}
}
