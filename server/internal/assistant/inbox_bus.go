package assistant

import (
	"context"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

// The inbox on the bus: the hub's calls about it (BusHub.request hands the ones it does not know here) and what the
// inbox tells the hub.

// inboxRequest answers the hub's inbox calls; ok false for a method that is not one of them.
func inboxRequest(ctx context.Context, s *Service, method string, decode func(any) error) (any, bool, error) {
	switch method {
	case assistantwire.MethodInboxCollected:
		var p assistantwire.InboxRound
		if err := decode(&p); err != nil {
			return nil, true, err
		}
		if err := s.InboxCollected(ctx, p); err != nil {
			return nil, true, err
		}
		return map[string]any{}, true, nil
	case assistantwire.MethodInboxItem:
		var p struct {
			ID string `json:"id"`
		}
		if err := decode(&p); err != nil {
			return nil, true, err
		}
		raw, ok := s.InboxItemJSON(ctx, p.ID)
		return assistantwire.InboxItemResult{Item: raw, OK: ok}, true, nil
	case assistantwire.MethodInboxForget:
		var p struct {
			Source string `json:"source"`
		}
		if err := decode(&p); err != nil {
			return nil, true, err
		}
		n, err := s.InboxForget(ctx, p.Source)
		if err != nil {
			return nil, true, err
		}
		return map[string]any{"deleted": n}, true, nil
	case assistantwire.MethodInboxRepoMutes:
		var p assistantwire.InboxRepoMutes
		if err := decode(&p); err != nil {
			return nil, true, err
		}
		repos, err := s.InboxRepoMutes(ctx, p)
		if err != nil {
			return nil, true, err
		}
		return map[string]any{"repos": repos}, true, nil
	}
	return nil, false, nil
}

// InboxChanged tells the hub inbox items changed (inbox.changed, one way).
func (b *BusHub) InboxChanged(_ context.Context, c assistantwire.InboxChanged) {
	if err := b.notifyHub(assistantwire.EventInboxChanged, c); err != nil {
		b.opts.Logf("assistant: %s: %v", assistantwire.EventInboxChanged, err)
	}
}
