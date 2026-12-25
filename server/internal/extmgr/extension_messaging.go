package extmgr

import (
	"github.com/shannon0321/jarvis/sdk/go/wire"
)

// messagingSource is the running extension that has the source, nil when none does.
func (ps *extensions) messagingSource(source string) *hubExtension {
	hp, _ := ps.messagingOwner(source)
	return hp
}

func (ps *extensions) messagingOwner(source string) (*hubExtension, wire.MessagingItem) {
	if ps == nil {
		return nil, wire.MessagingItem{}
	}
	for _, p := range ps.reg.List() {
		if !p.Record.Enabled || p.Problem != "" {
			continue
		}
		for _, it := range p.Manifest.Messaging() {
			if it.ID == source {
				if hp := ps.get(p.Record.ID); hp != nil && hp.proc != nil && hp.proxy != nil {
					return hp, it
				}
				return nil, wire.MessagingItem{}
			}
		}
	}
	return nil, wire.MessagingItem{}
}
