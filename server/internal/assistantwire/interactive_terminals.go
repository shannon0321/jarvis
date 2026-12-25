package assistantwire

// InteractiveTerminalsEvent replaces the apps' list of the interactive terminals Agents opened with personad tty-exec
// (assistant/terminalwait); GET /api/v1/interactive-terminals answers the same list.
const InteractiveTerminalsEvent = "interactive_terminals"

func init() {
	Routes = append(Routes, "GET /api/v1/interactive-terminals")
}
