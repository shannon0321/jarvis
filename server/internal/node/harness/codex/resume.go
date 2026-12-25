package codex

import "github.com/shannon0321/jarvis/server/internal/proto"

func ResumePermission(mode, sandbox, approval string) string {
	switch {
	case sandbox == "read-only":
		return "plan"
	case sandbox == "danger-full-access" && approval == "never":
		return proto.ModeBypass
	case sandbox == "workspace-write" && mode == proto.ModeBypass:
		return ""
	default:
		return mode
	}
}
