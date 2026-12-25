package osproc

import (
	"os"
	"slices"
)

// WantsHelp reports whether args ask for command help (-h, --help, or help).
func WantsHelp(args []string) bool {
	return slices.ContainsFunc(args, func(a string) bool {
		return a == "-h" || a == "--help" || a == "help"
	})
}

// EnsureHubElevation ensures Administrator privileges on Windows for hub commands that run the hub or install its
// service (`run`, default empty command, and `setup`).
func EnsureHubElevation(rawArgs, hubArgs []string) (bool, int, error) {
	if WantsHelp(hubArgs) {
		return false, 0, nil
	}
	sub := "run"
	if len(hubArgs) > 0 {
		sub = hubArgs[0]
	}
	if sub == "run" || sub == "setup" {
		return EnsureElevated(rawArgs)
	}
	return false, 0, nil
}

// EnsureAssistantElevation ensures Administrator privileges on Windows when running the built-in manager (`assistant`).
// In standalone service mode it relaunches with UAC; in hub-spawned child mode (token read from stdin) it verifies the
// inherited token without detaching stdio.
func EnsureAssistantElevation(rawArgs, assistantArgs []string) (bool, int, error) {
	if WantsHelp(assistantArgs) {
		return false, 0, nil
	}
	if len(assistantArgs) > 0 && assistantArgs[0] == "north-star" {
		return false, 0, nil
	}
	if os.Getenv("PERSONA_ASSISTANT_DEPLOY") == "service" {
		return EnsureElevated(rawArgs)
	}
	return false, 0, RequireElevated()
}

// EnsureManagerElevation ensures Administrator privileges on Windows for standalone manager daemon/service commands.
func EnsureManagerElevation(rawArgs, managerArgs []string) (bool, int, error) {
	if len(managerArgs) == 0 || WantsHelp(managerArgs) {
		return false, 0, nil
	}
	switch managerArgs[0] {
	case "join", "run", "uninstall":
		return EnsureElevated(rawArgs)
	case "install":
		if slices.Contains(managerArgs[1:], "--check") {
			return false, 0, nil
		}
		return EnsureElevated(rawArgs)
	}
	return false, 0, nil
}

// EnsureNodeElevation ensures Administrator privileges on Windows when running the Persona node daemon.
// `--attach` relaunches via UAC when needed; `--stdio` (or bare `node`) verifies the inherited token without breaking
// piped JSON-RPC stdio.
func EnsureNodeElevation(rawArgs, nodeArgs []string) (bool, int, error) {
	if WantsHelp(nodeArgs) {
		return false, 0, nil
	}
	if len(nodeArgs) == 0 || (len(nodeArgs) == 1 && nodeArgs[0] == "--stdio") {
		return false, 0, RequireElevated()
	}
	if nodeArgs[0] == "--attach" {
		return EnsureElevated(rawArgs)
	}
	return false, 0, nil
}

// EnsureLinkElevation ensures Administrator privileges on Windows for persona-link daemon and task-management commands.
func EnsureLinkElevation(rawArgs []string) (bool, int, error) {
	if len(rawArgs) == 0 || WantsHelp(rawArgs) {
		return false, 0, nil
	}
	switch rawArgs[0] {
	case "install", "uninstall", "run", "supervise":
		return EnsureElevated(rawArgs)
	}
	return false, 0, nil
}
