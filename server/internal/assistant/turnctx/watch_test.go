package turnctx

import (
	"fmt"
	"strings"
	"testing"
)

// estimateTokens is a conservative token count for ASCII text: one token per three bytes, rounded up.
func estimateTokens(s string) int { return (len(s) + 2) / 3 }

func TestTasksWatchAddsNothingWhenNoTaskIsStalled(t *testing.T) {
	if line := TasksWatch(nil); line != "" {
		t.Fatalf("TasksWatch(nil) = %q, want nothing", line)
	}
	if got := WithTasksWatch("hello", ""); got != "hello" {
		t.Fatalf("WithTasksWatch with no line = %q, want the text unchanged (zero tokens)", got)
	}
}

func TestTasksWatchIsOneLineUnder120Tokens(t *testing.T) {
	items := []WatchItem{{ID: "todo_1a2b3c4d5e6f7a8b", Words: "worker offline", For: "17m"},
		{ID: "todo_2b3c4d5e6f7a8b9c", Words: "supervisor idle, no check set", For: "3m"}}
	line := TasksWatch(items)
	want := "[Tasks Watch] stalled=2 (todo_1a2b3c4d5e6f7a8b: worker offline 17m; todo_2b3c4d5e6f7a8b9c: supervisor idle, no check set 3m); todo_get <id> for details"
	if line != want {
		t.Fatalf("line = %q\nwant  %q", line, want)
	}
	block := WithTasksWatch("what is the status?", line)
	head, rest, _ := strings.Cut(block, "\n\n")
	if rest != "what is the status?" || strings.Contains(head, "\n") || !strings.HasPrefix(head, `<persona-context kind="tasks-watch">[Tasks Watch]`) {
		t.Fatalf("block = %q", block)
	}
	if n := estimateTokens(head); n >= 120 {
		t.Fatalf("context block is ~%d tokens, want < 120", n)
	}
}

func TestTasksWatchStaysUnder120TokensWithManyLongEntries(t *testing.T) {
	var items []WatchItem
	for i := range 40 {
		items = append(items, WatchItem{ID: fmt.Sprintf("todo_%016x", i), Words: strings.Repeat("very long reason ", 10), For: "999d"})
	}
	line := TasksWatch(items)
	if !strings.Contains(line, "stalled=40") || !strings.Contains(line, "+37 more") {
		t.Fatalf("line = %q", line)
	}
	head, _, _ := strings.Cut(WithTasksWatch("x", line), "\n\n")
	if len(head) > watchBytes || estimateTokens(head) >= 120 || !strings.HasSuffix(head, "</persona-context>") {
		t.Fatalf("block of %d bytes (~%d tokens): %q", len(head), estimateTokens(head), head)
	}
}
