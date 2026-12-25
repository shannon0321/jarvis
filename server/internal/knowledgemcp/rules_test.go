package knowledgemcp

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/knowledge"
)

// owner knows one answered card and one thing the owner said.
type owner struct {
	told     []knowledge.RuleChange
	memories []knowledge.MemoryChange
}

func (o *owner) Proof(_ context.Context, quote string) (string, error) {
	switch quote {
	case "odc_1234567890ab":
		return "card odc_1234567890ab: all approved", nil
	case "delete before you add":
		return "the owner: “delete before you add”", nil
	}
	return "", errors.New("the owner said no such words")
}
func (o *owner) AboutMe(context.Context) string { return "" }
func (o *owner) Changed(_ context.Context, change knowledge.RuleChange) {
	o.told = append(o.told, change)
}
func (o *owner) Remembered(_ context.Context, change knowledge.MemoryChange) {
	o.memories = append(o.memories, change)
}

func ruleCall(rule, quote string) map[string]any {
	return map[string]any{"domain": "equipment", "markdown": "# Delete first\n\n先删后加 delete first.\n",
		"questions": []string{"先删后加", "delete first"}, "rule": rule, "applies_to": "global", "quote": quote}
}

func TestOnlyACallerWithTheOwnersProofWritesARule(t *testing.T) {
	t.Parallel()
	s, commits := testServer(t)
	ctx := t.Context()
	for name, call := range map[string]map[string]any{
		"an agent":           ruleCall("Delete first.", "delete before you add"),
		"an agent, replaces": {"ref": "x", "replaces": "none"},
	} {
		tool := "knowledge_create"
		if call["ref"] != nil {
			tool = "knowledge_patch"
		}
		if _, err := s.Call(ctx, tool, payload(call)); !errors.Is(err, errRuleNotOwner) {
			t.Errorf("%s: %v", name, err)
		}
	}
	o := &owner{}
	s.Owned(o)
	if _, err := s.Call(ctx, "knowledge_create", payload(ruleCall("Delete first.", ""))); !errors.Is(err, errRuleQuote) {
		t.Errorf("no quote: %v", err)
	}
	if _, err := s.Call(ctx, "knowledge_create", payload(ruleCall("Delete first.", "I always wanted this"))); err == nil || !strings.Contains(err.Error(), "no such words") {
		t.Errorf("made-up quote: %v", err)
	}
	if len(*commits) != 0 || len(o.told) != 0 {
		t.Fatalf("refused writes left a trace: %v %v", *commits, o.told)
	}

	result, err := s.Call(ctx, "knowledge_create", payload(ruleCall("Delete first.", "odc_1234567890ab")))
	if err != nil {
		t.Fatal(err)
	}
	if len(*commits) != 1 || len(o.told) != 1 || o.told[0].Action != "added" || o.told[0].Rule != "Delete first." {
		t.Fatalf("commits %v, told %+v", *commits, o.told)
	}
	// The model's view carries neither the change told to the owner nor anything it did not ask.
	text, failed := resultText(result, nil)
	if failed || strings.Contains(text, "\"Rule\"") || strings.Contains(text, "pages") {
		t.Fatalf("model view: %s", text)
	}
	if len(o.memories) != 0 {
		t.Fatalf("rule write emitted memory change: %+v", o.memories)
	}
}

func TestNonRuleWritesNotifyMainOwnerWithLogicalRefAndNoPaths(t *testing.T) {
	t.Parallel()
	s, _ := testServer(t)
	ctx := t.Context()

	// A worker session (no owner) writes a regular page without notifying any owner.
	workerRes, err := s.Call(ctx, "knowledge_create", payload(map[string]any{
		"domain":    "equipment",
		"kind":      "qa",
		"markdown":  "# Worker note\n\n工人笔记 Worker note summary.\n\n## Evidence\n- 2026-01-02 test Verified.\n",
		"questions": []string{"工人笔记", "worker note"},
	}))
	if err != nil {
		t.Fatal(err)
	}
	workerChange := workerRes.(knowledge.ChangeResult)
	if workerChange.Ref == "" {
		t.Fatal("missing ref")
	}

	o := &owner{}
	s.Owned(o)
	created, err := s.Call(ctx, "knowledge_create", payload(map[string]any{
		"domain":    "equipment",
		"kind":      "runbook",
		"markdown":  "# Browser check\n\n浏览器检查 Browser check summary.\n\n## Evidence\n- 2026-01-02 user_confirmed Confirmed.\n",
		"questions": []string{"浏览器检查", "browser check"},
	}))
	if err != nil {
		t.Fatal(err)
	}
	if len(o.memories) != 1 {
		t.Fatalf("memories = %+v", o.memories)
	}
	got := o.memories[0]
	if got.Action != "added" || got.Title != "Browser check" || got.Domain != "equipment" || got.Kind != "runbook" ||
		got.Page != "runbook:browser-check" || strings.ContainsAny(got.Page, "/\\") || strings.HasSuffix(got.Page, ".md") {
		t.Fatalf("unexpected memory create: %+v", got)
	}
	text, failed := resultText(created, nil)
	if failed || strings.Contains(text, "\"Memory\"") {
		t.Fatalf("model view leaked Memory: %s", text)
	}

	changeRes := created.(knowledge.ChangeResult)
	if _, err := s.Call(ctx, "knowledge_patch", payload(map[string]any{
		"ref":     changeRes.Ref,
		"summary": "更新后的浏览器检查 Updated browser check summary.",
		"edits":   []map[string]any{{"old": "Browser check summary.", "new": "Updated browser check summary."}},
	})); err != nil {
		t.Fatal(err)
	}
	if len(o.memories) != 2 {
		t.Fatalf("memories after patch = %+v", o.memories)
	}
	patched := o.memories[1]
	if patched.Action != "updated" || patched.Page != "runbook:browser-check" || !strings.Contains(patched.Summary, "Updated browser check") {
		t.Fatalf("unexpected memory patch: %+v", patched)
	}
}
