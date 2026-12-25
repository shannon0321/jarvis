package prompts

// RenderInteractiveTTY explains how an Agent can hand terminal input to the owner.
func RenderInteractiveTTY() string { return render("agents/interactive_tty", nil) }

// RenderInteractiveA2A gives a session with Persona collaboration tools its native routing rule.
func RenderInteractiveA2A() string { return render("agents/interactive_a2a", nil) }

// RenderCodexWorkerQuestions directs a managed Codex session to its decision channels.
func RenderCodexWorkerQuestions() string { return render("agents/codex_worker_questions", nil) }
