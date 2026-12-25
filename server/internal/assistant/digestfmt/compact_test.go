package digestfmt

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/prompts"
)

func TestAcceptedEntryStaysUnder300BytesAndPreservesKeyMetadata(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		in   AcceptedInput
		want []string
	}{
		{
			name: "standard accepted with PR and multi-line review note",
			in: AcceptedInput{
				ID:      "todo_574158c99e2d0d7f",
				Title:   "Fix the login crash",
				By:      "supervisor",
				Agent:   "s2",
				PR:      "https://github.com/example/repo/pull/42",
				PRState: "merged",
				Reason:  "Verified all 4 criteria independently.\nVerbose second line stays in SQLite.",
			},
			want: []string{"Fix the login crash", "todo_574158c99e2d0d7f", "Accepted", "its supervisor Agent s2", "https://github.com/example/repo/pull/42", "(merged)", "Verified all 4 criteria independently.", `todo_get(id="todo_574158c99e2d0d7f")`},
		},
		{
			name: "adversarial long Chinese title and conclusion with PR",
			in: AcceptedInput{
				ID:      "todo_abcdef0123456789",
				Title:   "上下文工程重构四跳消息放大链全面指针化改造与端到端回归验证专项任务",
				By:      "supervisor",
				Agent:   "lead9",
				PR:      "https://github.com/example/service/pull/9876",
				PRState: "merged",
				Reason:  strings.Repeat("已完成独立验收并通过全量门禁校验与体积压测，", 8),
			},
			want: []string{"todo_abcdef0123456789", "Accepted", "its supervisor Agent lead9", "https://github.com/example/service/pull/9876", `todo_get(id="todo_abcdef0123456789")`},
		},
		{
			name: "cancelled outcome keeps reason and lookup hint",
			in: AcceptedInput{
				ID:      "todo_cancel01",
				Title:   "Deprecated cleanup",
				Outcome: "cancelled",
				Reason:  "The repository is archived.",
			},
			want: []string{"todo_cancel01", "Cancelled, not done", "The repository is archived.", `todo_get(id="todo_cancel01")`},
		},
		{
			name: "cannot outcome keeps reason and lookup hint",
			in: AcceptedInput{
				ID:      "todo_cannot01",
				Title:   "External webhook sync",
				Outcome: "cannot",
				Reason:  "Vendor API is not public.",
			},
			want: []string{"todo_cannot01", "Closed as cannot be done", "Vendor API is not public.", `todo_get(id="todo_cannot01")`},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			entry := AcceptedEntry(tc.in)
			blocks := prompts.SuperviseBlocks([]prompts.SuperviseEntry{entry}, prompts.SuperviseForMain)
			if len(blocks) != 1 {
				t.Fatalf("got %d blocks, want 1", len(blocks))
			}
			rendered := prompts.RenderSuperviseBlock(blocks[0])
			if !utf8.ValidString(rendered) {
				t.Fatalf("rendered block is not valid UTF-8: %q", rendered)
			}
			if len(rendered) >= AcceptedPointerMaxBytes {
				t.Fatalf("rendered sigAccepted block = %d bytes, want < %d:\n%s", len(rendered), AcceptedPointerMaxBytes, rendered)
			}
			if strings.Contains(rendered, "Acceptance criteria") {
				t.Fatalf("sigAccepted block leaked Acceptance criteria:\n%s", rendered)
			}
			for _, want := range tc.want {
				if !strings.Contains(rendered, want) {
					t.Errorf("rendered block missing %q:\n%s", want, rendered)
				}
			}
		})
	}
}

func TestRuleMemoryDeduplicatesPerSessionAndResetsOnCompaction(t *testing.T) {
	t.Parallel()
	var mem RuleMemory
	prepare := func(to string, count int) (*Delivery, []prompts.SuperviseEntry) {
		entries := []prompts.SuperviseEntry{{Kind: "worker_stopped"}, {Kind: "accepted"}, {Kind: "worker_fault"}}
		return mem.Prepare(to, entries[:count]), entries
	}
	receipt, first := prepare("conv1", 2)
	if first[0].OmitRule || first[1].OmitRule {
		t.Fatal("rules hidden on first delivery")
	}
	first[1].Kind = "worker_fault"
	mem.Confirm(receipt)
	_, again := prepare("conv1", 3)
	if !again[0].OmitRule || !again[1].OmitRule || again[2].OmitRule {
		t.Fatal("confirmed kinds not retained")
	}
	_, other := prepare("conv2", 3)
	if other[0].OmitRule || other[1].OmitRule {
		t.Fatal("other session leaked omit state")
	}
	mem.Reset("conv1")
	mem.Confirm(receipt)
	_, after := prepare("conv1", 3)
	if after[0].OmitRule || after[1].OmitRule {
		t.Fatal("receipt survived compaction")
	}
}
