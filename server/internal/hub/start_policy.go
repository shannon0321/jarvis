package hub

func startsAsync(asked bool, resume, launcher, agentType string, runtimeAsync bool) bool {
	return asked && resume == "" && (agentType == "claude" || agentType == "" && (launcher != "agy" || runtimeAsync) ||
		runtimeAsync && (agentType == "codex" || agentType == "agy"))
}

func desktopStartLauncher(launcher string) bool {
	return launcher == "claude-desktop" || launcher == "codex-app"
}
