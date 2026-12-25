package prompts

// TodoHandoff carries the head to check and the deadline together with the supervisor's message.
type TodoHandoff struct {
	Text, Head, Until string
}

func RenderTodoHandoff(v TodoHandoff) string { return render("assistant/task_handoff", v) }

type TodoHandoffResult struct {
	Todo, Title, Head, Check, Result, Detail string
}

func RenderTodoHandoffResult(v TodoHandoffResult) string {
	return render("assistant/task_handoff_result", v)
}
