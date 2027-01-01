package assistant

import "time"

// The weekly report still reads timestamps from legacy dispatch records.
const (
	dispatchSettingKey = "agents.dispatch.tasks"
	dispatchKeep       = 7 * 24 * time.Hour
	dispatchKeepMost   = 200
)

type dispatchTask struct {
	At time.Time `json:"at"`
}

// canonical is machine's id as the manager keeps it.
func (s *Service) canonical(machine string) string {
	if s.devs != nil {
		return s.devs.Canonical(machine)
	}
	return machine
}
