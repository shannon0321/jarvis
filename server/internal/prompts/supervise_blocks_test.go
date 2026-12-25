package prompts

import (
	"slices"
	"strings"
	"testing"
)

func TestDedupeSuperviseWordsRemovesOverlapsAndPreservesDistinctFacts(t *testing.T) {
	t.Parallel()

	t.Run("exact duplicate said last and evidence", func(t *testing.T) {
		t.Parallel()
		got := DedupeSuperviseWords(SuperviseEntry{
			Said:     "All checks green.",
			Last:     "  All   checks green.\n",
			Evidence: []string{"All checks green.", "commit 1234abcd", "commit 1234abcd"},
		})
		if got.Said != "All checks green." || got.Last != "" || !slices.Equal(got.Evidence, []string{"commit 1234abcd"}) {
			t.Fatalf("unexpected dedup result: %+v", got)
		}
	})

	t.Run("strict substring containment keeps richer superset", func(t *testing.T) {
		t.Parallel()
		got := DedupeSuperviseWords(SuperviseEntry{
			Said:     "Tests passed.",
			Last:     "Updated cache invalidation. Tests passed. Ready to merge.",
			Evidence: []string{"Tests passed.", "go test -race ok"},
		})
		if got.Said != "" || !strings.Contains(got.Last, "Updated cache invalidation.") || !slices.Equal(got.Evidence, []string{"go test -race ok"}) {
			t.Fatalf("unexpected subset dedup result: %+v", got)
		}
	})

	t.Run("richer evidence replaces redundant said without dropping facts", func(t *testing.T) {
		t.Parallel()
		got := DedupeSuperviseWords(SuperviseEntry{
			Said:     "go test ok",
			Evidence: []string{"go test ok (24/24 passed in 0.4s)"},
		})
		if got.Said != "" || !slices.Equal(got.Evidence, []string{"go test ok (24/24 passed in 0.4s)"}) {
			t.Fatalf("unexpected evidence superset result: %+v", got)
		}
	})

	t.Run("a partial overlap leaves both whole", func(t *testing.T) {
		t.Parallel()
		in := SuperviseEntry{Said: "Not done:\n- The rollback script.", Last: "Not done:\n- The dashboard."}
		if got := DedupeSuperviseWords(in); got.Said != in.Said || got.Last != in.Last {
			t.Fatalf("a line both have was taken out of one: %+v", got)
		}
	})

	t.Run("short mid-word tokens are never falsely matched", func(t *testing.T) {
		t.Parallel()
		got := DedupeSuperviseWords(SuperviseEntry{
			Said:     "BOOKING service updated.",
			Last:     "OK",
			Evidence: []string{"in", "updated_at index added"},
		})
		if got.Said != "BOOKING service updated." || got.Last != "OK" || !slices.Equal(got.Evidence, []string{"in", "updated_at index added"}) {
			t.Fatalf("distinct short tokens altered: %+v", got)
		}
	})

	t.Run("cjk substrings adjacent to other letters are never falsely stripped", func(t *testing.T) {
		t.Parallel()
		gotNeg1 := DedupeSuperviseWords(SuperviseEntry{
			Said:     "单测未通过，请修复",
			Evidence: []string{"通过"},
		})
		if gotNeg1.Said != "单测未通过，请修复" || !slices.Equal(gotNeg1.Evidence, []string{"通过"}) {
			t.Fatalf("negated CJK substring falsely stripped from Evidence: %+v", gotNeg1)
		}

		gotNeg2 := DedupeSuperviseWords(SuperviseEntry{
			Said: "回归测试通过率下降，请排查",
			Last: "测试通过",
		})
		if gotNeg2.Said != "回归测试通过率下降，请排查" || gotNeg2.Last != "测试通过" {
			t.Fatalf("compound CJK substring falsely stripped from Last: %+v", gotNeg2)
		}

		gotNeg3 := DedupeSuperviseWords(SuperviseEntry{
			Said:     "修复完成但未发布",
			Last:     "发布",
			Evidence: []string{"完成"},
		})
		if gotNeg3.Said != "修复完成但未发布" || gotNeg3.Last != "发布" || !slices.Equal(gotNeg3.Evidence, []string{"完成"}) {
			t.Fatalf("adjacent CJK terms falsely stripped: %+v", gotNeg3)
		}
	})

	t.Run("cjk segments separated by punctuation or whitespace deduplicate cleanly", func(t *testing.T) {
		t.Parallel()
		gotPos1 := DedupeSuperviseWords(SuperviseEntry{
			Said: "已完成改造，测试全绿，等待验收。",
			Last: "测试全绿",
		})
		if gotPos1.Said != "已完成改造，测试全绿，等待验收。" || gotPos1.Last != "" {
			t.Fatalf("punctuation-delimited CJK Last not deduped: %+v", gotPos1)
		}

		gotPos2 := DedupeSuperviseWords(SuperviseEntry{
			Said:     "CI 检查：测试通过！",
			Evidence: []string{"测试通过", "go test -race ok"},
		})
		if gotPos2.Said != "CI 检查：测试通过！" || !slices.Equal(gotPos2.Evidence, []string{"go test -race ok"}) {
			t.Fatalf("punctuation-delimited CJK Evidence not deduped: %+v", gotPos2)
		}

		gotPos3 := DedupeSuperviseWords(SuperviseEntry{
			Said:     "单测未通过，复测后：通过",
			Evidence: []string{"通过"},
		})
		if gotPos3.Said != "单测未通过，复测后：通过" || len(gotPos3.Evidence) != 0 {
			t.Fatalf("later standalone CJK occurrence should match after skipping mid-word occurrence: %+v", gotPos3)
		}
	})
}

