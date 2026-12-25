package turnctx

import (
	"strings"

	"github.com/shannon0321/jarvis/server/internal/prompts"
)

// WatchItem is one stalled task for the [Tasks Watch] line: its id, the stall in a few words and how long it lasted.
type WatchItem struct {
	ID, Words, For string
}

// watchShown is how many tasks the line names; watchBytes bounds the whole context block (under 120 tokens even at
// three bytes a token).
const (
	watchShown = 3
	watchBytes = 340
)

// TasksWatch is the one line Main reads with a turn while open tasks are stalled (abnormally parked, or a legal wait
// overdue): how many, and the oldest few with why (prompts.RenderTasksWatch). No stalled task: "" (nothing is added,
// zero tokens).
func TasksWatch(items []WatchItem) string {
	if len(items) == 0 {
		return ""
	}
	w := prompts.TasksWatch{Stalled: len(items), More: max(len(items)-watchShown, 0)}
	for _, it := range items[:min(len(items), watchShown)] {
		w.Tasks = append(w.Tasks, prompts.TasksWatchTask{ID: it.ID, Words: clipWords(it.Words, 32), For: it.For})
	}
	return prompts.RenderTasksWatch(w)
}

// WithTasksWatch puts line before text as a model-only context block, its line cut to keep the block within
// watchBytes; text unchanged when line is "".
func WithTasksWatch(text, line string) string {
	if line == "" {
		return text
	}
	block := prompts.RenderTasksWatchBlock(line)
	if len(block) > watchBytes {
		cut := watchBytes - len(block) + len(line) - len("…")
		block = prompts.RenderTasksWatchBlock(strings.ToValidUTF8(line[:cut], "") + "…")
	}
	return block + "\n\n" + text
}

func clipWords(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "…"
}
