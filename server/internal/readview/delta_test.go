package readview

import (
	"strings"
	"testing"
)

const deltaBody = "todo_1 \"Ship it\" [open]\n" +
	"notes: (omitted, 900 characters; include_notes=true for full notes)\n" +
	"done_when (current reports, not a task acceptance):\n" +
	"1. [unmet] the build passes\n" +
	"2. [unmet] the docs say how\n" +
	"agents:\n" +
	"- box/s1 \"worker\" working\n" +
	"- box/s2 \"helper\" idle\n"

func TestDeltaListsChangedAndRemovedBlocksOnly(t *testing.T) {
	t.Parallel()
	next := strings.Replace(deltaBody, "1. [unmet] the build passes\n", "1. [met] the build passes\n   go build: ok\n", 1)
	next = strings.Replace(next, "- box/s2 \"helper\" idle\n", "", 1)
	got, ok := Delta(deltaBody, next)
	want := "1. [met] the build passes\n   go build: ok\nremoved: - box/s2 \"helper\" idle\n"
	if !ok || got != want {
		t.Fatalf("delta %v: %q, want %q", ok, got, want)
	}
	if _, ok := Delta(deltaBody, "something else entirely\n"); ok {
		t.Fatal("a delta longer than the view was preferred to it")
	}
}

func TestKeptProjectionsBelongToOneReaderAndViewUntilReset(t *testing.T) {
	t.Parallel()
	var b Book
	scope := b.Bind(t.Context(), "reader", "todo_1")
	scope.Keep("v1", "full", "body")
	if got, ok := scope.Kept("v1", "full"); !ok || got != "body" {
		t.Fatalf("kept %q %v", got, ok)
	}
	if _, ok := scope.Kept("v1", "brief"); ok {
		t.Fatal("another view got the projection")
	}
	if _, ok := b.Bind(t.Context(), "other", "todo_1").Kept("v1", "full"); ok {
		t.Fatal("another reader got the projection")
	}
	b.Reset("reader")
	if _, ok := b.Bind(t.Context(), "reader", "todo_1").Kept("v1", "full"); ok {
		t.Fatal("a compacted reader kept its projection")
	}
	scope.Keep("v2", "full", "body")
	if _, ok := scope.Kept("v2", "full"); ok {
		t.Fatal("a scope from before the reset kept a projection")
	}
	scope = b.Bind(t.Context(), "reader", "todo_1")
	scope.Keep("big", "full", strings.Repeat("x", keptBytes+1))
	if _, ok := scope.Kept("big", "full"); ok {
		t.Fatal("an oversized projection was kept")
	}
	for i := range keptViews + 5 {
		scope.Keep("n"+strings.Repeat("i", i), "full", "body")
	}
	if len(b.kept) != keptViews {
		t.Fatalf("kept %d projections", len(b.kept))
	}
}
