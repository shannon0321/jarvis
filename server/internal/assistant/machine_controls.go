package assistant

import "github.com/shannon0321/jarvis/server/internal/extwire"

// MachineControlPort is the part of the extensions that says what can be done on each Mac besides handing work to
// its Agents: computer use (cua), its browser (ego) and its live screen. Optional: extensions without it (older ones,
// tests) leave machines_list as it was.
type MachineControlPort interface {
	MachineControls() map[string]extwire.MachineControl
}

// machineControls are the Macs computer use or the browser is on for, by machine id; nil when none is, or the
// extensions do not say.
func (s *Service) machineControls() map[string]extwire.MachineControl {
	if c := s.controls; c != nil {
		return c.MachineControls()
	}
	return nil
}

// screenNotAllowed: macOS was asked whether Persona Screen may record the Mac's screen, and it still may not.
func screenNotAllowed(c extwire.MachineControl) bool {
	return c.ScreenPermission == "missing" && c.ScreenAsked
}
