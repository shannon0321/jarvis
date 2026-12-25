package assistant

import "github.com/shannon0321/jarvis/server/internal/extmgr"

// machineControlSource is the part of the extensions that says what can be done on each Mac besides handing work to
// its Agents: computer use (cua), its browser (ego) and its live screen. Optional: extensions without it (older ones,
// tests) leave machines_list as it was.
type machineControlSource interface {
	MachineControls() map[string]extmgr.MachineControl
}

// The extensions in this process say it.
var _ machineControlSource = (*extmgr.Manager)(nil)

// machineControls are the Macs computer use or the browser is on for, by machine id; nil when none is, or the
// extensions do not say.
func (s *Service) machineControls() map[string]extmgr.MachineControl {
	if c, ok := s.ext.(machineControlSource); ok {
		return c.MachineControls()
	}
	return nil
}

// screenNotAllowed: macOS was asked whether Persona Screen may record the Mac's screen, and it still may not.
func screenNotAllowed(c extmgr.MachineControl) bool {
	return c.ScreenPermission == "missing" && c.ScreenAsked
}
