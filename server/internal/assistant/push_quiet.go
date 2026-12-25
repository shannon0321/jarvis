package assistant

import (
	"context"
	"sync"

	"github.com/shannon0321/jarvis/server/internal/assistant/ownerattention"
)

// The hub's low-distraction mode, as the assistant honours it. The hub filters the phone pushes by level; what never was a hub push is the assistant's to hold back: with
// the switch on, an ordinary agent card does not climb to the owner on its own (ask_route.go askTick; owner-only
// cards keep their absolute deadline and needs_you release), an escalated card pushes only when what it asks is the
// owner's alone, urgent or irreversible (escalateLevel), and leader progress reaches the owner through the briefing
// and the board instead of a card (leaderReportLevel). An fyi push never goes out at P0 (notifyOwner). With the switch
// off, everything is as before.

// quietSwitch overrides the hub's answer in tests.
type quietSwitch struct {
	mu sync.Mutex
	// force, when set, answers instead of the hub's hello (tests).
	force *bool
}

// quietModeOn says whether the hub's push tiering switch is on, as its hello last said (Hello.QuietPush; the hub sends
// manager.updated when the switch changes). The manager never reads the hub's settings itself (db/settings.go: each
// side has its own), and an older hub that does not send it is off.
func (s *Service) quietModeOn(ctx context.Context) bool {
	b := &s.pushQuiet
	b.mu.Lock()
	force := b.force
	b.mu.Unlock()
	if force != nil {
		return *force
	}
	return s.hello(ctx).QuietPush
}

// notifyOwner has the hub push n (notify.request) at the level its attention allows (ownerattention.Level: an fyi
// never interrupts), and counts it by attention and level in the availability record (ownerattention.EmissionEvent).
func (s *Service) notifyOwner(ctx context.Context, n Notification) (NotifyResult, error) {
	n.Level = ownerattention.Level(n.Attention, n.Level)
	s.workEvent(n.DeviceID, n.SessionID, ownerattention.EmissionEvent, ownerattention.Emission(n.Kind, n.Attention, n.Level))
	return s.hub.NotifyRequest(ctx, NotifyRequest{Notification: n})
}
