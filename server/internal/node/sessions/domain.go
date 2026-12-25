// Package sessions owns session records, inventory, history and transcript subscriptions.
package sessions

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

type Clock interface {
	Now() time.Time
}

type Domain struct {
	clock     Clock
	sent      sentList
	inventory inventoryTracker
	inputs    inputState
	watches   watchRegistry
	state     State
	listRows  atomic.Int32
}

type Dependencies struct {
	Clock      Clock
	WatchClock WatchClock
	NodeLock   *sync.Mutex
	EvictFiles func()
	ListKey    func([]proto.Session, int) string
}

func New(deps Dependencies) *Domain {
	return &Domain{
		clock:     deps.Clock,
		inventory: inventoryTracker{mu: deps.NodeLock, key: deps.ListKey},
		state:     State{clock: deps.Clock, records: make(map[string]Record)},
		watches:   watchRegistry{mu: deps.NodeLock, evict: deps.EvictFiles, clock: deps.WatchClock},
	}
}

func (d *Domain) now() time.Time { return d.clock.Now() }

func (d *Domain) State() *State { return &d.state }