func TestSuperviseBlocksHidesCriteriaOnlyForAcceptedEntries(t *testing.T) {
	t.Parallel()
	blocks := SuperviseBlocks([]SuperviseEntry{
		{ID: "todo_acc", Title: "Done task", Kind: "accepted", Detail: "Accepted by the hub", Criteria: []SuperviseCriterion{{Text: "c1", State: "met"}}},
		{ID: "todo_stop", Title: "Open task", Kind: "worker_stopped", Criteria: []SuperviseCriterion{{Text: "c1", State: "met", Evidence: "proof"}}},
	}, SuperviseForMain)
	if len(blocks) != 2 {
		t.Fatalf("got %d blocks, want 2", len(blocks))
	}
	if blocks[0].ShowCriteria {
		t.Fatalf("accepted block should hide criteria: %+v", blocks[0])
	}
	if !blocks[1].ShowCriteria || len(blocks[1].Criteria) != 1 || blocks[1].Criteria[0].Evidence != "proof" {
		t.Fatalf("worker_stopped block lost criteria: %+v", blocks[1])
	}
}

func TestSuperviseBlocksSpecFromTodoStickyAcrossMergedEntries(t *testing.T) {
	t.Parallel()

	t.Run("specFromTodo true followed by non-accepted false stays hidden", func(t *testing.T) {
		t.Parallel()
		blocks := SuperviseBlocks([]SuperviseEntry{
			{ID: "todo_1", Title: "Task 1", Kind: "worker_stopped", SpecFromTodo: true, Criteria: []SuperviseCriterion{{Text: "c1", State: "pending"}}},
			{ID: "todo_1", Title: "Task 1", Kind: "worker_input", SpecFromTodo: false},
		}, SuperviseForMain)
		if len(blocks) != 1 {
			t.Fatalf("got %d blocks, want 1", len(blocks))
		}
		if blocks[0].ShowCriteria {
			t.Fatalf("ShowCriteria flipped back to true after SpecFromTodo=true entry: %+v", blocks[0])
		}
	})

	t.Run("specFromTodo true after non-accepted stays hidden on third entry", func(t *testing.T) {
		t.Parallel()
		blocks := SuperviseBlocks([]SuperviseEntry{
			{ID: "todo_2", Title: "Task 2", Kind: "worker_stopped", SpecFromTodo: false, Criteria: []SuperviseCriterion{{Text: "c1", State: "pending"}}},
			{ID: "todo_2", Title: "Task 2", Kind: "worker_input", SpecFromTodo: true},
			{ID: "todo_2", Title: "Task 2", Kind: "worker_fault", SpecFromTodo: false},
		}, SuperviseForMain)
		if len(blocks) != 1 {
			t.Fatalf("got %d blocks, want 1", len(blocks))
		}
		if blocks[0].ShowCriteria {
			t.Fatalf("ShowCriteria did not remain false once SpecFromTodo=true appeared: %+v", blocks[0])
		}
	})

	t.Run("accepted followed by non-accepted without specFromTodo shows criteria", func(t *testing.T) {
		t.Parallel()
		blocks := SuperviseBlocks([]SuperviseEntry{
			{ID: "todo_3", Title: "Task 3", Kind: "accepted", SpecFromTodo: false, Criteria: []SuperviseCriterion{{Text: "c1", State: "met"}}},
			{ID: "todo_3", Title: "Task 3", Kind: "worker_stopped", SpecFromTodo: false},
		}, SuperviseForMain)
		if len(blocks) != 1 {
			t.Fatalf("got %d blocks, want 1", len(blocks))
		}
		if !blocks[0].ShowCriteria {
			t.Fatalf("ShowCriteria should be true when non-accepted entry merges and no entry had SpecFromTodo: %+v", blocks[0])
		}
	})

	t.Run("cross-entry CJK last words respect unicode rune boundaries", func(t *testing.T) {
		t.Parallel()
		blocks := SuperviseBlocks([]SuperviseEntry{
			{ID: "todo_4", Title: "Task 4", Kind: "worker_stopped", Session: "s1", Said: "回归测试通过率下降，请排查"},
			{ID: "todo_4", Title: "Task 4", Kind: "worker_input", Session: "s2", Last: "测试通过"},
		}, SuperviseForMain)
		if len(blocks) != 1 || len(blocks[0].Words) != 1 || blocks[0].Words[0].Text != "测试通过" {
			t.Fatalf("cross-entry CJK Last was falsely suppressed: %+v", blocks)
		}
	})
}

func TestMainCloseoutKeepsIndependentProofInMixedDigests(t *testing.T) {
	t.Parallel()
	worker := SuperviseEntry{ID: "todo_1", Kind: "worker_input", SpecFromTodo: true, Criteria: []SuperviseCriterion{{Text: "build", State: "pending"}}}
	verified := SuperviseEntry{ID: "todo_1", Kind: "ready_for_main_closeout", Criteria: []SuperviseCriterion{{Text: "build", State: "met", Evidence: "commit abcd1234"}}}
	for _, entries := range [][]SuperviseEntry{{worker, verified}, {verified, worker}} {
		got := RenderSupervise(Supervise{Entries: entries})
		if strings.Count(got, "commit abcd1234") != 1 || !strings.Contains(got, "accept: {}") || strings.Contains(got, "[pending] build") {
			t.Fatalf("missing review proof or action in merged digest: %s", got)
		}
	}
}
