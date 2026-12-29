package terminal

import "github.com/shannon0321/jarvis/server/internal/proto"

// SwitchCommand applies the launcher's existing argument transformations for a parked thread or rollback.
// Check the inherited effort before adding bypass flags, which themselves can change the remote route.
type SwitchCommand struct {
	ReadOnly       func(string, []string, string) ([]string, error)
	Bypass         func(string, []string) []string
	InheritsEffort func([]string) bool
	Execution      func([]string, string) []string
}

func (c SwitchCommand) Args(launcher string, argv []string, mode, effort string) ([]string, error) {
	argv, err := c.ReadOnly(launcher, argv, mode)
	if err != nil {
		return nil, err
	}
	if effort != "" && c.InheritsEffort(argv) {
		effort = ""
	}
	if mode == proto.ModeBypass {
		argv = c.Bypass(launcher, argv)
	}
	return c.Execution(argv, effort), nil
}
