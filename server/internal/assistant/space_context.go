package assistant

import (
	"cmp"
	"context"
	"time"
)

// spaceLookupTimeout bounds asking the conversation's computer for its space when the manager never noted it.
const spaceLookupTimeout = 2 * time.Second

// contextTrack is the track conversation p.SessionID works in when that is one other than the main space, else "".
// The main conversation belongs to the main space. Other conversations use the recorded space or the node's
// session directory, including subdirectories of a track.
func (s *Service) contextTrack(ctx context.Context, p ContextParams) string {
	id := p.SessionID
	if id == "" || s.isMain(ctx, id) {
		return ""
	}
	if space, ok := s.notedSpaces(ctx, []string{id})[id]; ok {
		return space
	}
	machine := cmp.Or(p.MachineID, s.settings(ctx).MachineID)
	if machine == "" {
		return ""
	}
	lctx, cancel := context.WithTimeout(ctx, spaceLookupTimeout)
	defer cancel()
	if c, ok := s.session(lctx, machine, id); ok {
		return runSpace(c)
	}
	return ""
}
