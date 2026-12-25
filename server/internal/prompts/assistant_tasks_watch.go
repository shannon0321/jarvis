package prompts

// TasksWatch is the [Tasks Watch] line Main reads with a turn while open tasks are stalled (assistant/tasks_watch.md):
// how many are stalled, the oldest few with why and for how long, and how many more there are.
type TasksWatch struct {
	Stalled, More int
	Tasks         []TasksWatchTask
}

// TasksWatchTask is one stalled task on the line: its id, the stall in a few words (already clipped) and how long it
// lasted.
type TasksWatchTask struct {
	ID, Words, For string
}

func RenderTasksWatch(w TasksWatch) string { return render("assistant/tasks_watch", w) }

// RenderTasksWatchBlock is a [Tasks Watch] line as the model-only context block a message carries
// (assistant/tasks_watch_block.md).
func RenderTasksWatchBlock(line string) string { return render("assistant/tasks_watch_block", line) }
