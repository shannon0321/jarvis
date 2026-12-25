package assistant

import (
	"context"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

// useHerdrTabName: a session in a herdr tab is named after the tab (agents.display, internal/assistant/agentsdisplay).
// The hub's default manager keeps the choice for every manager.
func (s *Service) useHerdrTabName(ctx context.Context) bool {
	if s.fleetOn() {
		// An Agent's manager may differ from the one that stores this hub-wide choice.
		var shared struct {
			UseHerdrTabName *bool `json:"use_herdr_tab_name"`
		}
		readCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		err := s.appCall(readCtx, assistantwire.AppSettings, assistantwire.AgentsDisplayGet, nil, &shared)
		cancel()
		if err == nil && shared.UseHerdrTabName != nil {
			return *shared.UseHerdrTabName
		}
	}
	d, err := s.agentsDisplay.Read(ctx)
	return err == nil && d.UseHerdrTabName
}
